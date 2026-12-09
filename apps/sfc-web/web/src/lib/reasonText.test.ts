// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { ApiError } from '../api/client';
import { errorText } from '../components/states';
import { ERROR_TEXT, opReason } from './reasonText';

describe('HTTP 오류로 온 sfcd 까닭 코드', () => {
  it('op 까닭과 같은 문장 (qa4 VOLUME_LIMIT_MISSING)', () => {
    expect(errorText(new ApiError(422, { code: 'VOLUME_LIMIT_MISSING' })).title).toBe(ERROR_TEXT.VOLUME_LIMIT_MISSING);
    expect(errorText(new ApiError(422, { code: 'VOLUME_SIZE_REQUIRED' })).title).toBe(ERROR_TEXT.VOLUME_SIZE_REQUIRED);
  });
  it('소문자 코드는 화면 오류 문구를 그대로', () => {
    expect(errorText(new ApiError(503, { code: 'unavailable' })).title).not.toBe(ERROR_TEXT.unavailable);
  });
});

describe('op 까닭', () => {
  it('앞 배포에 막힌 배포는 그 배포 ID·상태를 넣는다', () => {
    expect(opReason({ errorCode: 'earlier-deployment-unsettled', blocker: { operation: 'op-7', status: 'Verifying' } })).toContain('op-7');
    expect(opReason({ errorCode: 'earlier-deployment-unsettled', blocker: { operation: 'op-7', status: 'Verifying' } })).toContain('Verifying');
    expect(opReason({ errorCode: 'earlier-deployment-unsettled' })).toBe(ERROR_TEXT['earlier-deployment-unsettled']);
    expect(opReason({ errorCode: 'X_UNKNOWN' })).toBe('X_UNKNOWN');
  });
});
