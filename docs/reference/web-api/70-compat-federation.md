## 외부 JWT 교환 규칙 (compat-federation)

바깥 발급자가 서명한 JWT(CI의 OIDC 토큰 등)를 이 계정의 access 토큰으로 바꿔 주는 규칙이다. sfcd 계약은 [클라이언트 인증](../client-authentication.md)에 있고, 웹은 CLI `sfcli user compat create --kind federation`, `sfcli user compat keys`와 같은 검사를 한다. 클러스터는 키를 가져오지 않는다. 등록한 공개 키로만 검사한다. 모든 노드가 기능 `account-compat-federation-v1`를 켜기 전에는 sfcd가 거절한다(op `rejected`, `refusal:"FEATURE_UNAVAILABLE"`). 복구 로그인은 쓸 수 없다(403 `recovery-only`).

### 목록

새 끝점은 없다. `GET /me/credentials`(자기 것)와 `GET /users/{u}`(시스템 관리자)의 `credentials` 가운데 `method:"compat-federation"`인 줄이다: `{id, enabled, label?, purposes, tenants?, cluster?, readOnly?, expiresAt?, revision, federation:{issuer, audience, claims:[{name, value, prefix?}], keys:[{kid, alg, jwk}], maxAccessSeconds?}}`. 키에는 공개 멤버만 있다. 키를 더한 시각은 sfcd가 갖지 않는다.

### 만들기

`POST /me/compat-federations` 또는 `POST /users/{u}/compat-federations`(시스템 관리자가 다른 계정에) `{opId, expected, name?, purposes, tenants?, cluster?, readOnly?, expiresIn?, label?, issuer, audience, claims, keys, kid?, maxAccessSeconds?}` → 보통 op 응답에 `credential`(규칙 ID)을 더한 것.

- `expected`는 그 계정의 `accountRevision`이다. 그 사이 바뀌었으면 409 `stale`.
- `name`: 규칙 ID(소문자·숫자·`-`). 없으면 비어 있는 첫 `federation-N`. 이미 있는 ID면 409 `name-taken`.
- `claims`: 1–8개, `{name, value, prefix?}`. `sub` 규칙이 꼭 있어야 한다(400). `prefix:true`인 `sub` 값이 `repo:`처럼 첫 `:`에서 끝나면 그 종류의 주체를 모두 받으므로 422 `sub-prefix`.
- `keys`: 붙여 넣은 JWK 하나 또는 JWKS(`{"keys":[…]}`) 문자열, 1–8개. EdDSA(Ed25519), ES256(P-256), RS256(2048–4096비트). 웹은 공개 멤버만 남긴다. 비밀 멤버(`d` 등)가 있거나 읽을 수 없는 키는 422 `invalid-jwk`.
- `kid`: kid가 없는 JWK 하나에만 붙인다. JWKS는 키마다 자기 kid가 있어야 하고, 이때 `kid`를 주면 400. kid가 끝내 없으면 422 `invalid-jwk`.
- `tenants`·`cluster`·`purposes`·`readOnly`·`expiresIn`은 [호환 토큰](69-compat-tokens.md)과 같다. `/users/{u}`에서는 `tenants`나 `cluster`를 꼭 준다.
- `maxAccessSeconds`: 바꿔 준 access 토큰 수명의 상한, 60–86400. 0이나 생략은 클러스터 값([토큰 수명](68-access-policy.md)).
- 계정당 16개가 차 있으면 op가 거절되고 `refusal:"COMPAT_FEDERATION_FULL"`.
- 흐름: `add-compat-federation`(payload `access.CompatFederationChange{User, Credential}`, Expected = 계정 revision).

### 키 바꾸기

`POST /me/compat-federations/{id}/keys`(시스템 관리자는 `/users/{u}/compat-federations/{id}/keys`) `{opId, expected, add?, kid?, remove?:[kid]}` → op.

- `expected`는 **그 규칙의** `revision`이다(계정 revision 아님). 다르면 409 `stale`. 없는 규칙은 404 `not-found`.
- `add`는 만들기의 `keys`와 같은 문자열, `kid`도 같은 규칙. `add`와 `remove`가 둘 다 없으면 400.
- 키는 하나 이상 남아야 한다. 발급자가 서명 키를 바꿀 때는 새 키를 먼저 더하고, 옛 키는 그 뒤에 뺀다.
- 흐름: `change-compat-federation-keys`(payload `access.CompatFederationKeys{User, Credential, Add, Remove}`).

### 규칙 고치기·회수

발급자·audience·claims를 고치는 동작은 없다. 지우고 다시 만든다. 지우기는 다른 호환 자격과 같다: `POST /ops` `delete-compat-credential` `{User, Credential, Tenant?}`.
