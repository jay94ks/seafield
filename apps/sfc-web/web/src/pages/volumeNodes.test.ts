// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from 'vitest';
import { ApiError } from '../api/client';
import { mountsGone, mountState } from './VolumeNodes';

describe('연결된 노드 카드', () => {
  it('저장소나 경로가 없을 때만 숨기고, 다른 실패는 보인다', () => {
    expect(mountsGone(new ApiError(404, { code: 'not-found' } as never))).toBe(true);
    expect(mountsGone(new ApiError(502, { code: 'transport' } as never))).toBe(false);
    expect(mountsGone(new Error('network'))).toBe(false);
  });
  it('아직 안 붙은 것은 까닭이 있을 때만 주의로 보인다', () => {
    expect(mountState({ state: 'detached' }).tone).toBe('un');
    expect(mountState({ state: 'detached', error: 'x' }).tone).toBe('wa');
  });
});
