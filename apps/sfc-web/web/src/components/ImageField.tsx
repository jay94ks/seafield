// SPDX-License-Identifier: Apache-2.0

import { useEffect, useState } from 'react';
import { loadImageCatalog } from '../lib/imageCatalog';
import { ApiError } from '../api/client';
import { resolveImage } from '../api/endpoints';
import type { ImageResolveView, ImageView } from '../api/types';
import { usePoll } from '../lib/usePoll';
import { ago, middle } from '../lib/format';
import { Dialog } from './Dialog';
import { Badge, Field, Segmented } from './ui';
import { Empty, Load } from './states';
import { tr } from '../i18n';

/**
 * 고른 이미지를 원문에 쓸 이름으로: 저장소 주소/repo:tag. 태그를 digest로 바꿔 고정하지 않는다(Jay 2026-11-28:
 * digest 고정은 이미 만들어진 컨테이너에만 해당). 태그가 없는 이미지만 digest로 적는다.
 */
export function imageRef(i: Pick<ImageView, 'repo' | 'tag' | 'digest'>, endpoint: string | undefined): string {
  const host = endpoint ? `${endpoint.replace(/\/+$/, '')}/` : '';
  return i.tag ? `${host}${i.repo}:${i.tag}` : `${host}${i.repo}@${i.digest}`;
}

/** 형식 검사(브라우저에서 할 수 있는 것만): 저장소/경로[:태그][@sha256:64hex] */
export function imageRefProblem(v: string): string | undefined {
  if (!v) return tr('이미지 참조를 넣어 주세요.');
  if (/\s/.test(v)) return tr('이미지 참조에 빈칸이 있습니다.');
  if (!/^[a-z0-9][a-z0-9._\-/:]*[a-z0-9](:[\w][\w.-]{0,127})?(@sha256:[0-9a-f]{64})?$/.test(v)) return tr('저장소/이름:태그 또는 @sha256:… 형식이 아닙니다.');
  return undefined;
}

// 최근 사용: 이 브라우저에만(웹 서버에 저장하지 않음). 저장이 막혀도 동작은 그대로.
const RECENT_KEY = 'sfc.recent-images';
interface Recent {
  ref: string;
  at: string;
  note?: string;
}
export function recentImages(): Recent[] {
  try {
    return (JSON.parse(localStorage.getItem(RECENT_KEY) ?? '[]') as Recent[]).slice(0, 10);
  } catch {
    return [];
  }
}
export function rememberImage(ref: string, note?: string) {
  try {
    const next = [{ ref, at: new Date().toISOString(), note }, ...recentImages().filter((r) => r.ref !== ref)].slice(0, 10);
    localStorage.setItem(RECENT_KEY, JSON.stringify(next));
  } catch {
    /* 저장 불가 */
  }
}

type Tab = 'list' | 'manual' | 'recent';

/** 이미지 참조 확인 실패 코드(#237, sfcd image-resolve) */
const RESOLVE_FAIL: Record<string, string> = {
  'not-found': tr('이 태그나 digest를 찾지 못했습니다'),
  unauthorized: tr('저장소 로그인에 실패했습니다. 외부 저장소의 로그인 정보를 확인하세요'),
  denied: tr('로그인은 됐지만 이 이미지를 읽을 권한이 없습니다'),
  unavailable: tr('저장소에 닿지 않습니다'),
  unsupported: tr('지원하지 않는 이미지 형식입니다'),
  timeout: tr('저장소가 제때 답하지 않았습니다'),
  cancelled: tr('확인이 취소됐습니다. 다시 확인해 보세요'),
  'metadata-budget': tr('이미지 정보가 너무 커서 읽기를 멈췄습니다'),
  'image-budget': tr('이미지가 받을 수 있는 크기를 넘습니다'),
  'invalid-ca': tr('외부 저장소의 CA 인증서를 쓸 수 없습니다'),
  'invalid-credential': tr('외부 저장소의 로그인 정보(비밀값)를 쓸 수 없습니다'),
  'invalid-source': tr('외부 저장소 정의가 올바르지 않습니다'),
};
function digestMiss(code?: string) {
  if (code === 'untrusted') return tr('신뢰 규칙에 없어 저장소에 묻지 않았습니다');
  if (code === 'source-revoked' || code === 'source-not-ready') return tr('저장소를 쓸 수 없어 묻지 않았습니다');
  return (code && RESOLVE_FAIL[code]) ?? (code ? tr('읽지 못했습니다 ({code})', { code }) : tr('읽지 못했습니다'));
}
function findRow(r: ImageResolveView): ['ok' | 'er' | 'wa' | 'un', React.ReactNode] {
  const at = r.registry ? <code>{r.registry}</code> : null;
  if (r.code === 'source-revoked') return ['er', <>{tr('맞는 외부 저장소 정의{p0}가 지워졌거나 꺼져 있습니다', { p0: r.source ? ` ${r.source}` : '' })}</>];
  if (r.code === 'source-not-ready') return ['wa', <>{tr('외부 저장소 {name}를 읽을 노드가 없습니다. 외부 저장소 탭에서 노드를 연결하세요', { name: r.source ?? r.registry ?? '' })}</>];
  if (r.registryKind === 'builtin') return ['ok', <>{tr('내장 저장소')}{r.source ? ` ${r.source}` : ''} {at}</>];
  if (r.registryKind === 'external') return ['ok', <>{tr('외부 저장소')}{' '}{r.source ?? ''} {at}</>];
  return ['ok', <>{tr('공개 저장소')}{' '}{at} {' '}{tr('· 로그인 없이 받음')}</>];
}
function TrustMiss({ r }: { r: ImageResolveView }) {
  const rules = r.rules ?? [];
  return (
    <span className="col" style={{ gap: 4 }}>
      <span>{r.reason ?? tr('신뢰 출처가 아님')}</span>
      {rules.length > 0 && (
        <span>
          {tr('이 테넌트 규칙')}{' '}
          {rules.map((x, i) => (
            <span key={i}>
              <code style={{ whiteSpace: 'nowrap' }}>
                {x.registry}/{x.repository}
              </code>{' '}
            </span>
          ))}
        </span>
      )}
    </span>
  );
}

/** 직접 입력 확인 결과 네 줄(형식 → 저장소 → 신뢰 → digest). sfcd image-resolve(#237)는 신뢰를 먼저 보고, 신뢰 안 되면 저장소에 묻지 않는다. */
function ResolveSteps({ problem, r, waiting, failed }: { problem?: string; r?: ImageResolveView; waiting: boolean; failed?: string }) {
  const row = (label: string, tone: 'ok' | 'er' | 'wa' | 'un' | 'pr', text: React.ReactNode) => (
    <div className="row" style={{ gap: 8 }}>
      <Badge tone={tone}>{tone === 'ok' ? '✓' : tone === 'er' ? '✕' : tone === 'pr' ? '…' : '–'}</Badge>
      <b style={{ width: 90, flex: 'none' }}>{label}</b>
      <span className="muted" style={{ flex: 1, minWidth: 0 }}>
        {text}
      </span>
    </div>
  );
  if (problem) return <div className="col small">{row(tr('형식 확인'), 'er', problem)}</div>;
  return (
    <div className="col small" style={{ gap: 6 }}>
      {row(tr('형식 확인'), 'ok', tr('맞음'))}
      {failed ? (
        row(tr('저장소 찾기'), 'un', failed)
      ) : waiting || !r ? (
        row(tr('저장소 찾기'), 'pr', tr('확인 중'))
      ) : (
        <>
          {row(tr('저장소 찾기'), ...findRow(r))}
          {row(tr('신뢰 정책'), r.trusted !== false && r.code !== 'untrusted' ? 'ok' : 'er', r.trusted !== false && r.code !== 'untrusted' ? tr('신뢰 출처') : <TrustMiss r={r} />)}
          {row(tr('digest 확인'), r.digest && !r.code ? 'ok' : r.code === 'untrusted' || r.code === 'source-revoked' || r.code === 'source-not-ready' ? 'un' : 'er', r.digest && !r.code ? <code>{middle(r.digest, 11, 4)}</code> : digestMiss(r.code))}
        </>
      )}
    </div>
  );
}

interface PickRow {
  key: string;
  registry: string;
  external: boolean;
  repo: string;
  tag: string;
  pushedAt?: number;
  ref: string;
}

/**
 * 이미지 고르기 다이얼로그(캔버스 UI-3F 눌렀을 때): 목록에서 고르기 / 직접 입력 / 최근 사용. 고른 참조를 그대로 넣는다.
 * 목록은 이미지 관리(UI-84)와 같은 웹 캐시다.
 */
export function ImagePickDialog({ tenant, current = '', onPick, onClose }: { tenant: string; current?: string; onPick: (ref: string) => void; onClose: () => void }) {
  const [tab, setTab] = useState<Tab>('list');
  // 목록
  const list = usePoll((s) => loadImageCatalog(tenant, false, s), [tenant], 0);
  const [find, setFind] = useState('');
  const [reg, setReg] = useState('');
  const [sel, setSel] = useState<PickRow>();
  // 직접 입력
  const [manual, setManual] = useState(current);
  const [checked, setChecked] = useState<string>();
  const [res, setRes] = useState<ImageResolveView>();
  const [resFail, setResFail] = useState<string>();
  const [resolving, setResolving] = useState(false);
  // 최근
  const [recent] = useState(recentImages);
  const [recentSel, setRecentSel] = useState<string>();

  const problem = imageRefProblem(manual);
  const check = async () => {
    if (problem || checked === manual) return;
    setChecked(manual);
    setRes(undefined);
    setResFail(undefined);
    setResolving(true);
    try {
      setRes(await resolveImage(tenant, manual));
    } catch (e) {
      setResFail(
        e instanceof ApiError && e.code === 'invalid-ref'
          ? tr('이미지 참조 형식이 맞지 않습니다. 저장소/이름:태그 또는 @sha256:… 형식으로 넣으세요')
          : e instanceof ApiError && (e.status === 404 || e.status === 501)
            ? tr('서버 기능 대기: 실행 전 확인에서 검사합니다')
            : tr('확인하지 못했습니다. 실행 전 확인에서 다시 검사합니다'),
      );
    } finally {
      setResolving(false);
    }
  };
  useEffect(() => {
    if (checked && checked !== manual) {
      setRes(undefined);
      setResFail(undefined);
    }
  }, [manual, checked]);

  const result: string | undefined =
    tab === 'list' ? sel?.ref : tab === 'recent' ? recentSel : problem ? undefined : manual;
  const use = () => {
    if (!result) return;
    rememberImage(result);
    onPick(result);
    onClose();
  };
  const rowsAll: PickRow[] = (list.data?.groups ?? []).flatMap((g) =>
    (g.page?.items ?? []).flatMap((i) =>
      (i.tags.length ? i.tags : ['']).map((tag) => ({
        key: `${g.reg.id}/${i.repository}@${i.digest}:${tag}`,
        registry: g.reg.id,
        external: g.external,
        repo: i.repository,
        tag,
        pushedAt: i.pushedAt,
        ref: imageRef({ repo: i.repository, tag, digest: i.digest }, g.reg.endpoint),
      })),
    ),
  );
  const regName = (id: string, external: boolean) => (external ? tr('외부 {n}', { n: id }) : id === 'builtin' ? tr('내장') : id);
  const broken = (list.data?.groups ?? []).filter((g) => g.error || g.page?.code);

  return (
    <Dialog
      title={tr('이미지 고르기')}
      onClose={onClose}
      width={720}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose}>
            {tr('취소')}</button>
          <button type="button" className="btn primary" disabled={!result} onClick={use}>
            {tr('이 이미지 쓰기')}</button>
        </>
      }
    >
      <div style={{ marginBottom: 12 }}>
        <Segmented
          label={tr('고르는 방법')}
          value={tab}
          onChange={setTab}
          options={[
            ['list', tr('목록에서 고르기')],
            ['manual', tr('직접 입력')],
            ['recent', tr('최근 사용')],
          ]}
        />
      </div>
      {tab === 'list' && (
          <div className="col" style={{ gap: 8 }}>
            <div className="row small">
              <Field label={tr('찾기')}>
                <input type="search" value={find} onChange={(e) => setFind(e.target.value)} placeholder={tr('이미지 이름')} style={{ width: 220 }} />
              </Field>
              <Field label={tr('저장소')}>
                <select value={reg} onChange={(e) => setReg(e.target.value)}>
                  <option value="">{tr('전체')}</option>
                  {(list.data?.groups ?? []).map((g) => (
                    <option key={g.reg.id} value={g.reg.id}>
                      {regName(g.reg.id, g.external)}
                    </option>
                  ))}
                </select>
              </Field>
            </div>
            {broken.map((g) => (
              <div key={g.reg.id} className="note wa small">{tr('{id} 저장소의 목록을 읽지 못했습니다({code})', { id: regName(g.reg.id, g.external), code: g.page?.code ?? (g.error instanceof ApiError ? g.error.code : tr('연결 오류')) })}</div>
            ))}
            {!!list.data?.unread.length && <span className="small muted">{tr('읽는 노드가 없어 목록에 없는 외부 저장소: {names}', { names: list.data.unread.join(', ') })}</span>}
            <Load q={list}>
              {() => {
                const rows = rowsAll.filter((i) => (!reg || i.registry === reg) && (!find || `${i.repo}:${i.tag}`.toLowerCase().includes(find.toLowerCase())));
                return rows.length === 0 ? (
                  <Empty kind={find || reg ? 'filtered' : 'first'} title={find || reg ? tr('찾는 이미지가 없습니다') : tr('이 테넌트에 이미지가 없습니다')} />
                ) : (
                  <div className="table-wrap">
                    <table className="tbl">
                      <thead>
                        <tr>
                          <th>{tr('이미지 · 태그')}</th>
                          <th>{tr('저장소')}</th>
                          <th>{tr('올린 때')}</th>
                        </tr>
                      </thead>
                      <tbody>
                        {rows.map((i) => (
                          <tr key={i.key} className={sel?.key === i.key ? 'selected' : undefined} onClick={() => setSel(i)} onDoubleClick={() => (rememberImage(i.ref), onPick(i.ref), onClose())} style={{ cursor: 'pointer' }} aria-selected={sel?.key === i.key}>
                            <td>
                              <code>{i.tag ? `${i.repo}:${i.tag}` : i.repo}</code>
                            </td>
                            <td>{regName(i.registry, i.external)}</td>
                            <td>{i.pushedAt ? ago(new Date(i.pushedAt).toISOString()) : '—'}</td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                );
              }}
            </Load>
            <span className="small muted">
              {tr('이미지 관리와 같은 목록입니다.')}{' '}
              <button type="button" className="btn ghost sm" onClick={() => list.refreshByUser()}>
                {tr('↻ 새로고침')}</button>
              {' '}{tr('신뢰 여부는 실행 전 확인에서 검사합니다.')}</span>
          </div>
        )}
      {tab === 'manual' && (
        <div className="col" style={{ gap: 10 }}>
          <Field group label={tr('이미지 참조')} hint={tr('저장소/이름:태그 또는 @sha256:… 형식')} error={manual && problem}>
            <span className="row" style={{ flexWrap: 'nowrap' }}>
              <input
                className="mono grow"
                value={manual}
                onChange={(e) => setManual(e.target.value.trim())}
                onBlur={() => void check()}
                onKeyDown={(e) => e.key === 'Enter' && void check()}
                placeholder="ghcr.io/acme/tools:1.4"
              />
              <button type="button" className="btn sm" disabled={!!problem} onClick={() => void check()}>
                {tr('확인')}</button>
            </span>
          </Field>
          {(checked || problem) && (
            <div className="card" style={{ padding: 12 }}>
              <b className="small">{tr('확인 결과')}</b>
              <ResolveSteps problem={manual ? problem : undefined} r={checked === manual ? res : undefined} waiting={resolving} failed={checked === manual ? resFail : undefined} />
            </div>
          )}
          {res && checked === manual && !!res.platforms?.length && (
            <span className="small muted">
              {tr('여러 플랫폼 이미지:')}{' '}{res.platforms.map((p) => p.platform ?? tr('플랫폼 미상')).join(', ')}{tr('. 노드가 자기 플랫폼을 고릅니다.')}</span>
          )}
          {res && checked === manual && (res.trusted === false || res.code === 'untrusted') && <div className="note er small">{tr('신뢰 출처가 아니라 이대로는 실행할 수 없습니다. 신뢰 출처에 추가하거나 다른 이미지를 고르세요.')}</div>}
          <span className="small muted">{tr('입력이 끝나면(포커스를 옮기거나 [확인]) 저장소에서 이미지가 있는지 확인합니다. 적은 참조는 그대로 넣습니다(태그를 digest로 바꾸지 않음). 목록에 없는 이미지도 쓸 수 있습니다.')}</span>
        </div>
      )}
      {tab === 'recent' &&
        (recent.length === 0 ? (
          <Empty title={tr('최근에 고른 이미지가 없습니다')}>{tr('이 브라우저에서 고른 이미지가 여기에 남습니다.')}</Empty>
        ) : (
          <div className="col" style={{ gap: 6 }}>
            {recent.map((r) => (
              <label key={r.ref} className={`choice${recentSel === r.ref ? ' on' : ''}`}>
                <input type="radio" name="recent-image" checked={recentSel === r.ref} onChange={() => setRecentSel(r.ref)} />
                <code className="grow">{r.ref}</code>
                <span className="small muted">
                  {ago(r.at)}
                  {r.note ? ` · ${r.note}` : ''}
                </span>
              </label>
            ))}
            <span className="small muted">{tr('이 브라우저에서 내가 고른 이미지 10개. 웹 서버에 저장하지 않습니다.')}</span>
          </div>
        ))}
    </Dialog>
  );
}

/** 이미지 칸: 고른 결과(참조·저장소·digest)만 보이고, 바꾸려면 언제나 '이미지 고르기…' 다이얼로그를 연다. */
export function ImageInput({ tenant, value, onChange, sub }: { tenant: string; value: string; onChange: (v: string) => void; sub?: React.ReactNode }) {
  const [open, setOpen] = useState(false);
  const digest = /@(sha256:[0-9a-f]{64})$/.exec(value)?.[1];
  return (
    <span className="image-field">
      <span className="col grow" style={{ minWidth: 0, gap: 0 }}>
        {value ? <b className="mono el">{value.replace(/@sha256:[0-9a-f]{64}$/, '')}</b> : <span className="muted">{tr('아직 고르지 않았습니다')}</span>}
        {value && <span className="muted mono small el">{sub ?? (digest ? tr('digest로 적음 · {p0}', { p0: middle(digest, 11, 4) }) : tr('태그 그대로 · 컨테이너를 만들 때 digest가 정해집니다'))}</span>}
      </span>
      <button type="button" className="btn sm" onClick={() => setOpen(true)}>
        {tr('이미지 고르기…')}</button>
      {open && <ImagePickDialog tenant={tenant} current={value} onPick={onChange} onClose={() => setOpen(false)} />}
    </span>
  );
}
