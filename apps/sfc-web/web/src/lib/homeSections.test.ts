// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import type { HomeView } from '../api/home';
import { homeAsk, mergeHome } from './homeSections';

describe('home sections', () => {
  it('asks only for what a ref can move', () => {
    expect(homeAsk([{ kind: 'notification', name: 'n' }])).toEqual({ sections: ['alarms'], tenants: [] });
    expect(homeAsk([{ kind: 'node-observation', name: 'n1', tenant: 'shop', app: 'web' }])).toEqual({ sections: ['nodes', 'tenants'], tenants: ['shop'] });
    expect(homeAsk([{ kind: 'node-observation', name: 'n1' }])).toEqual({ sections: ['consensus', 'ingress', 'nodes'], tenants: [] });
    expect(homeAsk([{ kind: 'app', tenant: 'shop', name: 'web' }, { kind: 'vps', name: 'server/a' }])).toEqual({ sections: ['ingress', 'tenants', 'vps'], tenants: ['shop'] });
    // 어느 테넌트인지 모르는 참조가 끼면 카드는 모두 읽는다
    expect(homeAsk([{ kind: 'app', tenant: 'shop', name: 'web' }, { kind: 'node', name: 'n1' }]).tenants).toEqual([]);
    expect(homeAsk([{ kind: 'tenant', tenant: 'shop', name: 'shop' }]).tenants).toEqual([]);
  });

  const card = (id: string, apps: number) => ({ id, role: 'viewer', state: 'ok' as const, problems: 0, apps, containers: 0, usage: null });
  const now = {
    cluster: { admin: true, nodes: { state: 'ok' as const }, consensus: { state: 'ok' as const }, resources: null, ingress: null, certificates: null, vps: null },
    tenants: [card('a', 1), card('b', 1)],
    alarms: null,
    errors: [{ section: 'cluster.consensus', code: 'x' }, { section: 'tenants.a', code: 'y' }, { section: 'tenants.b', code: 'z' }],
    asOf: '1',
  } as unknown as HomeView;

  it('puts the answered sections in and keeps the others', () => {
    const got = { ...now, sections: ['tenants'], tenants: [card('b', 2)], cluster: { admin: true }, errors: [], asOf: '2' } as unknown as HomeView;
    const out = mergeHome(now, got, { sections: ['tenants'], tenants: ['b'] });
    expect(out.tenants.map((t) => `${t.id}${t.apps}`)).toEqual(['a1', 'b2']);
    expect(out.cluster.nodes).toEqual({ state: 'ok' });
    expect(out.errors.map((e) => e.section)).toEqual(['cluster.consensus', 'tenants.a']);
    expect(out.asOf).toBe('2');
  });

  it('takes a whole answer from a daemon that does not know sections', () => {
    const whole = { ...now, asOf: '3' };
    expect(mergeHome(now, whole, { sections: ['alarms'], tenants: [] })).toBe(whole);
  });

  it('keeps the cards and one line per section when the tenant list failed', () => {
    const got = { ...now, sections: ['nodes'], cluster: { admin: false, nodes: null, resources: null }, tenants: [], errors: [{ section: 'cluster.nodes', code: 'e1' }] } as unknown as HomeView;
    const once = mergeHome(now, got, { sections: ['nodes'], tenants: [] });
    const twice = mergeHome(once, got, { sections: ['nodes'], tenants: [] });
    expect(twice.errors.filter((e) => e.section === 'cluster.nodes')).toHaveLength(1);
    expect(twice.tenants).toHaveLength(2);
    const lost = { ...now, sections: ['tenants'], cluster: { admin: true }, tenants: [], errors: [{ section: 'tenants', code: 'e2' }] } as unknown as HomeView;
    const kept = mergeHome(mergeHome(now, lost, { sections: ['tenants'], tenants: [] }), lost, { sections: ['tenants'], tenants: [] });
    expect(kept.tenants).toHaveLength(2);
    expect(kept.errors.filter((e) => e.section === 'tenants')).toHaveLength(1);
  });
});
