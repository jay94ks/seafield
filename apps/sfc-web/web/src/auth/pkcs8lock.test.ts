// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, it, vi } from 'vitest';
import opensslPem from '../../../../../internal/identity/testdata/openssl-aes256.pem?raw';
import webPem from '../../../../../internal/identity/testdata/web-export.pem?raw';
import { lockPkcs8, unlockPkcs8 } from './pkcs8lock';
import { readPrivateKeyPem } from './keystore';

const data = (name: string) => (name === 'web-export.pem' ? webPem : opensslPem);
const hex = (b: Uint8Array) => Array.from(b, (x) => x.toString(16).padStart(2, '0')).join('');
const der = (pem: string) => Uint8Array.from(atob(pem.replace(/-----[^-]+-----|\s/g, '')), (c) => c.charCodeAt(0));

describe('잠근 PEM', () => {
  afterEach(() => vi.unstubAllGlobals());

  it('openssl이 만든 파일과 내보낸 파일을 연다', async () => {
    for (const name of ['openssl-aes256', 'web-export']) {
      expect(data(name + '.pem')).toContain('ENCRYPTED');
      const k = await readPrivateKeyPem(data(name + '.pem'), 'fixture-pass');
      expect(k).toHaveLength(48);
      await expect(readPrivateKeyPem(data(name + '.pem'), 'other-pass')).rejects.toThrow(/암호 문구가 맞지|Ed25519/);
    }
  });

  it('crypto.subtle이 없어도 같은 형식을 만들고 푼다', async () => {
    const plain = await readPrivateKeyPem(data('openssl-aes256.pem'), 'fixture-pass');
    const locked = await lockPkcs8(plain, 'pass-one-two', 2000);
    vi.stubGlobal('crypto', { getRandomValues: crypto.getRandomValues.bind(crypto) });
    expect(hex(await unlockPkcs8(der(locked), 'pass-one-two'))).toBe(hex(plain));
    const again = await lockPkcs8(plain, 'pass-one-two', 2000);
    vi.unstubAllGlobals();
    expect(hex(await unlockPkcs8(der(again), 'pass-one-two'))).toBe(hex(plain));
  });

  it('횟수가 범위를 벗어나면 계산하지 않고 거절한다', async () => {
    const plain = new Uint8Array(48);
    await expect(unlockPkcs8(der(await lockPkcs8(plain, 'p', 999)), 'p')).rejects.toThrow('이 방식으로 잠근 PEM');
    const d = der(data('openssl-aes256.pem'));
    d.set([0x02, 0x02, 0x00, 0x01], d.findIndex((x, i) => x === 2 && d[i + 1] === 2 && d[i + 2] === 8 && d[i + 3] === 0));
    await expect(unlockPkcs8(d, 'fixture-pass')).rejects.toThrow('이 방식으로 잠근 PEM');
  });
});
