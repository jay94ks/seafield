// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { stopStage } from './stopOrder';

describe('stopStage', () => {
  it('goes hold → vote → release → done', () => {
    expect([stopStage(false, 0), stopStage(false, 2), stopStage(true, 2), stopStage(true, 0)]).toEqual(['hold', 'vote', 'release', 'done']);
  });
});
