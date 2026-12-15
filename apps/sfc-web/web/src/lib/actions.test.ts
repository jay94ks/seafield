// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from 'vitest';
import { actionHits, NAV_ACTIONS } from './actions';

describe('actions', () => {
  it('lists the deploy action per tenant the user can deploy to, and the shared ones once', () => {
    const hits = actionHits(['a', 'b'], false);
    expect(hits.filter((h) => h.to === '/deploy/new').map((h) => h.tenant)).toEqual(['a', 'b']);
    expect(hits.filter((h) => h.to === '/images/upload')).toHaveLength(1);
    expect(actionHits([], false).some((h) => h.to === '/deploy/new')).toBe(false);
  });
  it('only navigates: every target is an in-app path', () => {
    for (const a of NAV_ACTIONS) expect(a.to({ tenant: 't' }).startsWith('/')).toBe(true);
    expect(actionHits(['a'], true).every((h) => h.kind === '동작' && h.to.startsWith('/'))).toBe(true);
  });
});

describe('hub menu actions', () => {
  it('builds navigation items from the table', async () => {
    const { hubNavItems, HUB_NAV_ACTIONS } = await import('./actions');
    const went: string[] = [];
    const items = hubNavItems('volume', { tenant: 't x', name: 'd' }, (to) => went.push(to));
    expect(items).toHaveLength(HUB_NAV_ACTIONS.volume.length);
    items[0].onSelect?.();
    expect(went[0]).toBe('/t/t%20x/data/-/d/ops');
    hubNavItems('network', { tenant: 't', name: 'n' }, (to) => went.push(to))[0].onSelect?.();
    expect(went[1]).toBe('/t/t/network/dns?net=n');
  });
});
