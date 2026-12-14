// SPDX-License-Identifier: Apache-2.0

import { tr } from '../i18n';
import { paths } from './paths';

// 앱·노드 허브 머리의 '관련' 줄 (UI 개편 계획 P2, devel/notes/ui-p2-related.md).
// 허브가 이미 읽은 값만 쓴다. 새 읽기도, 새 주제도 없다. 주소는 lib/paths.ts에서만 만든다.

export interface Relation {
  /** 종류 이름: 실행 노드, 네트워크 … */
  kind: string;
  items: { label: string; to: string }[];
}

const uniq = (xs: string[]) => [...new Set(xs.filter((x) => x !== ''))];

/** 인그레스 읽기에서 호스트만 쓴다 */
export interface IngressHosts {
  tenant: string;
  app: string;
  node?: string;
  routes: { host: string }[];
}
const hostChips = (instances: IngressHosts[], match: (i: IngressHosts) => boolean) => {
  const seen = new Map<string, { label: string; to: string }>();
  for (const i of instances)
    if (match(i))
      for (const r of i.routes)
        if (r.host && !seen.has(`${i.tenant}/${i.app}/${r.host}`)) seen.set(`${i.tenant}/${i.app}/${r.host}`, { label: r.host, to: paths.ingressHost(i.tenant, i.app, r.host) });
  return [...seen.values()];
};

/** 앱 허브: 실행 노드(작업), 네트워크·볼륨·비밀(app.yaml 모양), 작업 기록 */
export function appRelations(
  tenant: string,
  app: string,
  tasks: { node: string }[] | undefined,
  shape: { networks: string[]; volumes: string[]; secrets: string[] } | undefined,
  nodeLabel: (id: string) => string,
  gateway?: { instances: IngressHosts[] },
): Relation[] {
  const out: Relation[] = [];
  const nodes = uniq((tasks ?? []).map((t) => t.node));
  if (nodes.length) out.push({ kind: tr('실행 노드'), items: nodes.map((n) => ({ label: nodeLabel(n), to: paths.node(n) })) });
  if (shape?.networks.length) out.push({ kind: tr('네트워크'), items: shape.networks.map((n) => ({ label: n, to: paths.networks(tenant) })) });
  if (shape?.volumes.length) out.push({ kind: tr('볼륨'), items: shape.volumes.map((v) => ({ label: v, to: paths.volumes(tenant) })) });
  const hosts = hostChips(gateway?.instances ?? [], (i) => i.tenant === tenant && i.app === app);
  if (hosts.length) out.push({ kind: tr('인그레스 호스트'), items: hosts });
  // 비밀은 이름만, 값은 어디에도 없다
  if (shape?.secrets.length) out.push({ kind: tr('비밀'), items: shape.secrets.map((s) => ({ label: s, to: `${paths.app(tenant, app)}/secrets` })) });
  out.push({ kind: tr('작업 기록'), items: [{ label: app, to: paths.log(tenant) }] });
  return out;
}

/** 노드 허브: 이 노드의 앱(작업), 작업 기록. 네트워크·인그레스·디스크 칸은 PR B에서 */
export function nodeRelations(
  node: string,
  tasks: { tenant: string; app: string }[] | undefined,
  gateway?: { instances: IngressHosts[] },
): Relation[] {
  const out: Relation[] = [];
  const seen = new Set<string>();
  const apps: { label: string; to: string }[] = [];
  for (const t of tasks ?? []) {
    const key = `${t.tenant}/${t.app}`;
    if (!t.app || seen.has(key)) continue;
    seen.add(key);
    apps.push({ label: `${t.tenant}/${t.app}`, to: paths.app(t.tenant, t.app) });
  }
  if (apps.length) out.push({ kind: tr('이 노드의 앱'), items: apps });
  const hosts = hostChips(gateway?.instances ?? [], (i) => i.node === node);
  if (hosts.length) out.push({ kind: tr('인그레스 호스트'), items: hosts });
  out.push({ kind: tr('작업 기록'), items: [{ label: node, to: paths.clusterLog() }] });
  return out;
}

/** 종류마다 최대 3개, 나머지는 '외 N개' */
export const RELATED_MAX = 3;

/** 네트워크 허브: 참여 노드, 도메인 이름 영역 */
export function networkRelations(
  tenant: string,
  n: { name: string; nodes: string[]; members: { node: string }[]; dns?: { zone: string; enabled: boolean } },
  nodeLabel: (id: string) => string,
): Relation[] {
  const out: Relation[] = [];
  const nodes = uniq(n.members.length ? n.members.map((m) => m.node) : n.nodes);
  if (nodes.length) out.push({ kind: tr('노드'), items: nodes.map((x) => ({ label: nodeLabel(x), to: paths.node(x) })) });
  if (n.dns) out.push({ kind: tr('도메인 이름'), items: [{ label: n.dns.zone, to: paths.networkDns(tenant, n.name) }] });
  return out;
}

/** 볼륨 허브: 노드, 저장 경로, 앱(쓰는 앱·쓰기 앱), 이동 대상 노드 */
export function volumeRelations(
  tenant: string,
  v: { node?: string; storage?: string; app?: string; writer?: string; targetNode?: string; kind: string },
  nodeLabel: (id: string) => string,
): Relation[] {
  const out: Relation[] = [];
  if (v.node) out.push({ kind: tr('노드'), items: [{ label: nodeLabel(v.node), to: paths.node(v.node) }] });
  if (v.node && v.storage) out.push({ kind: tr('저장 경로'), items: [{ label: v.storage, to: `${paths.node(v.node)}/storage` }] });
  const apps = uniq([v.app ?? '', v.writer ?? '']);
  if (apps.length) out.push({ kind: tr('앱'), items: apps.map((a) => ({ label: a, to: paths.app(tenant, a) })) });
  if (v.targetNode) out.push({ kind: tr('이동 대상'), items: [{ label: nodeLabel(v.targetNode), to: paths.node(v.targetNode) }] });
  return out;
}

/** 인그레스 호스트 허브: 앱, 이 호스트를 받는 노드, 인증서(앞 12자) */
export function ingressHostRelations(
  tenant: string,
  app: string,
  host: string,
  instances: { tenant: string; app: string; node: string; routes: { host: string; certificates?: { id?: string }[] }[] }[],
  nodeLabel: (id: string) => string,
): Relation[] {
  const mine = instances.filter((i) => i.tenant === tenant && i.app === app && i.routes.some((r) => r.host === host));
  const out: Relation[] = [{ kind: tr('앱'), items: [{ label: app, to: paths.app(tenant, app) }] }];
  const nodes = uniq(mine.map((i) => i.node));
  if (nodes.length) out.push({ kind: tr('게이트웨이 노드'), items: nodes.map((n) => ({ label: nodeLabel(n), to: paths.node(n) })) });
  const certs = uniq(mine.flatMap((i) => i.routes.filter((r) => r.host === host).flatMap((r) => (r.certificates ?? []).map((c) => c.id ?? ''))));
  if (certs.length) out.push({ kind: tr('인증서'), items: certs.map((c) => ({ label: c.slice(0, 12), to: paths.cert(c) })) });
  return out;
}

/** 도메인 상세: 이름을 배정받은 테넌트(→ 그 테넌트의 인그레스), 인증서 목록. 이미 읽은 도메인 줄만 쓴다 */
export function domainRelations(domain: string, assignments: { tenant: string; names: string[] }[] | null | undefined): Relation[] {
  const out: Relation[] = [];
  const tenants = uniq((assignments ?? []).map((a) => a.tenant));
  if (tenants.length) out.push({ kind: tr('배정된 테넌트'), items: tenants.map((t) => ({ label: t, to: paths.ingress(t) })) });
  out.push({ kind: tr('인증서'), items: [{ label: domain, to: paths.certs() }] });
  return out;
}

/** 인증서 상세: 링크된 호스트를 지금 서빙하는 인그레스 노드, 같은 이름을 가진 다른 인증서 */
export function certRelations(
  c: { id: string; links: { host: string; servedBy?: string[] }[] },
  others: { id: string; names: string[] }[],
  nodeLabel: (id: string) => string,
): Relation[] {
  const out: Relation[] = [];
  const nodes = uniq(c.links.flatMap((l) => l.servedBy ?? []));
  if (nodes.length) out.push({ kind: tr('서빙 노드'), items: nodes.map((n) => ({ label: nodeLabel(n), to: paths.node(n) })) });
  const same = others.filter((o) => o.id !== c.id);
  if (same.length) out.push({ kind: tr('같은 이름의 인증서'), items: same.map((o) => ({ label: `${o.names[0] ?? ''} ${o.id.slice(0, 12)}`.trim(), to: paths.cert(o.id) })) });
  return out;
}
