## 호환 토큰 (외부 도구·자동화용)

`docker login` 같은 도구나 자동화가 계정 사용자 이름과 함께 쓰는 bearer 토큰이다. sfcd 계약은 [클라이언트 인증](../client-authentication.md)에 있다. 웹이 토큰(`sfr_` + 32바이트 base64url)을 만들어 **응답에서 한 번만** 보여 주고, sfcd에는 SHA-256(`TokenDigest`)만 보낸다. 토큰은 웹 bbolt·op 기록·로그에 남지 않는다. 복구 로그인은 쓸 수 없다(403 `recovery-only`).

### 목록

새 끝점은 없다. `GET /me/credentials`(자기 것), `GET /users/{u}`(시스템 관리자)의 `credentials` 가운데 `method:"compat-token"`인 줄이다: `{id, enabled, tokenFormat:"bearer", label?, purposes, tenants?, cluster?, readOnly?, expiresAt?, revision}`. pair면 `refreshExpiresAt`(지금 refresh의 만료, Unix 초)도 있다. 클러스터가 끈 토큰은 `enabled:false`와 `disabledReason`·`disabledAt`이 있다: `"refresh-reused"`는 이미 돌아간 refresh가 다시 쓰여 도난이 의심돼 꺼진 것이다. digest는 어느 화면에도 나오지 않는다.

- 호환 비밀번호와 달리 토큰끼리는 용도가 겹쳐도 된다. 한 계정에 20개까지.
- `purposes`·`tenants`/`cluster`·`readOnly`·`expiresAt`의 뜻은 [호환 비밀번호](67-compat-passwords.md)와 같다.

### 만들기

`POST /me/compat-tokens`(자기 계정) 또는 `POST /users/{u}/compat-tokens`(시스템 관리자가 다른 계정, 자동화 계정 포함) `{opId, expected, purposes, tenants?, cluster?, readOnly?, expiresIn?, label?, format?}` → 보통 op 응답에 `credential`(새 ID)과 `token`을 더한 것.

- `expected`는 그 계정의 `accountRevision`이다. 그 사이 바뀌었으면 409 `stale`.
- `token`은 op가 `rejected`가 아닐 때 이 응답에서 한 번만 나온다. 같은 opId를 다시 보내면 op만 돌아오고 토큰은 다시 나오지 않는다(잃어버렸으면 지우고 새로 만든다).
- `format`: `"bearer"`(없으면 이것, 토큰을 그대로 쓴다) 또는 `"pair"`(보여 준 토큰이 refresh다. 쓰는 쪽이 레지스트리 `POST /token`(`grant_type=refresh_token`, `refresh_token`, `sfc_new_refresh_sha256`)으로 access JWT를 받고 그때 refresh가 다음 것으로 돌아간다. 웹은 갱신하지 않는다). 다른 값은 400. pair는 모든 노드가 pair 기능을 켜기 전에는 rejected(`FEATURE_UNAVAILABLE`).
- `/me`에서 `tenants`를 비우고 `cluster`도 아니면 내가 속한 테넌트 모두(없으면 422 `no-tenant`). `/users/{u}`에서는 `tenants`나 `cluster`를 꼭 준다(400). `tenants`와 `cluster`를 같이 주면 400. `cluster`는 대상 계정이 시스템 관리자일 때만 sfcd가 받는다. `tenants`는 대상 계정이 켜진 구성원인 테넌트만.
- `expiresIn`: 초, 60초–3650일. 없거나 0이면 만료 없음.
- `label`: 사람이 알아볼 이름(한 줄).
- ID: 그 계정에서 비어 있는 첫 `compat-token-N`. digest는 클러스터 전체에서 유일해야 하지만 32바이트 난수라 겹치지 않는다(겹치면 op가 rejected, 새 opId로 다시 만든다).
- 20개가 차 있으면 op가 거절되고 `refusal:"COMPAT_TOKENS_FULL"`.
- 흐름: `add-compat-token`(payload `access.CompatTokenChange{User, Credential}`, Expected = 계정 revision). 계정의 다른 세션·자격은 끊기지 않는다.

### 회수

호환 비밀번호와 같다: `POST /ops` `delete-compat-credential` `{User, Credential, Tenant?}`.
