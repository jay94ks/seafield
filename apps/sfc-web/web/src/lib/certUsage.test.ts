// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from 'vitest';
import { atLimit, certUsage } from './certUsage';

const now = Date.parse('2026-12-26T00:00:00Z');
const run = (hoursAgo: number, names: string[], ca?: string, account?: string) => ({ at: new Date(now - hoursAgo * 3600e3).toISOString(), names, domains: ['example.com'], ca, account });

describe('certUsage', () => {
  const issued = [run(167, ['a.example.com'], 'letsencrypt'), run(1, ['b.example.com'], 'letsencrypt'), run(2, ['a.example.com'], undefined, 'le'), run(169, ['a.example.com'], 'letsencrypt')];
  const accounts = [{ id: 'le', ca: 'letsencrypt' }] as never;

  it('counts the same names and the registered domain inside 7 days', () => {
    const u = certUsage(['A.example.com'], 'letsencrypt', issued, accounts, now);
    expect(u.set).toMatchObject({ count: 2, limit: 5 });
    expect(u.set.nextOut?.getTime()).toBe(now + 3600e3);
    expect(u.domains).toMatchObject([{ domain: 'example.com', count: 3, limit: 50 }]);
    expect(atLimit(u.set)).toBe(false);
  });

  it('gives no limit for another authority', () => {
    const u = certUsage(['a.example.com'], 'letsencrypt-staging', [run(1, ['a.example.com'], 'letsencrypt-staging')], accounts, now);
    expect(u.set).toMatchObject({ count: 1, limit: undefined });
  });
});
