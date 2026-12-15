// SPDX-License-Identifier: Apache-2.0

// v2 범위 주소 (캔버스 v2 Shell · Map). 클러스터는 /c/…, 테넌트는 /t/{테넌트}/….
// 화면들이 아직 v1 주소로 링크를 만들기 때문에, 옮기는 동안 두 주소를 서로 바꾸는 표를 여기 하나만 둔다.
//  - toV2: v1 주소를 v2 주소로 (옛 주소로 들어오면 넘겨 주고, 탭 링크도 이것으로 바꾼다)
//  - toV1: 지금 v2 주소를 v1 주소로 (화면 안의 "지금 어느 탭인가" 판단이 v1 주소를 보므로)
// 화면을 v2로 옮길 때마다 그 화면의 링크를 v2 주소로 바꾸고 이 표에서 줄을 지운다.

export interface ScopeCtx {
  /** 지금 테넌트. v1 주소에는 테넌트가 없어서 이것으로 채운다 */
  tenant: string;
  /** 클러스터 관리자. 클러스터 범위가 있는 사람 */
  admin: boolean;
}

interface Rule {
  v1: string;
  /** {T}는 지금 테넌트, :x는 v1 쪽에서 받은 값 */
  v2: string;
  /** 관리자에게는 이 주소로 (없으면 v2) */
  v2admin?: string;
  /** 관리자가 아니면 이 주소로 (없으면 v2) */
  v2user?: string;
  exact?: boolean;
  /** 옛 별칭. v2→v1로는 쓰지 않는다 */
  alias?: boolean;
}

// 위에서부터 처음 맞는 줄을 쓴다. 더 긴 주소를 먼저 둔다.
const RULES: Rule[] = [
  { v1: '/servers', v2: '/c/nodes' },
  { v1: '/node-shell', v2: '/c/nodes', exact: true, alias: true },
  { v1: '/deploy/apps/:tenant/:app', v2: '/t/:tenant/apps/:app' },
  { v1: '/deploy/new', v2: '/t/{T}/apps/-/new' },
  { v1: '/deploy/archived', v2: '/t/{T}/apps/-/archived' },
  { v1: '/deploy', v2: '/t/{T}/apps', exact: true },
  { v1: '/shared/lifecycle', v2: '/t/{T}/apps/-/lifecycle' },
  { v1: '/standalone/new', v2: '/t/{T}/containers/-/new' },
  { v1: '/standalone', v2: '/t/{T}/containers', exact: true },
  { v1: '/images', v2: '/t/{T}/images' },
  { v1: '/incidents', v2: '/t/{T}/automation' },
  { v1: '/shared/networks', v2: '/t/{T}/network' },
  { v1: '/shared/ingress/:tenant/:app', v2: '/t/:tenant/ingress/:app' },
  { v1: '/shared/ingress', v2: '/t/{T}/ingress', v2admin: '/c/ingress', exact: true },
  { v1: '/shared/volumes', v2: '/t/{T}/data', exact: true },
  { v1: '/shared/vault', v2: '/t/{T}/data/vault', exact: true },
  { v1: '/system/tenants/:id', v2: '/t/:id/settings' },
  { v1: '/system/tenants', v2: '/c/tenants', v2user: '/', exact: true },
  { v1: '/system/domains', v2: '/c/domains' },
  { v1: '/system/users', v2: '/c/users', exact: true },
  { v1: '/system/ops/resources', v2: '/t/{T}/log/resources', exact: true },
  { v1: '/system/ops/cluster', v2: '/t/{T}/log/changes', v2admin: '/c/log/changes', exact: true, alias: true },
  { v1: '/system/ops', v2: '/t/{T}/log', exact: true },
  { v1: '/system/ops', v2: '/t/{T}/log', v2admin: '/c/log' },
  { v1: '/system/audit', v2: '/c/log/web', exact: true, alias: true },
  { v1: '/system/providers', v2: '/c/settings/providers' },
  { v1: '/system/access', v2: '/c/settings/access' },
  { v1: '/system/ai', v2: '/c/settings/ai' },
  { v1: '/system/web', v2: '/c/settings', exact: true },
];

// v2에만 있는 주소가 v1의 어느 화면인지 (toV1 전용)
const V2_ONLY: Rule[] = [
  { v1: '/', v2: '/c', exact: true },
  { v1: '/', v2: '/t/{T}', exact: true },
  { v1: '/shared/networks/egress', v2: '/c/settings/policy', exact: true },
  { v1: '/shared/networks/upstreams', v2: '/c/settings/policy/upstreams', exact: true },
  { v1: '/system/web', v2: '/c/settings/backup', exact: true },
  // 클러스터 메뉴 '기록'은 내 작업부터 연다(검수 5회차 #9; 예전엔 관리 변경의 '변경 만들기'부터 열렸다)
  { v1: '/system/ops', v2: '/c/log', exact: true },
];

const segs = (p: string) => p.split('/').filter(Boolean);
const isVar = (s: string) => s.startsWith(':') || s === '{T}';

function match(pattern: string, path: string, exact?: boolean): { vars: Record<string, string>; rest: string[] } | undefined {
  const ps = segs(pattern);
  const xs = segs(path);
  if (xs.length < ps.length || (exact && xs.length !== ps.length)) return undefined;
  const vars: Record<string, string> = {};
  for (let i = 0; i < ps.length; i++) {
    if (isVar(ps[i])) {
      if (!xs[i] || xs[i] === '-') return undefined;
      vars[ps[i]] = xs[i];
    } else if (ps[i] !== xs[i]) return undefined;
  }
  return { vars, rest: xs.slice(ps.length) };
}

function fill(pattern: string, vars: Record<string, string>, rest: string[]): string | undefined {
  const out: string[] = [];
  for (const s of segs(pattern)) {
    if (!isVar(s)) out.push(s);
    else if (vars[s]) out.push(vars[s]);
    else return undefined;
  }
  return '/' + [...out, ...rest].join('/');
}

/** 주소에서 경로와 뒤(?쿼리·#조각)를 나눈다 */
function split(to: string): [string, string] {
  const i = to.search(/[?#]/);
  return i < 0 ? [to, ''] : [to.slice(0, i), to.slice(i)];
}

/** v1 주소를 v2 주소로. 테넌트가 필요한데 없으면 undefined. v1 표에 없는 주소는 그대로 */
export function toV2(to: string, ctx: ScopeCtx): string | undefined {
  const [path, tail] = split(to);
  for (const r of RULES) {
    const m = match(r.v1, path, r.exact);
    if (!m) continue;
    const target = (ctx.admin ? r.v2admin : r.v2user) ?? r.v2;
    const vars = { ...m.vars, '{T}': ctx.tenant };
    const out = fill(target, vars, m.rest);
    return out === undefined ? undefined : out + tail;
  }
  return to;
}

/** 이 주소가 v1 주소로 바꿔야 하는 옛 주소인가 */
export function isV1Path(path: string): boolean {
  const [p] = split(path);
  return RULES.some((r) => match(r.v1, p, r.exact));
}

// toV1은 v2 쪽의 고정 칸이 많은 줄부터 맞춘다(/t/x/apps/-/new가 /t/x/apps/:app보다 먼저)
const fixed = (p: string) => segs(p).filter((s) => !isVar(s)).length;
const REVERSE = [...RULES.filter((r) => !r.alias).flatMap((r) => [r.v2, r.v2admin, r.v2user].filter((v): v is string => !!v && v !== '/').map((v2) => ({ ...r, v2 }))), ...V2_ONLY].sort(
  (a, b) => fixed(b.v2) - fixed(a.v2) || Number(!!b.exact) - Number(!!a.exact),
);

/** 지금 v2 주소를 같은 화면의 v1 주소로. v2 주소가 아니면 그대로 */
export function toV1(pathname: string): string {
  const path = pathname.replace(/\/$/, '') || '/';
  for (const r of REVERSE) {
    const m = match(r.v2, path, r.exact);
    if (!m) continue;
    const vars: Record<string, string> = {};
    // v2의 :x 값을 v1의 같은 이름 칸에 넣는다
    for (const [k, v] of Object.entries(m.vars)) vars[k] = v;
    const out = fill(r.v1, vars, m.rest);
    if (out !== undefined) return out;
  }
  return pathname;
}

export type Scope = { kind: 'cluster' } | { kind: 'tenant'; tenant: string };

/** 주소의 범위. 범위 밖 화면(대시보드·알림·내 계정·코디네이터)은 undefined */
export function scopeOf(pathname: string): Scope | undefined {
  const s = segs(pathname);
  if (s[0] === 'c') return { kind: 'cluster' };
  if (s[0] === 't' && s[1]) return { kind: 'tenant', tenant: decodeURIComponent(s[1]) };
  return undefined;
}

/** 다른 테넌트로 바꿀 때 같은 메뉴(앱·이미지…)에 머문다. 상세 화면은 그 메뉴 첫 화면으로 */
export function switchTenantPath(pathname: string, to: string): string {
  const s = segs(pathname);
  const section = s[0] === 't' && s[2] ? `/${s[2]}` : '';
  return `/t/${encodeURIComponent(to)}${section}`;
}

/** 위쪽 범위 메뉴를 여는 사건(오류 화면 '없는 테넌트'의 '범위 바꾸기' 단추) */
export const OPEN_SCOPE_EVENT = 'sfc:open-scope';
