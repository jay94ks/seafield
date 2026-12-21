// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from 'vitest';
import { toOp } from './endpoints';
import { ResultCodeName } from './types';
import type * as D from './dto';

describe('resultReason', () => {
  it('keeps the sentence sfcd left for a NotMet (51) result', () => {
    const op = toOp({ id: 'op-1', action: 'deploy', state: 'failed', errorCode: 'result-51', resultCode: 51, resultReason: 'app web is not running', submittedAt: '', updatedAt: '' } as unknown as D.DOp);
    expect(op.resultReason).toBe('app web is not running');
    expect(op.resultCode).toBe(51);
    expect(ResultCodeName[51]).toBeTruthy();
  });
});
