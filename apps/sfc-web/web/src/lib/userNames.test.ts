// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { nameOf } from './userNames';

describe('배포한 사람 이름 (qa3 #5)', () => {
  const names = new Map([['b26a01', 'jay']]);
  it('sfcd actor user/<id>와 계정 ID를 이름으로 바꾼다', () => {
    expect(nameOf(names, 'user/b26a01')).toBe('jay');
    expect(nameOf(names, 'b26a01')).toBe('jay');
  });
  it('모르는 값은 그대로 둔다', () => {
    expect(nameOf(names, 'cd')).toBe('cd');
    expect(nameOf(names, 'user/ffff')).toBe('user/ffff');
    expect(nameOf(names, undefined)).toBeUndefined();
  });
});
