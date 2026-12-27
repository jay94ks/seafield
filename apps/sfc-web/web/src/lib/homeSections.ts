// SPDX-License-Identifier: Apache-2.0

// 홈 대시보드: 바뀜 참조가 움직일 수 있는 칸만 다시 읽어 끼워 넣는다 (web-api 59 "실시간 반영").

import type { HomeView } from '../api/home';
import type { LiveRef } from './live';

export type HomeSection = 'nodes' | 'consensus' | 'ingress' | 'certificates' | 'vps' | 'tenants' | 'previousLogin' | 'alarms';

export interface HomeAsk {
  sections: HomeSection[];
  /** tenants 칸을 이 테넌트들의 카드만 읽는다. 비면 모두 */
  tenants: string[];
}

/** 참조 하나가 움직일 수 있는 칸. 여기 없는 종류는 홈을 다시 읽지 않는다 */
const bySort = (r: LiveRef): HomeSection[] => {
  switch (r.kind) {
    case 'node':
      return ['nodes', 'consensus', 'ingress', 'tenants'];
    case 'node-observation':
      // 앱 작업의 관측은 노드 상태와 그 테넌트의 문제 수를, 노드의 관측은 클러스터 칸을 움직인다
      return r.app ? ['nodes', 'tenants'] : ['nodes', 'consensus', 'ingress'];
    case 'node-measured':
      return ['nodes', 'consensus', 'ingress'];
    case 'engine.container':
      return ['nodes', 'tenants'];
    case 'app':
      return ['tenants', 'ingress'];
    case 'tenant':
      return ['nodes', 'tenants'];
    case 'ingress':
      return ['ingress'];
    case 'certificate':
      return ['certificates'];
    case 'vps':
      return ['vps'];
    case 'notification':
      return ['alarms'];
    default:
      return [];
  }
};

export const homeMoves = (r: LiveRef) => bySort(r).length > 0;

export function homeAsk(refs: LiveRef[]): HomeAsk {
  const sections = new Set<HomeSection>();
  const tenants = new Set<string>();
  let allCards = false;
  for (const r of refs) {
    const s = bySort(r);
    for (const x of s) sections.add(x);
    if (!s.includes('tenants')) continue;
    // 테넌트 기록이 바뀌면 카드 목록이 달라질 수 있고, 노드 참조는 어느 테넌트인지 모른다
    if (r.tenant && r.kind !== 'tenant') tenants.add(r.tenant);
    else allCards = true;
  }
  return { sections: [...sections].sort(), tenants: allCards ? [] : [...tenants].sort() };
}

const errorSection = (s: HomeSection) => (s === 'previousLogin' || s === 'alarms' || s === 'tenants' ? s : `cluster.${s}`);

/** 부분 응답을 지금 값에 끼워 넣는다. sections가 없는 응답(옛 데몬)은 전체다 */
export function mergeHome(now: HomeView, got: HomeView, ask: HomeAsk): HomeView {
  if (!got.sections) return got;
  const out: HomeView = { ...now, cluster: { ...now.cluster, admin: got.cluster.admin }, asOf: got.asOf };
  const asked = new Set(got.sections as HomeSection[]);
  if (asked.has('nodes')) {
    out.cluster.nodes = got.cluster.nodes;
    out.cluster.resources = got.cluster.resources;
  }
  if (asked.has('consensus')) out.cluster.consensus = got.cluster.consensus;
  if (asked.has('ingress')) out.cluster.ingress = got.cluster.ingress;
  if (asked.has('certificates')) out.cluster.certificates = got.cluster.certificates;
  if (asked.has('vps')) out.cluster.vps = got.cluster.vps;
  // 목록을 못 읽은 답은 지금 카드를 지우지 않는다
  if (asked.has('tenants') && !got.errors.some((e) => e.section === 'tenants')) {
    out.tenants = ask.tenants.length ? now.tenants.map((t) => got.tenants.find((x) => x.id === t.id) ?? t) : got.tenants;
  }
  if (asked.has('previousLogin')) out.previousLogin = got.previousLogin;
  if (asked.has('alarms')) out.alarms = got.alarms;
  const replaced = (section: string) => {
    if (section.startsWith('tenants.')) return asked.has('tenants') && (!ask.tenants.length || ask.tenants.includes(section.slice('tenants.'.length)));
    return [...asked].some((s) => errorSection(s) === section);
  };
  // 칸마다 한 줄만 남긴다
  out.errors = [...now.errors.filter((e) => !replaced(e.section) && !got.errors.some((g) => g.section === e.section)), ...got.errors];
  return out;
}
