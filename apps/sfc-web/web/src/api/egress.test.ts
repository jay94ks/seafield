// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from 'vitest';
import { canonEgress, checkEgress, covers, isAll, kindLine, nearFirst, parseEgress } from './egress';

describe('바깥 연결 항목 해석', () => {
  it('주소·대역·도메인·*.도메인을 알아보고 저장 꼴로 바꾼다', () => {
    expect(parseEgress('9.9.9.9')?.kind).toBe('addr');
    expect(parseEgress('1.1.1.0/24')).toMatchObject({ kind: 'prefix', text: '1.1.1.0/24', bits: 24 });
    expect(parseEgress('API.Example.com.')).toMatchObject({ kind: 'domain', text: 'api.example.com' });
    expect(parseEgress('*.Sentry.io')).toMatchObject({ kind: 'wildcard', text: '*.sentry.io', name: 'sentry.io' });
    expect(canonEgress('한국.kr')).toBe('xn--3e0b707e.kr');
    // 숫자 이름은 IPv4로 바꾸지 않는다(sfcd도 도메인으로 받음)
    expect(parseEgress('1.2.3')?.kind).toBe('domain');
  });
  it('포트·IPv6·호스트 비트·한 마디 이름은 받지 않는다', () => {
    for (const s of ['api.example.com:443', '1.1.1.1:53', '2606:4700::1111', '1.1.1.1/24', '1.1.1.0/33', 'localhost', '*.', 'a b.com', '-a.com']) expect(parseEgress(s)).toBeUndefined();
  });
  it('단계별 사설·예약 검사', () => {
    expect(checkEgress('192.168.0.0/16', 'tenant', 'allow')).toBe('PRIVATE_ENTRY');
    expect(checkEgress('192.168.1.20/32', 'cluster', 'allow')).toBeUndefined();
    expect(checkEgress('10.254.0.0/16', 'cluster', 'allow')).toBe('RESERVED_ENTRY');
    expect(checkEgress('127.0.0.1', 'cluster', 'allow')).toBe('RESERVED_ENTRY');
    // 사설과 일부만 겹치는 넓은 대역은 공개
    expect(checkEgress('0.0.0.0/0', 'tenant', 'allow')).toBeUndefined();
    expect(isAll('0.0.0.0/0')).toBe(true);
    // 금지는 어느 대역이든 받는다
    expect(checkEgress('10.0.0.0/8', 'tenant', 'deny')).toBeUndefined();
    expect(checkEgress('api.example.com:443', 'tenant', 'allow')).toBe('INVALID_ENTRY');
  });
  it('금지가 허용을 다 덮는지(netpolicy Covers)', () => {
    expect(covers('45.33.0.0/16', '45.33.10.0/24')).toBe(true);
    expect(covers('45.33.0.0/16', '45.33.10.5')).toBe(true);
    expect(covers('45.33.10.0/24', '45.33.0.0/16')).toBe(false);
    expect(covers('*.ads.example', 'x.ads.example')).toBe(true);
    expect(covers('*.ads.example', '*.ads.example')).toBe(true);
    expect(covers('*.ads.example', 'ads.example')).toBe(false);
    expect(covers('pastebin.com', 'pastebin.com')).toBe(true);
    expect(covers('pastebin.com', '*.pastebin.com')).toBe(false);
    expect(covers('pastebin.com', '1.1.1.1')).toBe(false);
  });
  it('종류 줄과 가까운 단계부터 보이기', () => {
    expect(kindLine(parseEgress('*.sentry.io')!)).toBe('하위 도메인 전부 · sentry.io 자신은 들지 않습니다');
    expect(kindLine(parseEgress('0.0.0.0/0')!)).toBe('대역 · 공개 인터넷 전체');
    const rows = [{ entry: 'a', from: { level: 'cluster' } }, { entry: 'b', from: { level: 'app' } }, { entry: 'c', from: { level: 'tenant' } }];
    expect(nearFirst(rows).map((r) => r.entry)).toEqual(['b', 'c', 'a']);
  });
});
