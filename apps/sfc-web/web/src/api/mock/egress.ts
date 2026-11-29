// SPDX-License-Identifier: Apache-2.0

// 목업: 바깥 연결 단계 설정 (UI-52E, docs/reference/web-api/58-egress.md). 클러스터·테넌트 기록은 여기, 앱 단계는 app.yaml
// x-sfc.egress를 흉내 낸 고정 값(읽기만). sfcd처럼 revision이 다르면 409, 받지 않는 항목은 422, 허용은 정렬해 둔다(Union).
import type { RawResponse } from '../client';
import { canonEgress, checkEgress, coveringDeny, type EgressFrom, type EgressRemoved, type EgressSourced, type EgressView } from '../egress';
import * as fx from './fixtures';

type Applied = { code: number; errorCode?: string } | void;
interface Ctx {
  on: (method: string, pattern: string, h: (m: string[], body: Record<string, unknown>, q: URLSearchParams) => RawResponse) => void;
  ok: (json: unknown, status?: number) => RawResponse;
  err: (status: number, code: string, message?: string) => RawResponse;
  user: () => fx.MockUser;
  /** 테넌트를 볼 수 있는지(없으면 403을 던짐). 돌려주는 값: 망 관리 권한 */
  tenant: (u: fx.MockUser, t: string) => boolean;
  submit: (user: fx.MockUser, body: Record<string, unknown>, action: string, apply: () => Applied) => RawResponse;
}

interface Rec {
  revision: number;
  allow: string[];
  deny: string[];
}
const st = {
  cluster: { revision: 14, allow: ['*.letsencrypt.org', '192.168.1.20/32', 'api.github.com'], deny: ['*.ads.example', '45.33.0.0/16'] } as Rec,
  tenants: new Map<string, Rec>([['shop', { revision: 6, allow: ['*.sentry.io', '1.1.1.0/24', 'api.stripe.com'], deny: ['pastebin.com'] }]]),
  /** 앱 x-sfc.egress (배포로만 바뀜) */
  apps: new Map<string, string[]>([
    ['shop/shop-api', ['9.9.9.9', 'hooks.slack.com']],
    ['shop/billing', ['45.33.10.5', 'pastebin.com']],
  ]),
};
const tenantRec = (t: string): Rec => st.tenants.get(t) ?? { revision: 0, allow: [], deny: [] };

type Layer = { from: EgressFrom; allow: string[]; deny: string[] };
function layers(t?: string, app?: string): Layer[] {
  const out: Layer[] = [{ from: { level: 'cluster' }, ...st.cluster }];
  if (t) out.push({ from: { level: 'tenant', tenant: t }, ...tenantRec(t) });
  if (t && app) out.push({ from: { level: 'app', tenant: t, app }, allow: st.apps.get(`${t}/${app}`) ?? [], deny: [] });
  return out;
}
/** netpolicy.Combine(Union): 모든 단계 허용을 모으고(중복은 위 단계 것), 모든 단계 금지를 뺀다 */
function combine(ls: Layer[]) {
  const denies = ls.flatMap((l) => l.deny.map((d) => ({ entry: d, from: l.from })));
  const seen = new Set<string>();
  const effective: EgressSourced[] = [];
  const removed: EgressRemoved[] = [];
  for (const l of ls)
    for (const e of l.allow) {
      if (seen.has(e)) continue;
      seen.add(e);
      const d = coveringDeny(denies, e);
      if (d) removed.push({ entry: e, from: l.from, deniedBy: d.from, deny: d.entry });
      else effective.push({ entry: e, from: l.from });
    }
  return { effective, removed, denies };
}
function view(t: string | undefined, app: string | undefined, editable: boolean): EgressView {
  const ls = layers(t, app);
  const own = ls[ls.length - 1];
  const above = combine(ls.slice(0, -1));
  const all = combine(ls);
  const rec = !t ? st.cluster : app ? undefined : tenantRec(t);
  return {
    revision: rec && (rec.allow.length || rec.deny.length) ? rec.revision : 0,
    own: { allow: [...own.allow], deny: [...own.deny] },
    // 위 단계마다 그 단계 금지만 뺀 허용(control.Egress: Combine(Union, layer))
    inherited: { allow: ls.slice(0, -1).flatMap((l) => combine([l]).effective), deny: above.denies },
    effective: all.effective,
    removed: all.removed,
    editable: editable && !app,
  };
}

type Delta = { add?: unknown; remove?: unknown };
const strs = (x: unknown) => (Array.isArray(x) ? x.map(String) : []);

export function registerEgress({ on, ok, err, user, tenant, submit }: Ctx) {
  on('GET', '/cluster/egress', () => ok(view(undefined, undefined, user().systemAdmin)));
  on('GET', '/t/:t/egress', (m) => ok(view(m[0], undefined, tenant(user(), m[0]))));
  on('GET', '/t/:t/apps/:a/egress', (m) => {
    tenant(user(), m[0]);
    if (!fx.apps.some((a) => a.tenant === m[0] && a.app === m[1])) return err(403, 'denied', 'no such app');
    return ok(view(m[0], m[1], false));
  });

  const change = (t: string | undefined, b: Record<string, unknown>) => {
    const rec = t ? tenantRec(t) : st.cluster;
    const cur = rec.allow.length || rec.deny.length ? rec.revision : 0;
    if (Number(b.revision) !== cur) return err(409, 'conflict', 'the setting changed since it was read');
    if (b.allow === undefined && b.deny === undefined) return err(422, 'invalid', 'allow or deny: nothing to change');
    const level = t ? 'tenant' : 'cluster';
    const al = (b.allow ?? {}) as Delta;
    const dn = (b.deny ?? {}) as Delta;
    // 금지 먼저(netpolicy.Apply와 같은 차례)
    let deny = [...rec.deny];
    for (const raw of strs(dn.remove)) {
      if (checkEgress(raw, level, 'deny')) return err(422, 'INVALID_ENTRY', `${raw}: not an address, range or domain`);
      const s = canonEgress(raw);
      if (!deny.includes(s)) return err(422, 'INVALID_ENTRY', `${raw}: not in the deny list`);
      deny = deny.filter((x) => x !== s);
    }
    for (const raw of strs(dn.add)) {
      if (checkEgress(raw, level, 'deny')) return err(422, 'INVALID_ENTRY', `${raw}: not an address, range or domain`);
      const s = canonEgress(raw);
      if (deny.includes(s)) return err(422, 'INVALID_ENTRY', `${raw}: duplicate entry`);
      deny.push(s);
    }
    const above = t ? st.cluster.deny.map((entry) => ({ entry, from: { level: 'cluster' } })) : [];
    const own = deny.map((entry) => ({ entry, from: { level } }));
    let allow = [...rec.allow];
    for (const raw of strs(al.add)) {
      const code = checkEgress(raw, level, 'allow');
      if (code) return err(422, code, `${raw}: refused`);
      const d = coveringDeny(above, raw) ?? coveringDeny(own, raw);
      if (d) return err(422, 'ENTRY_DENIED', `${raw}: denied at ${d.from.level}`);
    }
    for (const raw of strs(al.remove)) {
      const s = canonEgress(raw);
      if (!allow.includes(s)) return err(422, 'INVALID_ENTRY', `${raw}: not in the list`);
      allow = allow.filter((x) => x !== s);
    }
    for (const raw of strs(al.add)) {
      const s = canonEgress(raw);
      if (allow.includes(s)) return err(422, 'INVALID_ENTRY', `${raw}: duplicate entry`);
      allow.push(s);
    }
    if (!strs(al.add).length && !strs(al.remove).length && !strs(dn.add).length && !strs(dn.remove).length) return err(422, 'INVALID_ENTRY', 'empty change');
    return submit(user(), { ...b, tenant: t, target: t ? 'egress' : 'cluster-egress' }, 'configure-egress', () => {
      const now = t ? tenantRec(t) : st.cluster;
      if ((now.allow.length || now.deny.length ? now.revision : 0) !== Number(b.revision)) return { code: 1 };
      const next = { revision: now.revision + 1, allow: allow.sort(), deny: deny.sort() };
      if (t) st.tenants.set(t, next);
      else st.cluster = next;
    });
  };
  on('PATCH', '/cluster/egress', (_m, b) => (user().systemAdmin ? change(undefined, b) : err(403, 'denied', '시스템 관리자 권한이 필요합니다.')));
  on('PATCH', '/t/:t/egress', (m, b) => (tenant(user(), m[0]) ? change(m[0], b) : err(403, 'denied', '이 테넌트의 망 관리 권한이 필요합니다.')));
}
