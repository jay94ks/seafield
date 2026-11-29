// SPDX-License-Identifier: Apache-2.0

// 목업: 외부 이름 확인 서버 단계 설정 (UI-52U, #1027 internal/web/server/dns_upstreams.go). 클러스터·테넌트 기록은 여기,
// 앱 단계는 app.yaml x-sfc.dns를 흉내 낸 고정 값(읽기만). 검사는 sfcd처럼 revision이 다르면 409, 받지 않는 항목은 422.
import type { RawResponse } from '../client';
import { checkDeny, checkUpstream, coveringDeny, entryKey, joinEntry, parseEntry, DEFAULT_KEEP, keepHours, SERVER, type DnsFrom, type DnsSourced, type DnsRemoved, type DnsUpstreamsView } from '../dnsUpstreams';
import * as fx from './fixtures';

type Applied = { code: number; errorCode?: string } | void;
interface Ctx {
  on: (method: string, pattern: string, h: (m: string[], body: Record<string, unknown>, q: URLSearchParams) => RawResponse) => void;
  ok: (json: unknown, status?: number) => RawResponse;
  err: (status: number, code: string, message?: string) => RawResponse;
  user: () => fx.MockUser;
  /** 테넌트를 볼 수 있는지(없으면 403을 던짐). 돌려주는 값: 관리 권한 */
  tenant: (u: fx.MockUser, t: string) => boolean;
  submit: (user: fx.MockUser, body: Record<string, unknown>, action: string, apply: () => Applied) => RawResponse;
}

interface Rec {
  revision: number;
  upstreams: string[];
  deny: string[];
}
const st = {
  cluster: { revision: 6, upstreams: [SERVER, '1.1.1.1:53', '192.168.1.53:53', '[2606:4700:4700::1111]:53'], deny: ['8.8.8.8'] } as Rec,
  failureKeep: DEFAULT_KEEP,
  tenants: new Map<string, Rec>([['shop', { revision: 3, upstreams: ['9.9.9.9:53', '1.0.0.1:53'], deny: ['192.168.1.53'] }]]),
  /** 앱 x-sfc.dns (배포로만 바뀜) */
  apps: new Map<string, { upstreams: string[]; deny: string[] }>([
    ['shop/mysql', { upstreams: ['208.67.222.222:53'], deny: ['1.0.0.1'] }],
    ['shop/worker-batch', { upstreams: [], deny: [SERVER, '0.0.0.0/0', '::/0'] }],
  ]),
};
const tenantRec = (t: string): Rec => st.tenants.get(t) ?? { revision: 0, upstreams: [], deny: [] };

type Layer = { from: DnsFrom; upstreams: string[]; deny: string[] };
function layers(t?: string, app?: string): Layer[] {
  const out: Layer[] = [{ from: { level: 'cluster' }, ...st.cluster }];
  if (t) out.push({ from: { level: 'tenant', tenant: t }, ...tenantRec(t) });
  if (t && app) out.push({ from: { level: 'app', tenant: t, app }, ...(st.apps.get(`${t}/${app}`) ?? { upstreams: [], deny: [] }) });
  return out;
}
/** netpolicy.Combine(Ordered): 위에서부터 이어 붙이고(중복은 앞의 것), 모든 단계 금지를 뺀다 */
function combine(ls: Layer[]) {
  const denies = ls.flatMap((l) => l.deny.map((d) => ({ entry: d, from: l.from })));
  const seen = new Set<string>();
  const effective: DnsSourced[] = [];
  const removed: DnsRemoved[] = [];
  for (const l of ls)
    for (const e of l.upstreams) {
      const k = entryKey(e);
      if (seen.has(k)) continue;
      seen.add(k);
      const d = denies.find((x) => coveringDeny([x.entry], e));
      if (d) removed.push({ entry: e, from: l.from, deniedBy: d.from, deny: d.entry });
      else effective.push({ entry: e, from: l.from });
    }
  return { effective, removed, denies };
}
function view(t: string | undefined, app: string | undefined, editable: boolean): DnsUpstreamsView {
  const ls = layers(t, app);
  const own = ls[ls.length - 1];
  const above = combine(ls.slice(0, -1));
  const all = combine(ls);
  return {
    revision: !t ? st.cluster.revision : app ? 0 : tenantRec(t).revision,
    own: { upstreams: [...own.upstreams], deny: [...own.deny] },
    inherited: { upstreams: above.effective, deny: above.denies },
    effective: all.effective,
    removed: all.removed,
    ...(t ? {} : { failureKeep: st.failureKeep }),
    editable: editable && !app,
    limits: { upstreams: 4, deny: 32 },
  };
}

type Delta = { add?: unknown; remove?: unknown; order?: unknown };
const strs = (x: unknown) => (Array.isArray(x) ? x.map(String) : []);
/** 정식 꼴: 서버는 포트까지(기본 53) */
const canonUp = (s: string) => {
  const p = parseEntry(s);
  return p?.kind === 'addr' ? joinEntry(p.addr, p.port ?? 53) : s;
};

// 노드별 상태(#1084): 엔진 seafield.dns 결과를 흉내 낸 고정 값. 192.168.1.1·183.111.0.9는 노드 자기 resolver로 풀린 server 줄
type SItem = { tenant?: string; app?: string; upstream: string; okAgo?: number; failAgo?: number; kind?: string; rttMS: number; failing: number; answered: number; failed: number };
const STATUS: Record<string, SItem[]> = {
  'node-a': [
    { tenant: 'shop', app: 'php-shop', upstream: '192.168.1.1:53', okAgo: 4, rttMS: 4, failing: 0, answered: 220, failed: 0 },
    { tenant: 'shop', app: 'shop-api', upstream: '1.1.1.1:53', okAgo: 6, failAgo: 86400 + 3600, kind: 'servfail', rttMS: 11, failing: 0, answered: 140, failed: 1 },
    { tenant: 'internal', app: 'metrics', upstream: '192.168.1.53:53', okAgo: 9, rttMS: 2, failing: 0, answered: 61, failed: 0 },
  ],
  'node-b': [
    { tenant: 'internal', app: 'metrics', upstream: '192.168.1.53:53', okAgo: 1140, failAgo: 12, kind: 'timeout', rttMS: 3, failing: 3, answered: 40, failed: 3 },
    { tenant: 'shop', app: 'mysql', upstream: '192.168.1.1:53', okAgo: 20, rttMS: 5, failing: 0, answered: 31, failed: 0 },
  ],
  vps1: [
    { tenant: 'shop', app: 'shop-api', upstream: '9.9.9.9:53', okAgo: 3060, failAgo: 2, kind: 'refused', rttMS: 30, failing: 12, answered: 8, failed: 12 },
    { app: 'sfc-web', upstream: '183.111.0.9:53', okAgo: 30, failAgo: 86400 * 2, kind: 'network', rttMS: 7, failing: 0, answered: 90, failed: 1 },
  ],
};
type FRec = { id: string; node: string; ago: number; span: number; count: number; upstream: string; tenant?: string; app?: string; kind: string };
const FAILS: FRec[] = [
  ...Array.from({ length: 64 }, (_, i): FRec => ({ id: `f${100 + i}`, node: i % 3 ? 'vps1' : 'node-b', ago: 2 + i * 1500, span: 40, count: 1 + (i % 4), upstream: i % 3 ? '9.9.9.9:53' : '192.168.1.53:53', tenant: i % 3 ? 'shop' : 'internal', app: i % 3 ? (i % 2 ? 'shop-api' : 'php-shop') : 'metrics', kind: i % 3 ? 'refused' : 'timeout' })),
  { id: 'f900', node: 'node-a', ago: 86400 + 3600, span: 0, count: 1, upstream: '1.1.1.1:53', tenant: 'shop', app: 'shop-api', kind: 'servfail' },
  { id: 'f901', node: 'vps1', ago: 86400 * 2, span: 0, count: 1, upstream: '183.111.0.9:53', app: 'sfc-web', kind: 'network' },
];
const FAIL_KINDS = ['timeout', 'refused', 'servfail', 'network'];
let liveFail = 0;

export function registerDnsUpstreams({ on, ok, err, user, tenant, submit }: Ctx) {
  on('GET', '/cluster/dns-upstreams', () => ok(view(undefined, undefined, user().systemAdmin)));
  on('GET', '/t/:t/dns-upstreams', (m) => ok(view(m[0], undefined, tenant(user(), m[0]))));
  on('GET', '/t/:t/apps/:a/dns-upstreams', (m) => {
    tenant(user(), m[0]);
    if (!fx.apps.some((a) => a.tenant === m[0] && a.app === m[1])) return err(404, 'not-found', 'no such app');
    return ok(view(m[0], m[1], false));
  });

  const impact = (t: string | undefined, entry: string) => {
    if (checkDeny(entry)) return err(422, 'INVALID_ENTRY', 'not an address, address:port or CIDR');
    const ts = t ? [t] : [...new Set(fx.apps.map((a) => a.tenant))];
    const byTenant: { tenant: string; apps: number; networks: number }[] = [];
    const emptied: { tenant: string; app: string }[] = [];
    const appNames: string[] = [];
    for (const x of ts) {
      const hit = fx.apps.filter((a) => a.tenant === x && combine(layers(x, a.app)).effective.some((e) => coveringDeny([entry], e.entry)));
      for (const a of hit) {
        appNames.push(a.app);
        if (combine(layers(x, a.app)).effective.every((e) => coveringDeny([entry], e.entry))) emptied.push({ tenant: x, app: a.app });
      }
      // 자기 목록(own)을 가진 망 가운데 그 줄을 잃는 망
      const networks = fx.resources.filter((r) => r.tenant === x && r.network?.dns?.upstreamMode === 'own' && (r.network.dns.upstreams ?? []).some((u) => coveringDeny([entry], u))).length;
      if (hit.length || networks) byTenant.push({ tenant: x, apps: hit.length, networks });
    }
    const apps = byTenant.reduce((n, x) => n + x.apps, 0);
    if (t) return ok({ apps, appNames: appNames.sort(), networks: byTenant[0]?.networks ?? 0, emptied });
    return ok({ tenants: byTenant.length, apps, byTenant, emptied });
  };
  on('POST', '/cluster/dns-upstreams/deny-impact', (_m, b) => (user().systemAdmin ? impact(undefined, String(b.entry ?? '')) : err(403, 'denied', '시스템 관리자 권한이 필요합니다.')));
  on('POST', '/t/:t/dns-upstreams/deny-impact', (m, b) => (tenant(user(), m[0]), impact(m[0], String(b.entry ?? ''))));

  const change = (t: string | undefined, b: Record<string, unknown>) => {
    const rec = t ? tenantRec(t) : st.cluster;
    if (Number(b.revision) !== rec.revision) return err(409, 'conflict', 'the setting changed since it was read');
    const level = t ? 'tenant' : 'cluster';
    const up = (b.upstreams ?? {}) as Delta;
    const dn = (b.deny ?? {}) as Delta;
    if (t && b.failureKeep) return err(422, 'invalid', 'failureKeep is a cluster setting');
    if (b.failureKeep !== undefined && b.failureKeep !== '' && keepHours(String(b.failureKeep)) === undefined) return err(422, 'INVALID_ENTRY', 'failureKeep: 7d or 72h');
    // 금지 먼저(sfcd netpolicy.Apply와 같은 차례)
    let deny = [...rec.deny];
    for (const s of strs(dn.remove)) {
      if (!deny.includes(s)) return err(422, 'INVALID_ENTRY', `${s}: not in the deny list`);
      deny = deny.filter((x) => x !== s);
    }
    for (const s of strs(dn.add)) {
      if (checkDeny(s)) return err(422, 'INVALID_ENTRY', `${s}: not an address, address:port or CIDR`);
      if (deny.includes(s)) return err(422, 'INVALID_ENTRY', `${s}: already denied`);
      deny.push(s);
    }
    if (deny.length > 32) return err(422, 'ENTRY_LIMIT', 'deny list over the limit');
    const above = t ? st.cluster.deny : [];
    let ups = [...rec.upstreams];
    for (const s of strs(up.remove)) {
      if (!ups.includes(s)) return err(422, 'INVALID_ENTRY', `${s}: not in the list`);
      ups = ups.filter((x) => x !== s);
    }
    for (const raw of strs(up.add)) {
      const code = checkUpstream(raw, level);
      if (code) return err(422, code, `${raw}: refused`);
      if (coveringDeny(above, raw)) return err(422, 'ENTRY_DENIED', `${raw}: denied at cluster`);
      if (coveringDeny(deny, raw)) return err(422, 'ENTRY_DENIED', `${raw}: denied at ${level}`);
      const s = canonUp(raw);
      if (ups.includes(s)) return err(422, 'INVALID_ENTRY', `${raw}: already in the list`);
      ups.push(s);
    }
    const order = strs(up.order).map(canonUp);
    if (order.length) {
      if (order.length !== ups.length || order.some((x) => !ups.includes(x))) return err(422, 'INVALID_ENTRY', 'order must name every entry once');
      ups = order;
    }
    if (ups.length > 4) return err(422, 'ENTRY_LIMIT', 'upstream list over the limit');
    if (b.failureKeep === undefined && !strs(up.add).length && !strs(up.remove).length && !order.length && !strs(dn.add).length && !strs(dn.remove).length) return err(422, 'INVALID_ENTRY', 'empty change');
    return submit(user(), { ...b, tenant: t, target: t ? 'dns-upstreams' : 'cluster-dns-upstreams' }, 'configure-dns-upstreams', () => {
      const cur = t ? tenantRec(t) : st.cluster;
      if (cur.revision !== Number(b.revision)) return { code: 1 };
      const next = { revision: cur.revision + 1, upstreams: ups, deny: [...deny].sort() };
      if (t) st.tenants.set(t, next);
      else {
        st.cluster = next;
        if (b.failureKeep) st.failureKeep = String(b.failureKeep);
      }
    });
  };
  on('GET', '/dns-upstreams/status', (_m, _b, q) => {
    const t = q.get('tenant') ?? '';
    const u = user();
    if (t) tenant(u, t);
    else if (!u.systemAdmin) return err(403, 'denied', '클러스터 읽기 권한이 필요합니다.');
    const node = q.get('node') ?? '';
    const nodes = Object.entries(STATUS)
      .filter(([n]) => !node || n === node)
      .map(([n, items]) => ({
        node: n,
        items: items
          .filter((x) => !t || x.tenant === t)
          .map(({ okAgo, failAgo, kind, ...x }) => ({ ...x, ...(okAgo !== undefined ? { lastOK: fx.agoIso(okAgo) } : {}), ...(failAgo !== undefined ? { lastFailure: fx.agoIso(failAgo), lastKind: kind } : {}) })),
      }));
    return ok({ nodes, missing: [] });
  });
  on('GET', '/dns-upstreams/failures', (_m, _b, q) => {
    const t = q.get('tenant') ?? '';
    const u = user();
    if (t) tenant(u, t);
    else if (!u.systemAdmin) return err(403, 'denied', '클러스터 읽기 권한이 필요합니다.');
    const app = q.get('app') ?? '';
    if (app && !t) return err(422, 'invalid', 'app needs tenant');
    const kind = q.get('kind') ?? '';
    if (kind && !FAIL_KINDS.includes(kind)) return err(422, 'invalid', 'kind');
    const lim = Number(q.get('limit') ?? 50);
    if (!Number.isInteger(lim) || lim < 1 || lim > 100) return err(422, 'invalid', 'limit 1-100');
    const since = q.get('since') ? Date.parse(q.get('since')!) : 0;
    // 화면이 열려 있는 동안 새 실패가 쌓이는 것처럼: 읽을 때마다 가끔 하나씩 더한다
    // 같은 앱·서버·종류는 60초 안이면 한 기록으로 묶여 count가 는다
    const nowAgo = Date.parse(fx.agoIso(0)) / 1000 - Date.now() / 1000;
    const recent = FAILS.find((f) => f.id.startsWith('n') && f.ago - nowAgo < 60);
    if (recent && Math.random() < 0.5) {
      recent.count++;
      recent.ago = nowAgo;
    } else if (Math.random() < 0.5) FAILS.unshift({ id: `n${++liveFail}`, node: 'vps1', ago: Date.parse(fx.agoIso(0)) / 1000 - Date.now() / 1000, span: 0, count: 1, upstream: '9.9.9.9:53', tenant: 'shop', app: 'shop-api', kind: 'refused' });
    const rows = FAILS.map((f) => ({ id: f.id, node: f.node, at: fx.agoIso(f.ago + f.span), lastAt: fx.agoIso(f.ago), count: f.count, upstream: f.upstream, tenant: f.tenant, app: f.app, kind: f.kind }))
      .filter((f) => (!t || f.tenant === t) && (!app || f.app === app) && (!q.get('node') || f.node === q.get('node')) && (!q.get('upstream') || f.upstream === q.get('upstream')) && (!kind || f.kind === kind) && (!since || Date.parse(f.lastAt) >= since))
      .sort((a, b) => Date.parse(b.lastAt) - Date.parse(a.lastAt));
    const counts = Object.fromEntries(FAIL_KINDS.map((k) => [k, 0]));
    for (const f of rows) counts[f.kind] = (counts[f.kind] ?? 0) + f.count;
    const after = q.get('after') ?? '';
    const from = after ? rows.findIndex((f) => `${Date.parse(f.lastAt)}/${f.node}/${f.id}` === after) + 1 : 0;
    const page = rows.slice(from, from + lim);
    const last = page[page.length - 1];
    return ok({ items: page, ...(from + lim < rows.length && last ? { next: `${Date.parse(last.lastAt)}/${last.node}/${last.id}` } : {}), counts, missing: [] });
  });

  on('PATCH', '/cluster/dns-upstreams', (_m, b) => (user().systemAdmin ? change(undefined, b) : err(403, 'denied', '시스템 관리자 권한이 필요합니다.')));
  on('PATCH', '/t/:t/dns-upstreams', (m, b) => (tenant(user(), m[0]) ? change(m[0], b) : err(403, 'denied', '이 테넌트의 관리자 권한이 필요합니다.')));
}
