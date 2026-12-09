## 로그인

| 끝점 | 본문 → 응답 |
|---|---|
| `POST /auth/credential/challenge` | `{username, method:"password"\|"token", credential?, extend?}` → `{ticketId, deadline}` |
| `POST /auth/credential/login` | `{ticketId, secret}` → 세션 보기 + 쿠키. secret은 이 요청 동안만 메모리에 있다 |
| `POST /auth/key/challenge` | `{username, publicKey(hex 32B), extend?}` → `{ticketId, ticket, ticketBytes(base64), proof(base64), deadline}` |
| `POST /auth/key/login` | `{ticketId, signature(hex 64B)}` → `{approve:true, ticketId, sessionDigest(hex 32B), approval(base64), deadline}`. 아직 쿠키 없음 |
| `POST /auth/key/approve` | `{ticketId(key/login이 돌려준 것), signature(hex 64B)}` → 세션 보기 + 쿠키. 다른 키의 서명·승인이 이미 붙은 세션은 403, ticketId가 없거나 지났으면 401 `ticket-expired` |
| `GET /auth/methods` | 로그인 없이 → `{credential:true, key}`. 로그인 화면이 브라우저 키 로그인을 보일지 정한다. 웹 앱 설정에서 끄면(`allowKeyLogin:false`) `key/challenge`·`key/login`·`key/approve`는 403 `key-login-disabled`. 이미 키로 들어와 있는 로그인은 끝내지 않는다 |
| `POST /auth/logout` | → 204. sfcd 연결을 닫고, 이 로그인으로 연 로그·감시 스트림과 터미널도 끝낸다(만료·session-expired도 같다) |
| `GET /auth/session` | → `{user:{id,username,revision,systemAdmin}, tenants:[{id,revision,role}], expiresAt, method, rootRevision, cluster:{id, displayName?, revision}}`. `cluster.id`는 클러스터 ID(64자 hex), `displayName`은 웹이 가진 표시 이름으로 정했을 때만 온다(없으면 화면이 ID 앞 8자를 보인다). 바꾸기는 [`PUT /system/cluster-name`](19-ui-c1.md) |

개인키 로그인: 노드가 연결을 열고 `challenge`로 받은 Ticket(세션 키는 노드 연결이 생성)을 돌려준다. 브라우저는 `ticketBytes`에 대한 `ticket.signature`를 `ticket.issuer` 키로 검증할 수 있고, `proof` 바이트(`sfc-user-key-proof-1\x00` + canonical JSON)를 사용자 개인키(Ed25519)로 서명해 보낸다. **개인키는 브라우저 밖으로 나가지 않는다.** challenge와 login은 같은 sfcd 연결에서 끝나야 하므로 ticket은 노드 메모리에만 있고 5분(또는 Ticket 기한) 뒤 사라진다. 실패하면 연결을 닫고 처음부터 다시 한다. login이 받아들여지면 sfcd가 발급한 세션에는 아직 사용자 승인이 없다(R02, `userauth.KeyLogin`). 브라우저는 `approval` 바이트(`sfc-user-session-approval-1\x00` + canonical `access.SessionApproval{Schema:1, PublicKey:사용자 키, Session:sessionDigest}`, `sessionDigest` = `access.IssuedSessionDigest(발급 세션)`)를 같은 개인키로 서명해 `key/approve`로 보낸다. 데몬이 세션과 연결을 들고 있고 브라우저에는 서명할 바이트만 준다. 승인은 데몬 안에서 붙이므로 연결과 상관없지만 key/login 응답의 `deadline` 안에 보낸다. **challenge와 login 사이가 30초를 넘으면 안 된다**: sfcd는 30초 유휴 Unix 연결을 닫고, ticket은 그 연결의 challenge에 묶여 있어 다시 연결하면 쓸 수 없다. 화면은 비밀번호(또는 passphrase로 키 복호화)를 다 받은 뒤 challenge → login을 바로 이어 부른다.

로그인 뒤의 세션은 연결이 아니라 세션 키에 묶인다(R03). sfcd가 유휴 연결을 닫아도 데몬은 다음 요청에서 다시 연결해 같은 세션을 쓰고, 연결을 붙잡는 keepalive는 보내지 않는다. 한 로그인의 요청은 동시에 처리된다. 세션 만료·계정 변경·폐기만 로그아웃(401 `session-expired`)이 된다. 세션은 sfcd Session의 `ExpiresAt`(최대 3600초)에 끝난다. 자동 연장은 없다(아래 연장 버튼). 데몬이 다시 시작되면 모든 세션이 끝난다(남은 세션 행은 `restart`로 닫힘).


**연장**(연장 버튼): 쿠키가 있는 로그인에서 challenge에 `extend:true`를 붙이고 나머지는 로그인과 똑같이 끝낸다(자격 증명이면 `credential/login`, 키면 `key/login` → `key/approve`). `username`은 비워도 되고, 보내면 로그인한 사용자와 같아야 한다(아니면 400). 쿠키 없는 extend는 401 `session-expired`. 마지막 단계에서 sfcd가 준 새 세션이 그 로그인의 사용자와 다르면 403 `extend-other-user`이고 새 연결은 닫는다. 받아들여지면:

- 같은 쿠키 값을 새 `Expires`로 다시 보내고, 응답은 세션 보기(새 `expiresAt`)다. 새 로그인 행은 생기지 않고 기존 행의 `expiresAt`만 바뀐다.
- `expiresAt`은 새 sfcd 세션의 만료지만, 웹 설정의 로그인 상한(`maxAge`)은 처음 로그인 시각부터 센다. 새 sfcd 세션이 지금 세션보다 먼저 끝나면 쓰지 않는다: 새 연결은 닫고 로그인은 그대로(같은 `expiresAt`) 200으로 답한다.
- 그 뒤 요청은 새 sfcd 세션을 쓴다. 변경 감시(`/live`)는 바로 새 세션으로 옮겨 탭 연결을 끊지 않는다(`reconnecting` 없음, 번호 붙은 변경은 이어받고 그 사이 알림만 빠질 수 있다).
- 이전 sfcd 세션의 연결은 그 세션이 끝날 때까지 열어 둔다. 연장 전에 연 로그·터미널 스트림은 그 연결에 남아 이전 세션 만료 때 끝난다(`session-renew` 프레임으로 옮기는 것은 sfcd 지원 뒤).

**로그인·연장 거절 코드**(계정 계약): sfcd가 준 코드를 그대로 응답 `error.code`로 보낸다(`credential/login`, `key/login`, `key/approve`, challenge 둘). 증명 전의 거절은 모두 403 `denied`. 증명 뒤에는 403 `user-disabled`(계정이 꺼짐), 403 `credential-suspended`(자격 증명 정지), 403 `credential-expired`(자격 증명 기한 지남). 잠깐의 장애는 503 `unavailable`이고 다시 시도할 수 있다. 연장이 거절돼도 기존 로그인은 제 만료까지 그대로다.

화면은 만료 5분 전 배너에 연장 버튼을 보이고, 자동으로 연장하지 않는다. 연장이 거절되면 로그인 화면으로 간다.
