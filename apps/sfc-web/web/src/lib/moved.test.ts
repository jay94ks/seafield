// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from 'vitest';
import { movedTo, SETTINGS_MOVES } from './moved';

describe('moved addresses', () => {
  it('keeps the rest of the path, the query and the hash', () => {
    expect(movedTo('/c/policy', '', '', '/c/policy', '/c/settings/policy')).toBe('/c/settings/policy');
    expect(movedTo('/c/policy/firewall', '?node=a', '#x', '/c/policy', '/c/settings/policy')).toBe('/c/settings/policy/firewall?node=a#x');
    expect(movedTo('/c/backup/web', '', '', '/c/backup', '/c/settings/backup')).toBe('/c/settings/backup/web');
  });
  it('does not touch another address that only starts the same', () => {
    expect(movedTo('/c/policy-x', '', '', '/c/policy', '/c/settings/policy')).toBeUndefined();
    expect(movedTo('/c/settings/policy', '', '', '/c/policy', '/c/settings/policy')).toBeUndefined();
  });
  it('moves every folded old address under /c/settings', () => {
    for (const [from, to] of SETTINGS_MOVES) expect(to.startsWith('/c/settings/') && !from.startsWith('/c/settings')).toBe(true);
  });
  it('leaves no screen linking to an old address', () => {
    const files = import.meta.glob('../**/*.{ts,tsx}', { query: '?raw', import: 'default', eager: true }) as Record<string, string>;
    const left = Object.entries(files)
      .filter(([name]) => !/\.test\.|\/moved\.ts$/.test(name))
      .filter(([, text]) => /['"`]\/c\/(policy|backup)(['"`/?#])/.test(text))
      .map(([name]) => name);
    expect(Object.keys(files).length).toBeGreaterThan(100);
    expect(left).toEqual([]);
  });
});
