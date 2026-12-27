// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { defaultPrefix, keepFirst, sourceTenants } from './blockChoices';

const route = (prefix: string, blocked = false) => ({ r: { prefix, blocked } });

describe('emergency block defaults', () => {
  it('keeps the source tenant chosen at open when the list arrives', () => {
    const atOpen = sourceTenants(undefined, [], ['shop', 'payments']);
    const chosen = atOpen[0];
    const later = sourceTenants(undefined, ['payments', 'shop'], atOpen);
    expect(chosen).toBe('shop');
    expect(later).toContain(chosen);
  });
  it('keeps the default path when a newer list has it blocked', () => {
    let kept = keepFirst(undefined, [route('/'), route('/admin')]);
    kept = keepFirst(kept, [route('/', true), route('/admin')]);
    expect(defaultPrefix(kept!)).toBe('/');
  });
});
