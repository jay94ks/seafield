// SPDX-License-Identifier: Apache-2.0
import { tr } from '../i18n';

// 왼쪽 메뉴의 묶음(UI P5). 이름은 화면에서 이미 쓰는 말이고 Jay가 정했다: 개요, 앱, 망, 데이터, 클러스터, 기록, 설정.
// 항목은 clusterItems/tenantItems에서 group으로 묶음을 고르고, 이 표가 묶음의 순서와 제목을 한곳에서 정한다.

export type NavGroup = 'overview' | 'apps' | 'network' | 'data' | 'cluster' | 'log' | 'settings';

export const NAV_GROUPS: { id: NavGroup; title: string }[] = [
  { id: 'overview', title: tr('개요') },
  { id: 'apps', title: tr('앱') },
  { id: 'network', title: tr('망') },
  { id: 'data', title: tr('데이터') },
  { id: 'cluster', title: tr('클러스터') },
  { id: 'log', title: tr('기록') },
  { id: 'settings', title: tr('설정') },
];

/** 항목을 묶음 순서대로 모은다. 항목이 없는 묶음은 없다. 묶음을 안 고른 항목은 맨 앞 묶음 제목 없이 앞에 둔다 */
export function groupNav<T extends { group?: NavGroup; label?: string }>(items: T[]): { id?: NavGroup; title?: string; items: T[] }[] {
  const out: { id?: NavGroup; title?: string; items: T[] }[] = [];
  const loose = items.filter((it) => !it.group);
  if (loose.length) out.push({ items: loose });
  for (const g of NAV_GROUPS) {
    const mine = items.filter((it) => it.group === g.id);
    // 항목 하나뿐인 묶음의 제목이 그 항목과 같은 이름이면 제목을 그리지 않는다(개요 > 개요)
    const same = mine.length === 1 && mine[0].label === g.title;
    if (mine.length) out.push({ id: g.id, title: same ? undefined : g.title, items: mine });
  }
  return out;
}
