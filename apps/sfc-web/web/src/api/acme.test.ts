// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from 'vitest';
import { ACME_ERROR, orderErrorText, publicCaRefuses, stepDetailText, stepLabel } from './acme';
import { certState } from '../pages/Certs';

describe('ACME 화면 낱말 (lab ACME 시험)', () => {
  it('빌리기 키 없음 영문 오류를 한국어로', () => {
    const o = { errorCode: 'account', steps: [{ name: 'preflight', state: 'failed' as const, at: '', detail: 'account le: the web automation account has no borrow key registered' }] };
    expect(orderErrorText(o)).toBe(ACME_ERROR['borrow-key-missing']);
  });
  it('HTTP-01 주문의 DNS 단계', () => {
    expect(stepLabel('txt', { name: 'txt', state: 'skipped', at: '' })).toContain('DNS 단계 없음(HTTP-01)');
    expect(stepLabel('txt', { name: 'txt', state: 'done', at: '', detail: '0 TXT record sets, 1 HTTP-01 tokens' })).toBe('확인용 HTTP 토큰 올리기');
    expect(stepDetailText('2 TXT record sets, 0 HTTP-01 tokens')).toBe('TXT 2개 · HTTP 토큰 0개');
  });
  it('첫 발급 실패는 갱신 실패가 아니다', () => {
    const base = { name: 'a', names: ['a.example'], account: 'le', keyTypes: ['ec256'], autoRenew: true, failures: 0, running: false };
    expect(certState({ ...base, lastOrder: 'o1' }, false).text).toBe('발급 실패');
    expect(certState(base, false).text).toBe('발급 전');
  });
});

describe('공개 인증 기관이 받지 않는 이름', () => {
  it('예약 최상위 이름과 한 칸 이름', () => {
    expect(publicCaRefuses('shop.lab.test')).toBe(true);
    expect(publicCaRefuses('*.home.arpa')).toBe(true);
    expect(publicCaRefuses('localhost')).toBe(true);
    expect(publicCaRefuses('shop.example.com')).toBe(false);
    expect(publicCaRefuses('*.jay.dev')).toBe(false);
  });
});
