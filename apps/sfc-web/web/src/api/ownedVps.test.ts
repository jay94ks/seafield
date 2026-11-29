// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from 'vitest';
import { bwText, installCommand, money, nextMonthStart, protectState, supportedImage, type OwnedServer } from './ownedVps';

const srv = (x: Partial<OwnedServer> = {}): OwnedServer => ({ name: 'hs-1', account: 'a', instanceID: '1', install: 'ssh', protect: 'exclude', phase: 'running', ...x });

describe('owned VPS helpers', () => {
  it('formats bandwidth in 1000 units', () => {
    expect(bwText(3_100_000)).toBe('3.1 TB');
    expect(bwText(16_000_000)).toBe('16 TB');
    expect(bwText(850)).toBe('850 MB');
    expect(bwText(undefined)).toBe('—');
  });
  it('formats minor-unit money', () => {
    expect(money(5988, 'USD')).toBe('$59.88');
    expect(money(1200, 'JPY')).toBe('¥1,200');
  });
  it('accepts only Ubuntu 24.04 and 26.04 LTS', () => {
    expect(supportedImage('Ubuntu 24.04 LTS')).toBe(true);
    expect(supportedImage('ubuntu-26.04')).toBe(true);
    expect(supportedImage('Ubuntu 22.04 LTS')).toBe(false);
    expect(supportedImage('Debian 12')).toBe(false);
  });
  it('judges slow before held', () => {
    const now = new Date('2026-11-28T10:00:00Z');
    const limit = { at: 1, month: '2026-11', mode: 'exclude', usedMB: 1, monthMB: 2 };
    expect(protectState(srv(), undefined, now)).toBe('normal');
    expect(protectState(srv({ limit }), undefined, now)).toBe('held');
    expect(protectState(srv({ limit: { ...limit, month: '2026-10' } }), undefined, now)).toBe('normal');
    expect(protectState(srv({ limit }), { name: 'hs-1', updatedAt: 1, usedMB: 2, monthMB: 2 }, now)).toBe('slow');
  });
  it('resets on the 1st (UTC) and builds the install command', () => {
    expect(nextMonthStart(new Date('2026-12-31T23:00:00Z')).toISOString()).toBe('2027-01-01T00:00:00.000Z');
    expect(installCommand('sfc.example.com', 'hs-sg-1')).toBe('curl -fsS "https://sfc.example.com/.well-known/sfc/node/install.sh?name=hs-sg-1" | sh');
  });
});
