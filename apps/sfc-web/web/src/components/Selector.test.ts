// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from 'vitest';
import { choiceAfterSearch, chosenRow } from './Selector';

type R = { it: { id: string }; free?: boolean; off?: boolean };
const can = (r: R) => !r.off;
const rows: R[] = [{ it: { id: 'qa' } }, { it: { id: 'qa2' }, off: true }, { it: { id: 'qa5u' } }];

describe('하나 고르기: 고른 줄', () => {
  it('창을 열 때 고른 값이 없으면 단추가 꺼진다(첫 줄을 저절로 고르지 않는다)', () => {
    expect(chosenRow(rows, undefined, can)).toBeUndefined();
  });
  it('누른 줄이 고른 줄이 된다', () => {
    expect(chosenRow(rows, 'qa5u', can)?.it.id).toBe('qa5u');
  });
  it('고를 수 없는 줄이나 목록에 없는 값은 고른 것이 아니다', () => {
    expect(chosenRow(rows, 'qa2', can)).toBeUndefined();
    expect(chosenRow(rows, 'gone', can)).toBeUndefined();
  });
  it('찾기 글이 있으면 처음 고를 수 있는 줄, 비면 처음 값으로', () => {
    expect(choiceAfterSearch([rows[1], rows[2]], 'qa', 'qa', can)).toBe('qa5u');
    expect(choiceAfterSearch(rows, '  ', 'qa', can)).toBe('qa');
    expect(choiceAfterSearch([rows[1]], 'x', undefined, can)).toBeUndefined();
  });
});
