// SPDX-License-Identifier: Apache-2.0

// 인그레스 트리 (docs/reference/web-api/61-ingress-tree.md, 설계 devel/design/ingress-mappable-slots.md).
// 기록은 sfcd의 mappable(point)·slot이고 camelCase로 온다. 트리 모양(부모)은 웹 데몬이 sfcd와 같은 규칙으로 계산해 준다.
// 바꿀 때는 op 목록을 보내고, 테넌트·클러스터 scope root revision(slot 제어는 그 slot의 revision)을 expected로 쓴다.
// 노드 관측 상태(effective·reason)는 아직 없어, 상태는 기록만으로 낸다.
import { api } from './client';

export interface TAddress {
  host: string;
  ports?: number[];
  path: string;
}
export interface TOwner {
  kind: 'cluster' | 'tenant' | 'app' | string;
  tenant?: string;
  app?: string;
}
export interface TAuto {
  by: string;
  revision?: number;
}
export type TargetKind = 'app' | 'standalone' | 'registry' | 'cluster-app';
export interface TTarget {
  kind: TargetKind | string;
  tenant?: string;
  name: string;
  service?: string;
  port?: number;
  network?: string;
  health?: string;
}
export interface TEntry {
  id: string;
  off?: boolean;
  weight?: number;
  target: TTarget;
  auto?: TAuto;
}
export interface TErrorRule {
  match: string[];
  to?: string;
  types?: { media: string; to: string; status?: number }[];
}
export interface TDisabled {
  hold?: number;
  voted?: number;
}
export interface TRoutable {
  kind: string;
  resolved?: string;
  config?: unknown;
}
export interface TPort {
  number: number;
  secured: boolean;
  protocols?: string[];
}
export type PointKind = 'host' | 'port' | 'path';
export interface TPoint {
  id: string;
  kind: PointKind | string;
  address: TAddress;
  owner: TOwner;
  domain?: boolean;
  pinned?: boolean;
  reserved?: boolean;
  pending?: boolean;
  /** 승인 대기 요청: 요청한 사용자 ID와 unix 초 (ingress 실행부 P1부터) */
  request?: { by: string; at: number };
  off?: boolean;
  placement?: { node?: string; gateway?: string }[];
  certificates?: { host?: string; family?: string; id?: string }[];
  aliases?: string[];
  ports?: TPort[];
  routable?: TRoutable;
  errors?: TErrorRule[];
  /** 오류 정보 노출 최소화 (port mappable, minimal-errors-set) */
  minimalErrors?: boolean;
  disabled?: TDisabled;
  auto?: TAuto;
  revision?: number;
}
export type SlotKind = 'balance' | 'static' | 'redirect';
export interface TSlot {
  id: string;
  address: TAddress;
  owner: TOwner;
  kind: SlotKind | string;
  internal?: boolean;
  name?: string;
  order?: number;
  off?: boolean;
  entries: TEntry[];
  rotation?: { method: string; key?: string };
  /** balance만: 건강하지 않은 backend를 다시 검사하기까지 초(10~300). 없거나 0이면 기본 180초 (#1510) */
  recheck?: number;
  limits?: Record<string, unknown>;
  /** body는 base64 */
  static?: { status: number; contentType?: string; headers?: Record<string, string>; body?: string };
  redirect?: { to: string; status?: number; keepQuery?: boolean };
  errors?: TErrorRule[];
  disabled?: TDisabled;
  auto?: TAuto;
  revision: number;
  /** 주소를 글로 쓴 것 */
  at: string;
  /** 달린 mappable ID. orphans에는 없다 */
  parent?: string;
}
export interface TMappable {
  id: string;
  kind: PointKind | string;
  address: TAddress;
  at: string;
  parent?: string;
  /** 접어서 보이는 지점(기본 포트 묶음, 자식만 있는 경로 뿌리) */
  implicit?: boolean;
  /** 명시 point(도메인·위임·고정 등). 없으면 나뉜 자리에서 생긴 지점 */
  point?: TPoint;
  patterns?: string[];
  wildcard?: string;
}
export interface IngressTreeView {
  revision: number;
  /** 이 scope의 root revision: 변경의 expected */
  root: number;
  mappables: TMappable[];
  slots: TSlot[];
  /** 최상위 host → mappable ID */
  domains: Record<string, string>;
  /** 도메인이 덮지 않아 서비스되지 않는 slot */
  orphans: string[];
  asOf: string;
}
export interface TreeOp {
  op: string;
  address?: string;
  slot?: string;
  entry?: string;
  value?: unknown;
}
export interface TreePlan {
  revision?: number;
  changed: string[];
  warnings: string[];
  code?: string;
  at?: string;
  why?: string;
}

/** 클러스터 scope는 '-' */
export const CLUSTER_SCOPE = '-';
const enc = encodeURIComponent;
export const treeBase = (scope: string) => (scope === CLUSTER_SCOPE ? '/cluster/ingress' : `/t/${enc(scope)}/ingress`);
export const treeChangesPath = (scope: string) => `${treeBase(scope)}/tree/changes`;
export const slotControlPath = (scope: string, slot: string) => `${treeBase(scope)}/slots/${enc(slot)}/control`;

type RawSlot = Omit<TSlot, 'entries'> & { entries?: TEntry[] | null };
export const ingressTree = async (scope: string, signal?: AbortSignal): Promise<IngressTreeView> => {
  const r = await api.get<Partial<Omit<IngressTreeView, 'slots'>> & { slots?: RawSlot[] | null }>(`${treeBase(scope)}/tree`, signal);
  return {
    revision: r.revision ?? 0,
    root: r.root ?? 0,
    mappables: r.mappables ?? [],
    slots: (r.slots ?? []).map((s) => ({ ...s, entries: s.entries ?? [] })),
    domains: r.domains ?? {},
    orphans: r.orphans ?? [],
    asOf: r.asOf ?? '',
  };
};
/** 적용하지 않고 결과만 본다. 거절은 오류가 아니라 code·at·why로 온다 */
export const planTree = async (scope: string, ops: TreeOp[], opts: { expected?: number; slot?: string } = {}): Promise<TreePlan> => {
  const r = await api.post<Partial<TreePlan>>(`${treeBase(scope)}/tree/plan`, { ops, ...(opts.expected ? { expected: opts.expected } : {}), ...(opts.slot ? { slot: opts.slot } : {}) });
  return { ...r, changed: r.changed ?? [], warnings: r.warnings ?? [] };
};

// ── 주소 (sfcli ADDR: host[:port[,port...]][/path]) ──
const LABEL = /^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?|[a-z0-9*?[\]-]+)$/;
/** 주소 글을 읽는다. 틀리면 이유(한국어 키) */
export function parseAddr(s: string): { addr?: TAddress; error?: string } {
  const t = s.trim().toLowerCase();
  if (!t) return { error: 'empty' };
  const i = t.indexOf('/');
  const hostPart = i < 0 ? t : t.slice(0, i);
  const path = i < 0 ? '/' : t.slice(i);
  const [host, portText, ...more] = hostPart.split(':');
  if (more.length) return { error: 'port' };
  if (!host || host.length > 253 || host.split('.').some((l) => !l || !LABEL.test(l))) return { error: 'host' };
  let ports: number[] | undefined;
  if (portText !== undefined) {
    ports = portText.split(',').map((p) => (/^\d{1,5}$/.test(p) ? Number(p) : NaN));
    if (!ports.length || ports.some((p) => !(p >= 1 && p <= 65535))) return { error: 'port' };
  }
  if (/\s/.test(path) || path.includes('//')) return { error: 'path' };
  return { addr: { host, ...(ports ? { ports } : {}), path } };
}
export const addrText = (a: TAddress) => `${a.host}${a.ports?.length ? `:${a.ports.join(',')}` : ''}${a.path && a.path !== '/' ? a.path : ''}`;
const isPattern = (seg: string) => /[*?[]/.test(seg);

// ── 트리 줄 ──
export interface TreeRow {
  key: string;
  depth: number;
  m?: TMappable;
  s?: TSlot;
  /** 부모 기준으로 줄인 이름 */
  label: string;
}
/** mappable·slot을 부모 아래로 펼친다. 접힌 지점(implicit)은 줄을 만들지 않고 자식을 그 자리에 둔다 */
export function treeRows(v: IngressTreeView): TreeRow[] {
  const kids = new Map<string, TMappable[]>();
  const slotKids = new Map<string, TSlot[]>();
  const ms = new Map(v.mappables.map((m) => [m.id, m]));
  for (const m of v.mappables) if (m.parent) kids.set(m.parent, [...(kids.get(m.parent) ?? []), m]);
  for (const s of v.slots) if (s.parent) slotKids.set(s.parent, [...(slotKids.get(s.parent) ?? []), s]);
  const out: TreeRow[] = [];
  // 접힌 지점과, point 없는 경로 뿌리(/)는 줄을 만들지 않는다: 그 위 host·포트 줄이 같은 자리다
  const folded = (m: TMappable) => !!m.implicit || (m.kind === 'path' && m.address.path === '/' && !m.point);
  const shownParent = (m: TMappable | undefined): TMappable | undefined => {
    let p = m;
    while (p && folded(p) && p.parent) p = ms.get(p.parent);
    return p;
  };
  const walk = (m: TMappable, depth: number) => {
    if (!folded(m)) out.push({ key: m.id, depth, m, label: mappableLabel(m, shownParent(m.parent ? ms.get(m.parent) : undefined)) });
    const d = folded(m) ? depth : depth + 1;
    const order = (s: TSlot) => (m.wildcard === s.id ? 2 : m.patterns?.includes(s.id) ? 1 : 0);
    const slots = [...(slotKids.get(m.id) ?? [])].sort((a, b) => order(a) - order(b) || (order(a) === 1 ? (m.patterns ?? []).indexOf(a.id) - (m.patterns ?? []).indexOf(b.id) : a.at.localeCompare(b.at)));
    // 글자 그대로인 slot, 그다음 아래 지점, 패턴, 마지막이 *
    for (const s of slots.filter((x) => order(x) === 0)) out.push({ key: s.id, depth: d, s, label: slotLabel(s, m) });
    for (const c of [...(kids.get(m.id) ?? [])].sort((a, b) => a.at.localeCompare(b.at))) walk(c, d);
    for (const s of slots.filter((x) => order(x) !== 0)) out.push({ key: s.id, depth: d, s, label: slotLabel(s, m) });
  };
  const roots = v.mappables.filter((m) => !m.parent || !ms.has(m.parent)).sort((a, b) => a.at.localeCompare(b.at));
  for (const r of roots) walk(r, 0);
  const internal = v.slots.filter((s) => s.internal && !s.parent);
  for (const s of internal) out.push({ key: s.id, depth: 0, s, label: s.name ? `${s.address.host} · ${s.name}` : s.at });
  return out;
}
function mappableLabel(m: TMappable, parent?: TMappable): string {
  if (m.kind === 'port') return m.address.ports?.length ? m.address.ports.map((p) => `:${p}`).join(' + ') : ':80 + :443';
  if (m.kind === 'path') {
    if (parent?.kind === 'path' && parent.address.path !== '/') return m.address.path.slice(parent.address.path.length) || m.address.path;
    return m.address.path;
  }
  return m.address.host;
}
function slotLabel(s: TSlot, parent?: TMappable): string {
  if (s.internal) return s.name || s.at;
  if (!parent) return s.at;
  if (parent.kind === 'host') return s.address.host === parent.address.host ? '*' : s.address.host;
  const base = parent.kind === 'path' ? parent.address.path : '/';
  if (s.address.path === base) return '*';
  const rest = s.address.path.startsWith(base) ? s.address.path.slice(base.length) : s.address.path;
  return rest.replace(/^\//, '') || '*';
}
export const slotIsPattern = (s: TSlot) => isPattern(s.address.path.split('/').pop() ?? '') || s.address.host.split('.').some(isPattern);

// ── 상태 (기록만으로) ──
/** 캔버스 상태 순서 중 기록으로 알 수 있는 것: 승인 대기 › 꺼짐(의결) › 부모가 꺼서 멈춤 › 대상 없음 › 켜짐 */
export type TreeState = 'pending' | 'off' | 'parent-off' | 'no-target' | 'on';
export interface StateOf {
  state: TreeState;
  /** parent-off일 때 끈 조상 */
  by?: TMappable;
}
function ancestors(v: IngressTreeView, parent?: string): TMappable[] {
  const ms = new Map(v.mappables.map((m) => [m.id, m]));
  const out: TMappable[] = [];
  for (let p = parent ? ms.get(parent) : undefined; p; p = p.parent ? ms.get(p.parent) : undefined) out.push(p);
  return out;
}
export function slotState(v: IngressTreeView, s: TSlot): StateOf {
  const up = ancestors(v, s.parent);
  if (up.some((m) => m.point?.pending)) return { state: 'pending' };
  if (s.off) return { state: 'off' };
  const by = up.find((m) => m.point?.off);
  if (by) return { state: 'parent-off', by };
  if (s.kind === 'balance' && !s.entries.some((e) => !e.off)) return { state: 'no-target' };
  if (!s.internal && !s.parent) return { state: 'no-target' };
  return { state: 'on' };
}
export function mappableState(v: IngressTreeView, m: TMappable): StateOf | undefined {
  if (m.point?.pending) return { state: 'pending' };
  if (m.point?.off) return { state: 'off' };
  const by = ancestors(v, m.parent).find((x) => x.point?.off);
  if (by) return { state: 'parent-off', by };
  if (ancestors(v, m.parent).some((x) => x.point?.pending)) return { state: 'pending' };
  return undefined;
}

/** 자리를 '손으로' 만들었는지 (auto = 앱·단독 컨테이너 정의가 만든 자리) */
export const autoOwner = (a?: TAuto): { kind: 'app' | 'standalone' | 'other'; name: string } | undefined => {
  if (!a) return undefined;
  const [k, ...n] = a.by.split('/');
  return { kind: k === 'app' ? 'app' : k === 'standalone' ? 'standalone' : 'other', name: n.join('/') || a.by };
};
/** 이 slot이 보내는 곳 가운데 그 앱·컨테이너가 있는지 */
export const slotTargets = (s: TSlot, kind: TargetKind, name: string, tenant?: string) =>
  s.entries.some((e) => e.target.kind === kind && e.target.name === name && (!tenant || !e.target.tenant || e.target.tenant === tenant)) || (autoOwner(s.auto)?.kind === kind && autoOwner(s.auto)?.name === name);

/** static 본문(base64)의 크기 */
export const b64Bytes = (b?: string) => (b ? Math.floor((b.replace(/=+$/, '').length * 3) / 4) : 0);
/** UTF-8 글을 base64로 */
export const toB64 = (s: string) => {
  const bytes = new TextEncoder().encode(s);
  let bin = '';
  for (const b of bytes) bin += String.fromCharCode(b);
  return btoa(bin);
};
export const fromB64 = (b: string) => {
  try {
    const bin = atob(b);
    return new TextDecoder().decode(Uint8Array.from(bin, (c) => c.charCodeAt(0)));
  } catch {
    return '';
  }
};
/** static 본문 한도: 서명한 변경 하나에 들어가는 크기(나눠 올리는 길이 생기면 64 KiB) */
export const STATIC_BODY_MAX = 46 << 10;

// ── 노드별 임시 정지 (ingress-slot-hold, #1235) ──
/** 노드에 걸린 임시 정지 하나. at·until은 Unix 초. entry가 없으면 자리 전체 */
export interface THold {
  node: string;
  slot: string;
  entry?: string;
  by: string;
  at: number;
  until: number;
  reason?: string;
}
/** 그 노드에서 지금 받지 않는 slot과 까닭 */
export interface THoldState {
  node: string;
  slot: string;
  state: 'off' | 'held' | 'no-target' | string;
  reason?: string;
  cause?: string;
}
export interface IngressHolds {
  items: THold[];
  states: THoldState[];
  /** 읽은 노드. 읽지 못한 노드는 error("unreachable") */
  nodes: { node: string; tree?: number; error?: string }[];
}
type RawHolds = { items?: THold[] | null; states?: THoldState[] | null; nodes?: IngressHolds['nodes'] | null };
const holdsOf = (r: RawHolds): IngressHolds => ({ items: r.items ?? [], states: r.states ?? [], nodes: r.nodes ?? [] });
/** node를 비우면 활성 노드 모두. 세션이 다룰 수 있는 slot만 온다 */
export const ingressHolds = async (node?: string, signal?: AbortSignal): Promise<IngressHolds> => holdsOf(await api.get<RawHolds>(`/ingress/holds${node ? `?node=${enc(node)}` : ''}`, signal));
/** op도 Raft도 없이 그 노드가 바로 답한다. 응답은 그 노드의 목록 */
export const setIngressHold = async (node: string, body: { slot: string; entry?: string; hold: boolean; until?: number; reason?: string }): Promise<IngressHolds> => holdsOf(await api.post<RawHolds>(`/nodes/${enc(node)}/ingress-holds`, body));
/** 아직 걸려 있는 임시 정지(만료 전). now는 Unix 초 */
export const liveHolds = (h: IngressHolds | undefined, now: number, slot?: string) => (h?.items ?? []).filter((x) => x.until > now && (slot === undefined || x.slot === slot));
