// SPDX-License-Identifier: Apache-2.0

// 외부 이름 확인 서버 › 노드별 상태 카드와 실패 기록 보드 (UI-52U, 캔버스 v294 NetworkUpstreams · NetworkUpstreamFailures).
// 계약: GET /dns-upstreams/status, GET /dns-upstreams/failures (#1084, docs/reference/web-api/57-dns-upstreams.md).
// 상태는 각 노드 sfcd가 엔진 내장 DNS 결과로 메모리에 둔 값이고 따로 찔러 보지 않는다. 바뀌면 노드 관측 ref(dns-upstream, #1089)가 밀려와
// 다시 읽는다(소켓이 없는 목업은 주기). 실패 기록 보드는 그때 첫 쪽을 다시 읽어 새 기록을 맨 위 띠에 모은다(표가 흔들리지 않게 누르면 붙음).
import { useEffect, useMemo, useState } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import { ApiError } from '../api/client';
import { apps } from '../api/endpoints';
import { useAuth, useTenantRole } from '../auth/session';
import {
  dnsFailures,
  dnsStatus,
  entryKey,
  entryState,
  FAIL_KINDS,
  nodeState,
  SERVER,
  splitEntry,
  usesOf,
  type DnsFailure,
  type DnsFailures,
  type DnsStatus,
  type FailureQuery,
  type NodeUse,
  type UseState,
} from '../api/dnsUpstreams';
import { Card } from '../components/ui';
import { Load } from '../components/states';
import { dayTime, hhmm, hhmmss } from '../lib/format';
import { DEFAULT_POLL_MS, usePoll } from '../lib/usePoll';
import { prefTimeZone } from '../lib/uiPrefs';
import { appsLive, dnsUpstreamLive } from '../lib/liveTopics';
import { NetFrame, useNetLists } from './NetFrame';
import { tr } from '../i18n';
import { NodeName, nodeName } from '../lib/nodeNames';

export const FAILURES_PATH = '/shared/networks/upstreams/failures';
/** 실패 기록 보드 링크(거르기를 붙여서) */
export const failuresLink = (q: { node?: string; upstream?: string; tenant?: string }) => {
  const p = new URLSearchParams();
  for (const [k, v] of Object.entries(q)) if (v) p.set(k, v);
  const s = p.toString();
  return s ? `${FAILURES_PATH}?${s}` : FAILURES_PATH;
};

/** 클러스터 관리자는 클러스터 보기, 아니면 그 테넌트 몫 */
export function useStatusScope(): { tenant?: string; ready: boolean } {
  const { tenant, isAdmin } = useTenantRole();
  return isAdmin ? { ready: true } : { tenant: tenant || undefined, ready: !!tenant };
}

export function useUpstreamStatus() {
  const scope = useStatusScope();
  return usePoll((s) => (scope.ready ? dnsStatus(scope.tenant, s) : Promise.resolve<DnsStatus>({ nodes: [], missing: [] })), [scope.tenant, scope.ready], DEFAULT_POLL_MS, dnsUpstreamLive(scope.tenant));
}

/** ● 정상 · ● 실패 중 · ○ 아직 안 씀 */
export function StateDot({ s, small }: { s: UseState; small?: boolean }) {
  return (
    <span style={{ display: 'inline-flex', alignItems: 'center', gap: 5, fontSize: small ? 11 : undefined, color: s.tone === 'er' ? 'var(--er-text)' : s.tone === 'wa' ? 'var(--wa-text, var(--text-2))' : s.tone === 'un' ? 'var(--muted)' : undefined }}>
      <span className={`dot ${s.tone}`} aria-hidden />
      {s.text}
    </span>
  );
}

/** 방금 · 23:12 · 어제 21:04 · 11월 25일 09:12 */
export function shortTime(iso?: string): string {
  if (!iso) return '—';
  if (Date.now() - Date.parse(iso) < 60_000) return tr('방금');
  return new Date(iso).toDateString() === new Date().toDateString() ? hhmm(iso) : dayTime(iso);
}

const addrText = (u: string) => {
  const { addr, port } = splitEntry(u);
  return port === undefined || port === 53 ? addr : u;
};

type StatusRow = { key: string; entry: string; use?: NodeUse };

/** 상태 · 노드별: 실제 목록 순서대로 (서버, 노드) 한 줄씩, 아무 노드도 안 쓴 줄은 '전체 · 아직 안 씀' */
export function StatusCard({ q, uses, order }: { q: ReturnType<typeof useUpstreamStatus>; uses: NodeUse[]; order: string[] }) {
  const [node, setNode] = useState('');
  const nodes = useMemo(() => [...new Set((q.data?.nodes ?? []).map((n) => n.node))].sort(), [q.data]);
  const rows: StatusRow[] = [];
  const seen = new Set<string>();
  const shown = uses.filter((u) => !node || u.node === node);
  for (const e of order) {
    const k = e === SERVER ? SERVER : entryKey(e);
    if (seen.has(k)) continue;
    seen.add(k);
    const us = usesOf(shown, e).sort((a, b) => a.node.localeCompare(b.node));
    if (!us.length) rows.push({ key: `${k}/-`, entry: e });
    for (const u of us) rows.push({ key: `${k}/${u.node}/${u.upstream}`, entry: e, use: u });
  }
  // 이 화면 목록에 없지만 노드가 쓴 주소(다른 테넌트·앱이 더한 것)
  for (const u of shown) {
    if (u.self || seen.has(entryKey(u.upstream))) continue;
    rows.push({ key: `x/${u.node}/${u.upstream}`, entry: u.upstream, use: u });
  }
  return (
    <Card
      title={tr('상태 · 노드별')}
      actions={
        <span className="row" style={{ gap: 10, alignItems: 'center' }}>
          {q.asOf && <span className="muted small">{tr('마지막 갱신')}{' '}{hhmmss(q.asOf)}</span>}
          <select value={node} onChange={(e) => setNode(e.target.value)} aria-label={tr('노드')}>
            <option value="">{tr('노드: 전체 (')}{nodes.length})</option>
            {nodes.map((n) => (
              <option key={n} value={n}>
                {tr('노드:')}{' '}{n}
              </option>
            ))}
          </select>
        </span>
      }
    >
      <Load q={q} what={tr('상태를 불러오지 못했습니다')}>
        {(st) => (
          <>
            <div style={{ overflowX: 'auto' }}>
              <table className="tbl">
                <thead>
                  <tr>
                    <th>{tr('외부 이름 확인 서버')}</th>
                    <th>{tr('노드')}</th>
                    <th>{tr('상태')}</th>
                    <th>{tr('마지막 성공')}</th>
                    <th>{tr('마지막 실패')}</th>
                    <th>{tr('최근 응답')}</th>
                    <th />
                  </tr>
                </thead>
                <tbody>
                  {rows.length === 0 && (
                    <tr>
                      <td colSpan={7} className="muted">
                        {tr('아직 물어본 기록이 없습니다.')}</td>
                    </tr>
                  )}
                  {rows.map((r) => (
                    <tr key={r.key}>
                      <td className="mono">{r.use?.self ? tr('노드 자기 · {p0}', { p0: addrText(r.use.upstream) }) : r.entry === SERVER ? tr('노드 자기 이름 확인 서버') : addrText(r.entry)}</td>
                      <td>{r.use ? <NodeName id={r.use.node} /> : <span className="muted">{tr('전체')}</span>}</td>
                      <td>
                        <StateDot s={nodeState(r.use)} />
                      </td>
                      <td>{shortTime(r.use?.lastOK)}</td>
                      <td>{r.use?.lastFailure ? `${shortTime(r.use.lastFailure)}${r.use.lastKind ? ` · ${r.use.lastKind}` : ''}` : '—'}</td>
                      <td>{r.use?.lastOK && r.use.failing === 0 ? `${r.use.rttMS}ms` : '—'}</td>
                      <td>
                        <Link to={failuresLink({ node: r.use?.node, upstream: r.use?.upstream ?? (r.entry === SERVER ? undefined : r.entry) })}>{tr('실패 기록')}</Link>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
            {st.missing.length > 0 && <div className="note wa small">{tr('답하지 않은 노드:')}{' '}{st.missing.join(', ')}</div>}
            <span className="small muted">
              {tr('각 노드의 sfcd가 실제로 물어본 결과이고, 따로 찔러 보지 않습니다. 바뀌면 바로 밀려옵니다(주기 조회 없음). 앞 서버가 답하면 뒤 서버는 쓰지 않아 ‘아직 안 씀’으로 남습니다. 테넌트 관리자는 그 테넌트 몫(테넌트 설정·그 테넌트 망 목록·앱 x-sfc.dns로 등록한 주소 전부와, 그 테넌트 앱이 클러스터 주소를 쓰다 실패한 기록)만 봅니다.')}</span>
          </>
        )}
      </Load>
    </Card>
  );
}

/** 실제 목록 줄마다 붙일 상태(노드를 합침) */
export const entryStateOf = (uses: NodeUse[]) => (entry: string) => entryState(usesOf(uses, entry));

// ── 실패 기록 보드 ──

const PERIODS: [string, string, number][] = [
  ['', tr('보관된 전체'), 0],
  ['1h', tr('최근 1시간'), 3600],
  ['24h', tr('최근 24시간'), 86400],
  ['7d', tr('최근 7일'), 7 * 86400],
];
/** 실패 기록 열쇠: id는 노드마다 매긴다 */
const fid = (x: DnsFailure) => `${x.node}/${x.id}`;
/** 11-28 23:31:52 (화면 설정 시간대) */
const stamp = (iso: string) => {
  const parts = Object.fromEntries(
    new Intl.DateTimeFormat('en-GB', { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false, timeZone: prefTimeZone() })
      .formatToParts(new Date(iso))
      .map((x) => [x.type, x.value]),
  );
  return `${parts.month}-${parts.day} ${parts.hour}:${parts.minute}:${parts.second}`;
};

export function NetworkUpstreamFailuresPage() {
  const { nq, rq, bq } = useNetLists();
  const { session } = useAuth();
  const scope = useStatusScope();
  const [sp, setSp] = useSearchParams();
  const get = (k: string) => sp.get(k) ?? '';
  // 테넌트 관리자는 그 테넌트로 고정
  const tenant = scope.tenant ?? get('tenant');
  const period = PERIODS.find((p) => p[0] === get('period')) ?? PERIODS[0];
  const filter: FailureQuery = { node: get('node'), upstream: get('upstream'), tenant, app: tenant ? get('app') : '', kind: get('kind') };
  const key = JSON.stringify([filter, period[0]]);
  const set = (k: string, v: string) => {
    const n = new URLSearchParams(sp);
    if (v) n.set(k, v);
    else n.delete(k);
    if (k === 'tenant') n.delete('app');
    setSp(n, { replace: true });
  };
  const since = () => (period[2] ? new Date(Date.now() - period[2] * 1000).toISOString() : undefined);

  const [page, setPage] = useState<DnsFailures>();
  const [more, setMore] = useState<DnsFailure[]>([]);
  const [fresh, setFresh] = useState<DnsFailure[]>([]);
  const [loadingMore, setLoadingMore] = useState(false);
  const [moreErr, setMoreErr] = useState<unknown>();
  /** 더 불러온 뒤의 커서('' = 끝). 처음 쪽만 읽었으면 undefined */
  const [moreNext, setMoreNext] = useState<string>();
  // 첫 쪽: 주기로 다시 읽고, 처음 본 줄은 띠에 모은다
  const fq = usePoll((s) => (scope.ready ? dnsFailures({ ...filter, since: since() }, s) : Promise.resolve<DnsFailures>({ items: [], counts: {}, missing: [] })), [key, scope.ready], DEFAULT_POLL_MS, dnsUpstreamLive(scope.tenant ?? (tenant || undefined)));
  useEffect(() => {
    setPage(undefined);
    setMore([]);
    setFresh([]);
    setMoreNext(undefined);
  }, [key]);
  useEffect(() => {
    const d = fq.data;
    if (!d) return;
    if (!page) return setPage(d);
    // 노드마다 따로 매긴 id라 노드/id로 본다. 이미 보이는 줄이 60초 안에 묶여 count·lastAt이 늘었으면 그 자리에서 고친다
    const latest = new Map(d.items.map((x) => [fid(x), x]));
    const upd = (xs: DnsFailure[]) => (xs.some((x) => latest.has(fid(x))) ? xs.map((x) => latest.get(fid(x)) ?? x) : xs);
    const have = new Set([...page.items, ...more, ...fresh].map(fid));
    const top = page.items[0] ? Date.parse(page.items[0].lastAt) : 0;
    const add = d.items.filter((x) => !have.has(fid(x)) && Date.parse(x.lastAt) >= top);
    setFresh((f) => [...add, ...upd(f)]);
    setMore(upd);
    setPage((p) => (p ? { ...p, items: upd(p.items), counts: d.counts, missing: d.missing } : d));
  }, [fq.data]);
  const items = [...(page?.items ?? []), ...more];
  const next = moreNext !== undefined ? moreNext || undefined : page?.next;
  const loadMore = async () => {
    if (!next) return;
    setLoadingMore(true);
    setMoreErr(undefined);
    try {
      const r = await dnsFailures({ ...filter, since: since(), after: next });
      setMore((m) => [...m, ...r.items]);
      setMoreNext(r.next ?? '');
    } catch (e) {
      setMoreErr(e);
    } finally {
      setLoadingMore(false);
    }
  };
  const unfold = () => {
    setPage((p) => (p ? { ...p, items: [...fresh, ...p.items] } : p));
    setFresh([]);
  };

  // 거르기 선택지: 노드·서버는 상태에서, 테넌트는 세션, 앱은 그 테넌트 앱 목록
  const sq = useUpstreamStatus();
  const nodes = [...new Set([...(sq.data?.nodes ?? []).map((n) => n.node), ...items.map((x) => x.node), filter.node ?? ''])].filter(Boolean).sort();
  const ups = [...new Set([...(sq.data?.nodes ?? []).flatMap((n) => n.items.map((x) => x.upstream)), ...items.map((x) => x.upstream), filter.upstream ?? ''])].filter(Boolean).sort();
  const tenants = (session?.tenants ?? []).map((t) => t.id);
  const aq = usePoll((s) => (tenant ? apps(tenant, s).then((p) => p.items.map((a) => a.app)) : Promise.resolve<string[]>([])), [tenant], 0, appsLive(tenant));
  const keepText = tr('노드마다 클러스터 보관 기간만큼(기본 7d) 남음 · 질의한 이름은 남기지 않음');
  const badFilter = fq.error instanceof ApiError && fq.error.status === 422;

  return (
    <NetFrame ids="UI-52U" help={null} q={fq} nq={nq} rq={rq} bq={bq} actions={<Link to="/shared/networks/upstreams">{tr('← 외부 이름 확인 서버')}</Link>}>
      <Card title={tr('실패 기록')} actions={<span className="muted small">{keepText}</span>}>
        <div className="row" style={{ gap: 8, flexWrap: 'wrap', alignItems: 'center' }}>
          <select aria-label={tr('노드')} value={filter.node} onChange={(e) => set('node', e.target.value)}>
            <option value="">{tr('노드 전체')}</option>
            {nodes.map((n) => (
              <option key={n} value={n}>{nodeName(n)}</option>
            ))}
          </select>
          <select aria-label={tr('외부 이름 확인 서버')} value={filter.upstream} onChange={(e) => set('upstream', e.target.value)}>
            <option value="">{tr('외부 이름 확인 서버 전체')}</option>
            {ups.map((u) => (
              <option key={u} value={u}>
                {u}
              </option>
            ))}
          </select>
          {scope.tenant ? (
            <span className="muted small">{tr('테넌트')}{' '}{scope.tenant}</span>
          ) : (
            <select aria-label={tr('테넌트')} value={tenant} onChange={(e) => set('tenant', e.target.value)}>
              <option value="">{tr('테넌트 전체')}</option>
              {tenants.map((t) => (
                <option key={t}>{t}</option>
              ))}
            </select>
          )}
          <select aria-label={tr('앱')} value={filter.app} disabled={!tenant} title={tenant ? undefined : tr('테넌트를 먼저 고르세요')} onChange={(e) => set('app', e.target.value)}>
            <option value="">{tr('앱 전체')}</option>
            {(aq.data ?? []).map((a) => (
              <option key={a}>{a}</option>
            ))}
          </select>
          <select aria-label={tr('기간')} value={period[0]} onChange={(e) => set('period', e.target.value)}>
            {PERIODS.map(([k, label]) => (
              <option key={k} value={k}>
                {tr('기간')}{' '}{label}
              </option>
            ))}
          </select>
          <button type="button" className="btn" onClick={() => setSp(new URLSearchParams(), { replace: true })}>
            {tr('초기화')}</button>
        </div>
        <div className="row" style={{ gap: 6, flexWrap: 'wrap', alignItems: 'center' }}>
          <span className="muted small">{tr('실패 종류')}</span>
          {FAIL_KINDS.map((k) => (
            <button key={k} type="button" className={`chip${filter.kind === k ? ' on' : ''}`} aria-pressed={filter.kind === k} onClick={() => set('kind', filter.kind === k ? '' : k)}>
              {k} {page?.counts[k] ?? 0}
            </button>
          ))}
        </div>
        {fresh.length > 0 && (
          <button type="button" className="note small" style={{ textAlign: 'left', cursor: 'pointer' }} onClick={unfold}>
            {tr('↑ 새 기록')}{' '}{fresh.length}{tr('건 · 눌러서 펼치기')}</button>
        )}
        {badFilter ? (
          <div className="note er small">{tr('거르기 조건이 맞지 않습니다. 초기화를 눌러 다시 고르세요.')}</div>
        ) : (
          <Load q={fq} what={tr('실패 기록을 불러오지 못했습니다')}>
            {() => (
              <div style={{ overflowX: 'auto' }}>
                <table className="tbl">
                  <thead>
                    <tr>
                      <th>{tr('시각')}</th>
                      <th>{tr('노드')}</th>
                      <th>{tr('외부 이름 확인 서버')}</th>
                      <th>{tr('테넌트')}</th>
                      <th>{tr('앱')}</th>
                      <th>{tr('실패 종류')}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {items.length === 0 && (
                      <tr>
                        <td colSpan={6} className="muted">
                          {tr('조건에 맞는 실패 기록이 없습니다.')}</td>
                      </tr>
                    )}
                    {items.map((x) => (
                      <tr key={`${x.node}/${x.id}`}>
                        <td className="mono" title={x.count > 1 ? tr('처음 {p0}', { p0: stamp(x.at) }) : undefined}>
                          {stamp(x.lastAt)}
                        </td>
                        <td><NodeName id={x.node} /></td>
                        <td className="mono">{x.upstream}</td>
                        <td>{x.tenant ?? '—'}</td>
                        <td>{x.app ?? '—'}</td>
                        <td>
                          {x.kind}
                          {x.count > 1 && <span className="muted"> ×{x.count}</span>}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </Load>
        )}
        {page?.missing.length ? <div className="note wa small">{tr('답하지 않은 노드:')}{' '}{page.missing.join(', ')} {' '}{tr('· 그 노드 기록은 빠져 있습니다.')}</div> : null}
        {next && (
          <div className="row" style={{ justifyContent: 'center' }}>
            <button type="button" className="btn" disabled={loadingMore} onClick={() => void loadMore()}>
              {loadingMore ? tr('불러오는 중…') : tr('더 불러오기')}
            </button>
          </div>
        )}
        {moreErr !== undefined && <div className="note er small">{tr('더 불러오지 못했습니다. 다시 눌러 주세요.')}</div>}
        <span className="small muted">
          {tr('최근 것부터 보이고 ‘더 불러오기’로 이어서 받습니다. 화면이 열려 있는 동안 새 실패는 표가 흔들리지 않게 맨 위 ‘새 기록 N건’ 띠에 모였다가 누르면 위에 붙습니다(거르기 조건에 맞는 것만). 같은 앱·서버·종류의 실패는 60초 안이면 한 줄로 묶여 ×N으로 보입니다. 클러스터 관리자는 모두, 테넌트 관리자는 그 테넌트 몫만 봅니다. 보관 기간이 지난 기록은 노드마다 저절로 지워집니다.')}</span>
      </Card>
    </NetFrame>
  );
}
