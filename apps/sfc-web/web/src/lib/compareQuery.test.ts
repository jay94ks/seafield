// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from 'vitest';
import { parseCompare, withCompare } from './compareQuery';
import { paths } from './paths';

describe('버전 비교 주소', () => {
  it('쿼리를 작은 것부터 읽고, 잘못된 값은 버린다', () => {
    expect(parseCompare('?from=3&to=5')).toEqual([3, 5]);
    expect(parseCompare('to=2&from=7')).toEqual([2, 7]);
    expect(parseCompare('from=4')).toEqual([4]);
    expect(parseCompare('from=4&to=4')).toEqual([4]);
    expect(parseCompare('from=x&to=-1')).toEqual([]);
    expect(parseCompare('from=0&to=1.5')).toEqual([]);
    expect(parseCompare('')).toEqual([]);
  });
  it('쓸 때 다른 쿼리는 두고 from/to만 바꾼다', () => {
    expect(withCompare('a=1&from=9&to=10', [5, 3])).toBe('a=1&from=3&to=5');
    expect(withCompare('a=1&from=9', [])).toBe('a=1');
    expect(withCompare('', [6])).toBe('from=6');
  });
  it('paths.appCompare는 작은 쪽을 from으로 둔다', () => {
    expect(paths.appCompare('t', 'a b', 9, 4)).toBe('/t/t/apps/a%20b/revisions?from=4&to=9');
  });
});
