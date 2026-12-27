// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from 'vitest';
import type { AppRevision } from '../api/types';
import { lastGoodBefore, lineCounts, versionOfOp } from './deployChange';
import { lineDiff } from './diff';

const rev = (version: number, status: string, operation = `op-${version}`): AppRevision => ({ version, status, operation, digest: '', submitter: '', at: '' });
const list = [rev(5, 'succeeded'), rev(4, 'failed'), rev(3, 'succeeded'), rev(2, 'succeeded')];

describe('deployChange', () => {
  it('finds the version an operation made', () => {
    expect(versionOfOp(list, 'op-4')).toBe(4);
    expect(versionOfOp(list, 'none')).toBeUndefined();
  });
  it('compares with the newest earlier version that ran', () => {
    expect(lastGoodBefore(list, 5)).toBe(3);
    expect(lastGoodBefore(list, 2)).toBeUndefined();
  });
  it('counts the changed lines', () => {
    expect(lineCounts(lineDiff('a\nb\n', 'a\nc\nd\n'))).toEqual({ add: 2, del: 1 });
  });
});
