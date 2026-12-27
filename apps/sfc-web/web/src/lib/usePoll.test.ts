// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { noteLiveAt, readLiveAt } from '../api/client';
import { currentAt } from './usePoll';

describe('live number of a read', () => {
  it('takes the smallest of several requests, and nothing known if one has none', () => {
    const a = new AbortController().signal;
    expect(readLiveAt(a)).toBe(0);
    noteLiveAt(a, '12');
    noteLiveAt(a, '10');
    noteLiveAt(a, '15');
    expect(readLiveAt(a)).toBe(10);
    noteLiveAt(a, null);
    noteLiveAt(a, '20');
    expect(readLiveAt(a)).toBe(0);
  });

  it('reads again only what began before the start point or has no number', () => {
    expect(currentAt(0, 5)).toBe(false);
    expect(currentAt(4, 5)).toBe(false);
    expect(currentAt(5, 5)).toBe(true);
    expect(currentAt(6, 5)).toBe(true);
  });
});
