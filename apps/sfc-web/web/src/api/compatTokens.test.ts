// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from 'vitest';
import { compatTokenBody, tokenLabelError } from './compatTokens';

const base = { expected: 5, purposes: ['registry'], tenants: [], cluster: false, readOnly: false, label: ' ci-push ', format: 'bearer' as const, forOther: false };
describe('compatTokens', () => {
  it('builds a minimal body for self', () => {
    expect(compatTokenBody(base)).toEqual({ expected: 5, purposes: ['registry'], label: 'ci-push' });
  });
  it('requires a scope when creating for another account', () => {
    expect(compatTokenBody({ ...base, forOther: true })).toBeUndefined();
    expect(compatTokenBody({ ...base, forOther: true, tenants: ['shop'], format: 'pair', expiresIn: 60 })).toEqual({ expected: 5, purposes: ['registry'], tenants: ['shop'], label: 'ci-push', format: 'pair', expiresIn: 60 });
    expect(compatTokenBody({ ...base, forOther: true, cluster: true, tenants: ['shop'] })).toMatchObject({ cluster: true });
  });
  it('checks the label', () => {
    expect(tokenLabelError('')).toBeUndefined();
    expect(tokenLabelError('a'.repeat(65))).toBe('long');
    expect(tokenLabelError('a\nb')).toBe('line');
  });
});
