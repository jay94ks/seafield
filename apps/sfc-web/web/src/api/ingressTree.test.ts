// SPDX-License-Identifier: Apache-2.0

import { beforeEach, describe, expect, it } from 'vitest';
import { addrText, parseAddr, slotState, slotTargets, treeRows, b64Bytes, toB64, fromB64 } from './ingressTree';
import { mockTreeChange, resetIngressTree, treeView } from './mock/ingressTree';
import { registryPlace, registryPlaceOp, sendsText } from '../pages/IngressTree';

describe('ingress tree address', () => {
  it('reads sfcli ADDR', () => {
    expect(parseAddr('Shop.Example.com:80,443/api').addr).toEqual({ host: 'shop.example.com', ports: [80, 443], path: '/api' });
    expect(parseAddr('shop.example.com').addr).toEqual({ host: 'shop.example.com', path: '/' });
    expect(parseAddr('*.cdn.example.com/static/*').addr?.host).toBe('*.cdn.example.com');
    expect(parseAddr('shop..com').error).toBe('host');
    expect(parseAddr('shop.com:0').error).toBe('port');
    expect(parseAddr('shop.com:1:2').error).toBe('port');
    expect(parseAddr('').error).toBe('empty');
    expect(addrText({ host: 'a.b', ports: [8443], path: '/' })).toBe('a.b:8443');
    expect(addrText({ host: 'a.b', path: '/x' })).toBe('a.b/x');
  });
  it('base64 bodies count bytes', () => {
    expect(b64Bytes(toB64('가나'))).toBe(6);
    expect(fromB64(toB64('점검 중'))).toBe('점검 중');
  });
  it('registry place follows the authority port', () => {
    expect(registryPlace('registry.shop.internal')).toEqual({ address: 'registry.shop.internal', kind: 'host' });
    expect(registryPlace('registry.shop.internal:443')).toEqual({ address: 'registry.shop.internal', kind: 'host' });
    expect(registryPlace('reg.sfc:5000')).toEqual({ address: 'reg.sfc:5000', kind: 'port' });
    const op = registryPlaceOp('shop', { id: 'builtin', endpoint: 'registry.shop.internal' });
    expect(op).toMatchObject({ op: 'routable-set', address: 'registry.shop.internal', value: { kind: 'host', routable: { kind: 'registry/forward', config: { tenant: 'shop', registry: 'builtin' } } } });
  });
});

describe('ingress tree (mock)', () => {
  beforeEach(() => resetIngressTree());
  it('a tenant sees its domain, the cluster domain it holds and its slots', () => {
    const v = treeView('shop');
    expect(Object.keys(v.domains).sort()).toEqual(['shop.example', 'shop.example.com', 'shop.internal']);
    expect(v.slots.every((s) => s.owner.tenant === 'shop')).toBe(true);
    const c = treeView('-');
    expect(c.slots.some((s) => s.entries.some((e) => e.target.kind === 'cluster-app'))).toBe(true);
    expect(c.mappables.filter((m) => m.point?.pending).map((m) => m.at).sort()).toEqual(['api.shop.example', 'beta.shop.example']);
  });
  it('rows hang slots under their place with short labels', () => {
    const v = treeView('shop');
    const rows = treeRows(v);
    const label = (at: string) => rows.find((r) => r.s?.at === at)?.label;
    expect(label('shop.example.com/api/v1')).toBe('v1');
    expect(label('shop.example.com/api/v?')).toBe('v?');
    expect(label('shop.example.com')).toBe('*');
    expect(label('shop.example.com/admin')).toBe('admin');
    const api = rows.find((r) => r.m?.at === 'shop.example.com/api')!;
    const v1 = rows.find((r) => r.s?.at === 'shop.example.com/api/v1')!;
    expect(v1.depth).toBeGreaterThan(api.depth);
    // 패턴은 글자 그대로인 자리 뒤에
    expect(rows.findIndex((r) => r.s?.at === 'shop.example.com/api/v?')).toBeGreaterThan(rows.findIndex((r) => r.s?.at === 'shop.example.com/api/v2'));
    // 접힌 기본 포트 묶음은 줄이 없다
    const hostPorts = (h: string) => rows.filter((r) => r.m?.kind === 'port' && r.m.address.host === h).length;
    expect(hostPorts('old.shop.example.com')).toBe(0);
    expect(hostPorts('shop.example.com')).toBe(2);
    expect(rows.some((r) => r.m?.at === 'shop.example.com:8443')).toBe(true);
  });
  it('states come from the records', () => {
    const v = treeView('shop');
    const s = (at: string) => slotState(v, v.slots.find((x) => x.at === at)!).state;
    expect(s('shop.example.com/api/v1')).toBe('on');
    expect(s('shop.example.com/api/v2')).toBe('off');
    expect(s('old.shop.example.com')).toBe('no-target');
    expect(mockTreeChange('shop', false, [{ op: 'enable', address: 'shop.example.com/api', value: { kind: 'path', on: false } }])).toHaveProperty('changed');
    const w = treeView('shop');
    const x = slotState(w, w.slots.find((y) => y.at === 'shop.example.com/api/v1')!);
    expect(x.state).toBe('parent-off');
    expect(x.by?.at).toBe('shop.example.com/api');
  });
  it('auto slots refuse edits but take on/off and switch', () => {
    const v = treeView('shop');
    const v1 = v.slots.find((x) => x.at === 'shop.example.com/api/v1')!;
    expect(mockTreeChange('shop', false, [{ op: 'entry-remove', slot: v1.id, entry: v1.entries[1].id }])).toMatchObject({ code: 'INGRESS_AUTO_OWNED' });
    expect(mockTreeChange('shop', false, [{ op: 'switch', slot: v1.id, value: { off: [v1.entries[0].id], on: [] } }], v1.id)).toHaveProperty('changed');
    expect(treeView('shop').slots.find((x) => x.id === v1.id)!.entries[0].off).toBe(true);
    expect(mockTreeChange('shop', false, [{ op: 'slot-add', address: 'x.example.org/', value: { kind: 'balance' } }], v1.id)).toMatchObject({ code: 'INGRESS_OP_NOT_ALLOWED' });
  });
  it('adds a slot under an owned domain and refuses elsewhere', () => {
    const add = (address: string) => mockTreeChange('shop', false, [{ op: 'slot-add', address, value: { kind: 'balance', entries: [{ target: { kind: 'app', tenant: 'shop', name: 'shop-api-next', service: 'api', port: 9000 } }] } }]);
    expect(add('shop.example.com/api/v3')).toHaveProperty('changed');
    expect(add('shop.example.com/api/v3')).toMatchObject({ code: 'INGRESS_SLOT_TAKEN' });
    expect(add('elsewhere.org/')).toMatchObject({ code: 'INGRESS_DOMAIN_UNKNOWN' });
    expect(add('sfc.example.com/x')).toMatchObject({ code: 'INGRESS_NOT_OWNER' });
    expect(add('shop.example.com/.well-known/acme-challenge/x')).toMatchObject({ code: 'INGRESS_MAPPABLE_RESERVED' });
    const s = treeView('shop').slots.find((x) => x.at === 'shop.example.com/api/v3')!;
    expect(s.parent).toBe(treeView('shop').mappables.find((m) => m.at === 'shop.example.com/api')!.id);
    expect(sendsText(s)).toContain('shop-api-next');
  });
  it('the cluster approves a request and the tenant then owns it', () => {
    expect(mockTreeChange('shop', false, [{ op: 'domain-approve', address: 'api.shop.example' }])).toMatchObject({ code: 'INGRESS_NOT_OWNER' });
    expect(mockTreeChange('-', true, [{ op: 'domain-approve', address: 'api.shop.example' }])).toHaveProperty('changed');
    expect(treeView('-').mappables.find((m) => m.at === 'api.shop.example')!.point!.pending).toBeUndefined();
    expect(mockTreeChange('-', true, [{ op: 'domain-reject', address: 'beta.shop.example' }])).toHaveProperty('changed');
    expect(treeView('-').mappables.some((m) => m.at === 'beta.shop.example')).toBe(false);
  });
  it('a registry place needs the registry in the same scope', () => {
    const op = registryPlaceOp('shop', { id: 'builtin', endpoint: 'registry.shop.internal' })!;
    expect(mockTreeChange('shop', false, [op])).toHaveProperty('changed');
    const m = treeView('shop').mappables.find((x) => x.at === 'registry.shop.internal')!;
    expect(m.point?.routable?.resolved).toBe('registry/forward:v1');
    expect(slotTargets({ ...treeView('shop').slots[0], entries: [] }, 'app', 'nope')).toBe(false);
  });
});

describe('고르는 방식 · 맡기기 op', () => {
  it('slot-update는 지금 칸을 싣고 rotation만 바꾼다', async () => {
    const { rotationOp, delegateOp } = await import('../pages/IngressTree');
    const s = { id: 's1', kind: 'balance', order: 2, limits: { timeoutMS: 1000 }, disabled: { hold: 503 }, entries: [], revision: 3, at: 'a/', address: {}, owner: { kind: 'tenant' } } as never;
    expect(rotationOp(s, 'hash', 'cookie:sid')).toEqual({ op: 'slot-update', slot: 's1', value: { kind: 'balance', order: 2, rotation: { method: 'hash', key: 'cookie:sid' }, limits: { timeoutMS: 1000 }, disabled: { hold: 503 } } });
    expect((rotationOp(s, 'random', 'x').value as { rotation: unknown }).rotation).toEqual({ method: 'random' });
    // 재검사 시간(#1510): slot-update가 값 전체를 바꾸므로 지금 값을 싣고, 0이면 뺀다
    expect((rotationOp({ ...(s as object), recheck: 30 } as never, 'random', '').value as { recheck?: number }).recheck).toBe(30);
    expect((rotationOp({ ...(s as object), recheck: 30 } as never, 'random', '', 0).value as { recheck?: number }).recheck).toBeUndefined();
    const { parseRecheck } = await import('../pages/IngressTree');
    expect([parseRecheck(''), parseRecheck('10'), parseRecheck('300'), parseRecheck('9'), parseRecheck('301'), parseRecheck('1.5')]).toEqual([0, 10, 300, undefined, undefined, undefined]);
    expect(delegateOp('api.example.com', { kind: 'app', tenant: 'shop', app: 'php-shop' })).toEqual({ op: 'delegate', address: 'api.example.com', value: { kind: 'host', owner: { kind: 'app', tenant: 'shop', app: 'php-shop' } } });
  });
});

describe('오류 정보 노출 최소화 · error 규칙', () => {
  beforeEach(() => resetIngressTree());
  it('op 모양과 코드 읽기', async () => {
    const { parseMatch, errorAddOp, minimalOp, SEAFIELD_TARGET } = await import('../pages/IngressTree');
    expect(parseMatch('502, 503 5XX 500-504 timeout')).toEqual({ match: ['502', '503', '5xx', '500-504', 'timeout'], bad: [] });
    expect(parseMatch('50, abc').bad).toEqual(['50', 'abc']);
    expect(minimalOp('shop.example.com:443', true)).toEqual({ op: 'minimal-errors-set', address: 'shop.example.com:443', value: { on: true } });
    expect(errorAddOp('s1', ['502'], SEAFIELD_TARGET)).toEqual({ op: 'error-add', slot: 's1', value: { rule: { match: ['502'], to: '@seafield' } } });
  });
  it('mock: 규칙을 더하고 뺀다, 켠 포트에 표시', async () => {
    const { errorAddOp, minimalOp } = await import('../pages/IngressTree');
    const v = treeView('shop');
    const s = v.slots.find((x) => !x.auto && x.owner.tenant === 'shop')!;
    const n = s.errors?.length ?? 0;
    expect(mockTreeChange('shop', false, [errorAddOp(s.id, ['503'], '@seafield')])).toHaveProperty('changed');
    const s2 = treeView('shop').slots.find((x) => x.id === s.id)!;
    expect(s2.errors).toHaveLength(n + 1);
    expect(mockTreeChange('shop', false, [{ op: 'error-remove', slot: s.id, value: { index: n } }])).toHaveProperty('changed');
    expect(treeView('shop').slots.find((x) => x.id === s.id)!.errors?.length ?? 0).toBe(n);
    const port = v.mappables.find((m) => m.kind === 'port' && m.at.startsWith('shop.example.com:'))!;
    expect(mockTreeChange('shop', false, [minimalOp(port.at, true)])).toHaveProperty('changed');
    expect(treeView('shop').mappables.find((m) => m.at === port.at)!.point?.minimalErrors).toBe(true);
  });
});
