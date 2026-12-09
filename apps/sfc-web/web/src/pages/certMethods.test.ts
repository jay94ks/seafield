// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import type { DnsDomain } from '../api/dns';
import { autoMethod, effectiveMethod, methodChoices, methodsBody } from './Certs';

const d = (domain: string, provider: boolean): DnsDomain => ({ domain, provider: provider ? { id: 'p', vendor: 'cloudflare', name: 'cf' } : null, defaultTtl: 300, assignments: null });
const ds = [d('shop.example', true), d('plain.example', false)];

describe('인증서 이름별 확인 방식 (23-ui-57-59)', () => {
  it('자동: 공급자가 붙은 도메인 아래면 DNS, 아니면 HTTP, 와일드카드는 DNS만', () => {
    expect(autoMethod('www.shop.example', ds)).toBe('dns-01');
    expect(autoMethod('www.plain.example', ds)).toBe('http-01');
    expect(autoMethod('*.plain.example', ds)).toBeNull();
    expect(autoMethod('*.shop.example', ds)).toBe('dns-01');
  });
  it('고를 수 있는 방식', () => {
    expect(methodChoices('www.shop.example', ds)).toEqual(['dns-01', 'http-01']);
    expect(methodChoices('www.plain.example', ds)).toEqual(['http-01']);
    expect(methodChoices('*.shop.example', ds)).toEqual(['dns-01']);
  });
  it('고른 값이 자동보다 앞서고, 보낼 때는 고른 이름만 · 목록에 없는 이름은 뺀다', () => {
    expect(effectiveMethod('www.shop.example', ds, { 'www.shop.example': 'http-01' })).toBe('http-01');
    expect(methodsBody(['a.shop.example'], { 'a.shop.example': 'http-01', 'gone.shop.example': 'dns-01' })).toEqual({ 'a.shop.example': 'http-01' });
    expect(methodsBody(['a.shop.example'], {})).toEqual({});
  });
});
