// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { certRelations, domainRelations, appRelations, ingressHostRelations, networkRelations, nodeRelations, volumeRelations } from './relations';

const shape = { networks: ['front'], volumes: ['data'], secrets: ['db-pass'] };

describe('appRelations', () => {
  it('같은 노드는 한 번만, 순서는 노드·네트워크·볼륨·비밀·기록', () => {
    const r = appRelations('t', 'web', [{ node: 'n1' }, { node: 'n1' }, { node: 'n2' }], shape, (id) => id);
    expect(r.map((x) => x.items.length)).toEqual([2, 1, 1, 1, 1]);
    expect(r[0].items[0].to).toBe('/c/nodes/n1');
    expect(r[1].items[0].to).toBe('/t/t/network');
    expect(r[2].items[0].to).toBe('/t/t/data');
    expect(r[3].items[0]).toEqual({ label: 'db-pass', to: '/t/t/apps/web/secrets' });
    expect(r[4].items[0].to).toBe('/t/t/log');
  });
  it('읽기 전에는 기록만 남는다', () => {
    const r = appRelations('t', 'web', undefined, undefined, (id) => id);
    expect(r).toHaveLength(1);
  });
});

describe('nodeRelations', () => {
  it('앱은 테넌트/이름으로 한 번씩', () => {
    const r = nodeRelations('n1', [{ tenant: 't', app: 'a' }, { tenant: 't', app: 'a' }, { tenant: 'u', app: 'b' }]);
    expect(r[0].items.map((i) => i.to)).toEqual(['/t/t/apps/a', '/t/u/apps/b']);
    expect(r[1].items[0].to).toBe('/c/log');
  });
  it('작업이 없으면 비어 있다', () => {
    expect(nodeRelations('n1', []).map((x) => x.kind)).toEqual(['작업 기록']);
  });
});

describe('인그레스 호스트', () => {
  const gw = {
    instances: [
      { tenant: 't', app: 'web', node: 'n1', routes: [{ host: 'a.example' }, { host: 'a.example' }] },
      { tenant: 't', app: 'web', node: 'n2', routes: [{ host: 'a.example' }, { host: 'b.example' }] },
      { tenant: 't', app: 'other', node: 'n1', routes: [{ host: 'c.example' }] },
    ],
  };
  it('앱은 자기 호스트만, 중복 없이 인그레스 화면으로', () => {
    const r = appRelations('t', 'web', [], undefined, (x) => x, gw).find((x) => x.kind === '인그레스 호스트');
    expect(r?.items.map((i) => i.label)).toEqual(['a.example', 'b.example']);
    expect(r?.items[0].to).toBe('/t/t/ingress/-/web/a.example');
  });
  it('노드는 그 노드의 인스턴스 호스트만', () => {
    const r = nodeRelations('n1', [], gw).find((x) => x.kind === '인그레스 호스트');
    expect(r?.items.map((i) => i.label)).toEqual(['a.example', 'c.example']);
  });
});

describe('networkRelations', () => {
  it('멤버 노드와 도메인 영역, 멤버가 없으면 노드 목록', () => {
    const a = networkRelations('t', { name: 'net', nodes: ['x'], members: [{ node: 'n1' }, { node: 'n2' }, { node: 'n1' }], dns: { zone: 'net.t', enabled: true } }, (i) => i);
    expect(a[0].items.map((i) => i.to)).toEqual(['/c/nodes/n1', '/c/nodes/n2']);
    expect(a[1].items[0]).toEqual({ label: 'net.t', to: '/t/t/network/dns?net=net' });
    const b = networkRelations('t', { name: 'net', nodes: ['x'], members: [] }, (i) => i);
    expect(b).toEqual([{ kind: '노드', items: [{ label: 'x', to: '/c/nodes/x' }] }]);
  });
});


describe('volumeRelations', () => {
  it('노드·저장 경로·앱은 있는 것만, 같은 앱은 한 번', () => {
    const r = volumeRelations('t', { kind: 'fixed', node: 'n1', storage: 'fast', app: 'web', writer: 'web' }, (x) => x);
    expect(r.map((x) => x.kind)).toEqual(['노드', '저장 경로', '앱']);
    expect(r[1].items[0].to).toBe('/c/nodes/n1/storage');
    expect(r[2].items).toEqual([{ label: 'web', to: '/t/t/apps/web' }]);
  });
  it('이동 중이면 대상 노드가 붙는다', () => {
    const r = volumeRelations('t', { kind: 'shared', targetNode: 'n2' }, (x) => x);
    expect(r).toEqual([{ kind: '이동 대상', items: [{ label: 'n2', to: '/c/nodes/n2' }] }]);
  });
});

describe('ingressHostRelations', () => {
  const inst = [
    { tenant: 't', app: 'web', node: 'n1', routes: [{ host: 'a.example', certificates: [{ id: 'abcdef0123456789' }] }] },
    { tenant: 't', app: 'web', node: 'n2', routes: [{ host: 'a.example' }, { host: 'b.example' }] },
    { tenant: 't', app: 'other', node: 'n3', routes: [{ host: 'a.example' }] },
  ];
  it('앱, 이 호스트를 받는 노드, 인증서(앞 12자)', () => {
    const r = ingressHostRelations('t', 'web', 'a.example', inst, (x) => x);
    expect(r.map((x) => x.kind)).toEqual(['앱', '게이트웨이 노드', '인증서']);
    expect(r[1].items.map((i) => i.label)).toEqual(['n1', 'n2']);
    expect(r[2].items[0].label).toBe('abcdef012345');
  });
  it('받는 노드가 없으면 앱만', () => {
    expect(ingressHostRelations('t', 'web', 'zzz', inst, (x) => x).map((x) => x.kind)).toEqual(['앱']);
  });
});

describe('domainRelations', () => {
  it('배정된 테넌트는 한 번씩, 인증서 목록은 늘 있다', () => {
    const r = domainRelations('a.example', [{ tenant: 't', names: ['x'] }, { tenant: 't', names: ['y'] }, { tenant: 'u', names: [] }]);
    expect(r[0].items.map((i) => i.to)).toEqual(['/t/t/ingress', '/t/u/ingress']);
    expect(r[1].items[0].to).toBe('/system/domains/certs');
    expect(domainRelations('a.example', null).map((x) => x.kind)).toEqual(['인증서']);
  });
});

describe('certRelations', () => {
  it('서빙 노드는 한 번씩, 같은 이름의 다른 인증서는 자기 자신 빼고', () => {
    const c = { id: 'c1', links: [{ host: 'a', servedBy: ['n1', 'n2'] }, { host: 'b', servedBy: ['n1'] }] };
    const r = certRelations(c, [{ id: 'c1', names: ['a'] }, { id: 'c2abcdefghijkl', names: ['a'] }], (x) => x);
    expect(r[0].items.map((i) => i.to)).toEqual(['/c/nodes/n1', '/c/nodes/n2']);
    expect(r[1].items).toEqual([{ label: 'a c2abcdefghij', to: '/system/domains/certs/c2abcdefghijkl' }]);
  });
  it('링크가 없으면 비어 있다', () => {
    expect(certRelations({ id: 'c', links: [] }, [], (x) => x)).toEqual([]);
  });
});
