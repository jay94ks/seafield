// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from 'vitest';
import { alertAppCount, alertAppsText, alertLink, alertTone, sortAlerts, type OpsAlert } from './opsAlerts';

const A = (x: Partial<OpsAlert>): OpsAlert => ({ key: x.kind ?? 'k', kind: 'node-down', scope: 'cluster', title: 't', openedAt: '2026-11-30T01:00:00Z', ...x });

describe('운영 경보 띠', () => {
  it('alerts-blind는 늘 맨 위, 나머지는 새 것부터', () => {
    const out = sortAlerts([A({ key: 'a', openedAt: '2026-11-30T01:00:00Z' }), A({ key: 'b', kind: 'alerts-blind', openedAt: '2026-11-29T01:00:00Z' }), A({ key: 'c', openedAt: '2026-11-30T02:00:00Z' })]);
    expect(out.map((a) => a.key)).toEqual(['b', 'c', 'a']);
  });
  it('error는 빨강, warning은 주황, 모르는 종류는 주황', () => {
    expect(['node-down', 'quorum-degraded', 'certificate-expired', 'alerts-blind'].map((kind) => alertTone(A({ kind })))).toEqual(['er', 'er', 'er', 'er']);
    expect(['disk-low', 'memory-low', 'certificate-expiring', 'new-kind'].map((kind) => alertTone(A({ kind })))).toEqual(['wa', 'wa', 'wa', 'wa']);
  });
  it('링크: 사건이 있으면 사건, 없으면 노드·디스크·인증서, 감시 멈춤은 장애 대응 설정', () => {
    expect(alertLink(A({ node: 'jay4', incident: 'inc-1' }))?.to).toBe('/incidents/inc-1');
    expect(alertLink(A({ node: 'jay4' }))?.to).toBe('/c/nodes/jay4');
    expect(alertTone(A({ kind: 'start-gave-up' }))).toBe('er');
    expect(alertLink(A({ kind: 'start-gave-up', tenant: 'shop', app: 'php-shop' }))?.to).toBe('/t/shop/apps/php-shop');
    expect(alertLink(A({ kind: 'disk-low', node: 'jay3', fs: '/var/lib/sfc' }))?.to).toBe('/c/nodes/jay3/disks');
    expect(alertLink(A({ kind: 'certificate-expired', host: 'a.example.com' }))?.to).toBe('/c/domains/certs');
    expect(alertLink(A({ kind: 'alerts-blind', incident: 'inc-2' }))?.to).toBe('/incidents/policy');
  });
  it('node-down 앱 목록', () => {
    const a = A({ apps: { shop: ['php-shop', 'worker'], internal: ['api'], empty: [] } });
    expect(alertAppCount(a)).toBe(3);
    expect(alertAppsText(a)).toBe('shop: php-shop, worker / internal: api');
  });
});
