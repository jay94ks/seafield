// SPDX-License-Identifier: Apache-2.0

// 인그레스 트리 화면 (캔버스 v2 TenantIngress · ClusterIngressRoutes · IngressTreeIx, 설계 #1147, API docs/reference/web-api/61-ingress-tree.md).
// 테넌트 › 인그레스 › 경로와 클러스터 › 인그레스 › 경로 전체가 같은 트리를 쓴다. 트래픽은 slot의 켜기·끄기로만 열고 닫는다.
// auto 자리(앱·단독 컨테이너 정의가 만든 것)는 주인 정의에서 바꾸고, 여기서는 켜기·끄기와 바꿔 끼우기만 한다.
// 노드별 임시 정지(ingress-slot-hold)는 GET /ingress/holds로 따로 읽어 배지와 자리 상세의 노드별 표를 그린다(#1235).
import { createContext, useContext, useEffect, useMemo, useState, type ReactNode } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import { ApiError, noEndpoint } from '../api/client';
import { clusterFeatures, registries } from '../api/endpoints';
import {
  CLUSTER_SCOPE,
  STATIC_BODY_MAX,
  addrText,
  autoOwner,
  b64Bytes,
  ingressHolds,
  ingressTree,
  liveHolds,
  mappableState,
  setIngressHold,
  parseAddr,
  planTree,
  slotControlPath,
  slotState,
  slotTargets,
  toB64,
  treeChangesPath,
  treeRows,
  type IngressHolds,
  type IngressTreeView,
  type TEntry,
  type THold,
  type TMappable,
  type TSlot,
  type TTarget,
  type TargetKind,
  type TreeOp,
  type TreePlan,
  type TreeRow,
  type TreeState,
  type TOwner,
} from '../api/ingressTree';
import type { RegistryView } from '../api/types';
import { useSession } from '../auth/session';
import { DataTable, type Column } from '../components/DataTable';
import { Dialog } from '../components/Dialog';
import { Menu } from '../components/Menu';
import { MutationError, OpPanel, sendOp, useMutation } from '../components/OpPanel';
import { Empty, Load, FailedCard } from '../components/states';
import { Badge, Card, Field, KV, Segmented, type Tone } from '../components/ui';
import { tr } from '../i18n';
import { ingressTreeLive, registriesLive, serversLive } from '../lib/liveTopics';
import { stopStage } from '../lib/stopOrder';
import { usePoll } from '../lib/usePoll';
import { MyHostsCard, myHostRequests } from './IngressDomains';
import { NodeName, nodeName } from '../lib/nodeNames';

const enc = encodeURIComponent;
export const STATE: Record<TreeState, [Tone, string]> = {
  pending: ['wa', tr('승인 대기')],
  off: ['un', tr('꺼짐 (의결)')],
  'parent-off': ['un', tr('부모가 꺼서 멈춤')],
  'no-target': ['er', tr('대상 없음')],
  on: ['ok', tr('켜짐')],
};
/** 노드별 임시 정지 목록(읽지 못했으면 h 없음). now는 Unix 초 */
const HoldsCtx = createContext<{ h?: IngressHolds; now: number; error?: unknown; retry?: () => void }>({ now: 0 });
/** ingress-tree-v1(0.1.0 기본 기능)을 모든 노드가 가졌는지 (최소 오류 페이지 · @seafield). 못 읽으면 undefined = 막지 않음(sfcd가 거절) */
const TreeV2Ctx = createContext<boolean | undefined>(undefined);
const V2_OFF = tr('사용 불가: 모든 노드가 ingress-tree-v1을 가져야 합니다');
const nowSec = () => Math.floor(Date.now() / 1000);
/** 자리 전체에 걸린 임시 정지가 있는 노드 */
const heldNodes = (h: IngressHolds | undefined, now: number, slot: string) => [...new Set(liveHolds(h, now, slot).filter((x) => !x.entry).map((x) => x.node))];
function leftText(until: number, now: number): string {
  const m = Math.max(0, Math.ceil((until - now) / 60));
  return m >= 60 ? tr('{h}시간 {m}분', { h: Math.floor(m / 60), m: m % 60 }) : tr('{m}분', { m });
}
const HOLD_ERR: Record<string, () => string> = {
  INGRESS_NOT_OWNER: () => tr('이 자리를 멈출 권한이 없습니다.'),
  INGRESS_SLOT_UNKNOWN: () => tr('그 노드의 트리에 이 자리가 아직 없습니다.'),
  INGRESS_HOLD_EXPIRY: () => tr('끝나는 시각은 지금부터 하루 안이어야 합니다.'),
  INGRESS_HOLD_UNAVAILABLE: () => tr('그 노드의 인그레스가 지금 받을 수 없습니다.'),
};
const holdErrText = (e: unknown) => (e instanceof ApiError ? (HOLD_ERR[e.code ?? '']?.() ?? e.message) : String(e));
/** INGRESS_* 거절 이유 */
const ING_ERR: Record<string, string> = {
  INGRESS_TREE_INVALID: tr('값이 맞지 않습니다.'),
  INGRESS_OP_NOT_ALLOWED: tr('이 자리에는 할 수 없는 변경입니다.'),
  INGRESS_SLOT_IS_TARGET: tr('다른 자리의 error 규칙이 보내는 자리입니다.'),
  INGRESS_SLOT_TAKEN: tr('그 주소에는 이미 자리가 있습니다.'),
  INGRESS_SLOT_UNKNOWN: tr('그 자리가 없습니다. 다시 읽고 하세요.'),
  INGRESS_SLOT_IN_USE: tr('다른 자리의 error 규칙이 이 자리로 보냅니다. 그 규칙을 먼저 빼세요.'),
  INGRESS_MANUAL_CONFLICT: tr('손으로 더한 항목과 부딪칩니다(수작업 충돌).'),
  INGRESS_AUTO_OWNED: tr('앱·단독 컨테이너 정의가 만든 자리입니다. 그 정의에서 바꾸세요.'),
  INGRESS_HOST_CONFLICT: tr('다른 주인의 host와 부딪칩니다.'),
  INGRESS_MAPPABLE_RESERVED: tr('클러스터 기능이 쓰는 예약 자리라 바꾸거나 아래에 더할 수 없습니다.'),
  INGRESS_ROUTABLE_UNKNOWN: tr('모든 노드가 아는 Routable 종류가 아닙니다.'),
  INGRESS_ROUTABLE_CONFIG_UNKNOWN: tr('Routable 설정을 읽지 못했습니다.'),
  INGRESS_PORT_OVERLAP: tr('포트 묶음이 겹칩니다.'),
  INGRESS_PORT_SECURITY_MISMATCH: tr('같은 포트의 secured 설정이 다릅니다.'),
  INGRESS_PORT_PROTOCOL_MISMATCH: tr('같은 포트의 프로토콜이 다릅니다.'),
  INGRESS_PORT_NOT_LISTENED: tr('게이트웨이가 듣지 않는 포트입니다.'),
  INGRESS_DOMAIN_UNKNOWN: tr('등록된 도메인이 덮지 않는 주소입니다. 도메인을 먼저 등록하거나 요청하세요.'),
  INGRESS_NOT_OWNER: tr('이 주소의 주인이 아닙니다.'),
  INGRESS_PATTERN_HAS_CHILD: tr('패턴 자리 아래에는 더할 수 없습니다.'),
  INGRESS_REVISION_STALE: tr('그사이 트리가 바뀌었습니다. 다시 읽고 하세요.'),
  INGRESS_REGISTRY_PLACE: tr('저장소 자리는 저장소 주소(authority)의 host, 경로 / 전체, secured 포트에만 둡니다.'),
  INGRESS_REGISTRY_UNKNOWN: tr('그 저장소가 없습니다.'),
};
export const ingressErrText = (code?: string, why?: string) => (code ? `${ING_ERR[code] ?? code}${why ? ` (${why})` : ''}` : '');
const errCode = (e: unknown) => (e instanceof ApiError ? e.code : '');

export function targetText(t: TTarget): string {
  const port = t.port ? `:${t.port}` : '';
  switch (t.kind) {
    case 'app':
      return tr('앱 {name} · {svc}', { name: t.name, svc: `${t.service ?? ''}${port}` });
    case 'standalone':
      return tr('단독 컨테이너 {name} · {port}', { name: t.name, port: port || '—' });
    case 'registry':
      return tr('저장소 {name}', { name: t.name });
    case 'cluster-app':
      return tr('클러스터 앱 {name} · {port}', { name: t.name === 'web' ? 'sfc-web' : t.name, port: port || '—' });
  }
  return `${t.kind} ${t.name}`;
}
const kib = (n: number) => (n >= 1024 ? `${(n / 1024).toFixed(1)} KiB` : `${n} B`);
export function sendsText(s: TSlot): string {
  if (s.kind === 'static') return `static · ${s.static?.status ?? '—'}${s.static?.contentType ? ` · ${s.static.contentType}` : ''} · ${kib(b64Bytes(s.static?.body))}`;
  if (s.kind === 'redirect') return `redirect → ${s.redirect?.to ?? '—'} (${s.redirect?.status ?? 308})`;
  if (!s.entries.length) return autoOwner(s.auto) ? `${autoOwner(s.auto)!.name} (${tr('지워짐')})` : '—';
  if (s.entries.length === 1) return targetText(s.entries[0].target);
  return tr('{n} 항목', { n: s.entries.length }) + ` · ${s.entries.map((e) => `${e.target.name}${e.weight ? ` ${e.weight}` : ''}`).join(' · ')}`;
}
function mappableText(m: TMappable, delegated: boolean): string {
  const p = m.point;
  const parts: string[] = [];
  if (m.kind === 'port') parts.push(m.address.ports?.length ? tr('포트') : tr('기본 묶음'));
  if (m.kind === 'path' && m.address.path === '/') parts.push(tr('경로 분기'));
  if (p?.domain) parts.push(p.owner.kind === 'cluster' ? tr('도메인 · 주인 클러스터') : tr('도메인 · 주인 테넌트 {t}', { t: p.owner.tenant ?? '' }));
  if (p?.pending) parts.push(tr('테넌트 {t}이 요청', { t: p.owner.tenant ?? '' }));
  else if (delegated && p) parts.push(tr('테넌트 {t}의 mappable', { t: p.owner.tenant ?? '' }));
  if (p?.aliases?.length) parts.push(tr('별칭 {a}', { a: p.aliases.join(', ') }));
  if (p?.certificates?.length) parts.push(tr('인증서 {n}', { n: p.certificates.length }));
  if (p?.ports?.some((x) => x.secured)) parts.push('secured');
  if (p?.routable) parts.push(p.routable.resolved ?? p.routable.kind);
  if (p?.errors?.length) parts.push(tr('error 규칙 {n}', { n: p.errors.length }));
  return parts.join(' · ');
}
function Tags({ m, s, delegated }: { m?: TMappable; s?: TSlot; delegated?: boolean }) {
  const out: ReactNode[] = [];
  const p = m?.point;
  if (p?.pinned) out.push(<Badge key="pin">{tr('고정')}</Badge>);
  if (p?.reserved) out.push(<Badge key="res" tone="un">{tr('예약')}</Badge>);
  if (delegated) out.push(<Badge key="del" tone="pr">{tr('위임')}</Badge>);
  if (s?.auto || p?.auto) out.push(<Badge key="auto" tone="pr" title={(s?.auto ?? p?.auto)?.by}>auto</Badge>);
  if (s?.internal) out.push(<Badge key="int" tone="un">{tr('내부')}</Badge>);
  return out.length ? <span className="row" style={{ display: 'inline-flex', gap: 4 }}>{out}</span> : null;
}
/** 위에 있는 주인과 다른 테넌트가 가진 point (클러스터 도메인 아래 넘긴 자리) */
function delegatedIn(v: IngressTreeView, m: TMappable): boolean {
  const p = m.point;
  if (!p || p.domain || p.pending || p.owner.kind !== 'tenant') return false;
  const ms = new Map(v.mappables.map((x) => [x.id, x]));
  for (let a = m.parent ? ms.get(m.parent) : undefined; a; a = a.parent ? ms.get(a.parent) : undefined) if (a.point) return a.point.owner.kind !== p.owner.kind || a.point.owner.tenant !== p.owner.tenant;
  return false;
}
const canOwn = (admin: boolean, scope: string, owner: { kind: string; tenant?: string }) => (scope === CLUSTER_SCOPE ? admin : owner.kind === 'tenant' && owner.tenant === scope);

/** 의결 스위치 (주황 = 의결로는 켜져 있지만 위에서 멈춤) */
function OnSwitch({ on, held, disabled, title, onClick }: { on: boolean; held?: boolean; disabled?: boolean; title?: string; onClick: () => void }) {
  return (
    <button type="button" className={`swb${held ? ' held' : ''}`} role="switch" aria-checked={on} aria-label={on ? tr('켜짐') : tr('꺼짐')} title={title} disabled={disabled} onClick={(e) => (e.stopPropagation(), onClick())}>
      <span className={`sw${on ? ' y' : ''}`} />
    </button>
  );
}

type Chip = '' | 'off' | 'problem' | 'pending' | 'auto' | 'manual';
type Dlg =
  | { kind: 'add' }
  | { kind: 'enable'; on: boolean; m?: TMappable; s?: TSlot; entry?: TEntry }
  | { kind: 'switch'; s: TSlot }
  | { kind: 'remove'; s: TSlot }
  | { kind: 'entry'; s: TSlot }
  | { kind: 'registry' }
  | { kind: 'domain' }
  | { kind: 'decide'; m: TMappable; approve: boolean }
  | { kind: 'hold'; s: TSlot }
  | { kind: 'release'; hold: THold }
  | { kind: 'stop'; s: TSlot }
  | { kind: 'rotation'; s: TSlot }
  | { kind: 'delegate' }
  | { kind: 'minimal'; m: TMappable; on: boolean }
  | { kind: 'error-add'; s: TSlot }
  | { kind: 'error-remove'; s: TSlot; index: number };

/** 테넌트 › 인그레스 › 경로 · 클러스터 › 인그레스 › 경로 전체 */
export function IngressTreeTab({ scope }: { scope: string }) {
  const session = useSession();
  const admin = !!session.user.systemAdmin;
  const canWrite = scope === CLUSTER_SCOPE ? admin : admin || session.tenants.some((x) => x.id === scope && x.role === 'manager');
  const [sp] = useSearchParams();
  const q = usePoll((s) => ingressTree(scope, s), [scope], 0, ingressTreeLive);
  const [view, setView] = useState<'tree' | 'list'>('tree');
  const [chip, setChip] = useState<Chip>('');
  const [find, setFind] = useState(sp.get('find') ?? '');
  const [sel, setSel] = useState<string>();
  const [dlg, setDlg] = useState<Dlg>();
  // 노드마다 묻는 목록이라 트리와 따로 읽는다. 읽지 못하면 기록만으로 상태를 낸다
  const holds = usePoll((s) => ingressHolds(undefined, s), [], 15000);
  const feats = usePoll((s) => clusterFeatures(s).catch(() => undefined), [], 0, serversLive);
  const v2 = feats.data ? feats.data.cluster.includes('ingress-tree-v1') : undefined;
  const done = () => (setDlg(undefined), q.refresh());
  const holdDone = () => (setDlg(undefined), holds.refresh());
  return (
    <HoldsCtx.Provider value={{ h: holds.data, now: nowSec(), error: noEndpoint(holds.error) ? undefined : holds.error, retry: holds.refreshByUser }}>
    <TreeV2Ctx.Provider value={v2}>
    <Load q={q} what={tr('인그레스 트리를 읽지 못했습니다')}>
      {(v) => {
        const rows = treeRows(v);
        const slots = v.slots.filter((s) => !v.orphans.includes(s.id));
        const st = (s: TSlot) => slotState(v, s).state;
        const match = (s: TSlot) => {
          if (find && !`${s.at} ${s.name ?? ''} ${sendsText(s)}`.toLowerCase().includes(find.toLowerCase())) return false;
          if (chip === 'off') return st(s) === 'off' || st(s) === 'parent-off';
          if (chip === 'problem') return st(s) === 'no-target';
          if (chip === 'pending') return st(s) === 'pending';
          if (chip === 'auto') return !!s.auto;
          if (chip === 'manual') return !s.auto;
          return true;
        };
        const pendingMs = v.mappables.filter((m) => m.point?.pending);
        const count = {
          all: slots.length,
          off: slots.filter((s) => ['off', 'parent-off'].includes(st(s))).length,
          problem: slots.filter((s) => st(s) === 'no-target').length,
          pending: slots.filter((s) => st(s) === 'pending').length + pendingMs.filter((m) => !v.slots.some((s) => s.parent && ancestorsHas(v, s.parent, m.id))).length,
        };
        const chipBtn = (k: Chip, label: string, n?: number) => (
          <button key={k || 'all'} type="button" className={`chip${chip === k ? ' on' : ''}`} aria-pressed={chip === k} onClick={() => setChip(k)}>
            {label}
            {n !== undefined ? ` ${n}` : ''}
          </button>
        );
        const filtering = chip !== '' || !!find;
        // 걸러 볼 때는 맞는 slot과 그 조상 mappable만
        const keep = new Set<string>();
        if (filtering) {
          const ms = new Map(v.mappables.map((m) => [m.id, m]));
          for (const s of v.slots)
            if (match(s)) {
              keep.add(s.id);
              for (let p = s.parent ? ms.get(s.parent) : undefined; p; p = p.parent ? ms.get(p.parent) : undefined) keep.add(p.id);
            }
          if (chip === 'pending' || chip === '') for (const m of pendingMs) if (!find || m.at.includes(find.toLowerCase())) keep.add(m.id);
        }
        const shown = filtering ? rows.filter((r) => keep.has(r.key)) : rows;
        const selSlot = v.slots.find((s) => s.id === sel);
        return (
          <>
            <div className="row between" style={{ flexWrap: 'wrap', gap: 10 }}>
              <span className="row" style={{ gap: 8, flexWrap: 'wrap' }}>
                <Segmented<'tree' | 'list'> label={tr('보기')} value={view} onChange={setView} options={[['tree', tr('트리')], ['list', tr('주소 목록')]]} />
                {chipBtn('', tr('전체'), count.all)}
                {chipBtn('off', tr('꺼짐'), count.off)}
                {chipBtn('problem', tr('문제 있음'), count.problem)}
                {chipBtn('pending', tr('승인 대기'), count.pending)}
                {chipBtn('auto', tr('auto만'))}
                {chipBtn('manual', tr('손으로 만든 것만'))}
                <input placeholder={tr('주소 찾기 (예: shop.example.com/api)')} aria-label={tr('주소 찾기')} value={find} onChange={(e) => setFind(e.target.value)} style={{ height: 30, width: 240 }} />
              </span>
              <span className="row" style={{ gap: 8 }}>
                {scope === CLUSTER_SCOPE ? (
                  <button type="button" className="btn" disabled={!canWrite} onClick={() => setDlg({ kind: 'domain' })}>
                    {tr('＋ 도메인 등록…')}
                  </button>
                ) : (
                  <>
                    <button type="button" className="btn" disabled={!canWrite} title={canWrite ? undefined : tr('테넌트 관리자만 바꿉니다')} onClick={() => setDlg({ kind: 'domain' })}>
                      {tr('host 요청…')}
                    </button>
                    <button type="button" className="btn" disabled={!canWrite} title={canWrite ? undefined : tr('테넌트 관리자만 바꿉니다')} onClick={() => setDlg({ kind: 'registry' })}>
                      {tr('＋ 저장소 자리…')}
                    </button>
                  </>
                )}
                <button type="button" className="btn" disabled={!canWrite} title={canWrite ? tr('host를 앱이나 다른 테넌트에 맡깁니다') : tr('테넌트 관리자만 바꿉니다')} onClick={() => setDlg({ kind: 'delegate' })}>
                  {tr('주소 맡기기…')}
                </button>
                <button type="button" className="btn primary" disabled={!canWrite} title={canWrite ? undefined : tr('테넌트 관리자만 바꿉니다')} onClick={() => setDlg({ kind: 'add' })}>
                  {tr('＋ 주소 추가')}
                </button>
              </span>
            </div>
            <HoldsCard v={v} scope={scope} admin={admin} canWrite={canWrite} onSel={setSel} onRelease={(hold) => setDlg({ kind: 'release', hold })} />
            {scope !== CLUSTER_SCOPE && myHostRequests(v, scope).length > 0 && <MyHostsCard tenant={scope} v={v} />}
            {scope === CLUSTER_SCOPE && pendingMs.length > 0 && <PendingCard ms={pendingMs} canWrite={canWrite} onDecide={(m, approve) => setDlg({ kind: 'decide', m, approve })} />}
            <div className={selSlot ? 'main-side' : undefined}>
              {view === 'tree' ? (
                <TreeTable v={v} rows={shown} scope={scope} admin={admin} canWrite={canWrite} sel={sel} onSel={setSel} onEnable={(x) => setDlg({ kind: 'enable', ...x })} onMinimal={(m, on) => setDlg({ kind: 'minimal', m, on })} filtering={filtering} />
              ) : (
                <ListTable v={v} slots={slots.filter(match)} scope={scope} admin={admin} canWrite={canWrite} sel={sel} onSel={setSel} onEnable={(x) => setDlg({ kind: 'enable', ...x })} />
              )}
              {selSlot && <SlotPanel v={v} s={selSlot} scope={scope} admin={admin} canWrite={canWrite} onClose={() => setSel(undefined)} onDialog={setDlg} />}
            </div>
            {v.orphans.length > 0 && (
              <Card title={tr('도메인이 덮지 않는 자리 ({n})', { n: v.orphans.length })}>
                <span className="small muted">{tr('등록된 도메인 아래에 있지 않아 서비스되지 않는 자리입니다. 도메인을 등록하거나 자리를 지우세요.')}</span>
                <ul className="small">
                  {v.slots
                    .filter((s) => v.orphans.includes(s.id))
                    .map((s) => (
                      <li key={s.id}>
                        <button type="button" className="linkbtn mono" onClick={() => setSel(s.id)}>
                          {s.at}
                        </button>{' '}
                        <span className="muted">{sendsText(s)}</span>
                      </li>
                    ))}
                </ul>
              </Card>
            )}
            <span className="small muted">
              {tr('트리는 sfcd가 주소를 보고 나누고 합친 모양 그대로입니다. 사용자는 mappable을 직접 만들지 않고 ‘＋ 주소 추가’로 주소와 보낼 곳만 적습니다. auto = 앱 정의(app.yaml)나 단독 컨테이너 정의가 만든 자리(앱 상세 › 인그레스에서 바꿈), 표시 없음 = 여기서 손으로 만든 자리, 고정 = 자식이 하나여도 합치지 않는 켜기·끄기 지점, 예약 = 클러스터 기능 자리(바꿀 수 없음), 내부 = 주소로는 닿지 않고 error 규칙으로만 닿는 자리. 굵은 줄(mappable)을 끄면 그 아래가 모두 멈춥니다.')}
            </span>
            {dlg?.kind === 'add' && <AddDialog scope={scope} v={v} admin={admin} onClose={() => setDlg(undefined)} onDone={done} />}
            {dlg?.kind === 'enable' && <EnableDialog scope={scope} v={v} d={dlg} onClose={() => setDlg(undefined)} onDone={done} />}
            {dlg?.kind === 'switch' && <SwitchDialog scope={scope} s={dlg.s} onClose={() => setDlg(undefined)} onDone={done} />}
            {dlg?.kind === 'remove' && <RemoveDialog scope={scope} v={v} s={dlg.s} onClose={() => setDlg(undefined)} onDone={() => (setSel(undefined), done())} />}
            {dlg?.kind === 'entry' && <EntryDialog scope={scope} v={v} s={dlg.s} admin={admin} onClose={() => setDlg(undefined)} onDone={done} />}
            {dlg?.kind === 'registry' && <RegistryPlaceDialog tenant={scope} v={v} onClose={() => setDlg(undefined)} onDone={done} />}
            {dlg?.kind === 'domain' && <DomainDialog scope={scope} v={v} onClose={() => setDlg(undefined)} onDone={done} />}
            {dlg?.kind === 'decide' && <DecideDialog m={dlg.m} approve={dlg.approve} v={v} onClose={() => setDlg(undefined)} onDone={done} />}
            {dlg?.kind === 'hold' && <HoldDialog s={dlg.s} onClose={() => setDlg(undefined)} onDone={holdDone} />}
            {dlg?.kind === 'release' && <ReleaseDialog v={v} hold={dlg.hold} onClose={() => setDlg(undefined)} onDone={holdDone} onVoteFirst={(s) => setDlg({ kind: 'stop', s })} />}
            {dlg?.kind === 'stop' && <StopDialog scope={scope} v={v} s={v.slots.find((x) => x.id === dlg.s.id) ?? dlg.s} onClose={() => (setDlg(undefined), q.refresh(), holds.refresh())} onHolds={holds.refresh} onVoted={q.refresh} />}
            {dlg?.kind === 'rotation' && <RotationDialog scope={scope} v={v} s={dlg.s} onClose={() => setDlg(undefined)} onDone={done} />}
            {dlg?.kind === 'minimal' && <MinimalDialog scope={scope} v={v} m={dlg.m} on={dlg.on} onClose={() => setDlg(undefined)} onDone={done} />}
            {dlg?.kind === 'error-add' && <ErrorRuleDialog scope={scope} v={v} s={dlg.s} onClose={() => setDlg(undefined)} onDone={done} />}
            {dlg?.kind === 'error-remove' && <ErrorRemoveDialog scope={scope} v={v} s={dlg.s} index={dlg.index} onClose={() => setDlg(undefined)} onDone={done} />}
            {dlg?.kind === 'delegate' && <DelegateDialog scope={scope} v={v} admin={admin} onClose={() => setDlg(undefined)} onDone={done} />}
          </>
        );
      }}
    </Load>
    </TreeV2Ctx.Provider>
    </HoldsCtx.Provider>
  );
}
function ancestorsHas(v: IngressTreeView, from: string, id: string) {
  const ms = new Map(v.mappables.map((m) => [m.id, m]));
  for (let p = ms.get(from); p; p = p.parent ? ms.get(p.parent) : undefined) if (p.id === id) return true;
  return false;
}

type EnableReq = { on: boolean; m?: TMappable; s?: TSlot; entry?: TEntry };
function StateBadge({ v, m, s }: { v: IngressTreeView; m?: TMappable; s?: TSlot }) {
  const { h, now } = useContext(HoldsCtx);
  const x = s ? slotState(v, s) : m ? mappableState(v, m) : undefined;
  // 캔버스 순서: 승인 대기 › 꺼짐(의결) › 임시 정지 › 부모가 꺼서 멈춤 › 대상 없음
  const held = s && x && x.state !== 'pending' && x.state !== 'off' ? heldNodes(h, now, s.id) : [];
  if (held.length)
    return (
      <Badge tone="wa" title={tr('임시 정지가 걸린 노드: {n}', { n: held.join(', ') })}>
        {tr('임시 정지')}
      </Badge>
    );
  if (!x) return null;
  const [tone, label] = STATE[x.state];
  return (
    <Badge tone={tone} title={x.by ? tr('{at}이 꺼져 있습니다', { at: x.by.at }) : undefined}>
      {label}
    </Badge>
  );
}
function TreeTable({ v, rows, scope, admin, canWrite, sel, onSel, onEnable, onMinimal, filtering }: { v: IngressTreeView; rows: TreeRow[]; scope: string; admin: boolean; canWrite: boolean; sel?: string; onSel: (id: string) => void; onEnable: (x: EnableReq) => void; onMinimal: (m: TMappable, on: boolean) => void; filtering: boolean }) {
  const hc = useContext(HoldsCtx);
  const v2 = useContext(TreeV2Ctx);
  if (!rows.length) return <Empty kind={filtering ? 'filtered' : 'first'} title={filtering ? tr('맞는 자리가 없습니다') : tr('아직 주소가 없습니다')}>{filtering ? undefined : tr('‘＋ 주소 추가’로 이 테넌트로 들어오는 첫 주소를 만드세요. 도메인은 클러스터 관리자가 등록합니다.')}</Empty>;
  return (
    <Card flush>
      <table className="tbl itree">
        <thead>
          <tr>
            <th>{tr('주소 (mappable ▸ slot)')}</th>
            <th>{tr('보내는 곳')}</th>
            <th>{tr('지금 상태')}</th>
            <th style={{ width: 150 }} title={tr('켜면 그 domain:port로 나가는 앱의 4xx · 5xx 본문을 같은 코드의 Seafield 오류 페이지로 바꿉니다(코드는 그대로)')}>{tr('오류 정보 노출 최소화')}</th>
            <th>{tr('켬')}</th>
          </tr>
        </thead>
        <tbody>
          {rows.map((r) => {
            const pad = { paddingLeft: 12 + r.depth * 18 };
            if (r.m) {
              const m = r.m;
              const can = canWrite && canOwn(admin, scope, m.point?.owner ?? { kind: scope === CLUSTER_SCOPE ? 'cluster' : 'tenant', tenant: scope }) && !m.point?.reserved && !m.point?.pending;
              return (
                <tr key={r.key} className="mrow">
                  <td style={pad}>
                    <span className="mono">▾ {r.label}</span> <span className="small muted">{m.kind}</span> <Tags m={m} delegated={delegatedIn(v, m)} />
                  </td>
                  <td className="small muted">{mappableText(m, delegatedIn(v, m))}</td>
                  <td>
                    <StateBadge v={v} m={m} />
                  </td>
                  <td>{m.kind === 'port' && m.address.ports?.length ? <OnSwitch on={!!m.point?.minimalErrors} disabled={!can || v2 === false} title={v2 === false ? V2_OFF : undefined} onClick={() => onMinimal(m, !m.point?.minimalErrors)} /> : null}</td>
                  <td>{m.kind !== 'port' || m.point ? <OnSwitch on={!m.point?.off} disabled={!can} title={m.point?.reserved ? tr('예약 자리라 바꿀 수 없습니다') : undefined} onClick={() => onEnable({ on: !!m.point?.off, m })} /> : null}</td>
                </tr>
              );
            }
            const s = r.s!;
            const x = slotState(v, s);
            const can = canWrite && canOwn(admin, scope, s.owner);
            const held = heldNodes(hc.h, hc.now, s.id).length > 0;
            return (
              <tr key={r.key} className={`clickable${sel === s.id ? ' selected' : ''}`} onClick={() => onSel(s.id)}>
                <td style={pad}>
                  <span className="mono">{r.label}</span> <Tags s={s} />
                </td>
                <td className="small">{sendsText(s)}</td>
                <td>
                  <StateBadge v={v} s={s} />
                </td>
                <td />
                <td>
                  <OnSwitch on={!s.off} held={!s.off && (x.state === 'parent-off' || held)} disabled={!can || x.state === 'pending'} onClick={() => onEnable({ on: !!s.off, s })} />
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </Card>
  );
}
function ListTable({ v, slots, scope, admin, canWrite, sel, onSel, onEnable }: { v: IngressTreeView; slots: TSlot[]; scope: string; admin: boolean; canWrite: boolean; sel?: string; onSel: (id: string) => void; onEnable: (x: EnableReq) => void }) {
  const hc = useContext(HoldsCtx);
  const cols: Column<TSlot>[] = [
    { key: 'at', header: tr('주소'), m: 'title', value: (s) => s.at, render: (s) => <span className="mono">{s.internal ? `${s.at} · ${s.name}` : s.at}</span> },
    { key: 'to', header: tr('보내는 곳'), value: (s) => sendsText(s), render: (s) => <span className="small">{sendsText(s)}</span> },
    { key: 'tag', header: tr('표시'), value: (s) => (s.auto ? 'auto' : ''), render: (s) => <Tags s={s} /> },
    { key: 'st', header: tr('지금 상태'), m: 'badge', value: (s) => slotState(v, s).state, render: (s) => <StateBadge v={v} s={s} /> },
    { key: 'on', header: tr('켬'), width: '56px', render: (s) => <OnSwitch on={!s.off} held={!s.off && (slotState(v, s).state === 'parent-off' || heldNodes(hc.h, hc.now, s.id).length > 0)} disabled={!canWrite || !canOwn(admin, scope, s.owner)} onClick={() => onEnable({ on: !!s.off, s })} /> },
  ];
  return (
    <Card flush>
      <DataTable rows={[...slots].sort((a, b) => a.at.localeCompare(b.at))} columns={cols} rowKey={(s) => s.id} selectedKey={sel} onRowClick={(s) => onSel(s.id)} emptyTitle={tr('맞는 자리가 없습니다')} />
    </Card>
  );
}

/** 승인 대기: 테넌트가 클러스터 도메인 아래 이름을 요청한 자리 */
function PendingCard({ ms, canWrite, onDecide }: { ms: TMappable[]; canWrite: boolean; onDecide: (m: TMappable, approve: boolean) => void }) {
  return (
    <Card title={tr('승인 대기 ({n})', { n: ms.length })} flush>
      <table className="tbl">
        <thead>
          <tr>
            <th>{tr('요청한 주소')}</th>
            <th>{tr('테넌트')}</th>
            <th>{tr('요청한 사람')}</th>
            <th>{tr('언제')}</th>
            <th />
          </tr>
        </thead>
        <tbody>
          {ms.map((m) => (
            <tr key={m.id}>
              <td className="mono">{m.at}</td>
              <td>{m.point?.owner.tenant ?? '—'}</td>
              <td className={m.point?.request?.by ? 'mono small' : 'muted'}>{m.point?.request?.by ?? '—'}</td>
              <td className={m.point?.request?.at ? 'small' : 'muted'}>{m.point?.request?.at ? new Date(m.point.request.at * 1000).toLocaleString() : '—'}</td>
              <td style={{ textAlign: 'right', whiteSpace: 'nowrap' }}>
                <button type="button" className="btn sm primary" disabled={!canWrite} onClick={() => onDecide(m, true)}>
                  {tr('승인')}
                </button>{' '}
                <button type="button" className="btn sm" disabled={!canWrite} onClick={() => onDecide(m, false)}>
                  {tr('거절')}
                </button>
              </td>
            </tr>
          ))}
        </tbody>
      </table>
      <div className="small muted" style={{ padding: '8px 12px' }}>
        {tr('테넌트가 클러스터 도메인 아래 이름을 요청하면 여기에 쌓입니다. 승인하면 그 자리에 테넌트 mappable이 끼워지고, 거절하면 요청한 자리가 지워집니다. 예전 ‘도메인 승인’ 목록이 이것으로 바뀌었습니다.')}
      </div>
    </Card>
  );
}

/** 자리 상세 (캔버스 TenantIngress 오른쪽) */
function SlotPanel({ v, s, scope, admin, canWrite, onClose, onDialog }: { v: IngressTreeView; s: TSlot; scope: string; admin: boolean; canWrite: boolean; onClose: () => void; onDialog: (d: Dlg) => void }) {
  const x = slotState(v, s);
  const own = canWrite && canOwn(admin, scope, s.owner);
  const by = autoOwner(s.auto);
  const tenant = s.owner.tenant ?? scope;
  const ownerLink = by?.kind === 'app' ? `/t/${enc(tenant)}/apps/${enc(by.name)}/ingress` : by?.kind === 'standalone' ? `/t/${enc(tenant)}/containers?pick=${enc(by.name)}` : undefined;
  const up = useMemo(() => {
    const ms = new Map(v.mappables.map((m) => [m.id, m]));
    const out: TMappable[] = [];
    for (let p = s.parent ? ms.get(s.parent) : undefined; p; p = p.parent ? ms.get(p.parent) : undefined) out.push(p);
    return out;
  }, [v, s.parent]);
  const inheritedErr = up.find((m) => m.point?.errors?.length);
  const inheritedDis = up.find((m) => m.point?.disabled);
  const dis = s.disabled ?? inheritedDis?.point?.disabled;
  const slotName = (id?: string) => (id === SEAFIELD_TARGET ? tr('Seafield 오류 페이지') : id ? (v.slots.find((y) => y.id === id)?.name ?? v.slots.find((y) => y.id === id)?.at ?? id) : '—');
  const ruleText = (r: NonNullable<TSlot['errors']>[number]) => `${r.match.join(', ')} → ${r.types?.length ? r.types.map((t) => `${t.media}: ${slotName(t.to)}${t.status ? ` (${t.status})` : ''}`).join(' · ') : slotName(r.to)}`;
  const balance = s.kind === 'balance';
  return (
    <Card
      title={
        <span className="row" style={{ gap: 8 }}>
          <span className="mono">{s.internal ? `${s.at} · ${s.name}` : s.at}</span> <StateBadge v={v} s={s} />
        </span>
      }
      actions={
        <button type="button" className="btn sm" aria-label={tr('닫기')} onClick={onClose}>
          ✕
        </button>
      }
    >
      <KV
        items={[
          [tr('의결 상태'), <span key="v">{s.off ? tr('꺼짐') : tr('켜짐')} <span className="small muted mono">rev {s.revision}</span></span>],
          [tr('담는 것'), s.kind === 'balance' ? tr('로드 밸런싱') : s.kind],
          [tr('만든 것'), by ? <span key="b">auto · <span className="mono">{s.auto!.by}</span>{ownerLink && <> · <Link to={ownerLink}>{tr('주인 정의 열기 →')}</Link></>}</span> : tr('손으로 (여기서 만든 자리)')],
          ...(x.by ? ([[tr('멈춘 까닭'), tr('{at}이 꺼져 있습니다', { at: x.by.at })]] as [ReactNode, ReactNode][]) : []),
        ]}
      />
      <SlotNodes s={s} own={own} onRelease={(hold) => onDialog({ kind: 'release', hold })} />
      <div className="row" style={{ gap: 8, flexWrap: 'wrap' }}>
        <button type="button" className="btn" disabled={!own || x.state === 'pending'} onClick={() => onDialog({ kind: 'enable', on: !!s.off, s })}>
          {s.off ? tr('켜기 (의결)…') : tr('끄기 (의결)…')}
        </button>
        {balance && s.entries.length >= 2 && (
          <button type="button" className="btn" disabled={!own} onClick={() => onDialog({ kind: 'switch', s })}>
            {tr('항목 바꿔 끼우기…')}
          </button>
        )}
        <button type="button" className="btn" disabled={!own || x.state === 'pending'} title={tr('의결을 기다리지 않고 노드에 바로 막습니다')} onClick={() => onDialog({ kind: 'hold', s })}>
          {tr('임시 정지…')}
        </button>
        <button type="button" className="btn" disabled={!own || x.state === 'pending'} title={tr('임시 정지, 정지 의결, 임시 정지 풀기를 차례로 합니다')} onClick={() => onDialog({ kind: 'stop', s })}>
          {tr('정지 순서대로…')}
        </button>
        {!s.auto && (
          <Menu
            label={tr('자리 메뉴')}
            button="⋯"
            className="btn"
            items={[
              ...(balance ? [{ label: tr('＋ 항목'), onSelect: () => onDialog({ kind: 'entry', s }), disabledReason: own ? undefined : tr('주인만 바꿉니다') }] : []),
              ...(balance ? [{ label: tr('고르는 방식·재검사 바꾸기…'), onSelect: () => onDialog({ kind: 'rotation', s }), disabledReason: own ? undefined : tr('주인만 바꿉니다') }] : []),
              { label: tr('＋ error 규칙…'), onSelect: () => onDialog({ kind: 'error-add', s }), disabledReason: own ? undefined : tr('주인만 바꿉니다') },
              { label: tr('자리 지우기…'), danger: true, onSelect: () => onDialog({ kind: 'remove', s }), disabledReason: own ? undefined : tr('주인만 바꿉니다') },
            ]}
          />
        )}
      </div>
      {balance && (
        <table className="tbl">
          <thead>
            <tr>
              <th>{tr('항목 (대상)')}</th>
              <th>weight</th>
              <th>{tr('표시')}</th>
              <th>{tr('켬')}</th>
            </tr>
          </thead>
          <tbody>
            {s.entries.length === 0 && (
              <tr>
                <td colSpan={4} className="muted">
                  {tr('항목이 없습니다. 보낼 곳이 없어 요청이 실패합니다.')}
                </td>
              </tr>
            )}
            {s.entries.map((e) => (
              <tr key={e.id}>
                <td className="small">{targetText(e.target)}</td>
                <td>{e.weight ?? '—'}</td>
                <td>{e.auto ? <Badge tone="pr">auto</Badge> : <span className="small muted">{tr('손으로')}</span>}</td>
                <td>
                  <OnSwitch on={!e.off} disabled={!own} onClick={() => onDialog({ kind: 'enable', on: !!e.off, s, entry: e })} />
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      {balance && s.auto && <span className="small muted">{tr('auto 항목의 weight · 고르는 방식 · 한도와 항목 더하기 · 빼기는 주인 정의에서만 바뀌고, 여기서는 켜기 · 끄기 · 바꿔 끼우기만 합니다.')}</span>}
      <KV
        items={[
          ...(balance
            ? ([
                [
                  tr('고르는 방식'),
                  <span key="r">
                    {s.rotation ? `${s.rotation.method}${s.rotation.key ? ` · ${s.rotation.key}` : ''}` : tr('기본')}
                    {!s.auto && own && (
                      <>
                        {' · '}
                        <button type="button" className="linkbtn" onClick={() => onDialog({ kind: 'rotation', s })}>
                          {tr('바꾸기…')}
                        </button>
                      </>
                    )}
                  </span>,
                ],
                [tr('재검사'), recheckText(s.recheck)],
              ] as [ReactNode, ReactNode][])
            : []),
          ...(s.kind === 'static' ? ([[tr('응답'), `${s.static?.status} · ${s.static?.contentType ?? '—'} · ${kib(b64Bytes(s.static?.body))}`]] as [ReactNode, ReactNode][]) : []),
          ...(s.kind === 'redirect' ? ([[tr('넘김'), `${s.redirect?.to} (${s.redirect?.status ?? 308})${s.redirect?.keepQuery ? ' · query' : ''}`]] as [ReactNode, ReactNode][]) : []),
          [tr('한도'), s.limits ? <span key="l" className="mono small">{limitsText(s.limits)}</span> : tr('물려받음')],
          [
            tr('error 규칙'),
            s.errors?.length ? (
              <span key="e" className="col" style={{ gap: 2 }}>
                {s.errors.map((r, i) => (
                  <span key={i}>
                    {ruleText(r)}
                    {!s.auto && own && (
                      <>
                        {' '}
                        <button type="button" className="linkbtn" aria-label={tr('{n}번째 error 규칙 빼기', { n: i + 1 })} onClick={() => onDialog({ kind: 'error-remove', s, index: i })}>
                          ✕
                        </button>
                      </>
                    )}
                  </span>
                ))}
              </span>
            ) : inheritedErr ? tr('없음 · 물려받음: {at} {rule}', { at: inheritedErr.at, rule: inheritedErr.point!.errors!.map(ruleText).join(' / ') }) : tr('없음'),
          ],
          [tr('꺼졌을 때 응답'), tr('임시 정지 {hold} · 의결 정지 {voted}', { hold: dis?.hold ?? 503, voted: dis?.voted ?? 404 }) + (s.disabled ? '' : inheritedDis ? tr(' (물려받음)') : tr(' (기본)'))],
        ]}
      />
    </Card>
  );
}
const limitsText = (l: Record<string, unknown>) =>
  Object.entries(l)
    .map(([k, x]) => `${k.replace(/MS$|Bytes$/, '')} ${k.endsWith('MS') ? `${Number(x) / 1000}s` : k.endsWith('Bytes') ? `${Math.round(Number(x) / (1 << 20))}MiB` : String(x)}`)
    .join(' · ');

/** 미리 본 결과 (ingress-tree-plan) */
export function PlanView({ plan, v }: { plan?: TreePlan; v: IngressTreeView }) {
  if (!plan) return null;
  if (plan.code)
    return (
      <div className="note er small" role="alert">
        <b>{plan.code}</b> · {ingressErrText(plan.code)}
        {plan.at ? <span className="mono small"> · {plan.at}</span> : null}
        {plan.why ? <span className="small muted"> · {plan.why}</span> : null}
      </div>
    );
  const known = new Map<string, string>([...v.mappables.map((m) => [m.id, m.at] as const), ...v.slots.map((s) => [s.id, s.internal ? `${s.at} · ${s.name}` : s.at] as const)]);
  return (
    <div className="note ok small">
      <b>{tr('트리가 이렇게 바뀝니다')}</b> <span className="small muted mono">tree rev {v.root} → {plan.revision ?? '—'}</span>
      <ul className="small" style={{ margin: '6px 0 0' }}>
        {plan.changed.map((id) => (
          <li key={id} className="mono">
            {known.has(id) ? `~ ${known.get(id)}` : `+ ${tr('새 기록')} ${id}`}
          </li>
        ))}
      </ul>
      {plan.warnings.length > 0 && <span className="small">{tr('경고: {w}', { w: plan.warnings.join(' · ') })}</span>}
    </div>
  );
}
/** 미리 보고 보내는 창의 공통 바닥 */
export function usePlanned(scope: string, v: IngressTreeView, slot?: string) {
  const m = useMutation();
  const [plan, setPlan] = useState<TreePlan>();
  const [planErr, setPlanErr] = useState<unknown>();
  const [busy, setBusy] = useState(false);
  const preview = async (ops: TreeOp[]) => {
    setBusy(true);
    setPlanErr(undefined);
    try {
      setPlan(await planTree(scope, ops, slot ? { slot } : { expected: v.root }));
    } catch (e) {
      setPlan(undefined);
      setPlanErr(e);
    } finally {
      setBusy(false);
    }
  };
  const send = (ops: TreeOp[], expected: number) => sendOp(m, slot ? slotControlPath(scope, slot) : treeChangesPath(scope), { ops, expected });
  return { m, plan, setPlan, planErr, busy, preview, send };
}
export function SentFooter({ m, onClose, onDone }: { m: ReturnType<typeof useMutation>; onClose: () => void; onDone: () => void }) {
  return (
    <button type="button" className="btn primary" onClick={m.op?.state === 'applied' ? onDone : onClose}>
      {tr('닫기')}
    </button>
  );
}
export function OpResult({ m }: { m: ReturnType<typeof useMutation> }) {
  const code = errCode(m.error);
  return (
    <>
      {m.error !== undefined && (code.startsWith('INGRESS_') ? <div className="note er small" role="alert"><b>{code}</b> · {ingressErrText(code)} <span className="small muted">{m.error instanceof Error ? m.error.message : ''}</span></div> : <MutationError error={m.error} />)}
      {m.op && <OpPanel op={m.op} onChange={m.setOp} />}
    </>
  );
}

// ── 주소 추가 ──
type AddKind = 'balance' | 'static' | 'redirect';
function AddDialog({ scope, v, admin, onClose, onDone }: { scope: string; v: IngressTreeView; admin: boolean; onClose: () => void; onDone: () => void }) {
  const p = usePlanned(scope, v);
  const [addr, setAddr] = useState('');
  const [kind, setKind] = useState<AddKind>('balance');
  const [tk, setTk] = useState<TargetKind>(scope === CLUSTER_SCOPE ? 'cluster-app' : 'app');
  const [name, setName] = useState('');
  const [svc, setSvc] = useState('');
  const [port, setPort] = useState('');
  const [status, setStatus] = useState(kind === 'redirect' ? '308' : '200');
  const [ctype, setCtype] = useState('text/html');
  const [body, setBody] = useState('');
  const [to, setTo] = useState('');
  const [keepQuery, setKeepQuery] = useState(true);
  const parsed = parseAddr(addr);
  const bodyB64 = kind === 'static' ? toB64(body) : '';
  const tooBig = b64Bytes(bodyB64) > STATIC_BODY_MAX;
  const target: TTarget = { kind: tk, ...(tk !== 'cluster-app' && scope !== CLUSTER_SCOPE ? { tenant: scope } : {}), name: name.trim(), ...(tk === 'app' && svc.trim() ? { service: svc.trim() } : {}), ...(Number(port) ? { port: Number(port) } : {}) };
  const bad = !parsed.addr ? tr('주소를 host[:포트] + 경로로 적으세요.') : kind === 'balance' && (!target.name || !(Number(port) >= 1 && Number(port) <= 65535) || (tk === 'app' && !target.service)) ? tr('보낼 곳을 다 적으세요.') : kind === 'static' && tooBig ? tr('본문은 지금 46 KiB까지입니다.') : kind === 'redirect' && !to.trim() ? tr('넘길 주소를 적으세요.') : '';
  const ops: TreeOp[] = parsed.addr
    ? [
        {
          op: 'slot-add',
          address: addrText(parsed.addr) || parsed.addr.host,
          value:
            kind === 'balance'
              ? { kind, entries: [{ target }] }
              : kind === 'static'
                ? { kind, static: { status: Number(status) || 200, contentType: ctype, body: bodyB64 } }
                : { kind, redirect: { to: to.trim(), status: Number(status) || 308, keepQuery } },
        },
      ]
    : [];
  const sent = !!p.m.op;
  const edited = () => p.setPlan(undefined);
  return (
    <Dialog
      title={tr('주소 추가')}
      width={560}
      onClose={onClose}
      footer={
        sent ? (
          <SentFooter m={p.m} onClose={onClose} onDone={onDone} />
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              {tr('취소')}
            </button>
            <button type="button" className="btn" disabled={!!bad || p.busy} onClick={() => void p.preview(ops)}>
              {tr('미리 보기')}
            </button>
            <button type="button" className="btn primary" disabled={!!bad || !p.plan || !!p.plan.code || p.m.busy} onClick={() => void p.send(ops, v.root)}>
              {tr('더하기')}
            </button>
          </>
        )
      }
    >
      <span className="small muted mono">tree rev {v.root}</span>
      <Field label={tr('주소')} hint={tr('host[:포트] + 경로. 패턴은 * ? [a-z] (예: /api/v?, /img/x*)')} error={addr && !parsed.addr ? tr('주소를 읽지 못했습니다.') : undefined}>
        <input className="mono" value={addr} placeholder="shop.example.com/api/v3" onChange={(e) => (setAddr(e.target.value), edited())} autoFocus />
      </Field>
      <Field label={tr('담는 것')} group>
        <div className="row" style={{ gap: 12, flexWrap: 'wrap' }}>
          {(
            [
              ['balance', tr('로드 밸런싱'), tr('앱 서비스 · 단독 컨테이너 · 클러스터 앱(관리자)')],
              ['static', 'static', tr('고정 응답 · 본문 46 KiB까지')],
              ['redirect', 'redirect', tr('다른 주소로 · {host} {path} {rest}')],
            ] as [AddKind, string, string][]
          ).map(([k, l, sub]) => (
            <label key={k} className="check">
              <input type="radio" name="kind" aria-label={l} checked={kind === k} onChange={() => (setKind(k), setStatus(k === 'redirect' ? '308' : '200'), edited())} /> {l} <span className="small muted">{sub}</span>
            </label>
          ))}
        </div>
      </Field>
      {kind === 'balance' && (
        <div className="g2">
          <Field label={tr('대상 종류')}>
            <select value={tk} onChange={(e) => (setTk(e.target.value as TargetKind), edited())}>
              {scope !== CLUSTER_SCOPE && <option value="app">{tr('앱 서비스')}</option>}
              {scope !== CLUSTER_SCOPE && <option value="standalone">{tr('단독 컨테이너')}</option>}
              <option value="cluster-app" disabled={!admin}>
                {tr('클러스터 앱 (관리자)')}
              </option>
            </select>
          </Field>
          <Field label={tk === 'app' ? tr('앱') : tk === 'standalone' ? tr('컨테이너') : tr('클러스터 앱')}>
            <input className="mono" value={name} placeholder={tk === 'cluster-app' ? 'web' : ''} onChange={(e) => (setName(e.target.value), edited())} />
          </Field>
          {tk === 'app' && (
            <Field label={tr('서비스')}>
              <input className="mono" value={svc} onChange={(e) => (setSvc(e.target.value), edited())} />
            </Field>
          )}
          <Field label={tr('포트')}>
            <input inputMode="numeric" value={port} onChange={(e) => (setPort(e.target.value), edited())} />
          </Field>
        </div>
      )}
      {kind === 'static' && (
        <>
          <div className="g2">
            <Field label={tr('상태 코드')}>
              <input inputMode="numeric" value={status} onChange={(e) => (setStatus(e.target.value), edited())} />
            </Field>
            <Field label="Content-Type">
              <input className="mono" value={ctype} onChange={(e) => (setCtype(e.target.value), edited())} />
            </Field>
          </div>
          <Field label={tr('본문')} hint={`${kib(b64Bytes(bodyB64))} / 46 KiB`} error={tooBig ? tr('본문은 지금 46 KiB까지입니다.') : undefined}>
            <textarea className="mono" rows={5} value={body} onChange={(e) => (setBody(e.target.value), edited())} />
          </Field>
        </>
      )}
      {kind === 'redirect' && (
        <div className="g2">
          <Field label={tr('넘길 주소')} hint="{host} {path} {rest}">
            <input className="mono" value={to} placeholder="https://{host}{path}" onChange={(e) => (setTo(e.target.value), edited())} />
          </Field>
          <Field label={tr('상태 코드')}>
            <select value={status} onChange={(e) => (setStatus(e.target.value), edited())}>
              {['301', '302', '307', '308'].map((x) => (
                <option key={x}>{x}</option>
              ))}
            </select>
          </Field>
          <label className="check">
            <input type="checkbox" checked={keepQuery} onChange={(e) => (setKeepQuery(e.target.checked), edited())} /> {tr('query 그대로 붙이기')}
          </label>
        </div>
      )}
      {p.planErr !== undefined && <MutationError error={p.planErr} />}
      <PlanView plan={p.plan} v={v} />
      {!p.plan && !bad && <span className="small muted">{tr('보내기 전에 ‘미리 보기’로 바뀌는 트리(나눔 · 합침 · 충돌)를 봅니다.')}</span>}
      {kind === 'balance' && tk === 'app' && <span className="small muted">{tr('앱 서비스로 보내는 주소를 여기서 더하면 ‘손으로 만든 자리’가 됩니다. 앱과 함께 움직이게 하려면 앱 상세 › 인그레스에서 더하세요(app.yaml에 들어가 auto 자리가 됨).')}</span>}
      <OpResult m={p.m} />
    </Dialog>
  );
}

// ── 켜기·끄기 (의결) ──
function EnableDialog({ scope, v, d, onClose, onDone }: { scope: string; v: IngressTreeView; d: EnableReq; onClose: () => void; onDone: () => void }) {
  const slot = d.s?.id;
  const p = usePlanned(scope, v, d.m ? undefined : slot);
  const op: TreeOp = d.m ? { op: 'enable', address: d.m.at, value: { kind: d.m.kind, on: d.on } } : { op: 'enable', slot, ...(d.entry ? { entry: d.entry.id } : {}), value: { on: d.on } };
  const what = d.m ? d.m.at : d.entry ? `${d.s!.at} · ${targetText(d.entry.target)}` : d.s!.internal ? `${d.s!.at} · ${d.s!.name}` : d.s!.at;
  const below = d.m ? v.slots.filter((s) => s.parent && (s.parent === d.m!.id || ancestorsHas(v, s.parent, d.m!.id))).length : 0;
  const title = d.on ? tr('켜기 (의결) · {what}', { what }) : tr('끄기 (의결) · {what}', { what });
  return (
    <Dialog
      title={title}
      width={560}
      onClose={onClose}
      danger={!d.on}
      footer={
        p.m.op ? (
          <SentFooter m={p.m} onClose={onClose} onDone={onDone} />
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              {tr('취소')}
            </button>
            <button type="button" className={`btn ${d.on ? 'primary' : 'danger solid'}`} disabled={p.m.busy} onClick={() => void p.send([op], d.m ? v.root : d.s!.revision)}>
              {d.on ? tr('켜기') : tr('끄기')}
            </button>
          </>
        )
      }
    >
      {d.on ? (
        <p>{d.entry ? tr('이 항목을 다시 고르는 대상에 넣습니다.') : tr('Raft 의결로 이 자리를 켭니다. 적용되면 바로 요청을 받습니다.')}</p>
      ) : (
        <p>
          {d.entry
            ? tr('이 항목을 고르는 대상에서 뺍니다. 항목은 지워지지 않습니다.')
            : d.m
              ? tr('이 mappable을 끄면 그 아래 자리 {n}개가 모두 멈춥니다(의결 정지 응답 404). 기록은 지워지지 않고, 켜면 다시 받습니다.', { n: below })
              : tr('Raft 의결로 이 자리를 끕니다(의결 정지 응답 404). 기록은 지워지지 않고, 켜면 다시 받습니다. 급하면 자리 상세의 ‘임시 정지’로 노드에 바로 막을 수 있습니다.')}
        </p>
      )}
      <span className="small muted mono">{d.m ? `tree rev ${v.root}` : `slot rev ${d.s!.revision}`}</span>
      <OpResult m={p.m} />
    </Dialog>
  );
}

// ── 항목 바꿔 끼우기 (ingress-slot-switch) ──
function SwitchDialog({ scope, s, onClose, onDone }: { scope: string; s: TSlot; onClose: () => void; onDone: () => void }) {
  const m = useMutation();
  const [next, setNext] = useState<Record<string, boolean>>(() => Object.fromEntries(s.entries.map((e) => [e.id, !e.off])));
  const off = s.entries.filter((e) => !e.off && !next[e.id]).map((e) => e.id);
  const on = s.entries.filter((e) => e.off && next[e.id]).map((e) => e.id);
  const none = !Object.values(next).some(Boolean);
  return (
    <Dialog
      title={tr('항목 바꿔 끼우기 · {at}', { at: s.at })}
      width={560}
      onClose={onClose}
      footer={
        m.op ? (
          <SentFooter m={m} onClose={onClose} onDone={onDone} />
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              {tr('취소')}
            </button>
            <button type="button" className="btn primary" disabled={(!off.length && !on.length) || none || m.busy} onClick={() => void sendOp(m, slotControlPath(scope, s.id), { ops: [{ op: 'switch', slot: s.id, value: { off, on } }], expected: s.revision })}>
              {tr('바꿔 끼우기')}
            </button>
          </>
        )
      }
    >
      <span className="small muted mono">slot rev {s.revision}</span>
      <table className="tbl">
        <thead>
          <tr>
            <th>{tr('항목')}</th>
            <th>{tr('지금')}</th>
            <th>{tr('바꾼 뒤')}</th>
          </tr>
        </thead>
        <tbody>
          {s.entries.map((e) => (
            <tr key={e.id} className={next[e.id] !== !e.off ? 'chg' : undefined}>
              <td className="small">{targetText(e.target)}</td>
              <td>{e.off ? <Badge tone="un">{tr('꺼짐')}</Badge> : <Badge tone="ok">{tr('켜짐')}</Badge>}</td>
              <td>
                <OnSwitch on={!!next[e.id]} onClick={() => setNext((x) => ({ ...x, [e.id]: !x[e.id] }))} />
              </td>
            </tr>
          ))}
        </tbody>
      </table>
      {none && <span className="small" style={{ color: 'var(--er)' }}>{tr('하나는 켜 두어야 합니다. 모두 끄려면 자리를 끄세요.')}</span>}
      <span className="small muted">{tr('한 번의 의결로 끄고 켭니다(ingress-slot-switch). 중간에 둘 다 꺼지는 순간이 없습니다. 항목은 지워지지 않으니 되돌리려면 다시 바꿔 끼우면 됩니다.')}</span>
      <OpResult m={m} />
    </Dialog>
  );
}

// ── 자리 지우기 (손으로 만든 자리만) ──
function RemoveDialog({ scope, v, s, onClose, onDone }: { scope: string; v: IngressTreeView; s: TSlot; onClose: () => void; onDone: () => void }) {
  const p = usePlanned(scope, v);
  const ops: TreeOp[] = [{ op: 'slot-remove', slot: s.id }];
  return (
    <Dialog
      title={tr('자리 지우기 · {at}', { at: s.internal ? `${s.at} · ${s.name}` : s.at })}
      width={560}
      danger
      onClose={onClose}
      footer={
        p.m.op ? (
          <SentFooter m={p.m} onClose={onClose} onDone={onDone} />
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              {tr('취소')}
            </button>
            <button type="button" className="btn" disabled={p.busy} onClick={() => void p.preview(ops)}>
              {tr('미리 보기')}
            </button>
            <button type="button" className="btn danger solid" disabled={!p.plan || !!p.plan.code || p.m.busy} onClick={() => void p.send(ops, v.root)}>
              {tr('지우기')}
            </button>
          </>
        )
      }
    >
      <p>{tr('이 자리와 항목을 트리에서 뺍니다. 요청을 잠시 막으려면 지우지 말고 끄세요. 끈 자리는 남고 켜면 다시 받습니다.')}</p>
      <PlanView plan={p.plan} v={v} />
      <OpResult m={p.m} />
    </Dialog>
  );
}

// ── 항목 더하기 ──
function EntryDialog({ scope, v, s, admin, onClose, onDone }: { scope: string; v: IngressTreeView; s: TSlot; admin: boolean; onClose: () => void; onDone: () => void }) {
  const p = usePlanned(scope, v);
  const [tk, setTk] = useState<TargetKind>(scope === CLUSTER_SCOPE ? 'cluster-app' : 'app');
  const [name, setName] = useState('');
  const [svc, setSvc] = useState('');
  const [port, setPort] = useState('');
  const [weight, setWeight] = useState('');
  const target: TTarget = { kind: tk, ...(tk !== 'cluster-app' && scope !== CLUSTER_SCOPE ? { tenant: scope } : {}), name: name.trim(), ...(tk === 'app' && svc.trim() ? { service: svc.trim() } : {}), ...(Number(port) ? { port: Number(port) } : {}) };
  const bad = !target.name || !(Number(port) >= 1 && Number(port) <= 65535) || (tk === 'app' && !target.service) || (weight !== '' && !(Number(weight) >= 0));
  const ops: TreeOp[] = [{ op: 'entry-add', slot: s.id, value: { target, ...(Number(weight) ? { weight: Number(weight) } : {}) } }];
  return (
    <Dialog
      title={tr('항목 더하기 · {at}', { at: s.at })}
      width={560}
      onClose={onClose}
      footer={
        p.m.op ? (
          <SentFooter m={p.m} onClose={onClose} onDone={onDone} />
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              {tr('취소')}
            </button>
            <button type="button" className="btn" disabled={bad || p.busy} onClick={() => void p.preview(ops)}>
              {tr('미리 보기')}
            </button>
            <button type="button" className="btn primary" disabled={bad || !p.plan || !!p.plan.code || p.m.busy} onClick={() => void p.send(ops, v.root)}>
              {tr('더하기')}
            </button>
          </>
        )
      }
    >
      <div className="g2">
        <Field label={tr('대상 종류')}>
          <select value={tk} onChange={(e) => (setTk(e.target.value as TargetKind), p.setPlan(undefined))}>
            {scope !== CLUSTER_SCOPE && <option value="app">{tr('앱 서비스')}</option>}
            {scope !== CLUSTER_SCOPE && <option value="standalone">{tr('단독 컨테이너')}</option>}
            <option value="cluster-app" disabled={!admin}>
              {tr('클러스터 앱 (관리자)')}
            </option>
          </select>
        </Field>
        <Field label={tk === 'app' ? tr('앱') : tk === 'standalone' ? tr('컨테이너') : tr('클러스터 앱')}>
          <input className="mono" value={name} onChange={(e) => (setName(e.target.value), p.setPlan(undefined))} />
        </Field>
        {tk === 'app' && (
          <Field label={tr('서비스')}>
            <input className="mono" value={svc} onChange={(e) => (setSvc(e.target.value), p.setPlan(undefined))} />
          </Field>
        )}
        <Field label={tr('포트')}>
          <input inputMode="numeric" value={port} onChange={(e) => (setPort(e.target.value), p.setPlan(undefined))} />
        </Field>
        <Field label="weight" hint={tr('비우면 기본')}>
          <input inputMode="numeric" value={weight} onChange={(e) => (setWeight(e.target.value), p.setPlan(undefined))} />
        </Field>
      </div>
      <PlanView plan={p.plan} v={v} />
      <OpResult m={p.m} />
    </Dialog>
  );
}

// ── 저장소 자리 (registry/forward:v1, #1178) ──
/** 저장소 authority를 자리 주소로: 443(또는 포트 없음)이면 host 자리, 다른 포트면 그 포트 자리 */
export function registryPlace(authority: string): { address: string; kind: 'host' | 'port' } | undefined {
  const [host, port] = authority.trim().toLowerCase().split(':');
  if (!host) return undefined;
  if (!port || port === '443') return { address: host, kind: 'host' };
  return { address: `${host}:${port}`, kind: 'port' };
}
export function registryPlaceOp(tenant: string, r: Pick<RegistryView, 'id' | 'endpoint' | 'ingressDefaults'>): TreeOp | undefined {
  const at = registryPlace(r.endpoint);
  if (!at) return undefined;
  return { op: 'routable-set', address: at.address, value: { kind: at.kind, routable: { kind: 'registry/forward', config: { tenant, registry: r.id, ...(r.ingressDefaults ? { limits: r.ingressDefaults.limits, blobLimits: r.ingressDefaults.blobLimits } : {}) } } } };
}
function RegistryPlaceDialog({ tenant, v, onClose, onDone }: { tenant: string; v: IngressTreeView; onClose: () => void; onDone: () => void }) {
  const rq = usePoll((s) => registries(tenant, s), [tenant], 0, registriesLive(tenant));
  const p = usePlanned(tenant, v);
  const [id, setId] = useState('');
  const list = (rq.data?.items ?? []).filter((r) => !r.deleted);
  const r = list.find((x) => x.id === id);
  const op = r ? registryPlaceOp(tenant, r) : undefined;
  const placed = (rid: string) => v.mappables.find((m) => m.point?.routable?.kind.startsWith('registry/') && (m.point.routable.config as { registry?: string } | undefined)?.registry === rid);
  const lim = r?.ingressDefaults;
  return (
    <Dialog
      title={tr('저장소 자리 만들기')}
      width={560}
      onClose={onClose}
      footer={
        p.m.op ? (
          <SentFooter m={p.m} onClose={onClose} onDone={onDone} />
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              {tr('취소')}
            </button>
            <button type="button" className="btn" disabled={!op || p.busy} onClick={() => op && void p.preview([op])}>
              {tr('미리 보기')}
            </button>
            <button type="button" className="btn primary" disabled={!op || !p.plan || !!p.plan.code || p.m.busy} onClick={() => op && void p.send([op], v.root)}>
              {tr('만들기')}
            </button>
          </>
        )
      }
    >
      <span className="small muted">{tr('클러스터 밖의 docker login · push · pull이 들어오는 자리입니다(registry/forward:v1). 저장소 주소(authority)의 host, 경로 / 전체, secured 포트에만 둘 수 있습니다.')}</span>
      <Field label={tr('저장소')}>
        <select value={id} onChange={(e) => (setId(e.target.value), p.setPlan(undefined))}>
          <option value="">{rq.loading ? tr('불러오는 중…') : tr('고르기')}</option>
          {list.map((x) => (
            <option key={x.id} value={x.id} disabled={!!placed(x.id)}>
              {x.name} · {x.endpoint}
              {placed(x.id) ? ` (${tr('자리 있음')})` : ''}
            </option>
          ))}
        </select>
      </Field>
      {r && op && (
        <KV
          items={[
            [tr('자리'), <span key="a" className="mono">{op.address} /</span>],
            [tr('한도 (토큰 · manifest · 목록)'), lim ? <span key="l" className="mono small">{limitsText(lim.limits as unknown as Record<string, unknown>)}</span> : tr('기본')],
            [tr('한도 (blob)'), lim ? <span key="b" className="mono small">{limitsText(lim.blobLimits as unknown as Record<string, unknown>)}</span> : tr('기본')],
          ]}
        />
      )}
      {r && registryPlace(r.endpoint)?.kind === 'port' && <span className="small muted">{tr('443이 아닌 포트는 그 포트 자리에 secured 포트가 있어야 합니다. 없으면 INGRESS_REGISTRY_PLACE로 거절됩니다.')}</span>}
      <PlanView plan={p.plan} v={v} />
      <OpResult m={p.m} />
    </Dialog>
  );
}

// ── 도메인 등록(클러스터) · 이름 요청(테넌트) ──
export function DomainDialog({ scope, v, onClose, onDone }: { scope: string; v: IngressTreeView; onClose: () => void; onDone: () => void }) {
  const cluster = scope === CLUSTER_SCOPE;
  const p = usePlanned(scope, v);
  const [host, setHost] = useState('');
  const [owner, setOwner] = useState('');
  const parsed = parseAddr(host);
  const ok = !!parsed.addr && parsed.addr.path === '/' && !parsed.addr.ports && !/[*?[]/.test(parsed.addr.host);
  const ops: TreeOp[] = ok ? [cluster ? { op: 'domain-add', address: parsed.addr!.host, value: owner ? { owner: { kind: 'tenant', tenant: owner } } : {} } : { op: 'domain-request', address: parsed.addr!.host }] : [];
  return (
    <Dialog
      title={cluster ? tr('도메인 등록') : tr('host 요청 · 테넌트 {t}', { t: scope })}
      width={560}
      onClose={onClose}
      footer={
        p.m.op ? (
          <SentFooter m={p.m} onClose={onClose} onDone={onDone} />
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              {tr('취소')}
            </button>
            <button type="button" className="btn" disabled={!ok || p.busy} onClick={() => void p.preview(ops)}>
              {tr('미리 보기')}
            </button>
            <button type="button" className="btn primary" disabled={!ok || !p.plan || !!p.plan.code || p.m.busy} onClick={() => void p.send(ops, v.root)}>
              {cluster ? tr('등록') : tr('요청 보내기')}
            </button>
          </>
        )
      }
    >
      <Field label="host" error={host && !ok ? tr('포트 · 경로 · 패턴 없이 host만 적습니다.') : undefined}>
        <input className="mono" value={host} placeholder={cluster ? 'shop.example.com' : 'api.shop.example'} onChange={(e) => (setHost(e.target.value), p.setPlan(undefined))} autoFocus />
      </Field>
      {cluster ? (
        <Field label={tr('주인')} hint={tr('비우면 클러스터. 테넌트를 적으면 그 테넌트가 이 도메인 아래를 바꿉니다.')}>
          <input className="mono" value={owner} placeholder={tr('클러스터')} onChange={(e) => (setOwner(e.target.value.trim()), p.setPlan(undefined))} />
        </Field>
      ) : (
        <span className="small muted">{tr('클러스터 도메인 아래 이름을 경로와 포트 없이 적습니다. 시스템 관리자가 승인하면 이 테넌트의 자리가 되고, 승인 전까지 이 host 아래는 서비스되지 않습니다.')}</span>
      )}
      <PlanView plan={p.plan} v={v} />
      <OpResult m={p.m} />
    </Dialog>
  );
}
// ── 고르는 방식 바꾸기 (web-api 61: slot-update의 rotation) ──
export const ROTATIONS: [string, string][] = [
  ['round-robin', tr('돌아가며 (round-robin, 기본)')],
  ['weighted', tr('weight 비율 (weighted)')],
  ['least-request', tr('요청이 적은 쪽 (least-request)')],
  ['hash', tr('같은 키는 같은 항목 (hash)')],
  ['random', tr('무작위 (random)')],
  ['failover', tr('앞 항목이 죽으면 다음 (failover)')],
];
/** slot-update는 이 칸들을 통째로 바꾼다(항목·error 규칙·의결 꺼짐은 남는다). 그래서 지금 값을 그대로 싣고 rotation만 바꾼다 */
/** 재검사 시간 (#1510): 비우면(0) 기본 3분, 10~300초. balance만 */
export const RECHECK_DEFAULT = 180;
export const recheckText = (n?: number) => (n ? tr('{n}초', { n }) : tr('기본 (3분)'));
/** 칸 글 → 초. 빈 칸은 0(기본), 틀리면 undefined */
export function parseRecheck(t: string): number | undefined {
  const v = t.trim();
  if (!v) return 0;
  if (!/^\d+$/.test(v)) return undefined;
  const n = Number(v);
  return n >= 10 && n <= 300 ? n : undefined;
}
export function rotationOp(s: TSlot, method: string, key: string, recheck = s.recheck ?? 0): TreeOp {
  return {
    op: 'slot-update',
    slot: s.id,
    value: {
      kind: s.kind,
      ...(s.internal ? { internal: true, name: s.name } : {}),
      ...(s.order ? { order: s.order } : {}),
      rotation: method === 'hash' ? { method, key } : { method },
      // slot-update는 값 전체를 바꾸므로 지금 재검사 시간을 그대로 싣는다(빠뜨리면 3분으로 돌아감)
      ...(recheck ? { recheck } : {}),
      ...(s.limits ? { limits: s.limits } : {}),
      ...(s.disabled ? { disabled: s.disabled } : {}),
    },
  };
}
function RotationDialog({ scope, v, s, onClose, onDone }: { scope: string; v: IngressTreeView; s: TSlot; onClose: () => void; onDone: () => void }) {
  const p = usePlanned(scope, v);
  const [method, setMethod] = useState(s.rotation?.method ?? 'round-robin');
  const [key, setKey] = useState(s.rotation?.key ?? '');
  const [recheckT, setRecheckT] = useState(s.recheck ? String(s.recheck) : '');
  const recheck = parseRecheck(recheckT);
  const same = method === (s.rotation?.method ?? 'round-robin') && (method !== 'hash' || key.trim() === (s.rotation?.key ?? '')) && recheck === (s.recheck ?? 0);
  const ok = !same && (method !== 'hash' || !!key.trim()) && recheck !== undefined;
  const ops: TreeOp[] = ok ? [rotationOp(s, method, key.trim(), recheck)] : [];
  return (
    <Dialog
      title={tr('고르는 방식·재검사 바꾸기 · {at}', { at: s.internal ? `${s.at} · ${s.name}` : s.at })}
      width={560}
      onClose={onClose}
      footer={
        p.m.op ? (
          <SentFooter m={p.m} onClose={onClose} onDone={onDone} />
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              {tr('취소')}
            </button>
            <button type="button" className="btn" disabled={!ok || p.busy} onClick={() => void p.preview(ops)}>
              {tr('미리 보기')}
            </button>
            <button type="button" className="btn primary" disabled={!ok || !p.plan || !!p.plan.code || p.m.busy} onClick={() => void p.send(ops, v.root)}>
              {tr('바꾸기')}
            </button>
          </>
        )
      }
    >
      <Field label={tr('고르는 방식')}>
        <select value={method} onChange={(e) => (setMethod(e.target.value), p.setPlan(undefined))} style={{ width: 320 }}>
          {ROTATIONS.map(([k, l]) => (
            <option key={k} value={k}>
              {l}
            </option>
          ))}
        </select>
      </Field>
      {method === 'hash' && (
        <Field label={tr('키')} hint={tr('예: cookie:sid, header:X-User. 같은 값이면 같은 항목으로 보냅니다.')} error={!key.trim() ? tr('키를 적어 주세요') : undefined}>
          <input className="mono" value={key} placeholder="cookie:sid" onChange={(e) => (setKey(e.target.value), p.setPlan(undefined))} />
        </Field>
      )}
      {method === 'weighted' && s.entries.every((e) => e.weight === undefined) && <span className="small muted">{tr('항목에 weight가 없으면 모두 같은 비율로 보냅니다.')}</span>}
      <Field
        label={tr('재검사 시간 (초)')}
        hint={tr('응답하지 않는 backend는 이 시간 동안 503으로 답한 뒤 한 번 다시 검사합니다. 비우면 기본 3분, 10~300초.')}
        error={recheck === undefined ? tr('10~300 사이 정수로 적거나 비우세요') : undefined}
      >
        <input inputMode="numeric" value={recheckT} placeholder={String(RECHECK_DEFAULT)} onChange={(e) => (setRecheckT(e.target.value), p.setPlan(undefined))} style={{ width: 120 }} />
      </Field>
      <span className="small muted">{tr('항목, error 규칙, 켜짐 · 꺼짐은 그대로 두고 고르는 방식과 재검사 시간만 바꿉니다.')}</span>
      <PlanView plan={p.plan} v={v} />
      <OpResult m={p.m} />
    </Dialog>
  );
}

// ── 주소 맡기기 (web-api 61: delegate) ──
export function delegateOp(host: string, owner: TOwner): TreeOp {
  return { op: 'delegate', address: host, value: { kind: 'host', owner } };
}
function DelegateDialog({ scope, v, admin, onClose, onDone }: { scope: string; v: IngressTreeView; admin: boolean; onClose: () => void; onDone: () => void }) {
  const cluster = scope === CLUSTER_SCOPE;
  const p = usePlanned(scope, v);
  const [host, setHost] = useState('');
  const [kind, setKind] = useState<'app' | 'tenant' | 'cluster'>(cluster ? 'tenant' : 'app');
  const [tenant, setTenant] = useState(cluster ? '' : scope);
  const [app, setApp] = useState('');
  const parsed = parseAddr(host);
  const hostOk = !!parsed.addr && parsed.addr.path === '/' && !parsed.addr.ports && !/[*?[]/.test(parsed.addr.host);
  const owner: TOwner = kind === 'cluster' ? { kind } : kind === 'tenant' ? { kind, tenant: tenant.trim() } : { kind, tenant: tenant.trim(), app: app.trim() };
  const ok = hostOk && (kind === 'cluster' || (!!tenant.trim() && (kind === 'tenant' || !!app.trim())));
  const ops: TreeOp[] = ok ? [delegateOp(parsed.addr!.host, owner)] : [];
  const kinds: [typeof kind, string][] = [
    ['app', tr('앱')],
    ['tenant', tr('테넌트')],
    ...(admin ? ([['cluster', tr('클러스터')]] as [typeof kind, string][]) : []),
  ];
  return (
    <Dialog
      title={tr('주소 맡기기')}
      width={560}
      onClose={onClose}
      footer={
        p.m.op ? (
          <SentFooter m={p.m} onClose={onClose} onDone={onDone} />
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              {tr('취소')}
            </button>
            <button type="button" className="btn" disabled={!ok || p.busy} onClick={() => void p.preview(ops)}>
              {tr('미리 보기')}
            </button>
            <button type="button" className="btn primary" disabled={!ok || !p.plan || !!p.plan.code || p.m.busy} onClick={() => void p.send(ops, v.root)}>
              {tr('맡기기')}
            </button>
          </>
        )
      }
    >
      <Field label="host" error={host && !hostOk ? tr('포트 · 경로 · 패턴 없이 host만 적습니다.') : undefined}>
        <input className="mono" value={host} placeholder="api.shop.example.com" onChange={(e) => (setHost(e.target.value), p.setPlan(undefined))} autoFocus />
      </Field>
      <Field label={tr('맡을 주인')}>
        <span className="row">
          <Segmented<typeof kind> label={tr('맡을 주인')} value={kind} options={kinds} onChange={(k) => (setKind(k), p.setPlan(undefined))} />
        </span>
      </Field>
      {kind !== 'cluster' && (
        <Field label={tr('테넌트')}>
          <input className="mono" value={tenant} disabled={!cluster && kind === 'app'} onChange={(e) => (setTenant(e.target.value), p.setPlan(undefined))} />
        </Field>
      )}
      {kind === 'app' && (
        <Field label={tr('앱')}>
          <input className="mono" value={app} placeholder="php-shop" onChange={(e) => (setApp(e.target.value), p.setPlan(undefined))} />
        </Field>
      )}
      <span className="small muted">{tr('그 host 아래는 맡은 주인이 바꿉니다. 맡긴 쪽은 그 자리를 켜고 끌 수 있고, 끄면 그 아래가 모두 멈춥니다. 되돌리려면 주인을 다시 이쪽으로 맡깁니다.')}</span>
      <PlanView plan={p.plan} v={v} />
      <OpResult m={p.m} />
    </Dialog>
  );
}

// ── 오류 정보 노출 최소화 (minimal-errors-set, port mappable) ──
export const minimalOp = (at: string, on: boolean): TreeOp => ({ op: 'minimal-errors-set', address: at, value: { on } });
function MinimalDialog({ scope, v, m, on, onClose, onDone }: { scope: string; v: IngressTreeView; m: TMappable; on: boolean; onClose: () => void; onDone: () => void }) {
  const p = usePlanned(scope, v);
  const ops = [minimalOp(m.at, on)];
  return (
    <Dialog
      title={on ? tr('오류 정보 노출 최소화 켜기 · {at}', { at: m.at }) : tr('오류 정보 노출 최소화 끄기 · {at}', { at: m.at })}
      width={560}
      onClose={onClose}
      footer={
        p.m.op ? (
          <SentFooter m={p.m} onClose={onClose} onDone={onDone} />
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              {tr('취소')}
            </button>
            <button type="button" className="btn" disabled={p.busy} onClick={() => void p.preview(ops)}>
              {tr('미리 보기')}
            </button>
            <button type="button" className="btn primary" disabled={!p.plan || !!p.plan.code || p.m.busy} onClick={() => void p.send(ops, v.root)}>
              {on ? tr('켜기') : tr('끄기')}
            </button>
          </>
        )
      }
    >
      <ul className="small" style={{ margin: 0, paddingLeft: 18 }}>
        <li>{tr('켜면 이 domain:port로 나가는 앱의 4xx · 5xx 본문을 같은 코드의 Seafield 오류 페이지로 바꿉니다. 상태 코드는 그대로입니다.')}</li>
        <li>{tr('1xx · 2xx · 3xx와 101 Upgrade는 그대로 보냅니다.')}</li>
        <li>{tr('그 경로에 다른 대상을 고른 error 규칙이 있으면 규칙이 이깁니다.')}</li>
      </ul>
      <PlanView plan={p.plan} v={v} />
      <OpResult m={p.m} />
    </Dialog>
  );
}

// ── error 규칙 더하기 · 빼기 (error-add / error-remove) ──
export const SEAFIELD_TARGET = '@seafield';
const MATCH_RE = /^(\d{3}|\dxx|\d{3}-\d{3}|upstream-dial|timeout|no-target|disabled|limit)$/;
/** '502, 503 5xx' → ['502','503','5xx']. 틀린 것이 있으면 bad에 */
export function parseMatch(text: string): { match: string[]; bad: string[] } {
  const xs = text.split(/[\s,]+/).map((x) => x.trim().toLowerCase()).filter(Boolean);
  return { match: xs.filter((x) => MATCH_RE.test(x)), bad: xs.filter((x) => !MATCH_RE.test(x)) };
}
export const errorAddOp = (slot: string, match: string[], to: string): TreeOp => ({ op: 'error-add', slot, value: { rule: { match, to } } });
function ErrorRuleDialog({ scope, v, s, onClose, onDone }: { scope: string; v: IngressTreeView; s: TSlot; onClose: () => void; onDone: () => void }) {
  const p = usePlanned(scope, v);
  const v2 = useContext(TreeV2Ctx);
  const [text, setText] = useState('502, 503, 504');
  const [to, setTo] = useState(v2 === false ? '' : SEAFIELD_TARGET);
  const { match, bad } = parseMatch(text);
  const others = v.slots.filter((x) => x.id !== s.id && (x.kind === 'static' || x.internal || x.kind === 'redirect'));
  const ok = match.length > 0 && !bad.length && !!to;
  const ops = ok ? [errorAddOp(s.id, match, to)] : [];
  return (
    <Dialog
      title={tr('error 규칙 더하기 · {at}', { at: s.internal ? `${s.at} · ${s.name}` : s.at })}
      width={560}
      onClose={onClose}
      footer={
        p.m.op ? (
          <SentFooter m={p.m} onClose={onClose} onDone={onDone} />
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              {tr('취소')}
            </button>
            <button type="button" className="btn" disabled={!ok || p.busy} onClick={() => void p.preview(ops)}>
              {tr('미리 보기')}
            </button>
            <button type="button" className="btn primary" disabled={!ok || !p.plan || !!p.plan.code || p.m.busy} onClick={() => void p.send(ops, v.root)}>
              {tr('더하기')}
            </button>
          </>
        )
      }
    >
      <Field label={tr('코드')} hint={tr('예: 502, 503, 5xx, 500-504. 인그레스 실패는 upstream-dial · timeout · no-target · disabled · limit')} error={bad.length ? tr('알 수 없는 값: {v}', { v: bad.join(', ') }) : !match.length ? tr('하나 이상 적어 주세요') : undefined}>
        <input className="mono" value={text} onChange={(e) => (setText(e.target.value), p.setPlan(undefined))} />
      </Field>
      <Field label={tr('보낼 곳')}>
        <select value={to} onChange={(e) => (setTo(e.target.value), p.setPlan(undefined))} style={{ width: '100%' }}>
          <option value="" disabled>
            {tr('고르세요')}
          </option>
          <option value={SEAFIELD_TARGET} disabled={v2 === false} title={v2 === false ? V2_OFF : undefined}>
            {tr('Seafield 오류 페이지 (@seafield · 그 코드의 페이지)')}
            {v2 === false ? ` · ${tr('사용 불가')}` : ''}
          </option>
          {others.map((x) => (
            <option key={x.id} value={x.id}>
              {x.internal ? `${x.at} · ${x.name}` : x.at} · {sendsText(x)}
            </option>
          ))}
        </select>
      </Field>
      <span className="small muted">{tr('인그레스가 스스로 만드는 오류(경로 없음 · 백엔드 없음 · 시간 초과 · 차단)는 원래 Seafield 페이지입니다. 규칙은 자식에서 부모 순으로 찾습니다.')}</span>
      <PlanView plan={p.plan} v={v} />
      <OpResult m={p.m} />
    </Dialog>
  );
}
function ErrorRemoveDialog({ scope, v, s, index, onClose, onDone }: { scope: string; v: IngressTreeView; s: TSlot; index: number; onClose: () => void; onDone: () => void }) {
  const p = usePlanned(scope, v);
  const ops: TreeOp[] = [{ op: 'error-remove', slot: s.id, value: { index } }];
  const r = s.errors?.[index];
  return (
    <Dialog
      title={tr('error 규칙 빼기 · {at}', { at: s.internal ? `${s.at} · ${s.name}` : s.at })}
      width={420}
      onClose={onClose}
      footer={
        p.m.op ? (
          <SentFooter m={p.m} onClose={onClose} onDone={onDone} />
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              {tr('취소')}
            </button>
            <button type="button" className="btn" disabled={p.busy} onClick={() => void p.preview(ops)}>
              {tr('미리 보기')}
            </button>
            <button type="button" className="btn primary" disabled={!p.plan || !!p.plan.code || p.m.busy} onClick={() => void p.send(ops, v.root)}>
              {tr('빼기')}
            </button>
          </>
        )
      }
    >
      <span className="mono small">{r ? `${r.match.join(', ')} → ${r.to === SEAFIELD_TARGET ? tr('Seafield 오류 페이지') : (r.to ?? '…')}` : '—'}</span>
      <PlanView plan={p.plan} v={v} />
      <OpResult m={p.m} />
    </Dialog>
  );
}

function DecideDialog({ m: pm, approve, v, onClose, onDone }: { m: TMappable; approve: boolean; v: IngressTreeView; onClose: () => void; onDone: () => void }) {
  const p = usePlanned(CLUSTER_SCOPE, v);
  const ops: TreeOp[] = [{ op: approve ? 'domain-approve' : 'domain-reject', address: pm.at }];
  return (
    <Dialog
      title={approve ? tr('요청 승인 · {at}', { at: pm.at }) : tr('요청 거절 · {at}', { at: pm.at })}
      width={420}
      danger={!approve}
      onClose={onClose}
      footer={
        p.m.op ? (
          <SentFooter m={p.m} onClose={onClose} onDone={onDone} />
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              {tr('취소')}
            </button>
            <button type="button" className={`btn ${approve ? 'primary' : 'danger solid'}`} disabled={p.m.busy} onClick={() => void p.send(ops, v.root)}>
              {approve ? tr('승인') : tr('거절')}
            </button>
          </>
        )
      }
    >
      <p>{approve ? tr('테넌트 {t}가 {at} 아래 자리를 만들고 바꿀 수 있게 됩니다.', { t: pm.point?.owner.tenant ?? '', at: pm.at }) : tr('요청한 자리를 지웁니다. 테넌트는 다시 요청할 수 있습니다.')}</p>
      <OpResult m={p.m} />
    </Dialog>
  );
}

// ── 앱 상세 › 인그레스 · 컨테이너: 그 대상의 자리 ──
/** 그 앱(또는 단독 컨테이너)으로 보내는 자리. 켜기·끄기와 바꿔 끼우기만 하고, 더하기·고치기는 주인 정의에서 */
export function TargetSlotsCard({ tenant, kind, name, editTo }: { tenant: string; kind: 'app' | 'standalone'; name: string; editTo?: string }) {
  const session = useSession();
  const admin = !!session.user.systemAdmin;
  const canWrite = admin || session.tenants.some((x) => x.id === tenant && x.role === 'manager');
  const q = usePoll((s) => ingressTree(tenant, s), [tenant], 0, ingressTreeLive);
  const [dlg, setDlg] = useState<Dlg>();
  return (
    <Load q={q} what={tr('인그레스 자리를 읽지 못했습니다')}>
      {(v) => {
        const mine = v.slots.filter((s) => slotTargets(s, kind, name, tenant)).sort((a, b) => a.at.localeCompare(b.at));
        return (
          <Card
            title={tr('이 {what}의 인그레스 자리 ({n})', { what: kind === 'app' ? tr('앱') : tr('컨테이너'), n: mine.length })}
            actions={
              editTo ? (
                <Link className="btn sm" to={editTo}>
                  {tr('정의에서 더하기 · 고치기 →')}
                </Link>
              ) : undefined
            }
            flush
          >
            {mine.length === 0 ? (
              <div className="small muted" style={{ padding: 12 }}>
                {tr('이 대상으로 보내는 자리가 없습니다.')}
              </div>
            ) : (
              <table className="tbl">
                <thead>
                  <tr>
                    <th>{tr('주소')}</th>
                    <th>{tr('보내는 곳')}</th>
                    <th>{tr('지금 상태')}</th>
                    <th style={{ width: 56 }}>{tr('켬')}</th>
                    <th style={{ width: 48 }} />
                  </tr>
                </thead>
                <tbody>
                  {mine.map((s) => {
                    const own = canWrite && canOwn(admin, tenant, s.owner);
                    return (
                      <tr key={s.id}>
                        <td>
                          <span className="mono">{s.at}</span> <Tags s={s} />
                        </td>
                        <td className="small">{sendsText(s)}</td>
                        <td>
                          <StateBadge v={v} s={s} />
                        </td>
                        <td>
                          <OnSwitch on={!s.off} disabled={!own || slotState(v, s).state === 'pending'} onClick={() => setDlg({ kind: 'enable', on: !!s.off, s })} />
                        </td>
                        <td>
                          <Menu
                            label={tr('자리 메뉴')}
                            items={[
                              { label: tr('항목 바꿔 끼우기…'), onSelect: () => setDlg({ kind: 'switch', s }), disabledReason: s.kind !== 'balance' || s.entries.length < 2 ? tr('항목이 둘 이상인 로드 밸런싱 자리만') : own ? undefined : tr('주인만 바꿉니다') },
                              { label: tr('트리에서 보기'), onSelect: () => window.location.assign(`/t/${enc(tenant)}/ingress?find=${enc(s.at)}`) },
                            ]}
                          />
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            )}
            <div className="small muted" style={{ padding: '8px 12px' }}>
              {tr('auto 자리는 주인 정의(app.yaml · 단독 컨테이너 정의)가 만들고 바꿉니다. 여기서는 켜기 · 끄기와 바꿔 끼우기만 합니다. 노드 관측 상태는 준비 중이라 상태는 기록만으로 냅니다.')}
            </div>
            {dlg?.kind === 'enable' && <EnableDialog scope={tenant} v={v} d={dlg} onClose={() => setDlg(undefined)} onDone={() => (setDlg(undefined), q.refresh())} />}
            {dlg?.kind === 'switch' && <SwitchDialog scope={tenant} s={dlg.s} onClose={() => setDlg(undefined)} onDone={() => (setDlg(undefined), q.refresh())} />}
          </Card>
        );
      }}
    </Load>
  );
}

/** 예전 저장소 인그레스 카드 · 클러스터 앱 경로 자리에 두는 한 줄: 이제 트리에서 바꾼다 */
export function ChangeWhereBox({ to, text }: { to: string; text: string }) {
  return (
    <div className="else">
      <span>{text}</span>
      <Link to={to}>{tr('바꾸는 곳: 인그레스 › 경로 →')}</Link>
    </div>
  );
}

// ── 노드별 임시 정지 (ingress-slot-hold, #1235) ──
const NODE_STATE: Record<string, [Tone, () => string]> = {
  held: ['wa', () => tr('임시 정지')],
  off: ['un', () => tr('꺼짐')],
  'no-target': ['er', () => tr('대상 없음')],
};
const entryText = (s: TSlot | undefined, id: string) => {
  const e = s?.entries.find((x) => x.id === id);
  return e ? targetText(e.target) : id;
};
const holdWhat = (s: TSlot | undefined, x: THold) => (x.entry ? tr('항목 {e}', { e: entryText(s, x.entry) }) : tr('자리 전체'));
const holdWho = (x: THold) => `${x.by}${x.reason ? ` · ${x.reason}` : ''}`;

/** 자리 상세: 노드마다 지금 받는지와 걸린 임시 정지 */
function SlotNodes({ s, own, onRelease }: { s: TSlot; own: boolean; onRelease: (h: THold) => void }) {
  const { h, now } = useContext(HoldsCtx);
  if (!h) return <span className="small muted">{tr('노드별 상태를 읽지 못했습니다. 위 상태는 기록만으로 낸 것입니다.')}</span>;
  if (!h.nodes.length) return <span className="small muted">{tr('인그레스를 받는 노드가 없습니다.')}</span>;
  const live = liveHolds(h, now, s.id);
  return (
    <div className="table-wrap">
      <table className="tbl">
        <thead>
          <tr>
            <th>{tr('노드')}</th>
            <th>{tr('이 노드에서')}</th>
            <th>{tr('임시 정지')}</th>
          </tr>
        </thead>
        <tbody>
          {h.nodes.map((n) => {
            const st = h.states.find((x) => x.node === n.node && x.slot === s.id);
            const ns = st ? NODE_STATE[st.state] : undefined;
            const hs = live.filter((x) => x.node === n.node);
            return (
              <tr key={n.node}>
                <td><NodeName id={n.node} /></td>
                <td>
                  {n.error ? (
                    <Badge tone="un" title={n.error}>
                      {tr('확인 불가')}
                    </Badge>
                  ) : st ? (
                    <Badge tone={ns?.[0] ?? 'un'} title={st.reason ?? st.cause}>
                      {ns ? ns[1]() : st.state}
                    </Badge>
                  ) : (
                    <Badge tone="ok">{tr('받음')}</Badge>
                  )}
                </td>
                <td className="small">
                  {hs.length === 0
                    ? '—'
                    : hs.map((x) => (
                        <div key={`${x.entry ?? ''}-${x.at}`} className="row" style={{ gap: 6, flexWrap: 'wrap' }}>
                          <span>
                            {holdWhat(s, x)} · {holdWho(x)} · {tr('{t} 남음', { t: leftText(x.until, now) })}
                          </span>
                          <button type="button" className="btn sm" disabled={!own} onClick={() => onRelease(x)}>
                            {tr('풀기…')}
                          </button>
                        </div>
                      ))}
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}

/** 걸려 있는 임시 정지 모두 (세션이 다룰 수 있는 자리만 온다) */
function HoldsCard({ v, scope, admin, canWrite, onSel, onRelease }: { v: IngressTreeView; scope: string; admin: boolean; canWrite: boolean; onSel: (id: string) => void; onRelease: (h: THold) => void }) {
  const { h, now, error, retry } = useContext(HoldsCtx);
  const live = liveHolds(h, now);
  const down = (h?.nodes ?? []).filter((n) => n.error).map((n) => n.node);
  if (!live.length && !down.length) return error && retry ? <FailedCard title={tr('걸려 있는 임시 정지')} error={error} onRetry={retry} /> : null;
  return (
    <Card title={tr('걸려 있는 임시 정지 ({n})', { n: live.length })}>
      {down.length > 0 && <div className="note wa small">{tr('읽지 못한 노드: {n}. 그 노드에 걸린 임시 정지는 보이지 않습니다.', { n: down.join(', ') })}</div>}
      {live.length > 0 && (
        <div className="table-wrap">
          <table className="tbl">
            <thead>
              <tr>
                <th>{tr('자리')}</th>
                {scope === CLUSTER_SCOPE && <th>{tr('테넌트')}</th>}
                <th>{tr('노드')}</th>
                <th>{tr('누가 · 왜')}</th>
                <th>{tr('남은 시간')}</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {live.map((x) => {
                const s = v.slots.find((y) => y.id === x.slot);
                const own = !!s && canWrite && canOwn(admin, scope, s.owner);
                return (
                  <tr key={`${x.node}-${x.slot}-${x.entry ?? ''}`}>
                    <td>
                      {s ? (
                        <button type="button" className="linkbtn mono" onClick={() => onSel(s.id)}>
                          {s.at}
                        </button>
                      ) : (
                        <span className="mono">{x.slot}</span>
                      )}
                      {x.entry && <span className="small muted"> · {holdWhat(s, x)}</span>}
                    </td>
                    {scope === CLUSTER_SCOPE && <td>{s?.owner.tenant ?? '—'}</td>}
                    <td><NodeName id={x.node} /></td>
                    <td className="small">{holdWho(x)}</td>
                    <td>{leftText(x.until, now)}</td>
                    <td>
                      <button type="button" className="btn sm" disabled={!own && !(scope === CLUSTER_SCOPE && admin)} onClick={() => onRelease(x)}>
                        {tr('풀기…')}
                      </button>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
    </Card>
  );
}

const HOLD_FOR: [number, () => string][] = [
  [15 * 60, () => tr('15분')],
  [60 * 60, () => tr('1시간')],
  [4 * 3600, () => tr('4시간')],
  [12 * 3600, () => tr('12시간')],
  // 하루 안이어야 하므로 보내는 데 걸리는 시간만큼 줄인다
  [24 * 3600 - 120, () => tr('하루')],
];
type NodeResult = { node: string; error?: string };

/** 노드에 바로 거는 임시 정지. 의결 상태는 바꾸지 않는다 */
function HoldDialog({ s, onClose, onDone }: { s: TSlot; onClose: () => void; onDone: () => void }) {
  const { h } = useContext(HoldsCtx);
  const reachable = (h?.nodes ?? []).filter((n) => !n.error).map((n) => n.node);
  const down = (h?.nodes ?? []).filter((n) => n.error).map((n) => n.node);
  const [picked, setPicked] = useState<string[]>(reachable);
  const [secs, setSecs] = useState(HOLD_FOR[1][0]);
  const [entry, setEntry] = useState('');
  const [reason, setReason] = useState('');
  const [busy, setBusy] = useState(false);
  const [results, setResults] = useState<NodeResult[]>();
  const send = async () => {
    setBusy(true);
    const until = nowSec() + secs;
    const out: NodeResult[] = [];
    for (const node of picked) {
      try {
        await setIngressHold(node, { slot: s.id, ...(entry ? { entry } : {}), hold: true, until, ...(reason.trim() ? { reason: reason.trim() } : {}) });
        out.push({ node });
      } catch (e) {
        out.push({ node, error: holdErrText(e) });
      }
    }
    setResults(out);
    setBusy(false);
  };
  const ok = results?.filter((r) => !r.error) ?? [];
  const failed = results?.filter((r) => r.error) ?? [];
  return (
    <Dialog
      title={tr('임시 정지 · {at}', { at: s.at })}
      onClose={results ? onDone : onClose}
      footer={
        results ? (
          <>
            {failed.length > 0 && (
              <button type="button" className="btn" onClick={() => (setPicked(failed.map((r) => r.node)), setResults(undefined))}>
                {tr('못 건 노드 다시 고르기')}
              </button>
            )}
            <button type="button" className="btn primary" onClick={onDone}>
              {tr('닫기')}
            </button>
          </>
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              {tr('취소')}
            </button>
            <button type="button" className="btn primary" disabled={busy || !picked.length} onClick={() => void send()}>
              {busy ? tr('거는 중…') : tr('임시 정지')}
            </button>
          </>
        )
      }
    >
      {results ? (
        <>
          {ok.length > 0 && <div className="note ok small">{tr('걸림: {n}', { n: ok.map((r) => nodeName(r.node)).join(', ') })}</div>}
          {failed.length > 0 && (
            <div className="note er small">
              {tr('못 걸림:')}
              <ul style={{ margin: '4px 0 0' }}>
                {failed.map((r) => (
                  <li key={r.node}>
                    <NodeName id={r.node} />: {r.error}
                  </li>
                ))}
              </ul>
              {tr('못 건 노드로 붙은 접속자는 아직 들어옵니다.')}
            </div>
          )}
        </>
      ) : (
        <>
          <Field label={tr('노드')} hint={tr('일부만 고르면 다른 노드로 붙은 접속자는 계속 들어옵니다.')}>
            <span className="row" style={{ gap: 10, flexWrap: 'wrap' }}>
              {reachable.length === 0 && <span className="small muted">{tr('닿는 노드가 없습니다.')}</span>}
              {reachable.map((n) => (
                <label key={n} className="check small">
                  <input type="checkbox" checked={picked.includes(n)} onChange={(e) => setPicked(e.target.checked ? [...picked, n] : picked.filter((x) => x !== n))} /> {n}
                </label>
              ))}
            </span>
          </Field>
          {down.length > 0 && <div className="note wa small">{tr('닿지 않는 노드: {n}. 그 노드에는 걸 수 없습니다.', { n: down.join(', ') })}</div>}
          {s.kind === 'balance' && s.entries.length > 1 && (
            <Field label={tr('막을 것')}>
              <select value={entry} onChange={(e) => setEntry(e.target.value)}>
                <option value="">{tr('자리 전체')}</option>
                {s.entries.map((e) => (
                  <option key={e.id} value={e.id}>
                    {tr('항목 {e}', { e: targetText(e.target) })}
                  </option>
                ))}
              </select>
            </Field>
          )}
          <Field label={tr('얼마 동안')} hint={tr('길어도 하루. 끝나면 저절로 풀립니다.')}>
            <select value={secs} onChange={(e) => setSecs(Number(e.target.value))}>
              {HOLD_FOR.map(([v, l]) => (
                <option key={v} value={v}>
                  {l()}
                </option>
              ))}
            </select>
          </Field>
          <Field label={tr('까닭 (선택)')}>
            <input value={reason} maxLength={200} onChange={(e) => setReason(e.target.value)} placeholder={tr('예: 침입 의심')} />
          </Field>
          <span className="small muted">{tr('의결을 기다리지 않고 노드에 바로 겁니다(다음 요청부터 {code}). 의결 상태는 그대로 켜짐이라, 오래 막으려면 ‘정지 순서대로’로 의결까지 이어 가세요.', { code: s.disabled?.hold ?? 503 })}</span>
        </>
      )}
    </Dialog>
  );
}

/** 임시 정지 풀기. 의결이 켜져 있으면 바로 다시 받는다 */
function ReleaseDialog({ v, hold, onClose, onDone, onVoteFirst }: { v: IngressTreeView; hold: THold; onClose: () => void; onDone: () => void; onVoteFirst: (s: TSlot) => void }) {
  const s = v.slots.find((x) => x.id === hold.slot);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<string>();
  const on = s ? slotState(v, s).state === 'on' : false;
  const send = async () => {
    setBusy(true);
    setErr(undefined);
    try {
      await setIngressHold(hold.node, { slot: hold.slot, ...(hold.entry ? { entry: hold.entry } : {}), hold: false });
      onDone();
    } catch (e) {
      setErr(holdErrText(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <Dialog
      title={tr('임시 정지를 풀까요?')}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose}>
            {tr('취소')}
          </button>
          {on && s && !s.off && (
            <button type="button" className="btn" onClick={() => onVoteFirst(s)}>
              {tr('정지 의결 먼저')}
            </button>
          )}
          <button type="button" className={`btn ${on ? 'danger' : 'primary'}`} disabled={busy} onClick={() => void send()}>
            {on ? tr('그래도 풀기') : tr('풀기')}
          </button>
        </>
      }
    >
      <KV
        items={[
          [tr('자리'), <span key="a" className="mono">{s?.at ?? hold.slot}</span>],
          [tr('노드'), nodeName(hold.node)],
          [tr('막은 것'), holdWhat(s, hold)],
          [tr('누가 · 왜'), holdWho(hold)],
        ]}
      />
      {on ? <div className="note wa small">{tr('이 자리는 의결 상태가 켜짐입니다. 풀면 {node}에서 바로 다시 요청을 받습니다.', { node: nodeName(hold.node) })}</div> : <span className="small muted">{tr('의결 상태가 꺼져 있거나 위가 막혀 있어, 풀어도 요청은 들어오지 않습니다.')}</span>}
      {err && <div className="note er small">{err}</div>}
    </Dialog>
  );
}

/** 정지 순서대로: ① 임시 정지 → ② 정지 의결 → ③ 임시 정지 풀기. 창을 닫았다 열면 지금 상태의 단계부터 잇는다 */
function StopDialog({ scope, v, s, onClose, onHolds, onVoted }: { scope: string; v: IngressTreeView; s: TSlot; onClose: () => void; onHolds: () => void; onVoted: () => void }) {
  const { h, now } = useContext(HoldsCtx);
  const holds = liveHolds(h, now, s.id).filter((x) => !x.entry);
  const held = [...new Set(holds.map((x) => x.node))];
  const reachable = (h?.nodes ?? []).filter((n) => !n.error).map((n) => n.node);
  const down = (h?.nodes ?? []).filter((n) => n.error).map((n) => n.node);
  // 고르지 않았으면 닿는 노드 모두
  const [only, setOnly] = useState<string[]>();
  const picked = only ?? reachable;
  const [secs, setSecs] = useState(HOLD_FOR[1][0]);
  const [reason, setReason] = useState('');
  const [busy, setBusy] = useState(false);
  // 방금 보낸 ①·③의 노드별 결과. 실패가 있으면 다음 단계로 넘어가지 않고 여기서 멈춘다
  const [sent, setSent] = useState<{ release: boolean; results: NodeResult[] }>();
  const p = usePlanned(scope, v, s.id);
  const applied = p.m.op?.state === 'applied';
  useEffect(() => {
    if (applied) onVoted();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [applied]);
  const failed = sent?.results.filter((r) => r.error) ?? [];
  // 못 건 채 두고 의결로 넘어간 노드
  const [skipped, setSkipped] = useState<string[]>();
  const stage = failed.length ? (sent!.release ? 'release' : 'hold') : stopStage(!!s.off, held.length, !!skipped);
  // 죽은 노드가 있어도 의결로 갈 수 있다
  const canSkip = stage === 'hold' && (failed.length > 0 || reachable.length === 0);
  const passed = skipped ?? (canSkip ? [...new Set([...failed.map((r) => r.node), ...down])] : []);
  const toNodes = async (release: boolean, nodes: string[]) => {
    setBusy(true);
    const until = nowSec() + secs;
    const results: NodeResult[] = [];
    for (const node of nodes) {
      try {
        await setIngressHold(node, release ? { slot: s.id, hold: false } : { slot: s.id, hold: true, until, ...(reason.trim() ? { reason: reason.trim() } : {}) });
        results.push({ node });
      } catch (e) {
        results.push({ node, error: holdErrText(e) });
      }
    }
    setSent({ release, results });
    if (!release) setSkipped(undefined);
    setBusy(false);
    onHolds();
  };
  const step = (at: number, label: string) => {
    const now = { hold: 1, vote: 2, release: 3, done: 4 }[stage];
    return <Badge tone={at < now ? 'ok' : at === now ? 'pr' : 'un'}>{label}</Badge>;
  };
  const ok = sent?.results.filter((r) => !r.error) ?? [];
  const soonest = holds.length ? Math.min(...holds.map((x) => x.until)) : 0;
  const pendingVote = !!p.m.op && !applied;
  return (
    <Dialog
      title={tr('정지 순서대로 · {at}', { at: s.at })}
      width={560}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose}>
            {stage === 'done' ? tr('닫기') : tr('취소')}
          </button>
          {canSkip && (
            <button
              type="button"
              className="btn"
              disabled={busy}
              onClick={() => {
                setSkipped(passed);
                setSent(undefined);
              }}
            >
              {tr('못 건 노드는 두고 정지 의결로')}
            </button>
          )}
          {stage === 'hold' && (
            <button type="button" className="btn primary" disabled={busy || !(failed.length || picked.length)} onClick={() => void toNodes(false, failed.length ? failed.map((r) => r.node) : picked)}>
              {failed.length ? tr('못 건 노드에만 다시') : tr('임시 정지')}
            </button>
          )}
          {stage === 'vote' && (
            <button type="button" className="btn primary" disabled={p.m.busy || pendingVote} onClick={() => void p.send([{ op: 'enable', slot: s.id, value: { on: false } }], s.revision)}>
              {tr('정지 의결')}
            </button>
          )}
          {stage === 'release' && (
            <button type="button" className="btn primary" disabled={busy} onClick={() => void toNodes(true, held)}>
              {tr('임시 정지 풀기')}
            </button>
          )}
        </>
      }
    >
      <span className="row" style={{ gap: 6, flexWrap: 'wrap' }}>
        {step(1, tr('① 임시 정지'))}
        {step(2, tr('② 정지 의결'))}
        {step(3, tr('③ 임시 정지 풀기'))}
      </span>
      {held.length > 0 && (
        <div className="note ok small">{tr('임시 정지가 {n}에 걸려 있습니다 · {left} 남음', { n: held.map(nodeName).join(', '), left: leftText(soonest, now) })}</div>
      )}
      {failed.length > 0 && (
        <div className="note er small" role="alert">
          {ok.length > 0 && <div>{sent!.release ? tr('풀림: {n}', { n: ok.map((r) => nodeName(r.node)).join(', ') }) : tr('걸림: {n}', { n: ok.map((r) => nodeName(r.node)).join(', ') })}</div>}
          {sent!.release ? tr('못 풂:') : tr('못 걸림:')}
          <ul style={{ margin: '4px 0 0' }}>
            {failed.map((r) => (
              <li key={r.node}>
                <NodeName id={r.node} />: {r.error}
              </li>
            ))}
          </ul>
          {sent!.release && <div>{tr('답하지 않는 노드의 임시 정지는 끝나는 시각까지 남습니다.')}</div>}
        </div>
      )}
      {stage === 'hold' && !sent && (
        <>
          <Field label={tr('노드')} hint={tr('일부만 고르면 다른 노드로 붙은 접속자는 계속 들어옵니다.')}>
            <span className="row" style={{ gap: 10, flexWrap: 'wrap' }}>
              {reachable.length === 0 && <span className="small muted">{tr('닿는 노드가 없습니다.')}</span>}
              {reachable.map((n) => (
                <label key={n} className="check small">
                  <input type="checkbox" checked={picked.includes(n)} onChange={(e) => setOnly(e.target.checked ? [...picked, n] : picked.filter((x) => x !== n))} /> {nodeName(n)}
                </label>
              ))}
            </span>
          </Field>
          <Field label={tr('얼마 동안')} hint={tr('길어도 하루. 끝나면 저절로 풀립니다.')}>
            <select value={secs} onChange={(e) => setSecs(Number(e.target.value))}>
              {HOLD_FOR.map(([x, l]) => (
                <option key={x} value={x}>
                  {l()}
                </option>
              ))}
            </select>
          </Field>
          <Field label={tr('까닭 (선택)')}>
            <input value={reason} maxLength={200} onChange={(e) => setReason(e.target.value)} placeholder={tr('예: 침입 의심')} />
          </Field>
        </>
      )}
      {down.length > 0 && stage !== 'done' && <div className="note wa small">{tr('닿지 않는 노드: {n}. 그 노드에는 걸 수 없습니다.', { n: down.map(nodeName).join(', ') })}</div>}
      {passed.length > 0 && (stage === 'hold' || stage === 'vote') && (
        <div className="note wa small">{tr('{n}: 의결이 닿을 때까지 계속 요청을 받습니다.', { n: passed.map(nodeName).join(', ') })}</div>
      )}
      {stage === 'vote' && <span className="small">{tr('이 자리를 의결로 끕니다. 의결이 적용되면 ③에서 임시 정지를 풀어도 계속 꺼져 있습니다(의결 정지 응답 {code}).', { code: s.disabled?.voted ?? 404 })}</span>}
      {pendingVote && held.length === 0 && !skipped && <div className="note wa small">{tr('의결이 적용되기 전에 임시 정지가 끝났습니다. 지금은 요청이 들어옵니다.')}</div>}
      {stage === 'done' && <div className="note ok small">{tr('의결로 꺼져 있고 남은 임시 정지가 없습니다.')}</div>}
      <OpResult m={p.m} />
      <span className="small muted">{tr('세 단계를 차례로 보냅니다. 창을 닫아도 지금 상태는 자리 상세에 남고, 다시 열면 이어서 할 수 있습니다.')}</span>
    </Dialog>
  );
}
