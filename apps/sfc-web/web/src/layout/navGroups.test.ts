// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from 'vitest';
import { groupNav, NAV_GROUPS } from './navGroups';
import { clusterItems, tenantItems, type NavItem } from './TopBar';

const shape = (g: ReturnType<typeof groupNav<NavItem>>) => g.map((x) => `${x.id}:${x.items.map((i) => i.to.replace(/^\/t\/t/, '')).join(',')}`);

describe('nav groups', () => {
  it('orders the groups as Jay named them and hides empty ones', () => {
    expect(NAV_GROUPS.map((g) => g.title)).toEqual(['개요', '앱', '망', '데이터', '클러스터', '기록', '설정']);
    expect(groupNav([{ group: 'log' as const, label: 'x' }, { group: 'overview' as const, label: 'y' }]).map((g) => g.id)).toEqual(['overview', 'log']);
    expect(groupNav([]).length).toBe(0);
  });
  it('hides a group title that repeats its only item', () => {
    const g = groupNav([{ group: 'log' as const, label: '기록' }, { group: 'apps' as const, label: '앱' }, { group: 'apps' as const, label: '이미지' }]);
    expect(g.map((x) => [x.id, x.title])).toEqual([['apps', '앱'], ['log', undefined]]);
  });
  it('puts every cluster item in a group, none lost or duplicated', () => {
    const items = clusterItems();
    const g = groupNav(items);
    expect(g.flatMap((x) => x.items)).toHaveLength(items.length);
    expect(items.every((it) => it.group)).toBe(true);
    expect(shape(g)[0]).toBe('overview:/c,/c/approvals');
    expect(g.find((x) => x.id === 'network')?.items.map((i) => i.to)).toEqual(['/c/ingress', '/c/domains']);
    expect(g.find((x) => x.id === 'cluster')?.items.map((i) => i.to)).toEqual(['/c/nodes', '/c/tenants', '/c/users']);
  });
  it('groups the tenant items the same way', () => {
    const g = groupNav(tenantItems('t'));
    expect(g.flatMap((x) => x.items)).toHaveLength(tenantItems('t').length);
    expect(g.map((x) => x.id)).toEqual(['overview', 'apps', 'network', 'data', 'log', 'settings']);
    expect(g.find((x) => x.id === 'apps')?.items.map((i) => i.label)).toEqual(['앱', '컨테이너', '자동화', '이미지']);
  });
});
