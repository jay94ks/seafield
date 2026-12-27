// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from 'vitest';
import { ApiError } from '../api/client';
import { sourceGone } from './revisions';

const answer = (status: number, code: string) => new ApiError(status, { code, message: '' });

describe('sourceGone', () => {
  it('is true only where sfcd says it does not hold the file', () => {
    expect(sourceGone(answer(502, 'version-reclaimed'))).toBe(true);
    expect(sourceGone(answer(502, 'original-not-retained'))).toBe(true);
    expect(sourceGone(answer(404, 'missing'))).toBe(true);
    expect(sourceGone(answer(503, 'disconnected'))).toBe(false);
    expect(sourceGone(answer(403, 'denied'))).toBe(false);
    expect(sourceGone(new TypeError('Failed to fetch'))).toBe(false);
  });
});
