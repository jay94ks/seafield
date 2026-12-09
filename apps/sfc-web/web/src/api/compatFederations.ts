// SPDX-License-Identifier: Apache-2.0

// 외부 JWT 교환 규칙 (compat-federation, sfcd #1474, 캔버스 AccountDeleteCompat ⑨).
// CI 같은 바깥 발급자의 JWT를 이 계정의 짧은 access 토큰으로 바꾼다. 공개키는 미리 등록하고 클러스터는 키를 가져오지 않는다.
// 목록: /me/credentials · /users/{u}의 method compat-federation 줄(federation {issuer, audience, claims, keys[{kid, alg}], maxAccessSeconds}).
// 웹 API 70 (docs/reference/web-api/70-compat-federation.md).
// 만들기: POST /me/compat-federations · /users/{u}/compat-federations(시스템 관리자). 키 바꾸기: …/{id}/keys {add?, remove?} (delta).
// 규칙 고치기는 없다: 회수(delete-compat-credential) 뒤 새로 만든다.
export const MY_FEDERATIONS_PATH = '/me/compat-federations';
export const userFederationsPath = (u: string) => `/users/${encodeURIComponent(u)}/compat-federations`;
export const federationKeysPath = (id: string, user?: string) => `${user ? userFederationsPath(user) : MY_FEDERATIONS_PATH}/${encodeURIComponent(id)}/keys`;
export const FEDERATION_FEATURE = 'account-compat-federation-v1';
/** 계정당 규칙 수, 규칙당 claim·키 수 */
export const MAX_FEDERATIONS = 16;
export const MAX_CLAIMS = 8;
export const MAX_KEYS = 8;
export const FEDERATION_ALGS = ['EdDSA', 'ES256', 'RS256'];
export interface FederationClaim {
  name: string;
  value: string;
  prefix?: boolean;
}

/** 화면 칸 한 줄: 값 끝이 *면 접두 */
export const claimOf = (name: string, text: string): FederationClaim => {
  const t = text.trim();
  return t.endsWith('*') ? { name: name.trim(), value: t.slice(0, -1), prefix: true } : { name: name.trim(), value: t };
};
export const claimText = (c: FederationClaim) => `${c.name}=${c.value}${c.prefix ? '*' : ''}`;

/** claim 규칙 검사: sub 꼭, 이름 겹침 없음, 8개까지, 접두 sub는 첫 ':'에서 끝나면 안 됨(repo:* 같은 너무 넓은 규칙) */
export function claimsError(list: FederationClaim[]): 'no-sub' | 'empty' | 'dup' | 'many' | 'sub-prefix' | undefined {
  if (list.some((c) => !c.name || !c.value)) return 'empty';
  if (!list.some((c) => c.name === 'sub')) return 'no-sub';
  if (new Set(list.map((c) => c.name)).size !== list.length) return 'dup';
  if (list.length > MAX_CLAIMS) return 'many';
  const sub = list.find((c) => c.name === 'sub')!;
  if (sub.prefix && /^[^:]*:$/.test(sub.value)) return 'sub-prefix';
  return undefined;
}

export interface JwkSummary {
  /** 붙여 넣은 것이 JWKS 문서인지 */
  set: boolean;
  keys: { kid?: string; alg?: string; kty?: string }[];
  /** 비밀 키 멤버(d·p·q 등)가 있는지. 있으면 웹 데몬이 거절한다 */
  hasPrivate: boolean;
}

/**
 * 붙여 넣은 JWK·JWKS를 화면에서만 읽어 본다(kid 칸을 열지, 키 수가 맞는지). 보내는 값은 붙여 넣은 문자열 그대로다.
 * 읽을 수 없으면 undefined.
 */
export function readJwk(text: string): JwkSummary | undefined {
  let v: unknown;
  try {
    v = JSON.parse(text);
  } catch {
    return undefined;
  }
  if (!v || typeof v !== 'object' || Array.isArray(v)) return undefined;
  const o = v as Record<string, unknown>;
  const set = Array.isArray(o.keys);
  const raw = (set ? (o.keys as unknown[]) : [o]).filter((k): k is Record<string, unknown> => !!k && typeof k === 'object' && !Array.isArray(k));
  if (!raw.length || (set && raw.length !== (o.keys as unknown[]).length) || raw.some((k) => typeof k.kty !== 'string')) return undefined;
  return {
    set,
    keys: raw.map((k) => ({ ...(typeof k.kid === 'string' && k.kid ? { kid: k.kid } : {}), ...(typeof k.alg === 'string' ? { alg: k.alg } : {}), kty: k.kty as string })),
    hasPrivate: raw.some((k) => ['d', 'p', 'q', 'dp', 'dq', 'qi', 'k'].some((m) => m in k)),
  };
}

/** 키 칸 검사. kid는 하나짜리 JWK에 kid가 없을 때만 쓰는 칸 */
export function jwkError(j: JwkSummary | undefined, kid: string, have: string[] = []): 'unreadable' | 'private' | 'set-kid' | 'need-kid' | 'many' | 'dup' | 'alg' | undefined {
  if (!j) return 'unreadable';
  // 비밀 멤버(d·p·q…)가 있으면 웹 데몬이 422 invalid-jwk로 거절한다
  if (j.hasPrivate) return 'private';
  if (j.keys.length + have.length > MAX_KEYS) return 'many';
  if (j.keys.some((k) => k.alg && !FEDERATION_ALGS.includes(k.alg))) return 'alg';
  if (j.set) {
    if (kid.trim()) return 'set-kid';
    if (j.keys.some((k) => !k.kid)) return 'need-kid';
  } else if (!j.keys[0].kid && !kid.trim()) return 'need-kid';
  const kids = j.keys.map((k) => k.kid ?? kid.trim());
  if (new Set(kids).size !== kids.length || kids.some((k) => have.includes(k))) return 'dup';
  return undefined;
}
/** kid 칸이 필요한지: 하나짜리 JWK에 kid가 없을 때만 */
export const needsKid = (j: JwkSummary | undefined) => !!j && !j.set && !j.keys[0].kid;

/** 규칙 ID(선택): 소문자·숫자·-. 비우면 federation-N */
export const ruleIdError = (v: string) => (!v ? undefined : /^[a-z0-9][a-z0-9-]{0,62}$/.test(v) ? undefined : 'bad');

export interface FederationBody {
  expected: number;
  name?: string;
  purposes: string[];
  tenants?: string[];
  cluster?: boolean;
  readOnly?: boolean;
  expiresIn?: number;
  label?: string;
  issuer: string;
  audience: string;
  claims: FederationClaim[];
  keys: string;
  kid?: string;
  maxAccessSeconds?: number;
}

/** 만들기 본문. 모자라면 undefined. 관리자가 남에게 만들 때는 범위가 꼭 있어야 한다 */
export function federationBody(o: { expected: number; purposes: string[]; tenants: string[]; cluster: boolean; readOnly: boolean; expiresIn?: number; label: string; name?: string; issuer: string; audience: string; claims: FederationClaim[]; keys: string; kid: string; maxAccessSeconds: number; forOther: boolean }): FederationBody | undefined {
  const name = (o.name ?? '').trim();
  if (ruleIdError(name)) return undefined;
  if (!o.purposes.length || !o.issuer.trim() || !o.audience.trim() || claimsError(o.claims)) return undefined;
  if (o.forOther && !o.cluster && !o.tenants.length) return undefined;
  const j = readJwk(o.keys);
  if (jwkError(j, o.kid)) return undefined;
  const label = o.label.trim();
  return {
    expected: o.expected,
    ...(name ? { name } : {}),
    purposes: o.purposes,
    ...(o.cluster ? { cluster: true } : o.tenants.length ? { tenants: o.tenants } : {}),
    ...(o.readOnly ? { readOnly: true } : {}),
    ...(o.expiresIn ? { expiresIn: o.expiresIn } : {}),
    ...(label ? { label } : {}),
    issuer: o.issuer.trim(),
    audience: o.audience.trim(),
    claims: o.claims.map((c) => ({ name: c.name, value: c.value, ...(c.prefix ? { prefix: true } : {}) })),
    keys: o.keys,
    ...(needsKid(j) ? { kid: o.kid.trim() } : {}),
    ...(o.maxAccessSeconds ? { maxAccessSeconds: o.maxAccessSeconds } : {}),
  };
}
