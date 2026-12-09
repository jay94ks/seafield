// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from 'vitest';
import { accessDelta, accessPolicyError, normAccessPolicy, splitSeconds } from './accessPolicy';

describe('accessPolicy', () => {
  const p = normAccessPolicy({ revision: 3, accessTokenSeconds: 1800 });
  it('fills defaults and effective', () => {
    expect(p.supported).toBe(true);
    expect(p.refreshTokenSeconds).toBe(0);
    expect(p.effective).toEqual({ accessTokenSeconds: 1800, refreshTokenSeconds: 86400 });
    expect(normAccessPolicy({ supported: false }).supported).toBe(false);
  });
  it('splits into the largest exact unit', () => {
    expect(splitSeconds(86400)).toEqual({ n: 1, unit: 'd' });
    expect(splitSeconds(7200)).toEqual({ n: 2, unit: 'h' });
    expect(splitSeconds(1800)).toEqual({ n: 30, unit: 'm' });
  });
  it('sends only changed fields, 0 resets', () => {
    expect(accessDelta({ accessTokenSeconds: 1800, refreshTokenSeconds: 0 }, { accessTokenSeconds: 1800, refreshTokenSeconds: 0 })).toBeUndefined();
    expect(accessDelta({ accessTokenSeconds: 1800, refreshTokenSeconds: 0 }, { accessTokenSeconds: 0, refreshTokenSeconds: 0 })).toEqual({ access_token_seconds: 0 });
  });
  it('checks range and order', () => {
    expect(accessPolicyError(p, { accessTokenSeconds: 60, refreshTokenSeconds: 0 })).toBe('range-access');
    expect(accessPolicyError(p, { accessTokenSeconds: 0, refreshTokenSeconds: 40 * 86400 })).toBe('range-refresh');
    expect(accessPolicyError(p, { accessTokenSeconds: 86400, refreshTokenSeconds: 3600 })).toBe('order');
    // 0(기본 refresh 1일)과 access 24시간은 같으므로 괜찮다
    expect(accessPolicyError(p, { accessTokenSeconds: 86400, refreshTokenSeconds: 0 })).toBeUndefined();
  });
});
