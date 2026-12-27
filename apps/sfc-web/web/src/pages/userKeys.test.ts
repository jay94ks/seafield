// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { addKeyPayload, parsePublicKey } from './UserKeys';

const HEX = '9c1d'.repeat(15) + '77ab';

describe('공개키 추가', () => {
  it('hex 64자리만 받는다', () => {
    expect(parsePublicKey(` ed25519:${HEX.toUpperCase()} `)).toBe(HEX);
    for (const bad of ['', HEX.slice(2), `${HEX}00`, 'g'.repeat(64), '0'.repeat(64)]) expect(parsePublicKey(bad)).toBeUndefined();
  });
  it('관리자 추가는 증명 없이 보낸다', () => {
    const p = addKeyPayload('user-7', 'desk-2', HEX);
    expect(p).toEqual({ User: 'user-7', Credential: { ID: 'key-9c1d9c1d9c1d', Method: 'private-key', PublicKey: p.Credential.PublicKey }, Label: 'desk-2' });
    expect(p.Credential.PublicKey).toHaveLength(32);
    expect(p).not.toHaveProperty('Proof');
  });
});
