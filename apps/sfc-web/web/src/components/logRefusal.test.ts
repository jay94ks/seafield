// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { ApiError } from '../api/client';
import { errorText } from './states';

describe('log read refusals', () => {
  it('names each reason sfcd gives', () => {
    const title = (inputCode?: string) => errorText(new ApiError(422, { code: 'invalid', inputCode, message: '' })).title;
    for (const c of ['LOG_CURSOR_CAPACITY', 'LOG_WINDOW_LIMIT', 'CURSOR_EXPIRED']) expect(title(c)).not.toBe(title());
  });
});
