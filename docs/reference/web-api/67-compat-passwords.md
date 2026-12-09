## 호환 비밀번호 (외부 도구용)

클러스터에 로그인하지 못하는 도구(`docker login`, S3, SFTP)가 계정 사용자 이름과 함께 쓰는 비밀번호다. sfcd 계약은 [클라이언트 인증](../client-authentication.md)에 있고, 웹은 CLI `sfcli user compat`과 같은 흐름을 쓴다. 비밀번호는 한 요청 동안 메모리에만 있고 웹 bbolt·op 기록·로그에 남지 않는다. 복구 로그인은 아래 어느 것도 쓸 수 없다(403 `recovery-only`).

### 목록

새 끝점은 없다. `GET /me/credentials`(자기 것), `GET /users/{u}`(시스템 관리자, 다른 계정)의 `credentials` 가운데 `method:"compat-password"`인 줄이다: `{id, enabled, purposes, tenants?, cluster?, readOnly?, expiresAt?, revision}`.

- `purposes`: `registry`·`s3`·`sftp` 가운데 하나 이상, 또는 `["*"]`(나중에 생길 용도까지 모두). 한 계정의 호환 비밀번호끼리 용도가 겹치지 않는다.
- `tenants`(정렬, 비지 않음) 또는 `cluster:true`(시스템 관리자). 쓸 때마다 지금의 구성원·역할로 다시 검사한다.
- `expiresAt`: Unix 초. 없으면 만료 없음.
- 바꾼 시각은 sfcd가 주지 않는다(`revision`만 있다).

### 정하기·바꾸기 (생성기 포함)

`POST /me/compat-passwords` `{opId, expected, purposes, tenants?, cluster?, readOnly?, expiresIn?, password?, generate?}` → 보통 op 응답에 `credential`(정한 ID)과, `generate`일 때만 `password`를 더한 것.

- `expected`는 `GET /me/credentials`의 `accountRevision`이다. 그 사이 계정이 바뀌었으면 409 `stale`.
- `password`와 `generate:true` 가운데 하나만 준다. `generate`면 웹이 32자(24바이트 base64url) 값을 만들어 **이 응답에서 한 번만** 보여 준다. 같은 opId를 다시 보내면 op만 돌아오고 값은 다시 나오지 않는다.
- 비밀번호 모양: 6자 이상, `sfr_`로 시작하지 않음, 줄바꿈·NUL 없음, 1024바이트 이하. 어기면 보내기 전에 422 `invalid`. 계정 비밀번호와 같으면 voter가 거절해 422 `compat-same-as-account`.
- `tenants`를 비우고 `cluster`도 아니면 내가 속한 테넌트 모두. 그런 테넌트가 없으면 422 `no-tenant`. `tenants`와 `cluster`를 같이 주면 400.
- `expiresIn`: 초, 60초–3650일. 없거나 0이면 만료 없음.
- ID: 같은 용도를 덮는 호환 비밀번호가 하나 있으면 그것을 바꾼다(같은 ID). 둘 이상이면 409 `compat-overlap`(하나만 남기고 먼저 지운다). 없으면 새 ID(`compat-registry`, `compat-s3-sftp`, `compat-all` …).
- 흐름: 연결된 voter에 `compat-password-stage`로 비밀번호를 보내 서명된 CompatFact를 받고, 그 fact로 `set-compat-password`(Expected = 계정 revision)를 보낸다. 답이 끊기면 `compat-password-observe`로 한 번만 묻고 비밀번호를 다시 보내지 않는다. 계정의 다른 세션·자격은 끊기지 않는다.
- 자기 계정만 정한다. 시스템 관리자도 다른 계정의 호환 비밀번호는 정하지 못한다(회수만 한다).

### 회수

새 끝점은 없다. `POST /ops` `{opId, action:"delete-compat-credential", principal, expected, payload:{User, Credential, Tenant?}}`. `expected`는 그 계정의 `accountRevision`, `User`는 계정 ID. 자기 것은 본인이, 누구 것이든 시스템 관리자가 지운다. 테넌트 manager는 `Tenant`에 자기 테넌트를 주어 그 테넌트만 범위에서 뺀다. 남은 테넌트가 없으면 지워진다. 다른 계정의 ID·`accountRevision`은 시스템 관리자면 `GET /users/{u}`, manager면 테넌트 구성원 목록에서 읽는다.
