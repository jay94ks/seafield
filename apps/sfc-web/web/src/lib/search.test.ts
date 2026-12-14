// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { ingressHits, searchHits, type Hit } from './search';

const H: Hit[] = [
  { kind: '화면', label: '테넌트 › shop › 권한', to: '/system/tenants/shop' },
  { kind: '망', label: 'shop-net', sub: 'shop · 노드 2', to: '/shared/networks?net=shop-net' },
  { kind: '앱', label: 'php-shop', sub: 'shop · 정상', to: '/deploy/apps/shop/php-shop' },
  { kind: '앱', label: 'shop-api', sub: 'shop · 진행 중', to: '/deploy/apps/shop/shop-api' },
  { kind: '테넌트', label: 'shop', to: '/system/tenants/shop' },
  { kind: '노드', label: 'node-a', to: '/servers/node-a' },
];

describe('전체 찾기', () => {
  it('빈 찾기는 아무것도 없다', () => expect(searchHits(H, '  ')).toEqual([]));
  it('같은 이름, 앞이 같은 이름, 들어 있는 이름 순, 같으면 종류 순', () => {
    expect(searchHits(H, 'shop').map((h) => `${h.kind}:${h.label}`)).toEqual(['테넌트:shop', '앱:shop-api', '망:shop-net', '앱:php-shop', '화면:테넌트 › shop › 권한']);
  });
  it('여러 낱말은 모두 들어 있어야 한다(설명 포함)', () => {
    expect(searchHits(H, 'shop 진행').map((h) => h.label)).toEqual(['shop-api']);
  });
  it('작업 ID 꼴이면 작업 기록 바로 가기', () => {
    const r = searchHits(H, '1c9f9caa-47c0');
    expect(r[0]).toMatchObject({ kind: '작업 ID', to: '/system/ops?focus=1c9f9caa-47c0' });
    expect(searchHits(H, 'node')[0].kind).toBe('노드');
  });
});

describe('ingressHits', () => {
  const v = {
    tenants: [{ tenant: 't', external: true, hosts: ['legacy.example'], usage: [] }],
    instances: [
      { tenant: 't', app: 'web', node: 'n1', routes: [{ host: 'a.example' }, { host: 'b.example' }] },
      { tenant: 't', app: 'web', node: 'n2', routes: [{ host: 'a.example' }] },
    ],
  } as never;
  it('호스트는 앱·받는 노드 이름으로도 찾힌다', () => {
    const hits = ingressHits(v, true);
    expect(searchHits(hits, 'web').map((h) => h.label)).toContain('a.example');
    expect(searchHits(hits, 'n2').map((h) => h.label)).toContain('a.example');
    expect(searchHits(hits, 'n2').map((h) => h.label)).not.toContain('b.example');
  });
  it('앱과 노드마다 문장 결과, 호스트 수와 함께', () => {
    const hits = ingressHits(v, true);
    const app = hits.find((h) => h.label === 'web의 인그레스 호스트');
    expect(app).toMatchObject({ to: '/t/t/ingress/web', sub: 't · 호스트 2개' });
    expect(hits.find((h) => h.label === 'n1의 인그레스 호스트')?.to).toBe('/c/nodes/n1');
  });
  it('노드 문장은 시스템 관리자에게만, 앱을 모르는 호스트는 목록으로', () => {
    const hits = ingressHits(v, false);
    expect(hits.some((h) => h.label.startsWith('n1의'))).toBe(false);
    expect(hits.find((h) => h.label === 'legacy.example')?.to).toBe('/t/t/ingress');
    expect(hits.find((h) => h.label === 'web의 인그레스 호스트')?.tenant).toBe('t');
  });
});
