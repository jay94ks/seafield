// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from 'vitest';
import { ingressReads } from './ingressReads';

const base = { inTenant: false, treeTab: false, pick: '', dialog: false, hostBlocks: false };

describe('ingress screen reads', () => {
  it('reads the list once on the gateway tab', () => {
    expect(ingressReads(base)).toEqual({ all: true, filtered: false, blocks: true });
  });
  it('reads the filtered list too when a node or tenant is picked', () => {
    expect(ingressReads({ ...base, pick: 'node-a' })).toEqual({ all: true, filtered: true, blocks: true });
  });
  it('reads no live list on a tenant route tab', () => {
    expect(ingressReads({ ...base, inTenant: true, treeTab: true, pick: 'shop' })).toEqual({ all: false, filtered: false, blocks: false });
  });
  it('reads only the tenant list on the tenant limits tab', () => {
    expect(ingressReads({ ...base, inTenant: true, pick: 'shop' })).toEqual({ all: false, filtered: true, blocks: false });
  });
  it('reads the list on a cluster tree tab only for the dialog or a host block', () => {
    const tree = { ...base, treeTab: true };
    expect(ingressReads(tree).all).toBe(false);
    expect(ingressReads({ ...tree, dialog: true }).all).toBe(true);
    expect(ingressReads({ ...tree, hostBlocks: true }).all).toBe(true);
  });
});
