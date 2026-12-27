// SPDX-License-Identifier: Apache-2.0

// 빌드 컨텍스트 zip 올리기. 한 번에 8 MiB씩 순서대로 보내고, 다음에 보낼 자리는 빌더 노드가 정한다(응답의 held).
// 끊기면 같은 파일로 이어 올린다. 이어 올리기 정보(업로드 ID·파일 이름·크기·digest)는 이 브라우저 localStorage에 둔다. 비밀값은 없다.
import { api, ApiError, newOpId } from '../api/client';
import type { DOp } from '../api/dto';
import { putZipRange, zipUpload, zipUploadsPath, type ZipUploadView } from '../api/endpoints';
import { tr } from '../i18n';
import { abortZipParts, chunkedZipParts } from './zipUploadChunks';

export const ZIP_CHUNK_MAX = 500 * 1024 * 1024;
const HASH_STEP = 4 * 1024 * 1024;
/** 요청 하나에 싣는 크기(서버의 상한) */
const CHUNK = 8 * 1024 * 1024;
const toHex = (b: Uint8Array) => Array.from(b, (x) => x.toString(16).padStart(2, '0')).join('');
/** way: 올리기를 시작한 방식. 없으면 조각 방식 */
export type ZipSaved = { way?: 'stream' | 'chunks'; upload: string; name: string; bytes: number; modified: number; digest: string; sent: number; finishOpId?: string };
export type ZipProgress = { phase: 'hash' | 'send' | 'finish'; sent: number; total: number };

const key = (t: string, id: string) => `sfc.zipUpload.${t}/${id}`;
export function loadZipSaved(t: string, id: string): ZipSaved | undefined {
  try {
    const v = localStorage.getItem(key(t, id));
    return v ? (JSON.parse(v) as ZipSaved) : undefined;
  } catch {
    return undefined;
  }
}
export const storeZipSaved = (t: string, id: string, v: ZipSaved | undefined) => {
  try {
    if (v) localStorage.setItem(key(t, id), JSON.stringify(v));
    else localStorage.removeItem(key(t, id));
  } catch {
    // 저장 못 하면 이어 올리기만 안 된다
  }
};
export const sameFile = (s: ZipSaved, f: File) => s.name === f.name && s.bytes === f.size && s.modified === f.lastModified;

export class ZipPaused extends Error {
  constructor() {
    super('paused');
    this.name = 'ZipPaused';
  }
}

const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms));
const changed = () => new Error(tr('파일이 바뀌었거나 읽을 수 없습니다. 파일을 다시 고르세요.'));

/** 파일 전체의 SHA-256. 조각씩 읽어 넣으므로 메모리는 조각 하나 크기이고, 조각 사이에 화면에 차례를 넘긴다 */
export async function hashFile(file: File, stop: () => boolean): Promise<string> {
  const { sha256 } = await import('@noble/hashes/sha2.js');
  const h = sha256.create();
  for (let at = 0; at < file.size; at += HASH_STEP) {
    if (stop()) throw new ZipPaused();
    let bytes: ArrayBuffer;
    try {
      bytes = await file.slice(at, Math.min(file.size, at + HASH_STEP)).arrayBuffer();
    } catch {
      throw changed();
    }
    if (bytes.byteLength !== Math.min(file.size - at, HASH_STEP)) throw changed();
    h.update(new Uint8Array(bytes));
    await sleep(0);
  }
  if (stop()) throw new ZipPaused();
  return toHex(h.digest());
}

/** 다시 해도 같은 거절: 저장해 둔 이어 올리기 정보를 버리고 그 까닭을 말한다 */
function refusal(e: unknown): Error | undefined {
  if (!(e instanceof ApiError)) return undefined;
  switch (e.code) {
    case 'bad-zip':
      return new Error(tr('올린 zip을 빌드 컨텍스트로 쓸 수 없습니다(바깥을 가리키는 경로, Dockerfile 없음, 또는 파일 손상). zip을 고쳐 다시 올리세요.'));
    case 'too-large':
      return new Error(tr('zip이 빌드 설정의 캐시 한도에 들어가지 않거나, 풀면 빌드 입력 한도보다 큽니다.'));
    case 'stale-id':
    case 'conflict':
      return new Error(tr('그 사이 컨텍스트나 빌드 설정이 바뀌었거나 업로드가 만료됐습니다. 다시 저장하면 처음부터 올립니다.'));
    case 'id-used':
      return new Error(tr('이 업로드는 이미 다른 파일이나 저장된 버전에 쓰였습니다. 다시 저장하면 새로 올립니다.'));
    case 'digest':
      return changed();
  }
  return undefined;
}

type ZipJob = { tenant: string; ctx: string; file: File; opId: string; stop: () => boolean; onProgress: (p: ZipProgress) => void };

/** 올리기 한 번. 시작하기 전에 클러스터가 받는 방식을 묻고, 시작한 업로드는 그 방식으로 잇는다 */
export async function chunkedZip(o: ZipJob): Promise<{ op: DOp }> {
  const saved = loadZipSaved(o.tenant, o.ctx);
  const way = saved && sameFile(saved, o.file) ? (saved.way ?? 'chunks') : (await api.get<{ way: 'stream' | 'chunks' }>(zipUploadsPath(o.tenant, o.ctx))).way;
  return way === 'stream' ? streamZip(o) : chunkedZipParts(o);
}

async function streamZip(o: ZipJob): Promise<{ op: DOp }> {
  const { tenant, ctx, file } = o;
  let saved = loadZipSaved(tenant, ctx);
  if (saved && !sameFile(saved, file)) saved = undefined;
  if (!saved) {
    o.onProgress({ phase: 'hash', sent: 0, total: file.size });
    const digest = await hashFile(file, o.stop);
    saved = { way: 'stream', upload: `web-${o.opId}`, name: file.name, bytes: file.size, modified: file.lastModified, digest, sent: 0 };
    storeZipSaved(tenant, ctx, saved);
  }
  const id = { upload: saved.upload, length: file.size, digest: saved.digest };
  const report = (held: number) => {
    saved = { ...saved!, sent: held };
    storeZipSaved(tenant, ctx, saved);
    o.onProgress({ phase: 'send', sent: held, total: file.size });
  };
  // 같은 요청을 다시 해도 되는 실패(다른 탭·끊긴 직전 요청의 busy, 5xx, 연결 끊김)는 잠깐 뒤 다시
  const retry = async (call: () => Promise<ZipUploadView>): Promise<ZipUploadView> => {
    for (let k = 0; ; k++) {
      try {
        return await call();
      } catch (e) {
        const known = refusal(e);
        if (known) {
          storeZipSaved(tenant, ctx, undefined);
          throw known;
        }
        const busy = e instanceof ApiError && e.code === 'busy';
        if (busy && k >= 3) throw new Error(tr('이 업로드를 다른 곳(다른 탭일 수 있습니다)에서 보내는 중입니다. 그쪽이 끝난 뒤 다시 저장하세요.'));
        if (!busy && (k >= 2 || (e instanceof ApiError && e.status >= 400 && e.status < 500))) throw e;
        await sleep(800 * (k + 1));
      }
    }
  };
  let held = (await retry(() => zipUpload(tenant, ctx, id))).held;
  report(held);
  for (let stuck = 0; held < file.size; ) {
    if (o.stop()) throw new ZipPaused();
    const from = held;
    held = (await retry(() => putZipRange(tenant, ctx, id, from, file.slice(from, Math.min(file.size, from + CHUNK))))).held;
    report(held);
    stuck = held > from ? 0 : stuck + 1;
    if (stuck > 3) throw new Error(tr('빌더 노드가 더 받지 않습니다. 잠시 뒤 다시 저장하면 이어 올립니다.'));
  }
  o.onProgress({ phase: 'finish', sent: file.size, total: file.size });
  const fid = saved.finishOpId ?? newOpId();
  storeZipSaved(tenant, ctx, { ...saved, finishOpId: fid });
  let res: { op: DOp };
  try {
    res = await api.post<{ op: DOp }>(`${zipUploadsPath(tenant, ctx)}/${encodeURIComponent(id.upload)}/finish`, { opId: fid, length: id.length, digest: id.digest });
  } catch (e) {
    const known = refusal(e);
    if (!known) throw e;
    storeZipSaved(tenant, ctx, undefined);
    throw known;
  }
  if (res.op.state === 'applied') storeZipSaved(tenant, ctx, undefined);
  else if (res.op.state === 'failed' || res.op.state === 'rejected') storeZipSaved(tenant, ctx, { ...saved, finishOpId: undefined });
  return res;
}

/** 멈춘 업로드 버리기. 조각 업로드는 노드에서도 지우고, 그 밖에는 이 브라우저의 기록만 지운다(빌더 노드의 것은 만료된다) */
export async function abortZip(tenant: string, ctx: string) {
  const s = loadZipSaved(tenant, ctx);
  storeZipSaved(tenant, ctx, undefined);
  if (s && s.way !== 'stream') await abortZipParts(tenant, ctx, s);
}
