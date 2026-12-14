// SPDX-License-Identifier: Apache-2.0
import { tr } from '../i18n';
import { paths } from './paths';
import type { IngressView } from '../api/ingress';

// 전체 찾기(Ctrl K, 캔버스 v224 StartSearch UI-10A): 기존 목록 API로 모은 항목에서 이름으로 찾는다.
// 내 권한으로 읽을 수 있는 목록만 모으므로 결과도 그 범위다.

export type HitKind = '앱' | '노드' | '망' | '인그레스' | '데이터 저장소' | '이미지' | '테넌트' | '사용자' | '작업 ID' | '화면' | '동작';
export interface Hit {
  kind: HitKind;
  label: string;
  /** 오른쪽 작은 설명 */
  sub?: string;
  to: string;
  /** 열기 전에 고를 테넌트 */
  tenant?: string;
  /** 찾기에만 쓰는 다른 이름(예: 경로) */
  keys?: string;
}

const ORDER: HitKind[] = ['앱', '노드', '망', '인그레스', '데이터 저장소', '이미지', '테넌트', '사용자', '작업 ID', '화면', '동작'];
const OP_ID = /^[0-9a-f]{8}(-?[0-9a-f]{4}){0,3}(-?[0-9a-f]{0,12})$/i;

/** q로 hits를 거른다. 이름이 q로 시작하는 것 먼저, 그다음 종류 순서. 작업 ID 꼴이면 작업 기록 바로 가기를 더한다 */
export function searchHits(hits: Hit[], q: string, limit = 30): Hit[] {
  const s = q.trim().toLowerCase();
  if (!s) return [];
  const words = s.split(/\s+/);
  const scored = hits
    .map((h) => {
      const name = h.label.toLowerCase();
      const hay = `${name} ${(h.sub ?? '').toLowerCase()} ${(h.keys ?? '').toLowerCase()}`;
      if (!words.every((w) => hay.includes(w))) return undefined;
      const rank = name === s ? 0 : name.startsWith(s) ? 1 : name.includes(s) ? 2 : 3;
      return { h, rank };
    })
    .filter((x): x is { h: Hit; rank: number } => !!x)
    .sort((a, b) => a.rank - b.rank || ORDER.indexOf(a.h.kind) - ORDER.indexOf(b.h.kind) || (a.h.label < b.h.label ? -1 : a.h.label > b.h.label ? 1 : 0));
  const out = scored.map((x) => x.h);
  if (OP_ID.test(s) && s.length >= 8) out.unshift({ kind: '작업 ID', label: s, sub: tr('작업 기록에서 보기'), to: `/system/ops?focus=${encodeURIComponent(s)}` });
  // 같은 곳을 가리키는 같은 이름은 하나만
  const seen = new Set<string>();
  return out.filter((h) => {
    const k = `${h.kind}/${h.label}/${h.to}`;
    if (seen.has(k)) return false;
    seen.add(k);
    return true;
  }).slice(0, limit);
}

/**
 * 인그레스 보기에서 호스트 결과와 관계 결과를 만든다. 새 읽기는 없다(전체 찾기가 이미 읽는 보기).
 * 호스트 결과는 앱·받는 노드 이름으로도 찾힌다. 앱마다 "{앱}의 인그레스 호스트", 노드마다 "{노드}의 인그레스 호스트" 문장 결과가 있다.
 */
export function ingressHits(v: Pick<IngressView, 'instances' | 'tenants'>, admin: boolean): Hit[] {
  const out: Hit[] = [];
  const seen = new Set<string>();
  const apps = new Map<string, { tenant: string; app: string; hosts: Set<string> }>();
  const nodes = new Map<string, Set<string>>();
  const hostNodes = new Map<string, Set<string>>();
  for (const i of v.instances)
    for (const r of i.routes) {
      if (!r.host) continue;
      const key = `${i.tenant}/${i.app}/${r.host}`;
      (hostNodes.get(key) ?? hostNodes.set(key, new Set()).get(key)!).add(i.node);
      const a = apps.get(`${i.tenant}/${i.app}`) ?? { tenant: i.tenant, app: i.app, hosts: new Set<string>() };
      a.hosts.add(r.host);
      apps.set(`${i.tenant}/${i.app}`, a);
      (nodes.get(i.node) ?? nodes.set(i.node, new Set()).get(i.node)!).add(r.host);
    }
  for (const i of v.instances)
    for (const r of i.routes) {
      const key = `${i.tenant}/${i.app}/${r.host}`;
      if (!r.host || seen.has(key)) continue;
      seen.add(key);
      out.push({ kind: '인그레스', label: r.host, sub: `${i.tenant} · ${i.app}`, to: paths.ingressHost(i.tenant, i.app, r.host), tenant: admin ? undefined : i.tenant, keys: `${i.app} ${[...(hostNodes.get(key) ?? [])].join(' ')}` });
    }
  for (const x of v.tenants)
    for (const h of x.hosts) if (!out.some((o) => o.label === h && o.sub?.startsWith(`${x.tenant} `))) out.push({ kind: '인그레스', label: h, sub: x.tenant, to: paths.ingress(x.tenant), tenant: admin ? undefined : x.tenant });
  for (const a of apps.values()) out.push({ kind: '인그레스', label: tr('{app}의 인그레스 호스트', { app: a.app }), sub: `${a.tenant} · ${tr('호스트 {n}개', { n: a.hosts.size })}`, to: paths.ingressApp(a.tenant, a.app), tenant: admin ? undefined : a.tenant, keys: [...a.hosts].join(' ') });
  if (admin) for (const [node, hosts] of nodes) out.push({ kind: '인그레스', label: tr('{node}의 인그레스 호스트', { node }), sub: tr('호스트 {n}개', { n: hosts.size }), to: paths.node(node), keys: [...hosts].join(' ') });
  return out;
}
