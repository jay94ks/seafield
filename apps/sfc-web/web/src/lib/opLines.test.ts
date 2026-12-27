// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from 'vitest';
import { opLines } from '../api/endpoints';

describe('operation lines', () => {
  it('shows what a running operation waits on, not the steps of an ended one', () => {
    expect(opLines({ Status: 'running', Steps: ['server n1 is getting the images'] }).waiting).toHaveLength(1);
    expect(opLines({ Status: 'succeeded', Steps: ['pull', 'start'] }).waiting).toEqual([]);
    expect(opLines({ Status: 'failed', Failures: ['x'] })).toEqual({ failures: ['x'], waiting: [] });
  });
});
