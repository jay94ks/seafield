// SPDX-License-Identifier: Apache-2.0

// 인그레스 트리 목업 (docs/reference/web-api/61-ingress-tree.md). 캔버스 v2 TenantIngress · ClusterIngressRoutes의 자리로 채운다.
// 트리 모양은 sfcd Build를 줄여 흉내 낸다: 도메인 host → 아래 host → 포트 묶음 → 경로 뿌리 → 명시 경로 point → slot.
// 경로가 갈라지는 자리에서 생기는 지점은 만들지 않는다(목업이라 명시 point만).
import type { RawResponse } from '../client';
import type { IngressTreeView, TAddress, TEntry, TErrorRule, TMappable, TOwner, TPoint, TreeOp, TSlot, TTarget } from '../ingressTree';
import { parseAddr, addrText, STATIC_BODY_MAX, b64Bytes } from '../ingressTree';
import * as fx from './fixtures';

type Handler = (m: string[], body: Record<string, unknown>, query: URLSearchParams) => RawResponse | undefined;
interface Ctx {
  on: (method: string, pattern: string, h: Handler) => void;
  ok: (json: unknown, status?: number) => RawResponse;
  err: (status: number, code: string, message?: string) => RawResponse;
  user: () => fx.MockUser;
  canRead: (t: string) => boolean;
  canWrite: (t: string) => boolean;
  submit: (user: fx.MockUser, body: Record<string, unknown>, action: string, apply: () => { code: number; errorCode?: string } | void) => RawResponse;
  /** 그 테넌트에 있는 저장소 ID */
  registryExists: (t: string, id: string) => boolean;
}

const CLUSTER = '-';
type Slot = Omit<TSlot, 'at' | 'parent'>;
interface Book {
  revision: number;
  roots: Record<string, number>;
  points: Map<string, TPoint>;
  slots: Map<string, Slot>;
}

// sfcd shortID처럼 주소에서 정해지는 ID
const hash = (s: string) => {
  let h = 0x811c9dc5;
  for (let i = 0; i < s.length; i++) h = Math.imul(h ^ s.charCodeAt(i), 0x01000193) >>> 0;
  return h.toString(16).padStart(8, '0');
};
const portKey = (a: TAddress) => (a.ports?.length ? a.ports.join(',') : '');
const endpoint = (a: TAddress) => `${a.host}:${portKey(a)}`;
export const pointId = (kind: string, a: TAddress) => 'm-' + hash(kind === 'host' ? `host|${a.host}` : kind === 'port' ? `port|${endpoint(a)}` : `path|${endpoint(a)}|${a.path}`);
export const slotId = (a: TAddress, internal?: boolean, name?: string) => 's-' + hash(internal ? `internal|${a.host}|${name ?? ''}` : `${endpoint(a)}|${a.path}`);
const entryId = (t: TTarget) => 'e-' + hash([t.kind, t.tenant ?? '', t.name, t.service ?? '', String(t.port ?? 0)].join('|'));
const A = (s: string): TAddress => parseAddr(s).addr!;
const under = (h: string, d: string) => h === d || h.endsWith('.' + d);
const isPat = (seg: string) => /[*?[]/.test(seg);
const hostBase = (h: string) => {
  const l = h.split('.');
  let i = 0;
  while (i < l.length && isPat(l[i])) i++;
  return l.slice(i).join('.');
};
const scopeOf = (o: TOwner) => (o.kind === 'cluster' ? CLUSTER : o.tenant ?? CLUSTER);
const shop: TOwner = { kind: 'tenant', tenant: 'shop' };
const cluster: TOwner = { kind: 'cluster' };
const lab: TOwner = { kind: 'tenant', tenant: 'lab' };

function fixture(): Book {
  const b: Book = { revision: 412, roots: { [CLUSTER]: 398, shop: 412, lab: 377 }, points: new Map(), slots: new Map() };
  const pt = (kind: string, at: string, owner: TOwner, more: Partial<TPoint> = {}, rev = 400) => {
    const address = kind === 'host' ? { host: A(at).host, path: '/' } : A(at);
    const p: TPoint = { id: pointId(kind, address), kind, address, owner, revision: rev, ...more };
    b.points.set(p.id, p);
    return p;
  };
  const sl = (at: string, owner: TOwner, more: Partial<Slot> & { kind: string }, rev = 409) => {
    const address = A(at);
    const s: Slot = { id: slotId(address, more.internal, more.name), address, owner, entries: [], revision: rev, ...more };
    s.entries = s.entries.map((e) => ({ ...e, id: e.id || entryId(e.target) }));
    b.slots.set(s.id, s);
    return s;
  };
  const app = (name: string, service: string, port: number, extra: Partial<TEntry> = {}): TEntry => ({ id: '', target: { kind: 'app', tenant: 'shop', name, service, port }, ...extra });
  const auto = (by: string, revision = 409) => ({ by, revision });
  // 클러스터 도메인
  pt('host', 'shop.example', cluster, { domain: true, certificates: [{ host: 'shop.example' }] }, 120);
  pt('host', 'sfc.example.com', cluster, { domain: true, certificates: [{ host: 'sfc.example.com' }] }, 98);
  pt('host', 'm.shop.example', shop, {}, 301); // 위임
  pt('host', 'api.shop.example', shop, { pending: true }, 411); // 요청
  pt('host', 'beta.shop.example', lab, { pending: true }, 396);
  sl('sfc.example.com/', cluster, { kind: 'balance', entries: [{ id: '', target: { kind: 'cluster-app', name: 'web', port: 8080 } }] }, 98);
  sl('m.shop.example/', shop, { kind: 'balance', entries: [app('php-shop', 'web', 8080)], auto: auto('app/php-shop', 301) }, 301);
  // 테넌트 도메인
  pt('host', 'shop.example.com', shop, { domain: true, aliases: ['www'], certificates: [{ host: 'shop.example.com' }, { host: 'www.shop.example.com' }], disabled: { hold: 503 } }, 200);
  pt('host', 'shop.internal', shop, { domain: true }, 150);
  pt('host', 'lab.example.net', lab, { domain: true }, 360);
  pt('port', 'shop.example.com:8443', shop, { ports: [{ number: 8443, secured: true }] }, 300);
  pt('path', 'shop.example.com/.well-known/acme-challenge', shop, { reserved: true, routable: { kind: 'acme/challenge:v1', resolved: 'acme/challenge:v1' }, auto: { by: 'acme' } }, 210);
  const html = sl('shop.example.com', shop, { kind: 'static', internal: true, name: 'maintenance-html', static: { status: 503, contentType: 'text/html', body: btoa('<h1>maintenance</h1>'.padEnd(3100, ' ')) } }, 405);
  const json = sl('shop.example.com', shop, { kind: 'static', internal: true, name: 'error-json', static: { status: 503, contentType: 'application/json', body: btoa('{"error":"maintenance"}') } }, 405);
  pt('path', 'shop.example.com/api', shop, { pinned: true, errors: [{ match: ['5xx'], types: [{ media: 'application/json', to: json.id }, { media: 'text/html', to: html.id, status: 503 }] }] }, 406);
  sl('shop.example.com:8443/', shop, { kind: 'balance', entries: [app('admin-panel', 'admin', 8081)], auto: auto('app/admin-panel', 300) }, 300);
  sl('shop.example.com/api/v1', shop, { kind: 'balance', rotation: { method: 'weighted' }, limits: { timeoutMS: 30000, bodyBytes: 8 << 20, requests: 64 }, entries: [app('shop-api', 'api', 9000, { weight: 90, auto: auto('app/shop-api') }), app('shop-api-next', 'api', 9000, { weight: 10 })], auto: auto('app/shop-api') });
  sl('shop.example.com/api/v2', shop, { kind: 'balance', off: true, entries: [app('shop-api-next', 'api', 9000, { auto: auto('app/shop-api-next', 402) })], auto: auto('app/shop-api-next', 402) }, 402);
  sl('shop.example.com/api/v?', shop, { kind: 'redirect', redirect: { to: '/api/v2{rest}', status: 308 } }, 407);
  sl('shop.example.com/admin', shop, { kind: 'balance', entries: [{ id: '', target: { kind: 'standalone', tenant: 'shop', name: 'report-cron', port: 8080 } }] }, 408);
  sl('shop.example.com/', shop, { kind: 'balance', entries: [app('php-shop', 'web', 8080, { auto: auto('app/php-shop', 410) })], auto: auto('app/php-shop', 410) }, 410);
  sl('old.shop.example.com/', shop, { kind: 'balance', entries: [], auto: auto('app/legacy-mailer', 280) }, 280);
  sl('lab.example.net/', lab, { kind: 'balance', entries: [{ id: '', target: { kind: 'app', tenant: 'lab', name: 'notebook', service: 'web', port: 8888 } }] }, 377);
  return b;
}
let book = fixture();
/** 시험이 처음 상태로 되돌린다 */
export const resetIngressTree = () => void (book = fixture());

// ── 보기 ──
function viewOf(b: Book, scope: string): { points: TPoint[]; slots: Slot[] } {
  const points = [...b.points.values()];
  const slots = [...b.slots.values()];
  if (scope === CLUSTER) return { points, slots };
  const mine = (a: TAddress, o: TOwner) => o.tenant === scope && !!a;
  const holds = (d: TPoint) => points.some((p) => p.owner.tenant === scope && under(p.address.host, d.address.host)) || slots.some((s) => s.owner.tenant === scope && under(hostBase(s.address.host), d.address.host));
  return { points: points.filter((p) => mine(p.address, p.owner) || (p.domain && holds(p))), slots: slots.filter((s) => mine(s.address, s.owner)) };
}
function build(points: TPoint[], slots: Slot[]): Pick<IngressTreeView, 'mappables' | 'slots' | 'domains' | 'orphans'> {
  const nodes = new Map<string, TMappable>();
  const pts = new Map(points.map((p) => [p.id, p]));
  const node = (kind: string, address: TAddress, parent?: string) => {
    const id = pointId(kind, address);
    let n = nodes.get(id);
    if (!n) {
      n = { id, kind, address, at: addrText(address), ...(parent ? { parent } : {}), ...(pts.has(id) ? { point: pts.get(id) } : {}) };
      nodes.set(id, n);
    }
    return n;
  };
  const domains = points.filter((p) => p.kind === 'host' && p.domain).map((p) => p.address.host).sort((a, b) => b.length - a.length);
  const domainOf = (h: string) => domains.find((d) => under(h, d));
  const parentOf = new Map<string, string>();
  const orphans: string[] = [];
  const hostNode = (h: string) => {
    const d = domainOf(h)!;
    const dn = node('host', { host: d, path: '/' });
    return h === d ? dn : node('host', { host: h, path: '/' }, dn.id);
  };
  for (const d of domains) hostNode(d);
  for (const p of points) if (p.kind === 'host' && !p.domain && domainOf(p.address.host)) hostNode(p.address.host);
  // 포트 묶음과 경로 뿌리
  const pathRoot = (a: TAddress) => {
    const h = hostNode(a.host);
    const group = { host: a.host, ...(a.ports?.length ? { ports: a.ports } : {}), path: '/' };
    const pn = node('port', group, h.id);
    const rn = node('path', group, pn.id);
    return rn;
  };
  const pathPoints = points.filter((p) => p.kind === 'path' && domainOf(p.address.host)).sort((a, b) => a.address.path.length - b.address.path.length);
  const deepest = (a: TAddress) => {
    let best = pathRoot(a);
    for (const p of pathPoints) if (endpoint(p.address) === endpoint(a) && (a.path === p.address.path || a.path.startsWith(p.address.path + '/'))) best = node('path', p.address, best.id);
    return best;
  };
  for (const p of points) if (p.kind === 'port' && domainOf(p.address.host)) pathRoot(p.address);
  for (const p of pathPoints) deepest(p.address);
  for (const s of [...slots].sort((a, b) => a.address.path.length - b.address.path.length)) {
    if (s.internal) continue;
    const base = hostBase(s.address.host);
    if (!domainOf(base)) {
      orphans.push(s.id);
      continue;
    }
    if (s.address.host !== base) {
      const hn = hostNode(base);
      if (s.address.host.split('.')[0] === '*' && s.address.host.split('.').length - 1 === base.split('.').length) hn.wildcard = s.id;
      else hn.patterns = [...(hn.patterns ?? []), s.id];
      parentOf.set(s.id, hn.id);
      continue;
    }
    const segs = s.address.path.split('/').filter(Boolean);
    const last = segs[segs.length - 1] ?? '';
    if (isPat(last)) {
      const dir = { ...s.address, path: '/' + segs.slice(0, -1).join('/') };
      const pn = dir.path === '/' ? pathRoot(dir) : deepest(dir).address.path === dir.path ? deepest(dir) : node('path', dir, deepest(dir).id);
      if (last === '*') pn.wildcard = s.id;
      else pn.patterns = [...(pn.patterns ?? []), s.id];
      parentOf.set(s.id, pn.id);
      continue;
    }
    const pn = deepest(s.address);
    if (pn.address.path === s.address.path) pn.wildcard = s.id;
    parentOf.set(s.id, pn.id);
  }
  // 접는 지점: 다른 묶음이 없는 기본 포트 묶음, slot이 붙지 않은 경로 뿌리
  const ports = new Map<string, number>();
  for (const n of nodes.values()) if (n.kind === 'port' && n.parent) ports.set(n.parent, (ports.get(n.parent) ?? 0) + 1);
  for (const n of nodes.values()) {
    if (n.point) continue;
    if (n.kind === 'port' && !n.address.ports?.length && ports.get(n.parent!) === 1) n.implicit = true;
    if (n.kind === 'path' && n.address.path === '/' && !n.wildcard && !n.patterns?.length) n.implicit = true;
  }
  const dmap: Record<string, string> = {};
  for (const d of domains) dmap[d] = pointId('host', { host: d, path: '/' });
  const sortedNodes = [...nodes.values()].sort((a, b) => a.id.localeCompare(b.id));
  return {
    mappables: sortedNodes,
    slots: [...slots].sort((a, b) => a.id.localeCompare(b.id)).map((s) => ({ ...s, at: addrText(s.address), ...(parentOf.has(s.id) ? { parent: parentOf.get(s.id) } : {}) })),
    domains: dmap,
    orphans: orphans.sort(),
  };
}
export function treeView(scope: string): IngressTreeView {
  const v = viewOf(book, scope);
  return { revision: book.revision, root: book.roots[scope] ?? 0, ...build(v.points, v.slots), asOf: new Date().toISOString() };
}

// ── op 적용 ──
class Refusal {
  constructor(
    readonly code: string,
    readonly at: string,
    readonly why: string,
  ) {}
}
const refuse = (code: string, at: string, why: string): never => {
  throw new Refusal(code, at, why);
};
const clone = (b: Book): Book => ({ revision: b.revision, roots: { ...b.roots }, points: new Map([...b.points].map(([k, v]) => [k, structuredClone(v)])), slots: new Map([...b.slots].map(([k, v]) => [k, structuredClone(v)])) });
interface Actor {
  scope: string;
  admin: boolean;
}
const ownerOfActor = (a: Actor): TOwner => (a.scope === CLUSTER ? cluster : { kind: 'tenant', tenant: a.scope });
const allowed = (a: Actor, o: TOwner) => a.admin && a.scope === CLUSTER ? true : o.kind === 'tenant' && o.tenant === a.scope;
/** 주소를 덮는 가장 깊은 host point의 주인 (승인 대기는 빼고) */
function ownerAt(b: Book, addr: TAddress): { owner?: TOwner; reserved: boolean } {
  let best: TPoint | undefined;
  let reserved = false;
  for (const p of b.points.values()) {
    if (p.pending) continue;
    if (p.kind === 'host' && under(hostBase(addr.host), p.address.host)) {
      if (!best || p.address.host.length > best.address.host.length) best = p;
    }
    if (p.reserved && p.kind === 'path' && endpoint(p.address) === endpoint(addr) && (addr.path === p.address.path || addr.path.startsWith(p.address.path + '/'))) reserved = true;
  }
  return { owner: best?.owner, reserved };
}
function addr(op: TreeOp): TAddress {
  const r = parseAddr(op.address ?? '');
  if (!r.addr) refuse('INGRESS_TREE_INVALID', op.address ?? '', `address: ${r.error}`);
  return r.addr!;
}
function slotOf(b: Book, op: TreeOp): Slot {
  if (op.slot) return b.slots.get(op.slot) ?? refuse('INGRESS_SLOT_UNKNOWN', op.slot, 'no such slot');
  const a = addr(op);
  return b.slots.get(slotId(a)) ?? refuse('INGRESS_SLOT_UNKNOWN', addrText(a), 'no slot here');
}
const val = (op: TreeOp) => (op.value ?? {}) as Record<string, unknown>;
function guardAuto(s: Slot) {
  if (s.auto) refuse('INGRESS_AUTO_OWNED', addrText(s.address), `built by ${s.auto.by}: change its definition`);
}
function mayWrite(b: Book, a: Actor, at: TAddress) {
  const { owner, reserved } = ownerAt(b, at);
  if (!owner) refuse('INGRESS_DOMAIN_UNKNOWN', addrText(at), 'no registered domain covers the host');
  if (reserved) refuse('INGRESS_MAPPABLE_RESERVED', addrText(at), 'a reserved place covers the address');
  if (!allowed(a, owner!) && !(owner!.kind === 'cluster' && a.scope === CLUSTER)) refuse('INGRESS_NOT_OWNER', addrText(at), 'not the owner');
}
function entriesOf(v: unknown): TEntry[] {
  return (Array.isArray(v) ? v : []).map((e: Record<string, unknown>) => {
    const target = e.target as TTarget;
    if (!target?.kind || !target.name) refuse('INGRESS_TREE_INVALID', '', 'entry target: kind and name');
    return { id: entryId(target), target, ...(e.weight ? { weight: Number(e.weight) } : {}), ...(e.off ? { off: true } : {}) };
  });
}
const ROUTABLES = ['ingress/host:v1', 'ingress/path:v1', 'registry/forward:v1', 'acme/challenge:v1'];
function applyOps(b: Book, a: Actor, ops: TreeOp[]): { changed: string[]; warnings: string[] } {
  const changed = new Set<string>();
  const warnings: string[] = [];
  const rev = b.revision + 1;
  const setSlot = (s: Slot) => (b.slots.set(s.id, { ...s, revision: rev }), changed.add(s.id));
  const setPoint = (p: TPoint) => (b.points.set(p.id, { ...p, revision: rev }), changed.add(p.id));
  const pointAt = (op: TreeOp, kind: string, create: boolean): TPoint => {
    const at = addr(op);
    const address = kind === 'host' ? { host: at.host, path: '/' } : at;
    const id = pointId(kind, address);
    const cur = b.points.get(id);
    if (cur) return cur;
    if (!create) refuse('INGRESS_SLOT_UNKNOWN', addrText(at), 'no point here');
    const { owner } = ownerAt(b, at);
    if (!owner) refuse('INGRESS_DOMAIN_UNKNOWN', addrText(at), 'no registered domain covers the host');
    return { id, kind, address, owner: owner! };
  };
  for (const op of ops) {
    const v = val(op);
    switch (op.op) {
      case 'slot-add':
      case 'slot-update': {
        // sfcd처럼 slot ID가 오면 그 자리, 아니면 주소로 찾는다
        const bySlot = op.slot ? b.slots.get(op.slot) : undefined;
        if (op.slot && !bySlot) refuse('INGRESS_SLOT_UNKNOWN', op.slot, 'no such slot');
        const at = bySlot ? bySlot.address : addr(op);
        const internal = bySlot ? !!bySlot.internal : !!v.internal;
        const id = bySlot ? bySlot.id : slotId(at, internal, v.name as string | undefined);
        const cur = b.slots.get(id);
        if (op.op === 'slot-add' && cur) refuse('INGRESS_SLOT_TAKEN', addrText(at), 'a slot is already here');
        if (op.op === 'slot-update' && !cur) refuse('INGRESS_SLOT_UNKNOWN', addrText(at), 'no slot here');
        if (cur) guardAuto(cur);
        mayWrite(b, a, at);
        const kind = String(v.kind ?? '');
        if (!['balance', 'static', 'redirect'].includes(kind)) refuse('INGRESS_TREE_INVALID', addrText(at), `slot kind ${kind}`);
        if (cur && cur.kind !== kind) refuse('INGRESS_OP_NOT_ALLOWED', addrText(at), `a ${cur.kind} slot cannot become ${kind}: remove it and add it again`);
        if (kind === 'redirect' && !(v.redirect as { to?: string })?.to) refuse('INGRESS_TREE_INVALID', addrText(at), 'redirect: to');
        if (kind === 'static' && !(v.static as { status?: number })?.status) refuse('INGRESS_TREE_INVALID', addrText(at), 'static: status');
        // 재검사 시간(#1510): 0·생략은 기본 180초, 10~300, balance만
        const recheck = Number(v.recheck ?? 0);
        if (recheck && kind !== 'balance') refuse('INGRESS_TREE_INVALID', addrText(at), 'recheck is for balance slots only');
        if (recheck && !(Number.isInteger(recheck) && recheck >= 10 && recheck <= 300)) refuse('INGRESS_TREE_INVALID', addrText(at), 'recheck: 10 to 300 seconds');
        const s: Slot = {
          id,
          address: at,
          owner: ownerOfActor(a),
          kind,
          ...(internal ? { internal: true, name: (v.name ?? cur?.name) as string } : {}),
          off: cur?.off ?? !!v.off,
          entries: cur ? cur.entries : entriesOf(v.entries),
          ...(v.rotation ? { rotation: v.rotation as Slot['rotation'] } : {}),
          ...(recheck ? { recheck } : {}),
          ...(v.limits ? { limits: v.limits as Slot['limits'] } : {}),
          ...(v.static ? { static: v.static as Slot['static'] } : {}),
          ...(v.redirect ? { redirect: v.redirect as Slot['redirect'] } : {}),
          ...(cur?.errors ? { errors: cur.errors } : {}),
          revision: rev,
        };
        setSlot(s);
        break;
      }
      case 'slot-remove': {
        const s = slotOf(b, op);
        guardAuto(s);
        if (!allowed(a, s.owner)) refuse('INGRESS_NOT_OWNER', addrText(s.address), 'not the owner');
        const by = [...b.slots.values(), ...b.points.values()].find((x) => x.errors?.some((r) => r.to === s.id || r.types?.some((t) => t.to === s.id)));
        if (by) refuse('INGRESS_SLOT_IN_USE', addrText(s.address), `error rule of ${addrText(by.address)} sends here`);
        b.slots.delete(s.id);
        changed.add(s.id);
        break;
      }
      case 'entry-add':
      case 'entry-update':
      case 'entry-remove': {
        const s = structuredClone(slotOf(b, op));
        if (s.kind !== 'balance') refuse('INGRESS_OP_NOT_ALLOWED', addrText(s.address), `${op.op} on a ${s.kind} slot`);
        guardAuto(s);
        if (!allowed(a, s.owner)) refuse('INGRESS_NOT_OWNER', addrText(s.address), 'not the owner');
        if (op.op === 'entry-remove') s.entries = s.entries.filter((e) => e.id !== op.entry);
        else {
          const [e] = entriesOf([v]);
          const i = s.entries.findIndex((x) => x.id === e.id);
          if (op.op === 'entry-add' && i >= 0) refuse('INGRESS_SLOT_TAKEN', addrText(s.address), 'entry exists');
          if (i >= 0) s.entries[i] = { ...s.entries[i], ...e };
          else s.entries.push(e);
        }
        setSlot(s);
        break;
      }
      case 'enable': {
        if (v.kind) {
          const p = pointAt(op, String(v.kind), true);
          if (!allowed(a, p.owner)) refuse('INGRESS_NOT_OWNER', op.address ?? '', 'not the owner');
          setPoint({ ...p, off: v.on ? undefined : true });
          break;
        }
        const s = structuredClone(slotOf(b, op));
        if (!allowed(a, s.owner) && !(a.scope === CLUSTER && a.admin)) refuse('INGRESS_NOT_OWNER', addrText(s.address), 'not the owner');
        if (!op.entry) s.off = v.on ? undefined : true;
        else {
          const e = s.entries.find((x) => x.id === op.entry) ?? refuse('INGRESS_SLOT_UNKNOWN', addrText(s.address), `no entry ${op.entry}`);
          e.off = v.on ? undefined : true;
        }
        setSlot(s);
        break;
      }
      case 'switch': {
        const s = structuredClone(slotOf(b, op));
        const offs = (v.off as string[]) ?? [];
        const ons = (v.on as string[]) ?? [];
        for (const id of [...offs, ...ons]) if (!s.entries.some((e) => e.id === id)) refuse('INGRESS_SLOT_UNKNOWN', addrText(s.address), `no entry ${id}`);
        for (const e of s.entries) {
          if (offs.includes(e.id)) e.off = true;
          if (ons.includes(e.id)) e.off = undefined;
        }
        setSlot(s);
        break;
      }
      case 'disabled-set': {
        const d = v.disabled as Slot['disabled'];
        if (v.kind) setPoint({ ...pointAt(op, String(v.kind), true), disabled: d });
        else setSlot({ ...structuredClone(slotOf(b, op)), disabled: d });
        break;
      }
      case 'pin':
      case 'unpin': {
        const p = pointAt(op, String(v.kind ?? 'path'), op.op === 'pin');
        if (!allowed(a, p.owner)) refuse('INGRESS_NOT_OWNER', op.address ?? '', 'not the owner');
        setPoint({ ...p, pinned: op.op === 'pin' ? true : undefined });
        break;
      }
      case 'routable-set': {
        const r = v.routable as { kind: string; config?: Record<string, unknown> } | undefined;
        const p = pointAt(op, String(v.kind ?? 'host'), true);
        if (!allowed(a, p.owner)) refuse('INGRESS_NOT_OWNER', op.address ?? '', 'not the owner');
        if (!r) {
          setPoint({ ...p, routable: undefined });
          break;
        }
        const resolved = r.kind.includes(':') ? r.kind : `${r.kind}:v1`;
        if (!ROUTABLES.includes(resolved)) refuse('INGRESS_ROUTABLE_UNKNOWN', op.address ?? '', `kind ${r.kind}`);
        if (resolved.startsWith('registry/')) {
          const cfg = r.config ?? {};
          const t = String(cfg.tenant ?? cfg.Tenant ?? '');
          const id = String(cfg.registry ?? cfg.Registry ?? '');
          if ((t || CLUSTER) !== a.scope) refuse('INGRESS_NOT_OWNER', op.address ?? '', 'the registry is in another scope');
          if (!registryExists(t, id)) refuse('INGRESS_REGISTRY_UNKNOWN', op.address ?? '', `registry ${id}`);
          if (p.address.path !== '/') refuse('INGRESS_REGISTRY_PLACE', op.address ?? '', 'the whole path of the authority host');
        }
        setPoint({ ...p, routable: { kind: r.kind, resolved, ...(r.config ? { config: r.config } : {}) } });
        break;
      }
      case 'domain-add': {
        if (!a.admin || a.scope !== CLUSTER) refuse('INGRESS_NOT_OWNER', op.address ?? '', 'only a cluster manager adds a domain');
        const at = addr(op);
        const id = pointId('host', at);
        if (b.points.get(id)?.domain) refuse('INGRESS_SLOT_TAKEN', at.host, 'domain exists');
        if (ownerAt(b, at).owner) refuse('INGRESS_HOST_CONFLICT', at.host, 'under a registered domain: request or delegate it');
        setPoint({ id, kind: 'host', address: { host: at.host, path: '/' }, owner: ((v.owner as TOwner)?.kind ? (v.owner as TOwner) : cluster), domain: true });
        break;
      }
      case 'domain-request': {
        if (a.scope === CLUSTER) refuse('INGRESS_NOT_OWNER', op.address ?? '', 'a tenant requests a host');
        const at = addr(op);
        const id = pointId('host', at);
        if (b.points.has(id)) refuse('INGRESS_SLOT_TAKEN', at.host, 'already mapped or requested');
        const { owner } = ownerAt(b, at);
        if (!owner) refuse('INGRESS_DOMAIN_UNKNOWN', at.host, 'no registered domain covers the host');
        if (owner!.kind !== 'cluster') refuse('INGRESS_HOST_CONFLICT', at.host, `owned by tenant ${owner!.tenant}`);
        setPoint({ id, kind: 'host', address: { host: at.host, path: '/' }, owner: ownerOfActor(a), pending: true });
        break;
      }
      case 'domain-approve':
      case 'domain-reject': {
        if (!a.admin || a.scope !== CLUSTER) refuse('INGRESS_NOT_OWNER', op.address ?? '', 'only a cluster manager decides');
        const at = addr(op);
        const p = b.points.get(pointId('host', at));
        if (!p?.pending) refuse('INGRESS_SLOT_UNKNOWN', at.host, 'no pending request');
        if (op.op === 'domain-reject') {
          b.points.delete(p!.id);
          changed.add(p!.id);
        } else setPoint({ ...p!, pending: undefined });
        break;
      }
      case 'domain-remove': {
        if (!a.admin || a.scope !== CLUSTER) refuse('INGRESS_NOT_OWNER', op.address ?? '', 'only a cluster manager removes a domain');
        const at = addr(op);
        const p = b.points.get(pointId('host', at));
        if (!p?.domain) refuse('INGRESS_SLOT_UNKNOWN', at.host, 'no such domain');
        const s = [...b.slots.values()].find((x) => under(hostBase(x.address.host), at.host));
        if (s) refuse('INGRESS_SLOT_IN_USE', addrText(s.address), 'slots remain under the domain');
        for (const x of [...b.points.values()]) if (under(x.address.host, at.host)) (b.points.delete(x.id), changed.add(x.id));
        break;
      }
      case 'delegate': {
        const p = pointAt(op, String(v.kind ?? 'host'), true);
        if (!allowed(a, p.owner)) refuse('INGRESS_NOT_OWNER', op.address ?? '', 'only the owner delegates');
        setPoint({ ...p, owner: v.owner as TOwner });
        break;
      }
      case 'minimal-errors-set': {
        const p = pointAt(op, 'port', true);
        if (!allowed(a, p.owner)) refuse('INGRESS_NOT_OWNER', op.address ?? '', 'not the owner');
        setPoint({ ...p, minimalErrors: v.on ? true : undefined });
        break;
      }
      case 'error-add':
      case 'error-remove': {
        const cur = structuredClone(slotOf(b, op));
        guardAuto(cur);
        const rules = [...(cur.errors ?? [])];
        if (op.op === 'error-add') {
          const r = v.rule as TErrorRule;
          if (!r?.to && !r?.types?.some((t) => t.to)) refuse('INGRESS_TREE_INVALID', op.slot ?? '', 'error rule sends nowhere');
          rules.push(r);
        } else {
          const i = Number(v.index ?? -1);
          if (i < 0 || i >= rules.length) refuse('INGRESS_SLOT_UNKNOWN', op.slot ?? '', `no error rule ${i}`);
          rules.splice(i, 1);
        }
        setSlot({ ...cur, errors: rules.length ? rules : undefined });
        break;
      }
      default:
        refuse('INGRESS_OP_NOT_ALLOWED', op.address ?? op.slot ?? '', `unknown op "${op.op}"`);
    }
  }
  b.revision = rev;
  for (const id of changed) {
    const r = b.points.get(id) ?? b.slots.get(id);
    if (r) b.roots[scopeOf(r.owner)] = rev;
  }
  if (!changed.size) warnings.push('nothing changed');
  return { changed: [...changed].sort(), warnings };
}
let registryExists: Ctx['registryExists'] = (t, id) => fx.registries.some((r) => r.tenant === t && r.id === id);

type Plan = { ok: true; next: Book; changed: string[]; warnings: string[] } | { ok: false; code: string; at: string; why: string };
function plan(scope: string, admin: boolean, ops: TreeOp[], expected: number | undefined, slot?: string): Plan {
  const next = clone(book);
  try {
    if (slot) {
      const s = book.slots.get(slot);
      if (!s) refuse('INGRESS_SLOT_UNKNOWN', slot, 'no such slot');
      if (ops.some((o) => !['enable', 'switch', 'disabled-set'].includes(o.op))) refuse('INGRESS_OP_NOT_ALLOWED', slot, 'slot control takes enable, switch and disabled-set');
      if (ops.some((o) => (o.slot && o.slot !== slot) || (!o.slot && o.address && slotId(parseAddr(o.address).addr ?? { host: '', path: '/' }) !== slot))) refuse('INGRESS_OP_NOT_ALLOWED', slot, 'ops on another slot');
      if (expected !== undefined && expected !== s!.revision) refuse('INGRESS_REVISION_STALE', slot, 'stale');
      ops = ops.map((o) => ({ ...o, slot }));
    } else if (expected !== undefined && expected !== (book.roots[scope] ?? 0)) refuse('INGRESS_REVISION_STALE', scope, 'stale');
    const r = applyOps(next, { scope, admin }, ops);
    return { ok: true, next, ...r };
  } catch (e) {
    if (e instanceof Refusal) return { ok: false, code: e.code, at: e.at, why: e.why };
    throw e;
  }
}

export function registerIngressTree(ctx: Ctx) {
  const { on, ok, err, user, submit } = ctx;
  registryExists = ctx.registryExists;
  const scopeOk = (scope: string, write: boolean) => (scope === CLUSTER ? user().systemAdmin : write ? ctx.canWrite(scope) : ctx.canRead(scope));
  const opsOf = (b: Record<string, unknown>): TreeOp[] | RawResponse => {
    const ops = Array.isArray(b.ops) ? (b.ops as TreeOp[]) : [];
    if (!ops.length || ops.length > 256) return err(422, 'invalid', 'ops: 1 to 256 ops');
    for (const o of ops) {
      const s = (o.value as { static?: { body?: string } } | undefined)?.static;
      if ((o.op === 'slot-add' || o.op === 'slot-update') && b64Bytes(s?.body) > STATIC_BODY_MAX) return err(422, 'invalid', 'a static body is at most 46 KiB for now');
    }
    return ops;
  };
  const read = (scope: string) => {
    if (!scopeOk(scope, false)) return err(403, 'denied', scope === CLUSTER ? '시스템 관리자만 봅니다.' : '이 테넌트를 볼 권한이 없습니다.');
    return ok(treeView(scope));
  };
  const doPlan = (scope: string, b: Record<string, unknown>) => {
    if (!scopeOk(scope, true)) return err(403, 'denied', '바꿀 권한이 없습니다.');
    const ops = opsOf(b);
    if (!Array.isArray(ops)) return ops;
    const p = plan(scope, user().systemAdmin, ops, b.expected ? Number(b.expected) : undefined, b.slot as string | undefined);
    return ok(p.ok ? { revision: p.next.revision, changed: p.changed, warnings: p.warnings } : { changed: [], warnings: [], code: p.code, at: p.at, why: p.why });
  };
  const doChange = (scope: string, b: Record<string, unknown>, slot?: string) => {
    if (!scopeOk(scope, true)) return err(403, 'denied', '바꿀 권한이 없습니다.');
    const ops = opsOf(b);
    if (!Array.isArray(ops)) return ops;
    if (slot && !book.slots.has(slot)) return err(404, 'not-found', 'no such slot');
    const expected = b.expected ? Number(b.expected) : slot ? book.slots.get(slot)!.revision : (book.roots[scope] ?? 0);
    const p = plan(scope, user().systemAdmin, ops, expected, slot);
    if (!p.ok) return err(p.code === 'INGRESS_REVISION_STALE' ? 409 : 422, p.code, p.at ? `${p.at}: ${p.why}` : p.why);
    return submit(user(), { ...b, tenant: scope === CLUSTER ? undefined : scope, target: slot ? `ingress/${scope}/${slot}` : `ingress/${scope}` }, slot ? 'ingress-slot-control' : 'ingress-tree-change', () => {
      const again = plan(scope, user().systemAdmin, ops, expected, slot);
      if (!again.ok) return { code: 1 };
      book = again.next;
    });
  };
  on('GET', '/cluster/ingress/tree', () => read(CLUSTER));
  on('GET', '/t/:t/ingress/tree', (m) => read(m[0]));
  on('POST', '/cluster/ingress/tree/plan', (_m, b) => doPlan(CLUSTER, b));
  on('POST', '/t/:t/ingress/tree/plan', (m, b) => doPlan(m[0], b));
  on('POST', '/cluster/ingress/tree/changes', (_m, b) => doChange(CLUSTER, b));
  on('POST', '/t/:t/ingress/tree/changes', (m, b) => doChange(m[0], b));
  on('POST', '/cluster/ingress/slots/:id/control', (m, b) => doChange(CLUSTER, b, m[0]));
  on('POST', '/t/:t/ingress/slots/:id/control', (m, b) => doChange(m[0], b, m[1]));

  // 노드별 임시 정지 (#1235): op도 Raft도 없이 노드가 바로 답한다. node-c는 닿지 않는다
  const NODES = ['node-a', 'node-b', 'node-c'];
  const now = () => Math.floor(Date.now() / 1000);
  if (!holdsSeeded) {
    holdsSeeded = true;
    const first = [...book.slots.values()].find((x) => x.owner.tenant === 'shop');
    if (first) holdList.push({ node: 'node-a', slot: first.id, by: 'bob', at: now() - 600, until: now() + 47 * 60, reason: '침입 의심' });
  }
  const visible = (slot: string) => {
    const x = book.slots.get(slot);
    return !!x && (user().systemAdmin || (!!x.owner.tenant && ctx.canWrite(x.owner.tenant)));
  };
  const holdsView = (nodes: string[]) => {
    const t = now();
    for (let i = holdList.length - 1; i >= 0; i--) if (holdList[i].until <= t) holdList.splice(i, 1);
    const items = holdList.filter((h) => nodes.includes(h.node) && visible(h.slot));
    return {
      items,
      states: items.filter((h) => !h.entry).map((h) => ({ node: h.node, slot: h.slot, state: 'held' })),
      nodes: nodes.map((n) => (n === 'node-c' ? { node: n, error: 'unreachable' } : { node: n, tree: book.revision })),
    };
  };
  on('GET', '/ingress/holds', (_m, _b, q) => ok(holdsView(q.get('node') ? [q.get('node')!] : NODES)));
  on('POST', '/nodes/:node/ingress-holds', (m, b) => {
    const node = m[0];
    if (node === 'node-c' || !NODES.includes(node)) return err(503, 'INGRESS_HOLD_UNAVAILABLE', "the node's ingress cannot take the hold now");
    const slot = String(b.slot ?? '');
    if (!book.slots.has(slot)) return err(404, 'INGRESS_SLOT_UNKNOWN', 'the ingress tree has no such slot or entry');
    if (!visible(slot)) return err(403, 'INGRESS_NOT_OWNER', 'the session may not hold this slot');
    const entry = b.entry ? String(b.entry) : undefined;
    const i = holdList.findIndex((h) => h.node === node && h.slot === slot && h.entry === entry);
    if (b.hold === true) {
      const until = Number(b.until);
      if (!(until > now()) || until > now() + 86400) return err(422, 'INGRESS_HOLD_EXPIRY', 'until must be in the future and at most a day ahead');
      const h = { node, slot, ...(entry ? { entry } : {}), by: user().username, at: now(), until, ...(b.reason ? { reason: String(b.reason) } : {}) };
      if (i >= 0) holdList[i] = h;
      else holdList.push(h);
    } else if (b.hold === false) {
      if (i >= 0) holdList.splice(i, 1);
    } else return err(422, 'invalid', 'slot and hold are required; hold true needs until');
    return ok(holdsView([node]));
  });
}
type MockHold = { node: string; slot: string; entry?: string; by: string; at: number; until: number; reason?: string };
const holdList: MockHold[] = [];
let holdsSeeded = false;

/** 시험용: 미리 보고 맞으면 적용한다 */
export function mockTreeChange(scope: string, admin: boolean, ops: TreeOp[], slot?: string) {
  const p = plan(scope, admin, ops, undefined, slot);
  if (p.ok) book = p.next;
  return p.ok ? { changed: p.changed, warnings: p.warnings } : { code: p.code, at: p.at, why: p.why };
}
