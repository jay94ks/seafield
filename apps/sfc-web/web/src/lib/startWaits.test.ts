// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from 'vitest';
import { heldStarts } from '../components/AppStartWaits';

describe('held starts', () => {
  it('shows what waits and what stays stopped, not plain tries', () => {
    const base = { task: '1', node: 'n1', tries: 1 };
    expect(heldStarts([base, { ...base, task: '2', waitingSince: 5 }, { ...base, task: '3', stopped: true }]).map((r) => r.task)).toEqual(['2', '3']);
    expect(heldStarts(undefined)).toEqual([]);
  });
});
