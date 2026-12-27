// SPDX-License-Identifier: Apache-2.0
import { reasonWithCode } from '../lib/reasonText';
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

describe('resultReasonCode', () => {
  it('keeps the code next to the sentence, and an old record shows the sentence only', () => {
    const withCode = toOp({ id: 'op-2', action: 'deploy', state: 'failed', errorCode: 'result-51', resultCode: 51, resultReason: 'app web is not running', resultReasonCode: 'APP_EXECUTION_NOT_RUNNING', submittedAt: '', updatedAt: '' } as unknown as D.DOp);
    expect(reasonWithCode(withCode.resultReason!, withCode.resultReasonCode)).toBe('app web is not running [APP_EXECUTION_NOT_RUNNING]');
    const old = toOp({ id: 'op-3', action: 'deploy', state: 'failed', errorCode: 'result-51', resultCode: 51, resultReason: 'app web is not running', submittedAt: '', updatedAt: '' } as unknown as D.DOp);
    expect(reasonWithCode(old.resultReason!, old.resultReasonCode)).toBe('app web is not running');
  });
});
