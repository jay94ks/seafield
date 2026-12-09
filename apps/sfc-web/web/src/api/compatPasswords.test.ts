// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { compatPasswordError, expiryState, overlapping } from './compatPasswords';
import { toUser } from './endpoints';

describe('외부 도구용 비밀번호 (#1356)', () => {
  it('직접 입력: 6자 이상, sfr_ 아님, 한 줄', () => {
    expect(compatPasswordError('')).toBeUndefined();
    expect(compatPasswordError('abc12')).toBe('6');
    expect(compatPasswordError('sfr_abcdef')).toBe('sfr');
    expect(compatPasswordError('abcdef\nx')).toBe('line');
    expect(compatPasswordError('correct-horse')).toBeUndefined();
  });
  it('용도 겹침: * 는 모두와 겹치고, 자리를 바꾸는 것은 하나일 때만', () => {
    const list = [
      { id: 'c1', purposes: ['registry'] },
      { id: 'c2', purposes: ['s3'] },
    ];
    expect(overlapping(list, ['registry'])).toEqual(['c1']);
    expect(overlapping(list, ['registry', 's3'])).toEqual(['c1', 'c2']);
    expect(overlapping(list, ['*'])).toEqual(['c1', 'c2']);
    expect(overlapping([{ id: 'c3', purposes: ['*'] }], ['sftp'])).toEqual(['c3']);
    expect(overlapping(list, ['sftp'])).toEqual([]);
  });
  it('만료: 없음 · 지남 · 14일 안 · 그 밖', () => {
    const now = Date.parse('2026-12-01T00:00:00Z');
    expect(expiryState(undefined, now)).toBe('none');
    expect(expiryState('2026-11-30T00:00:00Z', now)).toBe('expired');
    expect(expiryState('2026-12-10T00:00:00Z', now)).toBe('soon');
    expect(expiryState('2027-02-28T00:00:00Z', now)).toBe('ok');
  });
  it('목록 줄: compat-password는 kind compat, Unix 초 만료와 Go 필드 이름도 받는다', () => {
    const u = toUser({ id: 'u1', username: 'a', revision: 1, enabled: true, systemAdmin: false, credentials: [{ id: 'c1', method: 'compat-password', enabled: true, expiresAt: 1800000000, Purposes: ['registry'], Tenants: ['shop'], ReadOnly: true } as never] });
    expect(u.credentials[0]).toMatchObject({ kind: 'compat', expiresAt: new Date(1800000000 * 1000).toISOString(), compat: { purposes: ['registry'], tenants: ['shop'], cluster: false, readOnly: true } });
  });
});
