// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from 'vitest';
import { isV1Path } from './scopePaths';
import { paths } from './paths';

describe('paths', () => {
  it('never builds a v1 address', () => {
    const all = [
      paths.nodes(), paths.node('node-a'), paths.clusterLog(), paths.apps('shop'), paths.appsArchived('shop'), paths.app('shop', 'web'),
      paths.networks('shop'), paths.ingress('shop'), paths.ingressApp('shop', 'web'), paths.volumes('shop'), paths.vault('shop'), paths.log('shop', 'op1'),
    ];
    for (const p of all) expect(isV1Path(p.split('?')[0]), p).toBe(false);
  });
  it('escapes names and opens an operation row', () => {
    expect(paths.app('a b', 'c/d')).toBe('/t/a%20b/apps/c%2Fd');
    expect(paths.log('shop', 'x y')).toBe('/t/shop/log?focus=x%20y');
    expect(paths.log('shop')).toBe('/t/shop/log');
  });
  it('matches what the v1 table gives for the same screen', async () => {
    const { toV2 } = await import('./scopePaths');
    const ctx = { tenant: 'shop', admin: false };
    expect(toV2('/deploy/apps/shop/web', ctx)).toBe(paths.app('shop', 'web'));
    expect(toV2('/shared/networks', ctx)).toBe(paths.networks('shop'));
    expect(toV2('/shared/volumes', ctx)).toBe(paths.volumes('shop'));
    expect(toV2('/shared/vault', ctx)).toBe(paths.vault('shop'));
    expect(toV2('/deploy/archived', ctx)).toBe(paths.appsArchived('shop'));
    expect(toV2('/servers/node-a', ctx)).toBe(paths.node('node-a'));
  });
});
