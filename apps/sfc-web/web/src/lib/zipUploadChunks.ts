// SPDX-License-Identifier: Apache-2.0

// 클러스터의 모든 서버가 app-folder-build를 알리기 전의 zip 올리기: 4 MiB 조각을 빠진 것만 보낸다(노드 업로드는 약 24시간 열려 있다).
import { api, ApiError, newOpId } from '../api/client';
import type { DOp } from '../api/dto';
import { putZipChunk, zipParts, zipUploadsPath, type ZipPartsView } from '../api/endpoints';
import { sha256Hex } from './cryptoCompat';
import { loadZipSaved, sameFile, storeZipSaved as store, ZipPaused, type ZipProgress, type ZipSaved } from './zipUpload';
import { tr } from '../i18n';

const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms));
const sentOf = (u: ZipPartsView) => Math.max(0, u.length - (u.missingChunks ?? []).reduce((a, n) => a + (n === u.chunks - 1 ? u.length - n * u.chunkBytes : u.chunkBytes), 0));

/** 조각 올리기 한 번. begin op가 적용되지 않으면 그 op를, 끝나면 finish op를 돌려준다 */
export async function chunkedZipParts(o: { tenant: string; ctx: string; file: File; opId: string; stop: () => boolean; onProgress: (p: ZipProgress) => void }): Promise<{ op: DOp }> {
  const { tenant, ctx, file } = o;
  let saved = loadZipSaved(tenant, ctx);
  if (saved && !sameFile(saved, file)) saved = undefined;
  if (!saved) {
    o.onProgress({ phase: 'hash', sent: 0, total: file.size });
    const digest = await sha256Hex(await file.arrayBuffer());
    let r = await api.post<{ op: DOp }>(zipUploadsPath(tenant, ctx), { opId: o.opId, length: file.size, digest });
    // 결과를 아직 모르면 잠깐 묻고, 그래도 모르면 그 op를 보여 준다(다시 하면 같은 opId로 같은 업로드)
    for (let i = 0; i < 10 && ['pending', 'running', 'unknown'].includes(r.op.state); i++) {
      await sleep(1000);
      r = await api.post<{ op: DOp }>(`/ops/${encodeURIComponent(o.opId)}/result`);
    }
    // 시작이 적용되기 전에는 다음 단계로 넘어가면 안 되므로 결과 모름은 오류로 올린다(다시 하면 같은 opId)
    if (['pending', 'running', 'unknown'].includes(r.op.state)) throw new Error(tr('업로드 시작 결과를 아직 모릅니다. 다시 시도하면 같은 작업으로 이어 갑니다.'));
    if (r.op.state !== 'applied') return r;
    saved = { way: 'chunks', upload: `web-${o.opId}`, name: file.name, bytes: file.size, modified: file.lastModified, digest, sent: 0 };
    store(tenant, ctx, saved);
  }
  let u: ZipPartsView;
  try {
    u = await zipParts(tenant, ctx, saved.upload);
    if (u.expiresAt && Date.parse(u.expiresAt) <= Date.now()) throw new ApiError(404, { code: 'not-found', message: 'expired' });
  } catch (e) {
    if (e instanceof ApiError && e.status === 404) {
      store(tenant, ctx, undefined);
      throw new Error(tr('이어 올릴 업로드가 노드에 없습니다(끝났거나 취소됨). 다시 저장하면 처음부터 올립니다.'));
    }
    throw e;
  }
  const report = (v: ZipPartsView) => {
    const sent = sentOf(v);
    saved = { ...saved!, sent };
    store(tenant, ctx, saved);
    o.onProgress({ phase: 'send', sent, total: v.length });
  };
  report(u);
  for (let round = 0; round < 100 && (u.missingChunks ?? []).length; round++) {
    const missing = [...(u.missingChunks ?? [])];
    let next = 0;
    const worker = async () => {
      while (next < missing.length) {
        if (o.stop()) return;
        const n = missing[next++];
        const blob = file.slice(n * u.chunkBytes, Math.min(file.size, (n + 1) * u.chunkBytes));
        for (let k = 0; ; k++) {
          try {
            const v = await putZipChunk(tenant, ctx, saved!.upload, n, blob);
            u = v;
            report(v);
            break;
          } catch (e) {
            // 409 conflict: 올리는 사이 업로드 revision이 움직였으면 같은 조각을 다시 보내면 된다(#229, 확인된 부분은 건너뜀).
            // 몇 번 다시 보내도 같으면 컨텍스트·정책이 바뀌었거나 업로드가 만료된 것(#215): 이 업로드는 더 못 쓴다
            if (e instanceof ApiError && e.status === 409 && e.code === 'conflict') {
              if (k < 2) {
                await sleep(300 * (k + 1));
                continue;
              }
              store(tenant, ctx, undefined);
              throw new Error(tr('그 사이 컨텍스트나 빌드 설정이 바뀌었거나 업로드가 만료됐습니다. 다시 저장하면 처음부터 올립니다.'));
            }
            // 그 밖의 4xx(길이·digest·없는 업로드)는 다시 보내도 같다. 503 storage-unavailable 등 5xx는 잠깐 뒤 다시
            if (k >= 2 || (e instanceof ApiError && e.status >= 400 && e.status < 500)) throw e;
            await sleep(800 * (k + 1));
          }
        }
      }
    };
    await Promise.all([worker(), worker(), worker()]);
    if (o.stop()) throw new ZipPaused();
    u = await zipParts(tenant, ctx, saved.upload);
    report(u);
  }
  o.onProgress({ phase: 'finish', sent: u.length, total: u.length });
  const fid = saved.finishOpId ?? newOpId();
  store(tenant, ctx, { ...saved, finishOpId: fid });
  let res: { op: DOp };
  try {
    res = await api.post<{ op: DOp }>(`${zipUploadsPath(tenant, ctx)}/${encodeURIComponent(saved.upload)}/finish`, { opId: fid });
  } catch (e) {
    // 422 part-refused: 다 받았지만 컨텍스트 zip이 아니다(경로·Dockerfile 없음·풀면 너무 큼). 같은 파일로는 다시 해도 같다
    if (e instanceof ApiError && e.status === 422 && e.code === 'part-refused') {
      store(tenant, ctx, undefined);
      throw new Error(tr('올린 zip을 빌드 컨텍스트로 쓸 수 없습니다(바깥을 가리키는 경로, Dockerfile 없음, 또는 풀면 빌드 입력 한도보다 큼). zip을 고쳐 다시 올리세요.'));
    }
    throw e;
  }
  if (res.op.state === 'applied') store(tenant, ctx, undefined);
  else if (res.op.state === 'failed' || res.op.state === 'rejected') store(tenant, ctx, { ...saved, finishOpId: undefined });
  return res;
}

/** 조각으로 시작한 업로드를 노드에서 버리기 */
export async function abortZipParts(tenant: string, ctx: string, s: ZipSaved) {
  try {
    await api.del(`${zipUploadsPath(tenant, ctx)}/${encodeURIComponent(s.upload)}`, { opId: newOpId() });
  } catch (e) {
    if (!(e instanceof ApiError && e.status === 404)) throw e;
  }
}
