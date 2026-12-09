// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from 'vitest';
import type { IngressTreeView, TMappable, TPoint } from '../api/ingressTree';
import { domainRows, myHostRequests } from './IngressDomains';

const m = (host: string, point: Partial<TPoint> & Pick<TPoint, 'owner'>): TMappable => {
  const id = `h:${host}`;
  return { id, kind: 'host', address: { host, path: '/' }, at: host, point: { id, kind: 'host', address: { host, path: '/' }, ...point } };
};
const shop = { kind: 'tenant', tenant: 'shop' };
const cluster = { kind: 'cluster' };
const view = (ms: TMappable[]): IngressTreeView => ({
  revision: 1,
  root: 1,
  mappables: ms,
  slots: [],
  domains: Object.fromEntries(ms.filter((x) => x.point?.domain).map((x) => [x.address.host, x.id])),
  orphans: [],
  asOf: '',
});

describe('인그레스 도메인 표', () => {
  const v = view([
    m('cmdlet.run', { owner: cluster, domain: true, certificates: [{ host: 'cmdlet.run' }] }),
    m('api.cmdlet.run', { owner: shop, pending: true, request: { by: 'alice', at: 1 } }),
    m('www.cmdlet.run', { owner: shop }),
    m('shop.example.com', { owner: shop, domain: true }),
    m('m.shop.example.com', { owner: shop }),
  ]);
  it('도메인마다 주인 · 승인 대기 수 · 인증서 수', () => {
    expect(domainRows(v).map((d) => [d.host, d.owner.kind, d.pending, d.certs])).toEqual([
      ['cmdlet.run', 'cluster', 1, 1],
      ['shop.example.com', 'tenant', 0, 0],
    ]);
  });
  it('내 host 요청: 클러스터 도메인 아래 것만, 승인 대기가 먼저', () => {
    expect(myHostRequests(v, 'shop').map((x) => x.at)).toEqual(['api.cmdlet.run', 'www.cmdlet.run']);
    expect(myHostRequests(v, 'lab')).toEqual([]);
  });
});
