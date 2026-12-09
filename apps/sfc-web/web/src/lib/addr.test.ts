// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { addrText, contains, isAddr, isPrivate, lastOf, ipString, parseAddr, rangeToCidrs, sizeText } from './addr';

const ok = (s: string) => {
  const a = parseAddr(s);
  if (!isAddr(a)) throw new Error(a.error);
  return a;
};

describe('parseAddr', () => {
  it('IPv4 주소 하나는 /32, 호스트 부분은 맞춘 값을 알린다', () => {
    expect(addrText(ok('203.0.113.7'))).toBe('203.0.113.7/32');
    const a = ok('10.20.3.0/23');
    expect(a.hostSet).toBe(true);
    expect(addrText(a)).toBe('10.20.2.0/23');
    expect(ipString(4, lastOf(a))).toBe('10.20.3.255');
    expect(sizeText(a)).toBe('512개');
  });
  it('틀린 값은 이유를 준다', () => {
    expect(parseAddr('10.0.0.300/8')).toHaveProperty('error');
    expect(parseAddr('10.0.0.0/33')).toHaveProperty('error');
    expect(parseAddr('node-a')).toHaveProperty('error');
  });
  it('IPv6를 줄여 쓴다', () => {
    expect(addrText(ok('2001:db8::1/32'))).toBe('2001:db8::/32');
    expect(addrText(ok('::1'))).toBe('::1/128');
    expect(sizeText(ok('2001:db8::/32'))).toBe('2^96개');
  });
  it('포함·사설', () => {
    expect(contains(ok('10.20.0.0/16'), ok('10.20.2.0/23'))).toBe(true);
    expect(contains(ok('10.20.0.0/16'), ok('10.21.0.0/16'))).toBe(false);
    expect(isPrivate(ok('192.168.1.0/24'))).toBe(true);
    expect(isPrivate(ok('203.0.113.0/24'))).toBe(false);
  });
});

describe('rangeToCidrs', () => {
  it('범위를 가장 작은 CIDR 묶음으로', () => {
    expect(rangeToCidrs('10.0.0.1-10.0.0.9')).toEqual(['10.0.0.1/32', '10.0.0.2/31', '10.0.0.4/30', '10.0.0.8/31']);
    expect(rangeToCidrs('10.0.0.0 - 10.0.0.255')).toEqual(['10.0.0.0/24']);
    expect(rangeToCidrs('10.0.0.9-10.0.0.1')).toBeUndefined();
    // 64묶음을 넘으면 자르지 않고 받지 않는다
    expect(rangeToCidrs('2001:db8::1-2001:db8::ffff:ffff:ffff:fffe')).toBeUndefined();
  });
});
