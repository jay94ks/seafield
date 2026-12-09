// SPDX-License-Identifier: Apache-2.0

// 공유 자원 › 망 › 외부 이름 확인 서버 (UI-52U, 캔버스 v294 NetworkUpstreams). 계약: internal/web/server/dns_upstreams.go (#1027),
// 설계 devel/design/upstream-dns-levels.md. 클러스터 → 테넌트 → 앱 순서로 아래 단계는 뒤에 더하기만 하고, 금지는 어느 단계든 이긴다.
// 바꾸기는 읽은 revision + 변화량(add·remove·order)만 보낸다. 최종 판정은 sfcd가 하고, 여기 검사는 저장 전에 미리 알리는 것뿐이다.
import { api } from './client';
import { tr } from '../i18n';
import { nodeName } from '../lib/nodeNames';

export type DnsLevel = 'cluster' | 'tenant' | 'network' | 'app';
export interface DnsFrom {
  level: DnsLevel | string;
  tenant?: string;
  network?: string;
  app?: string;
}
export interface DnsSourced {
  entry: string;
  from: DnsFrom;
}
export interface DnsRemoved extends DnsSourced {
  deniedBy: DnsFrom;
  deny: string;
}
export interface DnsUpstreamsView {
  revision: number;
  own: { upstreams: string[]; deny: string[] };
  inherited: { upstreams: DnsSourced[]; deny: DnsSourced[] };
  effective: DnsSourced[];
  removed: DnsRemoved[];
  /** 클러스터만: 실패 기록 보관 기간(logs.keep 표기, 7d · 72h) */
  failureKeep?: string;
  editable: boolean;
  limits: { upstreams: number; deny: number };
}
export interface DnsDelta {
  add?: string[];
  remove?: string[];
  order?: string[];
}

const enc = encodeURIComponent;
const arr = <T,>(x: T[] | null | undefined): T[] => x ?? [];
const norm = (r: DnsUpstreamsView): DnsUpstreamsView => ({
  ...r,
  own: { upstreams: arr(r.own?.upstreams), deny: arr(r.own?.deny) },
  inherited: { upstreams: arr(r.inherited?.upstreams), deny: arr(r.inherited?.deny) },
  effective: arr(r.effective),
  removed: arr(r.removed),
  limits: r.limits ?? { upstreams: 4, deny: 32 },
});

export const UPSTREAMS = {
  cluster: '/cluster/dns-upstreams',
  tenant: (t: string) => `/t/${enc(t)}/dns-upstreams`,
  app: (t: string, a: string) => `/t/${enc(t)}/apps/${enc(a)}/dns-upstreams`,
};

export const dnsUpstreams = async (path: string, s?: AbortSignal) => norm(await api.get<DnsUpstreamsView>(path, s));
/** 금지 미리보기(#1053). 클러스터는 tenants·byTenant, 테넌트는 appNames를 준다. emptied는 전달할 곳이 하나도 남지 않는 앱 */
export interface DenyImpact {
  tenants?: number;
  apps: number;
  /** 자기 목록(upstreamMode own)을 가진 망 가운데 그 줄을 잃는 망 수(테넌트 요청) */
  networks?: number;
  appNames?: string[];
  byTenant?: { tenant: string; apps: number; networks: number }[];
  emptied?: { tenant?: string; app: string }[];
}
/** 금지를 더하면 빠지는 테넌트·앱·망(미리보기, 바꾸지 않음) */
export const denyImpact = async (path: string, entry: string): Promise<DenyImpact> => {
  const r = await api.post<DenyImpact>(`${path}/deny-impact`, { entry });
  return { ...r, apps: r.apps ?? 0, byTenant: arr(r.byTenant), emptied: arr(r.emptied), appNames: arr(r.appNames) };
};

/** 노드 자기 이름 확인 서버(클러스터 단계에만 있음, API 값) */
export const SERVER = 'server';
export const DEFAULT_PORT = 53;

export const LEVEL_TEXT: Record<string, string> = { cluster: tr('클러스터'), tenant: tr('테넌트'), network: tr('망'), app: tr('앱') };
/** 출처 꼬리표: 노드 자기 줄은 '노드' */
export const fromText = (entry: string, f: DnsFrom) => (entry === SERVER ? tr('노드') : (LEVEL_TEXT[f.level] ?? f.level));

/** 계약 코드(ENTRY_*) → 화면 문구(캔버스 Ix '받지 않는 주소') */
export const UPSTREAM_ERROR: Record<string, string> = {
  ENTRY_DENIED: tr('클러스터 단계에서 금지한 서버입니다'),
  PRIVATE_ENTRY: tr('사설 주소는 클러스터 단계에서만 쓸 수 있습니다'),
  RESERVED_ENTRY: tr('클러스터가 쓰는 예약 주소라 쓸 수 없습니다'),
  INVALID_ENTRY: tr('주소나 포트 형식이 맞지 않습니다'),
  ENTRY_LIMIT: tr('단계마다 4개까지'),
};
export const deniedText = (f?: DnsFrom) => tr('{p0} 단계에서 금지한 서버입니다', { p0: f ? LEVEL_TEXT[f.level] ?? f.level : tr('이') });

// ── 주소 해석 ──

type Ip = { v6: boolean; n: bigint };
function ip4(s: string): bigint | undefined {
  const p = s.split('.');
  if (p.length !== 4 || p.some((x) => !/^\d{1,3}$/.test(x) || Number(x) > 255 || (x.length > 1 && x[0] === '0'))) return undefined;
  return p.reduce((a, x) => (a << 8n) | BigInt(Number(x)), 0n);
}
function ip6(s: string): bigint | undefined {
  if (!/^[0-9a-fA-F:.]+$/.test(s) || (s.match(/::/g)?.length ?? 0) > 1) return undefined;
  const last = s.slice(s.lastIndexOf(':') + 1);
  if (last.includes('.')) {
    const v4 = ip4(last);
    if (v4 === undefined) return undefined;
    s = `${s.slice(0, s.length - last.length)}${(v4 >> 16n).toString(16)}:${(v4 & 0xffffn).toString(16)}`;
  }
  const [a, b] = s.includes('::') ? s.split('::') : [s, undefined];
  const parse = (x: string) => (x === '' ? [] : x.split(':'));
  const head = parse(a);
  const back = b === undefined ? [] : parse(b);
  if ([...head, ...back].some((g) => !/^[0-9a-fA-F]{1,4}$/.test(g))) return undefined;
  const fill = 8 - head.length - back.length;
  if (b === undefined ? fill !== 0 : fill < 1) return undefined;
  return [...head, ...Array<string>(fill).fill('0'), ...back].reduce((acc, g) => (acc << 16n) | BigInt(parseInt(g, 16)), 0n);
}
const parseIp = (s: string): Ip | undefined => {
  const v4 = ip4(s);
  if (v4 !== undefined) return { v6: false, n: v4 };
  const v6 = ip6(s);
  return v6 === undefined ? undefined : { v6: true, n: v6 };
};

export type Parsed = { kind: 'server' } | { kind: 'addr'; ip: Ip; addr: string; port?: number } | { kind: 'prefix'; ip: Ip; bits: number };

/** 주소 · 주소:포트 · [v6]:포트 · CIDR · server */
export function parseEntry(s: string): Parsed | undefined {
  s = s.trim();
  if (s === SERVER) return { kind: 'server' };
  const slash = s.indexOf('/');
  if (slash > 0) {
    const ip = parseIp(s.slice(0, slash));
    const bits = s.slice(slash + 1);
    if (!ip || !/^\d{1,3}$/.test(bits) || Number(bits) > (ip.v6 ? 128 : 32)) return undefined;
    return { kind: 'prefix', ip, bits: Number(bits) };
  }
  let addr = s;
  let port: string | undefined;
  const v6p = /^\[([^\]]+)\]:(\d+)$/.exec(s);
  if (v6p) [, addr, port] = v6p;
  else if (/^[^:]+:\d+$/.test(s)) [addr, port] = s.split(':');
  const ip = parseIp(addr);
  if (!ip || (v6p && !ip.v6)) return undefined;
  if (port !== undefined && (!/^\d{1,5}$/.test(port) || Number(port) < 1 || Number(port) > 65535)) return undefined;
  return { kind: 'addr', ip, addr, port: port === undefined ? undefined : Number(port) };
}

/** 위 단계 목록과 같은 꼴(포트까지): 1.1.1.1:53 · [2606:4700:4700::1111]:53 */
export const joinEntry = (addr: string, port: number) => (addr.includes(':') ? `[${addr}]:${port}` : `${addr}:${port}`);
/** 화면에 나눠 보이는 주소·포트 */
export function splitEntry(entry: string): { addr: string; port?: number } {
  const p = parseEntry(entry);
  if (p?.kind === 'addr') return { addr: p.addr, port: p.port };
  return { addr: entry };
}
/** 같은 서버인지 비교하는 열쇠(포트 없으면 53) */
export function entryKey(entry: string): string {
  const p = parseEntry(entry);
  if (!p) return entry;
  if (p.kind === 'server') return SERVER;
  if (p.kind === 'prefix') return `${p.ip.v6 ? 6 : 4}/${p.ip.n}/${p.bits}`;
  return `${p.ip.v6 ? 6 : 4}/${p.ip.n}:${p.port ?? DEFAULT_PORT}`;
}

/** 금지 항목이 그 서버를 막는가(포트 없는 금지는 모든 포트, CIDR은 그 대역 안) */
export function covers(deny: string, entry: string): boolean {
  const d = parseEntry(deny);
  const e = parseEntry(entry);
  if (!d || !e) return false;
  if (d.kind === 'server' || e.kind === 'server') return d.kind === e.kind;
  if (e.kind !== 'addr') return false;
  if (d.kind === 'addr') return d.ip.v6 === e.ip.v6 && d.ip.n === e.ip.n && (d.port === undefined || d.port === (e.port ?? DEFAULT_PORT));
  if (d.ip.v6 !== e.ip.v6) return false;
  const shift = BigInt((d.ip.v6 ? 128 : 32) - d.bits);
  return d.ip.n >> shift === e.ip.n >> shift;
}
export const coveringDeny = (denies: string[], entry: string) => denies.find((d) => covers(d, entry));

const inRange = (ip: Ip, cidr: string) => {
  const r = parseEntry(cidr);
  return r?.kind === 'prefix' && r.ip.v6 === ip.v6 && ip.n >> BigInt((ip.v6 ? 128 : 32) - r.bits) === r.ip.n >> BigInt((ip.v6 ? 128 : 32) - r.bits);
};
// 화면에서 미리 알리는 대역(최종 판정은 sfcd의 netpolicy). 예약: 루프백·시스템 대역·문서용·지정되지 않은 주소
const RESERVED = ['127.0.0.0/8', '0.0.0.0/8', '10.254.0.0/16', '169.254.0.0/16', '192.0.2.0/24', '198.51.100.0/24', '203.0.113.0/24', '224.0.0.0/4', '::1/128', '::/128', 'fe80::/10', 'ff00::/8', '2001:db8::/32'];
const PRIVATE = ['10.0.0.0/8', '172.16.0.0/12', '192.168.0.0/16', '100.64.0.0/10', 'fc00::/7'];

/** 이 단계에 더할 서버 검사: 오류 코드(ENTRY_*) 또는 undefined */
export function checkUpstream(entry: string, level: 'cluster' | 'tenant'): string | undefined {
  const p = parseEntry(entry);
  if (!p || p.kind === 'prefix') return 'INVALID_ENTRY';
  if (p.kind === 'server') return level === 'cluster' ? undefined : 'INVALID_ENTRY';
  if (RESERVED.some((r) => inRange(p.ip, r))) return 'RESERVED_ENTRY';
  if (level !== 'cluster' && PRIVATE.some((r) => inRange(p.ip, r))) return 'PRIVATE_ENTRY';
  return undefined;
}
/** 금지 항목 검사: 주소 · 주소:포트 · CIDR · server */
export const checkDeny = (entry: string) => (parseEntry(entry) ? undefined : 'INVALID_ENTRY');

/** 읽은 목록(own) → 고친 목록(next) 변화량. 빼고, 뒤에 더한 결과의 순서가 다르면 order에 새 순서 전체 */
export function listDelta(own: string[], next: string[], ordered: boolean): DnsDelta | undefined {
  const remove = own.filter((x) => !next.includes(x));
  const add = next.filter((x) => !own.includes(x));
  const after = [...own.filter((x) => next.includes(x)), ...add];
  const order = ordered && after.join('\n') !== next.join('\n') ? next : undefined;
  if (!remove.length && !add.length && !order) return undefined;
  return { ...(add.length ? { add } : {}), ...(remove.length ? { remove } : {}), ...(order ? { order } : {}) };
}

/** 보관 기간(7d · 72h) → 시간. 받지 않는 값은 undefined */
export function keepHours(v: string): number | undefined {
  const m = /^(\d{1,4})([dh])$/.exec(v.trim());
  if (!m || Number(m[1]) === 0) return undefined;
  return Number(m[1]) * (m[2] === 'd' ? 24 : 1);
}
export const DEFAULT_KEEP = '7d';

// ── 노드별 상태·실패 기록 (#1084, GET /dns-upstreams/status · /dns-upstreams/failures) ──

export type FailKind = 'timeout' | 'refused' | 'servfail' | 'network';
export const FAIL_KINDS: FailKind[] = ['timeout', 'refused', 'servfail', 'network'];
export interface DnsStatusItem {
  tenant?: string;
  app?: string;
  upstream: string;
  lastOK?: string;
  lastFailure?: string;
  lastKind?: string;
  rttMS: number;
  failing: number;
  answered: number;
  failed: number;
}
export interface DnsStatus {
  nodes: { node: string; items: DnsStatusItem[] }[];
  missing: string[];
}
export interface DnsFailure {
  id: string;
  node: string;
  at: string;
  lastAt: string;
  count: number;
  upstream: string;
  tenant?: string;
  app?: string;
  kind: string;
}
export interface DnsFailures {
  items: DnsFailure[];
  next?: string;
  counts: Record<string, number>;
  missing: string[];
}
export interface FailureQuery {
  node?: string;
  tenant?: string;
  app?: string;
  upstream?: string;
  kind?: string;
  since?: string;
  until?: string;
  after?: string;
  limit?: number;
}
const qs = (o: Record<string, string | number | undefined>) => {
  const p = new URLSearchParams();
  for (const [k, v] of Object.entries(o)) if (v !== undefined && v !== '') p.set(k, String(v));
  const s = p.toString();
  return s ? `?${s}` : '';
};
/** tenant가 없으면 클러스터 보기(모든 테넌트와 클러스터 앱) */
export const dnsStatus = async (tenant: string | undefined, s?: AbortSignal): Promise<DnsStatus> => {
  const r = await api.get<DnsStatus>(`/dns-upstreams/status${qs({ tenant })}`, s);
  return { nodes: arr(r.nodes).map((n) => ({ node: n.node, items: arr(n.items) })), missing: arr(r.missing) };
};
export const dnsFailures = async (q: FailureQuery, s?: AbortSignal): Promise<DnsFailures> => {
  const r = await api.get<DnsFailures>(`/dns-upstreams/failures${qs({ ...q })}`, s);
  return { items: arr(r.items), next: r.next || undefined, counts: r.counts ?? {}, missing: arr(r.missing) };
};

/** 한 노드에서 한 서버를 쓴 결과(앱 여럿을 합침) */
export interface NodeUse {
  node: string;
  upstream: string;
  /** 설정 목록에 없는 주소: 노드 자기 이름 확인 서버(server)가 풀린 것 */
  self: boolean;
  lastOK?: string;
  lastFailure?: string;
  lastKind?: string;
  rttMS?: number;
  failing: number;
  answered: number;
  failed: number;
}
const later = (a?: string, b?: string) => (!a ? b : !b ? a : Date.parse(a) >= Date.parse(b) ? a : b);
/**
 * 상태를 (노드, 서버)로 묶는다. known은 설정 목록에 있는 줄들(entryKey로 비교)이고, 그 밖의 주소는
 * 노드 자기 이름 확인 서버가 그 노드의 resolver로 풀린 것으로 본다. keep으로 테넌트 몫만 고를 수 있다.
 */
export function nodeUses(st: DnsStatus, known: string[], keep: (x: DnsStatusItem) => boolean = () => true): NodeUse[] {
  const ks = new Set(known.map(entryKey));
  const out = new Map<string, NodeUse>();
  for (const n of st.nodes)
    for (const x of n.items) {
      if (!keep(x)) continue;
      const k = `${n.node}\n${entryKey(x.upstream)}`;
      const u = out.get(k) ?? { node: n.node, upstream: x.upstream, self: !ks.has(entryKey(x.upstream)), failing: 0, answered: 0, failed: 0 };
      if (x.lastOK && later(u.lastOK, x.lastOK) === x.lastOK && x.lastOK !== u.lastOK) u.rttMS = x.rttMS;
      u.lastOK = later(u.lastOK, x.lastOK);
      if (later(u.lastFailure, x.lastFailure) === x.lastFailure && x.lastFailure) u.lastKind = x.lastKind;
      u.lastFailure = later(u.lastFailure, x.lastFailure);
      u.failing = Math.max(u.failing, x.failing);
      u.answered += x.answered;
      u.failed += x.failed;
      out.set(k, u);
    }
  return [...out.values()];
}

export type UseState = { tone: 'ok' | 'wa' | 'er' | 'un'; text: string };
/** 한 노드에서의 상태: 실패 중(연속 N회) · 정상 · 아직 안 씀 */
export const nodeState = (u?: NodeUse): UseState =>
  !u || (!u.answered && !u.failed) ? { tone: 'un', text: tr('아직 안 씀') } : u.failing > 0 ? { tone: 'er', text: tr('실패 중 · 연속 {failing}회', { failing: u.failing }) } : { tone: 'ok', text: tr('정상') };
/** 실제 목록 한 줄의 상태(노드를 합침): 정상 · 일부 노드 실패 node-b 3회 · 실패 중 12회 · 아직 안 씀 */
export function entryState(uses: NodeUse[]): UseState {
  const used = uses.filter((u) => u.answered || u.failed);
  if (!used.length) return { tone: 'un', text: tr('아직 안 씀') };
  const bad = used.filter((u) => u.failing > 0);
  if (!bad.length) return { tone: 'ok', text: tr('정상') };
  if (bad.length === used.length) return { tone: 'er', text: tr('실패 중 {p0}회', { p0: Math.max(...bad.map((u) => u.failing)) }) };
  return { tone: 'wa', text: tr('일부 노드 실패 {p0}', { p0: bad.map((u) => tr('{node} {failing}회', { node: nodeName(u.node), failing: u.failing })).join(', ') }) };
}
/** 실제 목록 줄(entry)에 해당하는 노드별 결과. server 줄은 노드 자기 주소로 풀린 것들 */
export const usesOf = (uses: NodeUse[], entry: string) => (entry === SERVER ? uses.filter((u) => u.self) : uses.filter((u) => !u.self && entryKey(u.upstream) === entryKey(entry)));
