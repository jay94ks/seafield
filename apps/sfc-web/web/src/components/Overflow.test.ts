// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from 'vitest';
import { midText, moreText } from './Overflow';

describe('글자 넘침 표기', () => {
  it('해시는 접두사를 두고 앞 8자…뒤 4자', () => {
    expect(midText('sha256:3f1a9c02aaaabbbbccccdddd9c02')).toBe('sha256:3f1a9c02…9c02');
    expect(midText('abc')).toBe('abc');
  });
  it('여러 값은 처음 몇 개와 외 N개, 남는 게 없으면 그대로', () => {
    expect(moreText(['a', 'b', 'c', 'd'], 2, '개')).toBe('a, b 외 2개');
    expect(moreText(['a', 'b'], 2, '개')).toBe('a, b');
  });
});
