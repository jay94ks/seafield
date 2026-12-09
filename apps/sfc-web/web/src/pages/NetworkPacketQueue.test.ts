// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from 'vitest';
import { packetQueueInput } from './NetworkPacketQueue';

describe('망 패킷 큐 입력', () => {
  it('둘 다 비우면 지우기, 하나만 넣으면 오류', () => {
    expect(packetQueueInput('', '', 'KiB').value).toBeNull();
    expect(packetQueueInput('10', '', 'KiB').error).toBeTruthy();
  });
  it('범위: 패킷 1–65536, 바이트 1B–64MiB', () => {
    expect(packetQueueInput('65536', '64', 'MiB').value).toEqual({ Packets: 65536, Bytes: 64 * 1024 * 1024 });
    expect(packetQueueInput('65537', '1', 'B').error).toBeTruthy();
    expect(packetQueueInput('1', '65', 'MiB').error).toBeTruthy();
    expect(packetQueueInput('1', '0.5', 'B').error).toBeTruthy();
    expect(packetQueueInput('1', '1.5', 'KiB').value).toEqual({ Packets: 1, Bytes: 1536 });
  });
});
