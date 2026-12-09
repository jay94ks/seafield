// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, it } from 'vitest';
import { nodeLabel, rememberNodeNames, resetNodeNames } from './nodeNames';

describe('nodeLabel', () => {
  afterEach(resetNodeNames);
  it('shows name with a short id, or the id when the name is unknown', () => {
    rememberNodeNames([{ id: '2953b764c8bd48e0', name: 'jay1' }]);
    expect(nodeLabel('2953b764c8bd48e0')).toBe('jay1 (2953b764…)');
    expect(nodeLabel('6cc41a0217a7d4c7')).toBe('6cc41a0217a7d4c7');
    expect(nodeLabel('')).toBe('');
  });
});
