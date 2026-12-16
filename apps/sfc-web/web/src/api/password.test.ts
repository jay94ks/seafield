// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { newPasswordName, passwordOk } from './password';

describe('password helpers', () => {
  it('names the credential password-YYYYMMDDHHMMSS in UTC', () => {
    expect(newPasswordName(new Date(Date.UTC(2026, 11, 15, 9, 5, 7)))).toBe('password-20261215090507');
  });
  it('counts code points, six at least', () => {
    expect(passwordOk('12345')).toBe(false);
    expect(passwordOk('123456')).toBe(true);
    expect(passwordOk('가나다라마')).toBe(false);
    expect(passwordOk('가나다라마바')).toBe(true);
  });
});
