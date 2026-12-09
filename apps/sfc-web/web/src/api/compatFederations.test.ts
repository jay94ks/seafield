// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { claimOf, claimsError, federationBody, jwkError, needsKid, readJwk } from './compatFederations';

const jwk = (o: Record<string, unknown> = {}) => JSON.stringify({ kty: 'OKP', crv: 'Ed25519', x: 'abc', alg: 'EdDSA', ...o });

describe('claims', () => {
  it('끝이 *면 접두', () => {
    expect(claimOf('sub', 'repo:jay94ks/app:*')).toEqual({ name: 'sub', value: 'repo:jay94ks/app:', prefix: true });
    expect(claimOf(' ref ', ' refs/heads/main ')).toEqual({ name: 'ref', value: 'refs/heads/main' });
  });
  it('sub 꼭, 겹침·빈 칸·너무 넓은 접두 거절', () => {
    expect(claimsError([claimOf('ref', 'main')])).toBe('no-sub');
    expect(claimsError([claimOf('sub', 'a'), claimOf('sub', 'b')])).toBe('dup');
    expect(claimsError([claimOf('sub', '')])).toBe('empty');
    expect(claimsError([claimOf('sub', 'repo:*')])).toBe('sub-prefix');
    expect(claimsError([claimOf('sub', 'repo:jay94ks/*')])).toBeUndefined();
    expect(claimsError(Array.from({ length: 9 }, (_, i) => claimOf(i ? `c${i}` : 'sub', 'x')))).toBe('many');
  });
});

describe('jwk', () => {
  it('하나짜리 JWK는 kid가 없으면 kid 칸', () => {
    const j = readJwk(jwk());
    expect(needsKid(j)).toBe(true);
    expect(jwkError(j, '')).toBe('need-kid');
    expect(jwkError(j, 'k1')).toBeUndefined();
    expect(needsKid(readJwk(jwk({ kid: 'k1' })))).toBe(false);
  });
  it('JWKS는 키마다 kid, kid 칸을 같이 주면 거절', () => {
    const set = readJwk(JSON.stringify({ keys: [JSON.parse(jwk({ kid: 'a' })), JSON.parse(jwk({ kid: 'b' }))] }));
    expect(set?.set).toBe(true);
    expect(jwkError(set, '')).toBeUndefined();
    expect(jwkError(set, 'x')).toBe('set-kid');
    expect(jwkError(readJwk(JSON.stringify({ keys: [JSON.parse(jwk())] })), '')).toBe('need-kid');
    expect(jwkError(set, '', ['a'])).toBe('dup');
  });
  it('읽을 수 없거나 허용 안 되는 알고리즘', () => {
    expect(readJwk('-----BEGIN PUBLIC KEY-----')).toBeUndefined();
    expect(readJwk('{"keys":[1]}')).toBeUndefined();
    expect(jwkError(readJwk(jwk({ kid: 'a', alg: 'HS256' })), '')).toBe('alg');
    expect(readJwk(jwk({ kid: 'a', d: 'secret' }))?.hasPrivate).toBe(true);
    expect(jwkError(readJwk(jwk({ kid: 'a', d: 'secret' })), '')).toBe('private');
  });
});

describe('federationBody', () => {
  const base = { expected: 3, purposes: ['registry'], tenants: ['shop'], cluster: false, readOnly: false, label: ' gh-deploy ', issuer: 'https://token.actions.githubusercontent.com', audience: 'seafield', claims: [claimOf('sub', 'repo:jay94ks/app:*')], keys: jwk(), kid: 'k1', maxAccessSeconds: 1800, forOther: false };
  it('보낼 모양', () => {
    expect(federationBody(base)).toEqual({ expected: 3, purposes: ['registry'], tenants: ['shop'], label: 'gh-deploy', issuer: base.issuer, audience: 'seafield', claims: [{ name: 'sub', value: 'repo:jay94ks/app:', prefix: true }], keys: base.keys, kid: 'k1', maxAccessSeconds: 1800 });
  });
  it('kid가 있는 JWK면 kid 칸을 보내지 않고, 0 수명은 뺀다', () => {
    const b = federationBody({ ...base, keys: jwk({ kid: 'a' }), kid: '', maxAccessSeconds: 0 })!;
    expect(b.kid).toBeUndefined();
    expect(b.maxAccessSeconds).toBeUndefined();
  });
  it('규칙 ID는 소문자·숫자·-', () => {
    expect(federationBody({ ...base, name: 'gh-deploy' })?.name).toBe('gh-deploy');
    expect(federationBody({ ...base, name: 'GH Deploy' })).toBeUndefined();
  });
  it('남에게 만들 때 범위가 없으면 없음', () => {
    expect(federationBody({ ...base, tenants: [], forOther: true })).toBeUndefined();
    expect(federationBody({ ...base, issuer: ' ' })).toBeUndefined();
  });
});
