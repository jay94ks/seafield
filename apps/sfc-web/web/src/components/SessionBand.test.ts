// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from 'vitest';
import { bandVisible, mmss } from './SessionBand';

describe('로그인 연장 띠', () => {
  it('5분 전부터 보이고 닫으면 1분 전에 다시 보인다', () => {
    expect(bandVisible(301, false)).toBe(false);
    expect(bandVisible(300, false)).toBe(true);
    expect(bandVisible(120, true)).toBe(false);
    expect(bandVisible(60, true)).toBe(true);
    expect(bandVisible(0, false)).toBe(false);
  });
  it('m:ss', () => {
    expect(mmss(299)).toBe('4:59');
    expect(mmss(5)).toBe('0:05');
  });
});

describe('다시 로그인 중 거절', () => {
  it('자격 거절만 로그인 화면으로, 비밀번호 denied는 그 자리에서', async () => {
    const { relogRejected } = await import('../pages/Login');
    expect(relogRejected('user-disabled', 'password')).toBe(true);
    expect(relogRejected('credential-suspended', 'key')).toBe(true);
    expect(relogRejected('credential-expired', 'token')).toBe(true);
    expect(relogRejected('denied', 'key')).toBe(true);
    expect(relogRejected('denied', 'password')).toBe(false);
    expect(relogRejected('unavailable', 'key')).toBe(false);
    expect(relogRejected('session-expired', 'key')).toBe(false);
  });
});
