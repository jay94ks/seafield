// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { retryDelay } from './backoff';

describe('retryDelay', () => {
  it('doubles up to a cap', () => {
    expect([0, 1, 2, 3, 9].map(retryDelay)).toEqual([10_000, 20_000, 40_000, 60_000, 60_000]);
    expect(retryDelay(-1)).toBe(10_000);
  });
});
