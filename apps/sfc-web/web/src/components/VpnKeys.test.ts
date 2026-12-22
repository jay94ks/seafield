// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from 'vitest';
import { credKindOf } from '../api/endpoints';
import { parseVpnPublicKey, validVpnKeyName } from './VpnKeys';

describe('VPN 접속 키', () => {
  it('wireguard-key 방식은 로그인 수단이 아닌 vpn 종류다', () => {
    expect(credKindOf('wireguard-key')).toBe('vpn');
    expect(credKindOf('private-key')).toBe('key');
    expect(credKindOf('password')).toBe('password');
  });
  it('wg pubkey 출력(44자 base64, 32바이트)만 받는다', () => {
    const ok = btoa(String.fromCharCode(...new Array(32).fill(7)));
    expect(parseVpnPublicKey(ok)).toHaveLength(32);
    expect(parseVpnPublicKey(` ${ok}\n`)).toHaveLength(32);
    expect(parseVpnPublicKey(btoa(String.fromCharCode(...new Array(32).fill(0))))).toBeUndefined();
    expect(parseVpnPublicKey(btoa('short'))).toBeUndefined();
    expect(parseVpnPublicKey('')).toBeUndefined();
  });
  it('이름은 소문자·숫자·대시', () => {
    expect(validVpnKeyName('phone-1')).toBe(true);
    expect(validVpnKeyName('Phone')).toBe(false);
    expect(validVpnKeyName('-x')).toBe(false);
    expect(validVpnKeyName('')).toBe(false);
  });
});
