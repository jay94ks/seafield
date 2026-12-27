// SPDX-License-Identifier: Apache-2.0
import { expect, test } from 'vitest';
import { lineDiff, sideRows } from './diff';

test('a changed block is paired line by line and the shorter side is empty', () => {
  expect(sideRows(lineDiff('a\nb\nc', 'a\nB\nB2\nc'))).toEqual([
    ['a', 'a', false],
    ['b', 'B', true],
    [undefined, 'B2', true],
    ['c', 'c', false],
  ]);
});
