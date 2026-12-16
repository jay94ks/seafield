// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { registerPathError, registerPlace } from './registerPath';

describe('registerPathError', () => {
  it('accepts empty and clean relative paths', () => {
    for (const p of ['', 'media', 'data/db', 'a.b_c-d/e', 'a/b/c/d/e/f/g/h']) expect(registerPathError(p)).toBeUndefined();
  });
  it('refuses absolute, .., empty levels, odd characters and nine levels', () => {
    for (const p of ['/etc', '../x', 'a/../b', 'a//b', 'a/', './a', 'a b', 'a/b/c/d/e/f/g/h/i', 'x'.repeat(65)]) expect(registerPathError(p)).toBeTruthy();
  });
});

describe('registerPlace', () => {
  it('previews root/tenants/tenant/path, or the name when the path is empty', () => {
    expect(registerPlace('/srv/sfc/', 'shop', 'data/db', 'uploads')).toBe('/srv/sfc/tenants/shop/data/db');
    expect(registerPlace('/srv/sfc', 'shop', '', 'uploads')).toBe('/srv/sfc/tenants/shop/uploads');
    expect(registerPlace('disk2:/data', 'shop', '', 'uploads')).toBe('disk2:/data/tenants/shop/uploads');
  });
});
