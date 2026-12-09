## 토큰 수명 (AccessPolicy)

클러스터가 내주는 access JWT(refresh·연동 교환에서 받음)와 refresh 토큰의 수명이다. sfcd 계약은 [클라이언트 인증](../client-authentication.md). 값은 비밀이 아니다.

| 끝점 | 뜻 |
|---|---|
| `GET /system/access-policy` | 로그인한 누구나. `{supported, revision, accessTokenSeconds, refreshTokenSeconds, effective:{accessTokenSeconds, refreshTokenSeconds}, defaults:{accessTokenSeconds:3600, refreshTokenSeconds:86400}, limits:{access:{min:300, max:86400}, refresh:{min:3600, max:2592000}}}`. `accessTokenSeconds`·`refreshTokenSeconds`는 설정한 값이고 0이면 기본값을 쓰는 중이다. `effective`가 지금 실제 수명이다. `revision` 0은 한 번도 바꾸지 않음. `supported:false`면 sfcd가 이 정책을 아직 모른다(whoami에 `Access`가 없음) |

바꾸기는 새 끝점 없이 `POST /ops` `{opId, action:"set-access-policy", principal, expected, payload}`다. 시스템 관리자만.

- `expected`는 위 `revision`(처음이면 0)이다.
- `payload`는 `access.AccessPolicyChange`로 칸 이름이 snake_case다: `{access_token_seconds?, refresh_token_seconds?}`. 바꾼 칸만 보내고, 0은 기본값으로 되돌린다.
- 결과 정책은 범위 안이어야 하고 refresh 수명 ≥ access 수명이어야 한다. 아니면 op가 거절된다.
- 이미 나간 토큰은 원래 만료 그대로이고, 바꾼 뒤 새로 나가는 토큰부터 새 수명을 쓴다.
