// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { moduleOn } from './ingress';

describe('ingress module state', () => {
  it('reads the daemon on|off|unknown strings', () => {
    expect(moduleOn('on', {})).toBe(true);
    expect(moduleOn('off', {})).toBe(false);
    expect(moduleOn('off', { external: {} })).toBe(false);
    expect(moduleOn('unknown', {})).toBe(false);
    expect(moduleOn('unknown', { local: {} })).toBe(true);
    expect(moduleOn(true, {})).toBe(true);
    expect(moduleOn(false, {})).toBe(false);
  });
});
