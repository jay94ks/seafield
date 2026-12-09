// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, it } from 'vitest';
import { nodeName, rememberNodeNames, resetNodeNames, typedNode } from './nodeNames';

describe('nodeNames', () => {
  afterEach(resetNodeNames);
  it('shows the name for a known id and the id otherwise', () => {
    rememberNodeNames([{ id: '9f3a1c0e5b7d22a8', name: 'jay2' }, { id: '0011223344556677' }]);
    expect(nodeName('9f3a1c0e5b7d22a8')).toBe('jay2');
    expect(nodeName('0011223344556677')).toBe('0011223344556677');
    expect(nodeName(undefined)).toBe('');
  });
  it('accepts the name or the id when typing to confirm', () => {
    rememberNodeNames([{ id: '9f3a1c0e5b7d22a8', name: 'jay2' }]);
    expect(typedNode('jay2', '9f3a1c0e5b7d22a8')).toBe(true);
    expect(typedNode('9f3a1c0e5b7d22a8', '9f3a1c0e5b7d22a8')).toBe(true);
    expect(typedNode('vps1', '9f3a1c0e5b7d22a8')).toBe(false);
  });
});
