// SPDX-License-Identifier: Apache-2.0
/**
 * 암호로 잠근 표준 PKCS#8 PEM(ENCRYPTED PRIVATE KEY): PBES2 = PBKDF2 + AES-CBC.
 * `openssl pkey -in 파일`과 `sfcli key import`가 여는 형식입니다. crypto.subtle이 없는
 * 페이지(평문 HTTP)는 번들에 넣은 @noble 구현을 씁니다.
 */
import { bufferSource } from '../lib/cryptoCompat';
import { tr } from '../i18n';

export const LOCK_ROUNDS = 600_000;
const MIN_ROUNDS = 1000;
const MAX_ROUNDS = 10_000_000;

const PBES2 = '2a864886f70d01050d';
const PBKDF2 = '2a864886f70d01050c';
const PRF: Record<string, 'SHA-1' | 'SHA-256' | 'SHA-512'> = { '2a864886f70d0207': 'SHA-1', '2a864886f70d0209': 'SHA-256', '2a864886f70d020b': 'SHA-512' };
const AES: Record<string, number> = { '608648016503040102': 16, '608648016503040116': 24, '60864801650304012a': 32 };

const unsupported = () => new Error(tr('이 방식으로 잠근 PEM은 열 수 없습니다.'));
const wrongPass = () => new Error(tr('PEM 암호 문구가 맞지 않습니다.'));

const hexOf = (b: Uint8Array) => Array.from(b, (x) => x.toString(16).padStart(2, '0')).join('');
const fromHex = (h: string) => Uint8Array.from(h.match(/../g) ?? [], (x) => parseInt(x, 16));

function tlv(tag: number, ...parts: Uint8Array[]): Uint8Array {
  const n = parts.reduce((a, p) => a + p.length, 0);
  const len = n < 128 ? [n] : n < 256 ? [0x81, n] : [0x82, n >> 8, n & 255];
  const out = new Uint8Array(1 + len.length + n);
  out.set([tag, ...len]);
  let at = 1 + len.length;
  for (const p of parts) {
    out.set(p, at);
    at += p.length;
  }
  return out;
}

interface Node {
  tag: number;
  body: Uint8Array;
}

/** DER 한 겹을 읽습니다 */
function nodes(der: Uint8Array): Node[] {
  const out: Node[] = [];
  let at = 0;
  while (at < der.length) {
    const tag = der[at++];
    let len = der[at++];
    if (len === undefined || len === 0x80 || len > 0x83) throw unsupported();
    if (len > 0x80) {
      let n = 0;
      for (let i = len & 0x7f; i > 0; i--) n = n * 256 + (der[at++] ?? NaN);
      len = n;
    }
    if (!(at + len <= der.length)) throw unsupported();
    out.push({ tag, body: der.subarray(at, at + len) });
    at += len;
  }
  return out;
}

function expect(n: Node | undefined, tag: number): Uint8Array {
  if (!n || n.tag !== tag) throw unsupported();
  return n.body;
}

const seq = (n: Node | undefined) => nodes(expect(n, 0x30));

async function deriveKey(passphrase: string, salt: Uint8Array, rounds: number, hash: 'SHA-1' | 'SHA-256' | 'SHA-512', size: number): Promise<Uint8Array> {
  const pass = new TextEncoder().encode(passphrase);
  try {
    if (globalThis.crypto?.subtle) {
      const base = await crypto.subtle.importKey('raw', pass, 'PBKDF2', false, ['deriveBits']);
      return new Uint8Array(await crypto.subtle.deriveBits({ name: 'PBKDF2', hash, salt: bufferSource(salt), iterations: rounds }, base, size * 8));
    }
    const [{ pbkdf2Async }, sha2, legacy] = await Promise.all([import('@noble/hashes/pbkdf2.js'), import('@noble/hashes/sha2.js'), import('@noble/hashes/legacy.js')]);
    const h = hash === 'SHA-1' ? legacy.sha1 : hash === 'SHA-256' ? sha2.sha256 : sha2.sha512;
    return await pbkdf2Async(h, pass, salt, { c: rounds, dkLen: size });
  } finally {
    pass.fill(0);
  }
}

async function aesCbc(mode: 'encrypt' | 'decrypt', key: Uint8Array, iv: Uint8Array, data: Uint8Array): Promise<Uint8Array> {
  // 브라우저의 WebCrypto는 AES-192를 빼기도 합니다
  if (globalThis.crypto?.subtle && key.length !== 24) {
    const k = await crypto.subtle.importKey('raw', bufferSource(key), 'AES-CBC', false, [mode]);
    return new Uint8Array(await crypto.subtle[mode]({ name: 'AES-CBC', iv: bufferSource(iv) }, k, bufferSource(data)));
  }
  const { cbc } = await import('@noble/ciphers/aes.js');
  return cbc(key, iv)[mode](data);
}

const b64 = (b: Uint8Array) => btoa(String.fromCharCode(...b));

/** PKCS#8 바이트를 passphrase로 잠근 PEM으로 만듭니다 */
export async function lockPkcs8(pkcs8: Uint8Array, passphrase: string, rounds = LOCK_ROUNDS): Promise<string> {
  const salt = crypto.getRandomValues(new Uint8Array(16));
  const iv = crypto.getRandomValues(new Uint8Array(16));
  const key = await deriveKey(passphrase, salt, rounds, 'SHA-256', 32);
  try {
    const data = await aesCbc('encrypt', key, iv, pkcs8);
    const bytes: number[] = [];
    for (let n = rounds; n > 0; n = Math.floor(n / 256)) bytes.unshift(n % 256);
    if (bytes[0] & 0x80) bytes.unshift(0);
    const oid = (h: string) => tlv(6, fromHex(h));
    const der = tlv(
      0x30,
      tlv(
        0x30,
        oid(PBES2),
        tlv(0x30, tlv(0x30, oid(PBKDF2), tlv(0x30, tlv(4, salt), tlv(2, new Uint8Array(bytes)), tlv(0x30, oid('2a864886f70d0209'), tlv(5)))), tlv(0x30, oid('60864801650304012a'), tlv(4, iv))),
      ),
      tlv(4, data),
    );
    return `-----BEGIN ENCRYPTED PRIVATE KEY-----\n${b64(der).replace(/.{64}/g, '$&\n').replace(/\n$/, '')}\n-----END ENCRYPTED PRIVATE KEY-----\n`;
  } finally {
    key.fill(0);
  }
}

/** 잠긴 DER(EncryptedPrivateKeyInfo)을 풀어 PKCS#8 바이트를 돌려줍니다 */
export async function unlockPkcs8(der: Uint8Array, passphrase: string): Promise<Uint8Array> {
  const [alg, data] = seq(nodes(der)[0]);
  const [scheme, params] = seq(alg);
  if (hexOf(expect(scheme, 6)) !== PBES2) throw unsupported();
  const [kdf, enc] = seq(params);
  const [kdfOid, kdfParams] = seq(kdf);
  if (hexOf(expect(kdfOid, 6)) !== PBKDF2) throw unsupported();
  const [salt, count, ...rest] = seq(kdfParams);
  const rounds = expect(count, 2).reduce((n, x) => n * 256 + x, 0);
  const length = rest[0]?.tag === 2 ? rest.shift()!.body.reduce((n, x) => n * 256 + x, 0) : 0;
  const hash = rest[0] ? PRF[hexOf(expect(seq(rest[0])[0], 6))] : 'SHA-1';
  const [cipherOid, iv] = seq(enc);
  const size = AES[hexOf(expect(cipherOid, 6))];
  const body = expect(data, 4);
  const ivBytes = expect(iv, 4);
  if (!hash || !size || (length && length !== size) || !(rounds >= MIN_ROUNDS && rounds <= MAX_ROUNDS) || ivBytes.length !== 16 || body.length === 0 || body.length % 16) throw unsupported();
  const key = await deriveKey(passphrase, expect(salt, 4), rounds, hash, size);
  try {
    return await aesCbc('decrypt', key, ivBytes, body);
  } catch {
    throw wrongPass();
  } finally {
    key.fill(0);
  }
}
