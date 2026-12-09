// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from 'vitest';
import { ASYM_CHOICES, choiceOf, DEFAULT_SPEC, fileName, specBody, specProblem, SYM_CHOICES } from './secretGen';

describe('비밀값 생성기 규칙', () => {
  it('데몬과 같은 범위만 받는다', () => {
    expect(specProblem({ kind: 'hex', bytes: 0 })).toBeTruthy();
    expect(specProblem({ kind: 'hex', bytes: 1024 })).toBeUndefined();
    expect(specProblem({ kind: 'string', length: 4097 })).toBeTruthy();
    expect(specProblem({ kind: 'password', length: 7 })).toBeTruthy();
    expect(specProblem({ kind: 'hmac-key', bytes: 15 })).toBeTruthy();
    expect(specProblem({ kind: 'hex', bytes: NaN })).toBeTruthy();
    expect(Object.values(DEFAULT_SPEC).every((s) => !specProblem(s))).toBe(true);
  });
  it('보내는 규칙에는 그 종류의 칸만', () => {
    expect(specBody({ kind: 'password', length: 24, symbols: false, bytes: 3 })).toEqual({ kind: 'password', length: 24, symbols: false });
    expect(specBody({ kind: 'ed25519', bits: 2048 })).toEqual({ kind: 'ed25519' });
    expect(specBody({ kind: 'ecdsa', curve: 'p384' })).toEqual({ kind: 'ecdsa', curve: 'p384' });
  });
  it('알고리즘 고르기와 파일 이름', () => {
    expect(choiceOf({ kind: 'rsa', bits: 4096 }, ASYM_CHOICES)).toBe('rsa4096');
    expect(choiceOf({ kind: 'hmac-key', bytes: 64 }, SYM_CHOICES)).toBe('hmac');
    expect(fileName('signing key', 'value', { kind: 'ed25519' }, true)).toBe('signing_key-value.pub.pem');
    expect(fileName('db', 'PASS', { kind: 'hex' })).toBe('db-PASS.txt');
  });
});
