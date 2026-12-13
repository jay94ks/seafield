// SPDX-License-Identifier: Apache-2.0

// 망 › 외부 이름 확인 서버 탭 (UI-52U, 캔버스 v294 NetworkUpstreams · NetworkUpstreamsIx). 계약 #1027: 클러스터·테넌트 GET/PATCH, 앱 GET(읽기만),
// 금지 영향 미리보기. 바꾸기는 읽은 revision + 바뀐 것만(add·remove·order). 노드별 상태·실패 기록은 NetworkUpstreamStatus.tsx.
import { useEffect, useMemo, useState, type ReactNode } from 'react';
import { Link } from 'react-router-dom';
import { appPath, apps, tenantList } from '../api/endpoints';
import { ApiError } from '../api/client';
import {
  checkDeny,
  checkUpstream,
  coveringDeny,
  DEFAULT_KEEP,
  DEFAULT_PORT,
  deniedText,
  denyImpact,
  dnsUpstreams,
  entryKey,
  fromText,
  joinEntry,
  keepHours,
  LEVEL_TEXT,
  listDelta,
  parseEntry,
  SERVER,
  splitEntry,
  UPSTREAM_ERROR,
  UPSTREAMS,
  nodeUses,
  type UseState,
  type DenyImpact,
  type DnsFrom,
  type DnsSourced,
  type DnsUpstreamsView,
} from '../api/dnsUpstreams';
import { Dialog } from '../components/Dialog';
import { LevelStrip } from '../components/LevelStrip';
import { casFailed, MutationError, OpPanel, sendOp, useMutation } from '../components/OpPanel';
import { useUnsaved } from '../components/Unsaved';
import { Load } from '../components/states';
import { Badge, Card, Field, HelpBox, type Tone } from '../components/ui';
import { DataTable } from '../components/DataTable';
import { usePoll, type Loaded } from '../lib/usePoll';
import { NET_NEED, NetFrame, useNetLists } from './NetFrame';
import { entryStateOf, failuresLink, StateDot, StatusCard, useUpstreamStatus } from './NetworkUpstreamStatus';
import { eulReul, eunNeun } from '../lib/josa';
import { tr } from '../i18n';
import { BOOK, anyLive, appsLive, bookLive, kindsLive } from '../lib/liveTopics';

type Level = 'cluster' | 'tenant';
const FROM_TONE: Record<string, Tone> = { cluster: 'tag', tenant: 'pr', network: 'pr', app: 'ok' };
const toneOf = (entry: string, f: DnsFrom): Tone => (entry === SERVER ? 'wa' : (FROM_TONE[f.level] ?? 'tag'));
const FromBadge = ({ entry, from }: { entry: string; from: DnsFrom }) => <Badge tone={toneOf(entry, from)}>{fromText(entry, from)}</Badge>;

/** 노드 자기 줄은 이름으로, 나머지는 주소(포트는 따로) */
function EntryText({ entry, gone }: { entry: string; gone?: boolean }) {
  if (entry === SERVER)
    return (
      <span className={gone ? 'gone' : undefined} style={{ display: 'flex', gap: 6, alignItems: 'center' }}>
        {tr('노드 자기 이름 확인 서버')}{' '}<span className="muted" style={{ fontSize: 11 }}>resolv.conf</span>
      </span>
    );
  const { addr } = splitEntry(entry);
  return <span className={`mono${gone ? ' gone' : ''}`} style={{ overflowWrap: 'anywhere' }}>{addr}</span>;
}
/** app.yaml에 적는 꼴: 포트 53은 뺀다 */
const yamlEntry = (e: string) => (e !== SERVER && (splitEntry(e).port ?? DEFAULT_PORT) === DEFAULT_PORT ? splitEntry(e).addr : e);
const portOf = (entry: string) => (entry === SERVER ? '' : `:${splitEntry(entry).port ?? DEFAULT_PORT}`);

export interface Row extends DnsSourced {
  /** 금지로 빠짐: 어느 단계 금지인지 */
  deniedBy?: DnsFrom;
  deny?: string;
}
/** 실제로 쓰는 순서(빠진 줄 포함): 물려받은 주소 → 이 단계가 더한 주소, 중복은 앞의 것, 금지는 어느 단계든 이김 */
export function orderedRows(inherited: DnsSourced[], own: string[], self: DnsFrom, denies: DnsSourced[]): Row[] {
  const seen = new Set<string>();
  const out: Row[] = [];
  for (const r of [...inherited, ...own.map((entry) => ({ entry, from: self }))]) {
    const k = entryKey(r.entry);
    if (seen.has(k)) continue;
    seen.add(k);
    const d = denies.find((x) => coveringDeny([x.entry], r.entry));
    out.push(d ? { ...r, deniedBy: d.from, deny: d.entry } : r);
  }
  return out;
}

const errCode = (e: unknown) => (e instanceof ApiError ? e.code : undefined);
const conflict = (e: unknown) => e instanceof ApiError && e.status === 409 && e.code === 'conflict';
const keepText = (v: string) => {
  const h = keepHours(v);
  if (h === undefined) return v;
  return v.endsWith('d') ? tr('{p0}일', { p0: h / 24 }) : tr('{h}시간', { h });
};

export function NetworkUpstreamsPage() {
  const { tenant, nq, rq, bq } = useNetLists();
  const cq = usePoll((s) => dnsUpstreams(UPSTREAMS.cluster, s), [], 0, bookLive(BOOK.dnsUpstreams));
  const tq = usePoll((s) => (tenant ? dnsUpstreams(UPSTREAMS.tenant(tenant), s) : Promise.resolve(undefined)), [tenant], 0, bookLive(BOOK.dnsUpstreams));
  const aq = usePoll(
    async (s) => {
      if (!tenant) return [];
      const p = await apps(tenant, s);
      return Promise.all(p.items.map(async (a) => ({ app: a.app, v: await dnsUpstreams(UPSTREAMS.app(tenant, a.app), s).catch(() => undefined) })));
    },
    [tenant], 0, anyLive(bookLive(BOOK.dnsUpstreams), appsLive(tenant)));
  const sq = useUpstreamStatus();
  // 설정 목록에 있는 줄들: 그 밖의 주소는 노드 자기 이름 확인 서버가 풀린 것으로 본다
  const known = [
    ...(cq.data?.effective ?? []).map((x) => x.entry),
    ...(cq.data?.removed ?? []).map((x) => x.entry),
    ...(tq.data ? [...tq.data.own.upstreams, ...tq.data.removed.map((x) => x.entry)] : []),
    ...(aq.data ?? []).flatMap((a) => a.v?.own.upstreams ?? []),
    ...(nq.data?.items ?? []).flatMap((n) => n.dns?.upstreams ?? []),
  ];
  const uses = sq.data ? nodeUses(sq.data, known) : [];
  const tenantUses = sq.data && tenant ? nodeUses(sq.data, known, (x) => x.tenant === tenant) : [];
  const order = [...(tq.data ?? cq.data)?.effective.map((x) => x.entry) ?? []];
  const [dirty, setDirty] = useState<Record<Level, boolean>>({ cluster: false, tenant: false });
  const un = useUnsaved({ dirty: dirty.cluster || dirty.tenant, what: tr('외부 이름 확인 서버 설정'), noDraft: tr('이 화면은 초안을 남기지 않습니다. 나가면 바꾼 값이 사라집니다.') });
  const onDirty = (l: Level) => (d: boolean) => setDirty((x) => (x[l] === d ? x : { ...x, [l]: d }));
  // 클러스터 범위 단계 띠 (캔버스 ClusterPolicyUpstreams): 목록·금지를 따로 정한 테넌트 수
  const ttq = usePoll(
    async (s) => {
      if (tenant) return [];
      const ts = await tenantList(s);
      return Promise.all(ts.map(async (t) => dnsUpstreams(UPSTREAMS.tenant(t.id), s).catch(() => undefined)));
    },
    [tenant], 0, anyLive(bookLive(BOOK.dnsUpstreams), kindsLive('tenant')));
  const own = (v?: { own: { upstreams: string[]; deny: string[] } }) => !!v && (v.own.upstreams.length > 0 || v.own.deny.length > 0);
  const reloadAll = () => void Promise.all([cq.refresh(), tq.refresh(), aq.refresh(), ttq.refresh()]);
  return (
    <NetFrame
      ids="UI-52U"
      q={cq}
      nq={nq}
      rq={rq}
      bq={bq}
      actions={
        <span className="row" style={{ gap: 12, alignItems: 'center' }}>
          <span className="muted" style={{ fontSize: 13 }}>
            {tr('클러스터 → 테넌트 → 앱')}</span>
          <Link className="btn" to={failuresLink({})}>
            {tr('실패 기록')}</Link>
        </span>
      }
      help={
        <HelpBox terms={tr('외부 이름 확인 서버 (upstream DNS) · 금지 (deny) · 물려받은 주소 (inherited) · 실제로 쓰는 순서 (effective) · 노드 자기 이름 확인 서버 (각 노드의 resolv.conf, API 값 server)')}>
          <b>{tr('이 화면은')}</b> {' '}{tr('앱이 망 밖 이름(예: api.stripe.com)을 찾을 때 물어볼 외부 이름 확인 서버를 정합니다. 기본으로 각 노드 자기 이름 확인 서버가 들어 있고, 클러스터 → 테넌트 → 앱 순서로 아래 단계는 위 단계 목록 뒤에 주소를 더하기만 하고, 물려받은 주소는 금지로만 뺄 수 있습니다. 망마다 ‘테넌트 설정 따름’(시스템 망은 클러스터) 대신 이 망 목록을 직접 정할 수도 있습니다(도메인 이름 탭의 망 설정). 특정 서버를 금지하면 어느 단계에서 걸었든 그 서버는 빠지고, 다른 단계에서 다시 허용할 수 없습니다. 단계마다 서버 4개, 금지 32개까지입니다.')}</HelpBox>
      }
    >
      {un.guard}
      {!tenant && (
        <LevelStrip
          cells={[
            { title: tr('클러스터 · 여기'), text: cq.data ? tr('서버 {n} · 금지 {d} · 여기서 바꿈', { n: cq.data.own.upstreams.length, d: cq.data.own.deny.length }) : '…', here: true },
            { title: tr('테넌트'), text: tr('테넌트 {n}개가 따로 정함 · 각 테넌트 › 네트워크', { n: (ttq.data ?? []).filter(own).length }) },
            { title: tr('앱'), text: tr('각 앱 상세') },
          ]}
        />
      )}
      <StatusCard q={sq} uses={uses} order={order} />
      <Load q={cq} what={tr('클러스터 설정을 불러오지 못했습니다')}>
        {(v) => <StageCard level="cluster" view={v} stateOf={sq.data ? entryStateOf(uses) : undefined} onDirty={onDirty('cluster')} onSaved={reloadAll} onConflict={reloadAll} />}
      </Load>
      {tenant && (
        <Load q={tq} what={tr('테넌트 설정을 불러오지 못했습니다')}>
          {(v) => v && <StageCard key={tenant} level="tenant" tenant={tenant} view={v} stateOf={sq.data ? entryStateOf(tenantUses) : undefined} onDirty={onDirty('tenant')} onSaved={reloadAll} onConflict={reloadAll} />}
        </Load>
      )}
      {tenant && <AppsCard tenant={tenant} q={aq} />}
    </NetFrame>
  );
}

// ── 단계 카드(클러스터 · 테넌트) ──

function StageCard({ level, tenant, view, stateOf, onDirty, onSaved, onConflict }: { level: Level; tenant?: string; view: DnsUpstreamsView; stateOf?: (entry: string) => UseState; onDirty: (d: boolean) => void; onSaved: () => void; onConflict: () => void }) {
  const cluster = level === 'cluster';
  const self: DnsFrom = cluster ? { level: 'cluster' } : { level: 'tenant', tenant };
  const path = cluster ? UPSTREAMS.cluster : UPSTREAMS.tenant(tenant ?? '');
  const baseKeep = view.failureKeep || DEFAULT_KEEP;
  const [ups, setUps] = useState(view.own.upstreams);
  const [deny, setDeny] = useState(view.own.deny);
  const [keep, setKeep] = useState(baseKeep);
  const [dialog, setDialog] = useState<'add' | 'deny' | 'keep'>();
  const [stale, setStale] = useState(false);
  const m = useMutation();

  const upDelta = listDelta(view.own.upstreams, ups, true);
  const denyDelta = listDelta([...view.own.deny].sort(), [...deny].sort(), false);
  const keepChanged = cluster && keep.trim() !== baseKeep;
  const keepBad = cluster && keepHours(keep) === undefined;
  const dirty = !!upDelta || !!denyDelta || keepChanged;
  useEffect(() => onDirty(dirty), [dirty]);
  useEffect(() => () => onDirty(false), []);
  // 새로 읽은 값: 바꾼 게 없으면 그대로 받고, 바꾼 게 있으면 바꾼 줄을 남겨 둔다(충돌 뒤 다시 확인)
  useEffect(() => {
    if (dirty) return;
    setUps(view.own.upstreams);
    setDeny(view.own.deny);
    setKeep(baseKeep);
  }, [view.revision, view.failureKeep]);

  const inheritedDeny = view.inherited.deny;
  const allDenies: DnsSourced[] = [...inheritedDeny, ...deny.map((entry) => ({ entry, from: self }))];
  const inheritedRows = orderedRows(view.inherited.upstreams, [], self, allDenies);
  const rows = orderedRows(view.inherited.upstreams, ups, self, allDenies);
  const used = rows.filter((r) => !r.deniedBy);
  const can = view.editable;
  const needText = cluster ? tr('시스템 관리자 권한 필요') : NET_NEED;
  const full = ups.length >= view.limits.upstreams;

  const save = async (confirmed = false) => {
    if (cluster && keepChanged && !confirmed && (keepHours(keep) ?? 0) < (keepHours(baseKeep) ?? 0)) return setDialog('keep');
    setDialog(undefined);
    setStale(false);
    const body: Record<string, unknown> = { revision: view.revision };
    if (upDelta) body.upstreams = upDelta;
    if (denyDelta) body.deny = denyDelta;
    if (keepChanged) body.failureKeep = keep.trim();
    const op = await sendOp(m, path, body, 'PATCH');
    if (op && casFailed(op)) {
      setStale(true);
      onConflict();
    } else if (op?.state === 'applied') onSaved();
  };
  useEffect(() => {
    if (conflict(m.error)) {
      setStale(true);
      onConflict();
    }
  }, [m.error]);
  const revert = () => {
    setUps(view.own.upstreams);
    setDeny(view.own.deny);
    setKeep(baseKeep);
    setStale(false);
    m.reset();
  };

  const denyHere = (entry: string) => {
    const d = entry === SERVER ? SERVER : splitEntry(entry).addr;
    if (!deny.includes(d)) setDeny([...deny, d]);
  };
  const code = errCode(m.error);

  return (
    <Card
      title={cluster ? tr('클러스터') : tr('테넌트 · {tenant}', { tenant: tenant ?? '' })}
      actions={
        <span className="row" style={{ gap: 10, alignItems: 'center' }}>
          {!cluster && <Link to={failuresLink({ tenant })}>{tr('실패 기록')}</Link>}
          <Badge tone="un">{cluster ? tr('시스템 관리자만 바꿈') : tr('테넌트 관리 권한으로 바꿈')}</Badge>
        </span>
      }
    >
      <div className="ustage">
        <div className="stack" style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
          {!cluster && (
            <div className="ulist ro" role="list" aria-label={tr('물려받은 주소')}>
              <div className="uh">{tr('물려받은 주소 · 위 단계에서 옴, 여기서 고칠 수 없음')}</div>
              {inheritedRows.length === 0 && <div className="ur foot muted small">{tr('위 단계에서 물려받은 주소가 없습니다.')}</div>}
              {inheritedRows.map((r) => {
                const n = inheritedRows.filter((x) => !x.deniedBy).indexOf(r) + 1;
                const mine = r.deniedBy?.level === self.level;
                return (
                  <div className="ur inh" role="listitem" key={r.entry}>
                    <span className="muted">{r.deniedBy ? '—' : n}</span>
                    <EntryText entry={r.entry} gone={!!r.deniedBy} />
                    {r.deniedBy ? <span style={{ fontSize: 11, color: 'var(--er)' }}>{mine ? tr('이 단계 금지') : tr('{p0} 금지', { p0: LEVEL_TEXT[r.deniedBy.level] ?? r.deniedBy.level })}</span> : <FromBadge entry={r.entry} from={r.from} />}
                    {r.deniedBy ? (
                      mine && can ? (
                        <button type="button" className="linkish small" onClick={() => setDeny(deny.filter((x) => x !== r.deny))}>
                          {tr('금지 풀기')}</button>
                      ) : (
                        <span />
                      )
                    ) : (
                      <button type="button" className="btn sm" disabled={!can} title={can ? undefined : needText} onClick={() => denyHere(r.entry)}>
                        {tr('⊘ 이 단계에서 금지')}</button>
                    )}
                  </div>
                );
              })}
            </div>
          )}
          <OwnList
            label={cluster ? tr('클러스터 주소') : tr('이 단계가 더한 주소')}
            head={cluster ? tr('클러스터 주소 · 위에서부터 차례로 물음') : tr('이 단계가 더한 주소 · 물려받은 주소 뒤에 차례로 물음')}
            empty={cluster ? tr('클러스터 주소가 없습니다. 테넌트·앱이 더한 주소만 씁니다.') : tr('이 단계가 더한 주소가 없습니다.')}
            items={ups}
            onChange={setUps}
            limit={view.limits.upstreams}
            can={can}
            needText={needText}
            gone={(e) => !!coveringDeny(allDenies.map((d) => d.entry), e)}
            onAdd={() => setDialog('add')}
            extra={
              cluster &&
              !ups.includes(SERVER) && (
                <button type="button" className="linkish" disabled={!can || full} title={!can ? needText : full ? UPSTREAM_ERROR.ENTRY_LIMIT : undefined} onClick={() => setUps([SERVER, ...ups])}>
                  {tr('＋ 노드 자기 이름 확인 서버 되살리기')}</button>
              )
            }
          />
          <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
            <span style={{ fontSize: 12, fontWeight: 600, color: 'var(--text-2)' }}>
              {tr('이 단계 금지')}{' '}
              <span className="muted" style={{ fontWeight: 400 }}>
                {deny.length}/{view.limits.deny} {' '}{tr('· 주소, 주소:포트, CIDR')}</span>
            </span>
            <div style={{ display: 'flex', flexWrap: 'wrap', gap: 6, alignItems: 'center' }}>
              {deny.map((d) => (
                <span className="chip deny" key={d}>
                  ⊘ <span className="mono">{d}</span>
                  <button type="button" className="linkish" style={{ color: 'inherit' }} aria-label={tr('{d} 금지 지우기', { d })} disabled={!can} title={can ? tr('금지 지우기') : needText} onClick={() => setDeny(deny.filter((x) => x !== d))}>
                    ✕
                  </button>
                </span>
              ))}
              <button type="button" className="linkish small" disabled={!can || deny.length >= view.limits.deny} title={!can ? needText : undefined} onClick={() => setDialog('deny')}>
                {tr('＋ 금지 추가')}</button>
            </div>
          </div>
          {!cluster && inheritedDeny.length > 0 && (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
              <span style={{ fontSize: 12, fontWeight: 600, color: 'var(--text-2)' }}>
                {tr('다른 단계 금지')}{' '}<span className="muted" style={{ fontWeight: 400 }}>{tr('여기서 풀 수 없음')}</span>
              </span>
              <div style={{ display: 'flex', flexWrap: 'wrap', gap: 6, alignItems: 'center' }}>
                {inheritedDeny.map((d) => (
                  <span className="chip" key={`${d.from.level}/${d.entry}`}>
                    ⊘ <span className="mono">{d.entry}</span> <span className="muted">{LEVEL_TEXT[d.from.level] ?? d.from.level}</span>
                  </span>
                ))}
              </div>
            </div>
          )}
        </div>
        <div>
          <EffectiveList rows={rows} stateOf={stateOf} />
          {used.length === 0 && <div className="note wa small" style={{ marginTop: 8 }}>{tr('실제로 쓰는 주소가 없어')}{' '}{cluster ? tr('클러스터 앱과 시스템 망은') : tr('이 테넌트의 앱은 앱이 더한 주소가 없으면')} {' '}{tr('바깥 이름을 찾지 못합니다.')}</div>}
          {cluster && (
            <div style={{ marginTop: 12 }}>
              <Field label={tr('실패 기록 보관 기간')} hint={tr('기본 7d · 7d, 72h처럼 적음 · 모든 노드에 적용 · 줄이면 오래된 기록이 지워짐')} error={keepBad ? tr('7d, 72h처럼 숫자 뒤에 d 또는 h를 붙여 적어 주세요') : undefined}>
                <input className="mono" value={keep} disabled={!can} title={can ? undefined : needText} onChange={(e) => setKeep(e.target.value)} aria-label={tr('실패 기록 보관 기간')} />
              </Field>
            </div>
          )}
        </div>
      </div>
      <span className="muted" style={{ fontSize: 12 }}>
        {cluster
          ? tr('‘노드 자기 이름 확인 서버’ 줄은 처음부터 들어 있고, 다른 주소처럼 끌어서 옮기거나 ✕로 뺄 수 있습니다(클러스터 단계에만 있음, 4개에 셈). 클러스터 주소를 다 비우면 테넌트·앱이 더한 주소만 씁니다. 사설 주소(192.168.1.53 같은 사내 DNS)는 클러스터 단계에서만 더할 수 있습니다.')
          : tr('아래 단계는 위 목록을 바꾸지 않고 뒤에 더하기만 합니다. 물려받은 주소를 빼려면 그 줄의 ‘이 단계에서 금지’를 누릅니다. 금지는 어느 단계에서 걸어도 이기고, 다른 단계에서 풀 수 없습니다.')}
      </span>
      {stale && <div className="note wa small">{tr('다른 사람이 먼저 바꿨습니다. 새 목록을 불러왔으니 다시 확인한 뒤 저장하세요.')}</div>}
      {!stale && code && UPSTREAM_ERROR[code] ? <div className="note er small">{code === 'ENTRY_DENIED' ? deniedText(undefined) : UPSTREAM_ERROR[code]}</div> : !stale && !conflict(m.error) && <MutationError error={m.error} />}
      {m.op && !casFailed(m.op) && (
        <OpPanel
          op={m.op}
          onChange={(o) => {
            m.setOp(o);
            if (o.state === 'applied') onSaved();
            else if (casFailed(o)) {
              setStale(true);
              onConflict();
            }
          }}
        />
      )}
      <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
        <button type="button" className="btn" disabled={!dirty || m.busy} onClick={revert}>
          {tr('되돌리기')}</button>
        <button type="button" className="btn primary" disabled={!can || !dirty || keepBad || m.busy} title={can ? undefined : needText} onClick={() => void save()}>
          {m.busy ? tr('보내는 중…') : tr('저장')}
        </button>
      </div>
      {dialog === 'add' && (
        <AddUpstreamDialog
          level={level}
          tenant={tenant}
          ups={ups}
          inherited={view.inherited.upstreams}
          denies={allDenies}
          onClose={() => setDialog(undefined)}
          onAdd={(e) => {
            setUps([...ups, e]);
            setDialog(undefined);
          }}
        />
      )}
      {dialog === 'deny' && (
        <AddDenyDialog
          level={level}
          tenant={tenant}
          path={path}
          deny={deny}
          onClose={() => setDialog(undefined)}
          onAdd={(e) => {
            setDeny([...deny, e]);
            setDialog(undefined);
          }}
        />
      )}
      {dialog === 'keep' && (
        <Dialog
          title={tr('보관 기간을 {baseKeep}에서 {p1}로 줄일까요?', { baseKeep, p1: keep.trim() })}
          width={420}
          danger
          onClose={() => setDialog(undefined)}
          footer={
            <>
              <button type="button" className="btn" onClick={() => setDialog(undefined)}>
                {tr('취소')}</button>
              <button type="button" className="btn danger solid" onClick={() => void save(true)}>
                {tr('줄이고 지우기')}</button>
            </>
          }
        >
          <p className="small">
            {tr('지금보다 오래된 기록(')}{keepText(keep.trim())}{tr('보다 오래된 것)은 모든 노드에서 지워지고 되살릴 수 없습니다. 표기는 logs.keep과 같습니다(7d · 72h). 저장하면 모든 노드에 적용됩니다.')}</p>
        </Dialog>
      )}
    </Card>
  );
}

/** 이 단계(또는 망)가 정한 목록: 끌어서 순서 바꾸기(이 목록 안에서만), ✕로 빼기, ＋ 주소 추가 n/한도 */
/** head가 없으면 번호 없는 간단한 꼴(캔버스 NetworkDns 설정 카드) */
export function OwnList({ label, head, empty, items, onChange, limit, can, needText, gone, onAdd, extra }: { label: string; head?: ReactNode; empty: string; items: string[]; onChange: (next: string[]) => void; limit: number; can: boolean; needText?: string; gone?: (entry: string) => boolean; onAdd: () => void; extra?: ReactNode }) {
  const [drag, setDrag] = useState<number>();
  const [over, setOver] = useState<number>();
  const full = items.length >= limit;
  const move = (from: number, to: number) => {
    if (from === to) return;
    const next = [...items];
    const [x] = next.splice(from, 1);
    next.splice(to, 0, x);
    onChange(next);
  };
  return (
    <div className="ulist" role="list" aria-label={label}>
      {head !== undefined && <div className="uh">{head}</div>}
      {items.map((e, i) => (
        <div
          key={e}
          role="listitem"
          className={`ur own${head === undefined ? ' plain' : ''}${over === i && drag !== undefined && drag !== i ? ' drag-over' : ''}`}
          draggable={can}
          onDragStart={(ev) => {
            setDrag(i);
            ev.dataTransfer.effectAllowed = 'move';
          }}
          onDragOver={(ev) => {
            if (drag === undefined) return;
            ev.preventDefault();
            setOver(i);
          }}
          onDrop={(ev) => {
            ev.preventDefault();
            if (drag !== undefined) move(drag, i);
            setDrag(undefined);
            setOver(undefined);
          }}
          onDragEnd={() => (setDrag(undefined), setOver(undefined))}
        >
          <span className="grip" aria-hidden title={tr('끌어서 순서 바꾸기')}>
            ⋮⋮
          </span>
          {head !== undefined && <span className="muted">{i + 1}</span>}
          <EntryText entry={e} gone={gone?.(e)} />
          <span className="muted mono">{portOf(e)}</span>
          <button type="button" className="linkish" style={{ color: 'var(--muted)' }} aria-label={tr('{p0} 빼기', { p0: e === SERVER ? tr('노드 자기 이름 확인 서버') : e })} disabled={!can} title={can ? tr('빼기') : needText} onClick={() => onChange(items.filter((x) => x !== e))}>
            ✕
          </button>
        </div>
      ))}
      {items.length === 0 && <div className="ur foot muted small">{empty}</div>}
      <div className="ur foot">
        <span style={{ display: 'flex', gap: 12, flexWrap: 'wrap' }}>
          <button type="button" className="linkish" disabled={!can || full} title={!can ? needText : full ? UPSTREAM_ERROR.ENTRY_LIMIT : undefined} onClick={onAdd}>
            {tr('＋ 주소 추가')}</button>
          {extra}
        </span>
        <span className="muted" style={{ fontSize: 12 }}>
          {items.length}/{limit}
        </span>
      </div>
    </div>
  );
}

export function EffectiveList({ rows, title = tr('실제로 쓰는 순서'), stateOf }: { rows: Row[]; title?: string; stateOf?: (entry: string) => UseState }) {
  let n = 0;
  return (
    <div className="ulist ro" role="list" aria-label={title}>
      <div className="uh">{title}</div>
      {rows.length === 0 && <div className="ur foot muted small">{tr('비어 있음 · 바깥 이름을 찾지 못함')}</div>}
      {rows.map((r) => (
        <div className="ur eff" role="listitem" key={r.entry}>
          <span className="muted">{r.deniedBy ? '—' : ++n}</span>
          <span style={{ display: 'flex', gap: 8, alignItems: 'center', flexWrap: 'wrap', minWidth: 0 }}>
            <EntryText entry={r.entry} gone={!!r.deniedBy} />
            {!r.deniedBy && stateOf && <StateDot s={stateOf(r.entry)} small />}
          </span>
          {r.deniedBy ? <span style={{ fontSize: 11, color: 'var(--er)' }}>{LEVEL_TEXT[r.deniedBy.level] ?? r.deniedBy.level} {' '}{tr('금지로 빠짐')}</span> : <FromBadge entry={r.entry} from={r.from} />}
        </div>
      ))}
    </div>
  );
}

// ── 다이얼로그 ──

export function AddUpstreamDialog({ level, tenant, ups, inherited, denies, onClose, onAdd, title, note }: { level: Level; tenant?: string; ups: string[]; inherited: DnsSourced[]; denies: DnsSourced[]; onClose: () => void; onAdd: (entry: string) => void; title?: string; note?: string }) {
  const [addr, setAddr] = useState('');
  const [port, setPort] = useState('');
  const a = addr.trim();
  const p = port.trim();
  // 주소 칸에 포트까지 적었으면(1.1.1.1:53, [v6]:53) 그대로 받는다
  const typed = parseEntry(a);
  const entry = !a ? '' : typed?.kind === 'addr' && typed.port !== undefined && !p ? a : typed?.kind === 'addr' && typed.port === undefined ? joinEntry(typed.addr, p ? Number(p) : DEFAULT_PORT) : a;
  const badPort = p !== '' && (!/^\d{1,5}$/.test(p) || Number(p) < 1 || Number(p) > 65535);
  const code = !a ? undefined : badPort ? 'INVALID_ENTRY' : checkUpstream(entry, level);
  const d = !a || code ? undefined : denies.find((x) => coveringDeny([x.entry], entry));
  const dup = !!a && !code && [...ups, ...inherited.map((x) => x.entry)].some((x) => entryKey(x) === entryKey(entry));
  const error = code ? UPSTREAM_ERROR[code] : d ? deniedText(d.from.level === level ? undefined : d.from) : dup ? tr('이미 목록에 있는 서버입니다') : undefined;
  const ok = !!a && !error;
  return (
    <Dialog
      title={title ?? tr('외부 이름 확인 서버 추가 · {p0}', { p0: level === 'cluster' ? tr('클러스터') : tr('테넌트 {tenant}', { tenant: tenant ?? '' }) })}
      width={420}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose}>
            {tr('취소')}</button>
          <button type="button" className="btn primary" disabled={!ok} onClick={() => onAdd(entry)}>
            {tr('추가')}</button>
        </>
      }
    >
      <Field label={tr('주소')} hint={tr('IPv4 또는 IPv6')} error={error}>
        <input className="mono" value={addr} onChange={(e) => setAddr(e.target.value)} placeholder="1.0.0.1" autoFocus aria-label={tr('주소')} />
      </Field>
      <Field label={tr('포트')} hint={tr('비우면 53')}>
        <input className="mono" value={port} onChange={(e) => setPort(e.target.value)} placeholder="53" inputMode="numeric" aria-label={tr('포트')} />
      </Field>
      <p className="small muted">
        {note ?? (level === 'cluster' ? tr('클러스터 주소 맨 아래에 붙습니다. 끌어서 순서를 바꿀 수 있습니다.') : tr('물려받은 주소 뒤, 이 단계가 더한 주소 맨 아래에 붙습니다. 이 단계 안에서만 끌어서 순서를 바꿀 수 있습니다.'))} {' '}{tr('일반 DNS(UDP·TCP)만 씁니다.')}</p>
    </Dialog>
  );
}

function AddDenyDialog({ level, tenant, path, deny, onClose, onAdd }: { level: Level; tenant?: string; path: string; deny: string[]; onClose: () => void; onAdd: (entry: string) => void }) {
  const [entry, setEntry] = useState('');
  const [confirm, setConfirm] = useState(false);
  const [impact, setImpact] = useState<DenyImpact & { entry: string }>();
  const e = entry.trim();
  const code = e ? checkDeny(e) : undefined;
  const dup = !!e && deny.includes(e);
  const error = code ? tr('주소, 주소:포트, CIDR 중 하나로 적어 주세요') : dup ? tr('이미 이 단계 금지 목록에 있습니다') : undefined;
  const ok = !!e && !error;
  // 영향 수는 입력이 끝나면 deny-impact 미리보기로 받는다
  useEffect(() => {
    if (!ok) return;
    let live = true;
    const t = setTimeout(() => {
      denyImpact(path, e)
        .then((r) => live && setImpact({ entry: e, ...r }))
        .catch(() => undefined);
    }, 300);
    return () => {
      live = false;
      clearTimeout(t);
    };
  }, [e, ok, path]);
  const cur = impact?.entry === e ? impact : undefined;
  const emptied = cur?.emptied ?? [];
  const emptiedNote = emptied.length > 0 && (
    <div className="note er small">
      <b>{emptied.map((x) => x.app).join(', ')}</b>{eunNeun(emptied[emptied.length - 1].app)} {' '}{tr('이 금지로 망 밖 이름을 찾지 못하게 됩니다. 남는 외부 이름 확인 서버가 하나도 없습니다.')}</div>
  );
  const tenantText: ReactNode = !cur ? null : cur.apps || cur.networks ? (
    <>
      {tr('이 테넌트의')}{' '}{cur.apps ? <>{tr('앱')}{' '}{cur.apps}{tr('개')}{cur.appNames?.length ? `(${cur.appNames.join(', ')})` : ''}</> : null}
      {cur.apps && cur.networks ? tr('와 ') : null}
      {cur.networks ? tr('직접 정한 망 {networks}개', { networks: cur.networks }) : null}{tr('가 이 서버를 쓰고 있습니다. 금지하면 그 앱·망에서 빠지고, 앱 정의나 망 설정에서 다시 허용할 수 없습니다.')}</>
  ) : (
    tr('이 테넌트에서 이 서버를 쓰는 앱·망은 없습니다.')
  );
  const byTenant = cur?.byTenant ?? [];
  const changeText = (t: { tenant: string; apps: number; networks: number }) => {
    const gone = emptied.filter((x) => x.tenant === t.tenant).map((x) => x.app);
    if (!t.apps && !t.networks) return tr('바뀌는 것 없음');
    return tr('이 서버가 빠짐{p0}', { p0: gone.length ? tr(' · {p0}{p1} 비게 됨', { p0: gone.join(', '), p1: eunNeun(gone[gone.length - 1]) }) : '' });
  };
  if (confirm)
    return (
      <Dialog
        title={tr('클러스터 전체에서 {e}{p1} 금지할까요?', { e, p1: eulReul(e) })}
        width={560}
        danger
        onClose={onClose}
        footer={
          <>
            <button type="button" className="btn" onClick={onClose}>
              {tr('취소')}</button>
            <button type="button" className="btn danger solid" onClick={() => onAdd(e)}>
              {tr('금지 추가')}</button>
          </>
        }
      >
        {!cur ? (
          <p className="small muted">{tr('영향 받는 테넌트·앱 수를 확인하는 중입니다…')}</p>
        ) : byTenant.length ? (
          <table className="tbl">
            <thead>
              <tr>
                <th>{tr('테넌트')}</th>
                <th>{tr('앱')}</th>
                <th>{tr('직접 정한 망')}</th>
                <th>{tr('바뀌는 것')}</th>
              </tr>
            </thead>
            <tbody>
              {byTenant.map((t) => (
                <tr key={t.tenant}>
                  <td>{t.tenant}</td>
                  <td>{t.apps}{tr('개')}</td>
                  <td>{t.networks}{tr('개')}</td>
                  <td>{changeText(t)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        ) : (
          <p className="small">{cur.apps ? tr('테넌트 {p0}곳의 앱 {apps}개가 이 서버를 쓰고 있습니다. 금지하면 그 앱들에서 빠집니다.', { p0: cur.tenants ?? 0, apps: cur.apps }) : tr('이 서버를 쓰는 앱·망은 없습니다.')}</p>
        )}
        {emptiedNote}
        <p className="small muted">{tr('어느 단계에서도 다시 허용할 수 없고, 풀려면 이 클러스터 금지를 지워야 합니다. 저장해야 반영됩니다.')}</p>
      </Dialog>
    );
  return (
    <Dialog
      title={tr('금지 추가 · {p0}', { p0: level === 'cluster' ? tr('클러스터') : tr('테넌트 {tenant}', { tenant: tenant ?? '' }) })}
      width={420}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose}>
            {tr('취소')}</button>
          <button type="button" className="btn primary" disabled={!ok} onClick={() => (level === 'cluster' ? setConfirm(true) : onAdd(e))}>
            {tr('금지 추가')}</button>
        </>
      }
    >
      <Field label={tr('금지할 서버')} hint={tr('예: 8.8.8.8 · 8.8.8.8:53 · 192.168.0.0/16')} error={error}>
        <input className="mono" value={entry} onChange={(x) => setEntry(x.target.value)} placeholder="192.168.0.0/16" autoFocus aria-label={tr('금지할 서버')} />
      </Field>
      {level === 'tenant' && tenantText && <p className="small">{tenantText}</p>}
      {level === 'tenant' && emptiedNote}
      <p className="small muted">{tr('목록에 없는 주소나 대역도 미리 막을 수 있습니다. 포트 없이 적으면 모든 포트를 막습니다.')}</p>
    </Dialog>
  );
}

// ── 앱별 ──

type AppRow = { app: string; v?: DnsUpstreamsView };
function AppsCard({ tenant, q }: { tenant: string; q: Loaded<AppRow[]> }) {
  const [open, setOpen] = useState<AppRow>();
  return (
    <Card
      title={tr('앱별 ({tenant})', { tenant: tenant ?? '' })}
      actions={
        <span className="muted" style={{ fontSize: 12 }}>
          {tr('앱 단계는 앱 정의(app.yaml)의')}{' '}<span className="mono">x-sfc.dns</span>{tr('에서 바꾸고 배포로 반영합니다')}</span>
      }
    >
      <Load q={q} what={tr('앱 목록을 불러오지 못했습니다')}>
        {(rows) => (
          <DataTable
            rows={rows}
            rowKey={(r) => r.app}
            emptyTitle={tr('앱이 없습니다')}
            columns={[
              { key: 'app', header: tr('앱'), value: (r) => r.app, render: (r) => <Link to={appPath(tenant, r.app)}>{r.app}</Link> },
              { key: 'own', header: tr('앱이 더한 주소'), value: (r) => r.v?.own.upstreams.join(' ') ?? '', render: (r) => <EntryList list={r.v?.own.upstreams} /> },
              { key: 'eff', header: tr('실제로 쓰는 순서'), value: (r) => r.v?.effective.length ?? -1, render: (r) => <Flow row={r} tenant={tenant} /> },
              { key: 'deny', header: tr('앱 금지'), value: (r) => r.v?.own.deny.join(' ') ?? '', render: (r) => <EntryList list={r.v?.own.deny} /> },
              {
                key: 'view',
                header: '',
                value: () => '',
                render: (r) =>
                  r.v ? (
                    <button type="button" className="linkish small" onClick={() => setOpen(r)}>
                      {tr('보기')}</button>
                  ) : null,
              },
            ]}
          />
        )}
      </Load>
      <span className="small muted">{tr('실제 순서는 클러스터 → 테넌트가 더한 것 → 앱이 더한 것입니다. 앱의 바깥 도메인 접근(egress) 허용 확인도 같은 순서로 이름을 찾고, 실제 목록이 비면 그 앱은 망 밖 이름을 찾지 못합니다.')}</span>
      {open?.v && <AppDialog tenant={tenant} app={open.app} v={open.v} onClose={() => setOpen(undefined)} />}
    </Card>
  );
}

const EntryList = ({ list }: { list?: string[] }) =>
  !list ? <span className="muted small">—</span> : list.length ? <span className="mono small">{list.map((e) => (e === SERVER ? 'server' : splitEntry(e).addr)).join(', ')}</span> : <span className="muted small">{tr('없음')}</span>;

const appRows = (tenant: string, app: string, v: DnsUpstreamsView) => {
  const self: DnsFrom = { level: 'app', tenant, app };
  return orderedRows(v.inherited.upstreams, v.own.upstreams, self, [...v.inherited.deny, ...v.own.deny.map((entry) => ({ entry, from: self }))]);
};

function Flow({ row, tenant }: { row: AppRow; tenant: string }) {
  const rows = useMemo(() => (row.v ? appRows(tenant, row.app, row.v) : []), [row, tenant]);
  if (!row.v) return <span className="muted small">{tr('읽지 못함')}</span>;
  if (!row.v.effective.length)
    return (
      <span className="small" style={{ color: 'var(--er)' }}>
        {tr('비어 있음 · 바깥 이름을 찾지 못함')}</span>
    );
  return (
    <span className="uflow">
      {rows.map((r) => (
        <span key={r.entry} style={{ display: 'inline-flex', gap: 4, alignItems: 'center' }}>
          <span className={r.entry === SERVER ? (r.deniedBy ? 'gone' : undefined) : `mono${r.deniedBy ? ' gone' : ''}`}>{r.entry === SERVER ? tr('노드 자기') : splitEntry(r.entry).addr}</span>
          {r.deniedBy ? <span style={{ fontSize: 11, color: 'var(--er)' }}>{LEVEL_TEXT[r.deniedBy.level] ?? r.deniedBy.level} {' '}{tr('금지')}</span> : <FromBadge entry={r.entry} from={r.from} />}
        </span>
      ))}
    </span>
  );
}

function AppDialog({ tenant, app, v, onClose }: { tenant: string; app: string; v: DnsUpstreamsView; onClose: () => void }) {
  const self: DnsFrom = { level: 'app', tenant, app };
  const denies = [...v.inherited.deny, ...v.own.deny.map((entry) => ({ entry, from: self }))];
  const inh = orderedRows(v.inherited.upstreams, [], self, denies);
  const rows = appRows(tenant, app, v);
  let n = 0;
  return (
    <Dialog
      title={tr('외부 이름 확인 서버 · {app}', { app })}
      width={720}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose}>
            {tr('닫기')}</button>
          <Link className="btn primary" to={`${appPath(tenant, app)}/edit`}>
            {tr('앱 정의에서 고치기')}</Link>
        </>
      }
    >
      <div className="ustage">
        <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
          <div className="ulist ro" role="list" aria-label={tr('물려받은 주소')}>
            <div className="uh">{tr('물려받은 주소 · 위 단계에서 옴, 여기서 고칠 수 없음')}</div>
            {inh.length === 0 && <div className="ur foot muted small">{tr('물려받은 주소가 없습니다.')}</div>}
            {inh.map((r) => (
              <div className="ur eff" role="listitem" key={r.entry}>
                <span className="muted">{r.deniedBy ? '—' : ++n}</span>
                <EntryText entry={r.entry} gone={!!r.deniedBy} />
                {r.deniedBy ? <span style={{ fontSize: 11, color: 'var(--er)' }}>{LEVEL_TEXT[r.deniedBy.level] ?? r.deniedBy.level} {' '}{tr('금지')}</span> : <FromBadge entry={r.entry} from={r.from} />}
              </div>
            ))}
          </div>
          <div className="ulist ro" role="list" aria-label={tr('앱이 더한 주소')}>
            <div className="uh">{tr('앱이 더한 주소')}</div>
            {v.own.upstreams.length === 0 && <div className="ur foot muted small">{tr('없음')}</div>}
            {v.own.upstreams.map((e, i) => (
              <div className="ur eff" role="listitem" key={e}>
                <span className="muted">{i + 1}</span>
                <EntryText entry={e} />
                <span className="muted mono">{portOf(e)}</span>
              </div>
            ))}
          </div>
          <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
            <span style={{ fontSize: 12, fontWeight: 600, color: 'var(--text-2)' }}>
              {tr('이 단계 금지')}{' '}
              <span className="muted" style={{ fontWeight: 400 }}>
                {v.own.deny.length}/{v.limits.deny} {' '}{tr('· 주소, 주소:포트, CIDR')}</span>
            </span>
            <div style={{ display: 'flex', flexWrap: 'wrap', gap: 6 }}>
              {v.own.deny.length === 0 && <span className="muted small">{tr('없음')}</span>}
              {v.own.deny.map((d) => (
                <span className="chip deny" key={d}>
                  ⊘ <span className="mono">{d}</span>
                </span>
              ))}
            </div>
          </div>
          {v.inherited.deny.length > 0 && (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
              <span style={{ fontSize: 12, fontWeight: 600, color: 'var(--text-2)' }}>
                {tr('다른 단계 금지')}{' '}<span className="muted" style={{ fontWeight: 400 }}>{tr('여기서 풀 수 없음')}</span>
              </span>
              <div style={{ display: 'flex', flexWrap: 'wrap', gap: 6 }}>
                {v.inherited.deny.map((d) => (
                  <span className="chip" key={`${d.from.level}/${d.entry}`}>
                    ⊘ <span className="mono">{d.entry}</span> <span className="muted">{LEVEL_TEXT[d.from.level] ?? d.from.level}</span>
                  </span>
                ))}
              </div>
            </div>
          )}
        </div>
        <div>
          <EffectiveList rows={rows} />
          {!v.effective.length && (
            <div className="note er small" style={{ marginTop: 8 }}>
              {app}{tr('는 망 밖 이름을 찾지 못합니다. 물려받은 주소가 모두 금지됐고 앱이 더한 주소가 없습니다. 앱 정의에서 금지를 줄이거나 주소를 더하세요.')}</div>
          )}
        </div>
      </div>
      <pre className="mono small" style={{ marginTop: 12 }}>{tr('x-sfc:\n  dns:\n    upstreams: [{p0}]  # 물려받은 주소 뒤에 더함\n    deny: [{p1}]', { p0: v.own.upstreams.map(yamlEntry).join(', '), p1: v.own.deny.join(', ') })}</pre>
    </Dialog>
  );
}
