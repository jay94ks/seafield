// SPDX-License-Identifier: Apache-2.0

// 비밀값 생성기 규칙 (web-api 64-app-secrets.md · 캔버스 v2 TenantAppSecrets 생성기).
// 값은 웹 데몬(sfc-web)이 만들어 바로 보관함에 쓰고, 값을 보낸 그 요청의 응답에만 한 번 싣는다.
// 브라우저는 규칙만 보내고 받은 값은 결과 창의 메모리에만 둔다(저장·로그·초안 없음).
import { tr } from '../i18n';

export type GenKind = 'hex' | 'string' | 'password' | 'aes-key' | 'chacha20-key' | 'hmac-key' | 'ed25519' | 'ecdsa' | 'rsa' | 'uuid';
export interface GenSpec {
  kind: GenKind;
  bytes?: number;
  length?: number;
  alphabet?: 'alnum' | 'alpha' | 'digits' | 'base64url';
  symbols?: boolean;
  bits?: number;
  curve?: 'p256' | 'p384' | 'p521';
}
/** 응답의 generated 한 칸 */
export interface GenValue {
  value: string;
  public?: string;
}

/** 화면의 큰 갈래 (캔버스: 랜덤 hex · 랜덤 문자열 · 비밀번호 · 암호화 키 · 비대칭 키 · UUID) */
export type GenGroup = 'hex' | 'string' | 'password' | 'sym' | 'asym' | 'uuid';
export const GROUPS: [GenGroup, string][] = [
  ['hex', tr('랜덤 hex')],
  ['string', tr('랜덤 문자열')],
  ['password', tr('비밀번호')],
  ['sym', tr('암호화 키')],
  ['asym', tr('비대칭 키')],
  ['uuid', 'UUID'],
];
export const groupOf = (k: GenKind): GenGroup => (k === 'aes-key' || k === 'chacha20-key' || k === 'hmac-key' ? 'sym' : k === 'ed25519' || k === 'ecdsa' || k === 'rsa' ? 'asym' : k);
/** 갈래를 고르면 기본 규칙 */
export const DEFAULT_SPEC: Record<GenGroup, GenSpec> = {
  hex: { kind: 'hex', bytes: 32 },
  string: { kind: 'string', length: 32, alphabet: 'alnum' },
  password: { kind: 'password', length: 24, symbols: true },
  sym: { kind: 'aes-key', bits: 256 },
  asym: { kind: 'ed25519' },
  uuid: { kind: 'uuid' },
};

/** 암호화 키 · 비대칭 키 고르기 (데몬이 받는 조합만) */
export const SYM_CHOICES: [string, string, GenSpec][] = [
  ['aes-256', 'AES-256', { kind: 'aes-key', bits: 256 }],
  ['aes-192', 'AES-192', { kind: 'aes-key', bits: 192 }],
  ['aes-128', 'AES-128', { kind: 'aes-key', bits: 128 }],
  ['chacha20', 'ChaCha20', { kind: 'chacha20-key' }],
  ['hmac', 'HMAC', { kind: 'hmac-key', bytes: 32 }],
];
export const ASYM_CHOICES: [string, string, GenSpec][] = [
  ['ed25519', 'Ed25519', { kind: 'ed25519' }],
  ['p256', 'ECDSA P-256', { kind: 'ecdsa', curve: 'p256' }],
  ['p384', 'ECDSA P-384', { kind: 'ecdsa', curve: 'p384' }],
  ['p521', 'ECDSA P-521', { kind: 'ecdsa', curve: 'p521' }],
  ['rsa2048', 'RSA 2048', { kind: 'rsa', bits: 2048 }],
  ['rsa3072', 'RSA 3072', { kind: 'rsa', bits: 3072 }],
  ['rsa4096', 'RSA 4096', { kind: 'rsa', bits: 4096 }],
];
export const choiceOf = (s: GenSpec, list: [string, string, GenSpec][]) => list.find(([, , c]) => c.kind === s.kind && (c.bits ?? 0) === (s.bits ?? 0) && (c.curve ?? '') === (s.curve ?? ''))?.[0] ?? (s.kind === 'hmac-key' ? 'hmac' : list[0][0]);

const inRange = (n: number | undefined, lo: number, hi: number) => n !== undefined && Number.isInteger(n) && n >= lo && n <= hi;

/** 틀린 칸의 이유. 맞으면 undefined (데몬과 같은 범위) */
export function specProblem(s: GenSpec): string | undefined {
  switch (s.kind) {
    case 'hex':
      return inRange(s.bytes, 1, 1024) ? undefined : tr('길이는 1–1024 바이트입니다');
    case 'string':
      return inRange(s.length, 1, 4096) ? undefined : tr('길이는 1–4096자입니다');
    case 'password':
      return inRange(s.length, 8, 256) ? undefined : tr('길이는 8–256자입니다');
    case 'hmac-key':
      return inRange(s.bytes, 16, 128) ? undefined : tr('길이는 16–128 바이트입니다');
    default:
      return undefined;
  }
}

/** 보내는 규칙: 그 종류가 받는 칸만 */
export function specBody(s: GenSpec): GenSpec {
  switch (s.kind) {
    case 'hex':
    case 'hmac-key':
      return { kind: s.kind, bytes: s.bytes };
    case 'string':
      return { kind: s.kind, length: s.length, alphabet: s.alphabet };
    case 'password':
      return { kind: s.kind, length: s.length, symbols: s.symbols };
    case 'aes-key':
    case 'rsa':
      return { kind: s.kind, bits: s.bits };
    case 'ecdsa':
      return { kind: s.kind, curve: s.curve };
    default:
      return { kind: s.kind };
  }
}

/** 결과 창의 한 줄 설명 */
export function specText(s: GenSpec): string {
  switch (s.kind) {
    case 'hex':
      return tr('랜덤 hex · {n}바이트', { n: s.bytes ?? 32 });
    case 'string':
      return tr('랜덤 문자열 · {n}자', { n: s.length ?? 32 });
    case 'password':
      return tr('비밀번호 · {n}자', { n: s.length ?? 24 });
    case 'aes-key':
      return `AES-${s.bits ?? 256} · base64`;
    case 'chacha20-key':
      return 'ChaCha20 · base64';
    case 'hmac-key':
      return tr('HMAC 키 · {n}바이트 · base64', { n: s.bytes ?? 32 });
    case 'ed25519':
      return tr('개인 키 (Ed25519, PEM)');
    case 'ecdsa':
      return tr('개인 키 (ECDSA {c}, PEM)', { c: (s.curve ?? 'p256').toUpperCase().replace('P', 'P-') });
    case 'rsa':
      return tr('개인 키 (RSA {n}, PEM)', { n: s.bits ?? 3072 });
    case 'uuid':
      return 'UUID v4';
  }
}

/** 파일로 받을 때의 이름 */
export const fileName = (secret: string, key: string, s: GenSpec | undefined, pub = false) => {
  const base = `${secret.replace(/[^A-Za-z0-9._-]+/g, '_')}-${key.replace(/[^A-Za-z0-9._-]+/g, '_')}`;
  if (s && groupOf(s.kind) === 'asym') return `${base}${pub ? '.pub' : ''}.pem`;
  return `${base}.txt`;
};
