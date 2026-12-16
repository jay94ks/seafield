# 복구 카드 (분실 자격 복구)

키나 비밀번호를 잃은 사람이 복구 카드로 로그인 없이 새 키·비밀번호를 넣는 끝점과, 첫 키·비밀번호를 넣을 때 카드를 받는 끝점이다. sfcd 쪽 규칙과 이유는 설계 문서 `devel/design/credential-recovery-cards.md`(sfcd PR #1336)에 있다. 웹 데몬은 sfcd에 전달만 한다.

공통 규칙:

- **칸 값은 응답 한 번에만 나온다.** 데몬은 칸 값(새 카드의 100칸)과 사용자가 입력한 일련번호·칸 값을 bbolt, 로그, 설정 변경 기록, 같은 요청 재전송 답 어디에도 두지 않는다. 브라우저도 메모리에서만 다룬다(localStorage 금지).
- **카드 그림은 브라우저가 그린다.** 응답의 `card`로 PNG(canvas)와 MD 파일을 만든다. 데몬에는 그림 만드는 끝점이 없다.
- **카드 모양:** `card` = `{serial, issuedAt, values}`. `serial`은 인쇄할 일련번호 전체(8자), `issuedAt`은 RFC 3339, `values`는 칸 00–99의 값 100개(각 0–255, 카드에는 헥스 두 자리로 적는다). 카드에는 사용자 이름과 클러스터 이름을 적지 않는다.
- **켜기 전:** X10 기능 `account-recovery-cards-v1`이 클러스터에 켜지기 전에는 아래 끝점이 모두 403 `denied`다.

## 로그인 화면의 복구 (로그인 없음)

"로그인 수단을 잃었어요" 흐름이다.

1. `POST /auth/recovery/challenge`: 물을 칸 10개를 받는다.
2. `POST /auth/recovery/answer`: 일련번호와 10칸을 보낸다. 맞으면 새 카드와 복구 로그인(쿠키)을 받는다.
3. 새 카드를 내려받는다. 받기 전에는 다음 단계로 넘어가지 않는다(화면 규칙).
4. 복구 로그인으로 새 브라우저 키 또는 새 비밀번호를 넣는다.
5. 잃은 수단 끄기를 기본으로 제안한다.
6. 로그아웃하고, 새 수단으로 보통 로그인을 한다.

### `POST /auth/recovery/challenge`

```json
{"username":"alice"}
```

데몬이 새 연결을 열어 sfcd `recovery-challenge`를 보낸다. 받은 노드가 투표 노드가 아니면(`not-session-issuer`) 다른 투표 노드로 다시 보낸다. 입력값은 다른 노드로 넘기지 않는다.

```json
{"ticketId":"…","cells":[7,23,41,58,60,71,82,90,3,15],"deadline":"2026-11-30T09:05:00Z"}
```

- `cells`는 물을 칸 번호 10개(00–99)이고, 이 순서대로 답한다. 카드가 바뀌기 전에는 다시 물어도 같은 10칸이다.
- `deadline`은 질문표 기한이다. 5분 또는 로그인 대기 기한 중 짧은 쪽이다.
- 없는 계정, 잠긴 계정, 카드 없음, 카드 정지, 영구 잠김은 모두 같은 403 `denied`다. 화면 문구는 "복구할 수 없습니다" 하나다.
- 잠깐의 장애는 503 `unavailable`이다.

### `POST /auth/recovery/answer`

```json
{"ticketId":"…","serial":"7KQ2M9XA","answers":[18,250,3,77,129,64,200,9,41,166]}
```

- `serial`은 카드에 인쇄된 일련번호 전체다.
- `answers`는 `cells` 순서의 값 10개(0–255)다. 화면은 헥스 두 자리로 받아 숫자로 바꿔 보낸다.
- `ticketId`는 한 번만 쓴다. 결과와 상관없이 이 요청으로 소비되고, 다시 하려면 challenge부터 한다.
- 데몬은 이 요청을 다시 보내지 않는다. 보낼 때마다 실패가 셀 수 있기 때문이다.

맞으면 200:

```json
{"matched":true,
 "card":{"serial":"P3WD8C1N","issuedAt":"2026-11-30T09:01:12Z","values":[…100개…]},
 "expiresAt":"2026-11-30T09:11:12Z","user":{"id":"u-alice","username":"alice"}}
```

- `card`는 새 카드다. 이전 카드는 이 답과 함께 파기됐다. 화면은 내려받은 이전 카드 파일을 지우라고 알린다.
- **이 답을 놓치면 새 카드는 root 과반 승인으로만 다시 받는다.** 화면은 받자마자 카드부터 저장하게 한다.
- 쿠키는 `method:"recovery"`인 복구 로그인이다. 10분(`expiresAt`) 동안 아래 끝점만 쓴다.

틀리면 200:

```json
{"matched":false,"left":2}
```

`left`는 남은 기회다("남은 기회 2번"). `0`이면 카드가 영구 잠겼다. 화면은 "투표 노드 과반의 root에서 `sfcli recovery approve`" 안내를 보인다.

다음 경우는 실패로 세지 않고 403 `denied`다:

- 일련번호가 그 카드의 것이 아님
- 동시에 들어온 다른 답이 먼저 카드를 바꿈
- 질문표 기한 지남
- `ticketId`가 없거나 이미 씀(이때는 401 `ticket-expired`)

### 복구 로그인 (`method:"recovery"`)

복구 로그인은 자기 계정의 키·비밀번호를 바꿀 기회 한 번이다. sfcd 세션의 Scope가 `recover` 하나뿐이다. 데몬도 아래 목록 밖 요청을 403 `recovery-only`로 막아, 화면이 엉뚱한 화면을 열지 않게 한다.

| 끝점 | 쓰임 |
|---|---|
| `GET /auth/session` | `method:"recovery"`, `expiresAt`. `tenants`는 빈 목록이다 |
| `GET /me/credentials` | 자기 자격 목록. 무엇을 끌지 고를 때 쓴다 |
| `POST /ops` `add-credential` | 새 브라우저 키. 본인 추가와 같은 증명(`access.CredentialAdditionBytes`)이 필요하다. `expected` = `accountRevision` |
| `POST /ops` `disable-credential` | 잃은 수단 끄기. 그 자격으로 연 세션만 끊긴다 |
| `POST /auth/recovery/password` | 새 비밀번호(아래) |
| `POST /auth/logout` | 끝내기 |

- 복구 로그인에서는 `POST /ops`도 `add-credential`과 `disable-credential`만 받는다. 다른 action은 403 `recovery-only`다.
- 복구 로그인은 연장(`extend:true`)할 수 없다. 403 `recovery-only`다.
- 새 자격은 키 하나와 비밀번호 하나까지다(sfcd 상한). 토큰은 만들 수 없다.
- 새 카드를 정지하거나 다시 발급하면 복구 로그인도 끝난다(401 `session-expired`).
- 변경 감시(`/live`)는 열지 않는다.

### `POST /auth/recovery/password`

복구 로그인에서만 쓴다.

```json
{"opId":"…","expected":14,"password":"…"}
```

- 데몬은 복구 세션으로 sfcd에 비밀번호를 봉인하고(`initial-credential-stage`), `issue-initial-credential`을 보낸다. 켜져 있던 이전 비밀번호는 같은 항목에서 꺼진다.
- `password`는 이 요청 동안만 메모리에 있다. 같은 opId로 다시 보내면 `op`만 온다.

```json
{"op":{…,"state":"applied"},"credential":"password-20261130090300"}
```

## 첫 키·비밀번호와 함께 받는 카드

계정의 **첫** 키나 비밀번호를 넣을 때만 카드를 처음 받는다. 받는 경우는 키 등록 대화상자, 초대 링크로 첫 키 등록, 관리자가 새 계정의 첫 비밀번호를 줄 때다.

- 본인이 다른 수단으로 로그인해 있어도 그 뒤의 새 카드 발급은 막힌다.
- 자동화 계정은 카드가 없다.
- 기능을 켜기 전부터 키나 비밀번호가 있던 계정은 root 과반 승인으로만 첫 카드를 받는다.

순서:

1. 카드를 받는다. 응답의 `card`를 저장하게 한 뒤에 다음 단계로 간다.
2. 응답의 `credential`을 첫 자격을 넣는 변경의 `RecoveryCard`에 그대로 넣는다.

카드는 그 변경과 함께만 계정에 들어간다. 변경을 보내지 않으면 봉인된 값은 쓰이지 않고 남았다가 sfcd가 정리한다.

### `POST /me/recovery-card`

본인 세션으로 sfcd `recovery-card-new {User: 본인}`을 보낸다. 본문은 `{}`다.

```json
{"credential":{"ID":"card-…","Method":"recovery-card","VerifierRef":"…","Enabled":true,
               "Recovery":{"Serial":"P3WD8C1N","IssuedAt":1796029272}},
 "card":{"serial":"P3WD8C1N","issuedAt":"2026-11-30T09:01:12Z","values":[…100개…]}}
```

- `credential`은 카탈로그 줄이다. 칸 값은 들어 있지 않다. 이름은 sfcd 그대로(PascalCase)이고, 화면은 이 값을 해석하지 않고 그대로 돌려보낸다.
- 다음 본인 `add-credential` payload에 넣는다: `{User, Credential, Label, Challenge, Proof, RecoveryCard: credential}`.
- 계정이 이미 키나 비밀번호를 가진 적이 있으면 403 `denied`다. 화면은 미리 `GET /me/credentials`의 `primarySeen`을 본다. `false`(또는 없음)일 때만 카드 단계를 넣고, `true`면 카드 단계 없이 키만 등록한다.
- 카드는 그 계정 앞으로 봉인된 것이어야 한다. 다른 계정의 줄을 넣으면 변경 전체가 거절된다.

### `POST /users/{u}/recovery-card`

시스템 관리자가 새 계정 `{u}`(사용자 이름)의 첫 비밀번호를 줄 때 쓴다. 응답은 위와 같다. 관리자가 카드를 받아 비밀번호와 함께 사용자에게 건넨다. `issue-initial-credential`의 `RecoveryCard`로 넣는다.

### 초대 링크 ([초대 링크](51-invite-links.md))

- `POST /login/invite/open` 응답에 `card`가 더 붙는다. 데몬이 초대 토큰 세션으로 `recovery-card-new`를 받는다. 첫 키가 아니거나 기능이 꺼져 있으면 `card`가 없다.
- 데몬은 `credential` 줄을 그 초대 대기 세션에만 들고 있다가, `finish`의 `add-credential`에 `RecoveryCard`로 넣는다.
- 화면은 `open` 뒤 카드 저장을 확인한 다음 `finish`를 보낸다. `open`과 `finish` 사이 할 일이 카드 저장 하나 늘어난다.

## 카드 상태 보기와 관리

- **카드 상태:**
  - `GET /me/credentials`와 `GET /users`의 `method:"recovery-card"` 줄에 `recovery:{serialPrefix, issuedAt, failures, locked}`가 붙는다. 일련번호는 앞 4자(`serialPrefix`)만 나온다. 전체는 복구 때 입력하는 값이라 카드에만 적혀 있다.
  - 시스템 관리자의 `GET /users/{u}`는 sfcd 전체 기록이라 `recovery:{serial, issuedAt, failures, locked}`(전체 일련번호, `issuedAt`은 Unix 초)다. 화면은 여기서도 앞 4자만 보인다.
  - 칸 값은 어디에도 없다.
  - 내 계정 화면은 일련번호 앞 4자, 발급일, 상태(정상·정지·영구 잠김)만 보인다. 정지는 `enabled:false`다. 재발급 버튼은 없다.
- **정지·풀기:**
  - 본인과 시스템 관리자는 기존 `disable-credential`과 켜기로 정지하고 푼다.
  - 보안 AI 에이전트는 `suspend-credentials`로 정지한다.
- **폐기:** sfcd에 관리자 폐기 변경이 아직 없어 웹 끝점도 없다. 관리자는 정지(`disable-credential`)로 막는다.
- **카드가 없거나 영구 잠김:** 관리자 사용자 화면과 내 계정 화면은 "투표 노드 과반의 root 셸에서 `sfcli recovery approve USER`" 안내를 보인다. root 승인(`recovery-approve`)은 투표 노드의 관리 소켓으로만 들어오고 웹 API는 없다.

## 오류

| 코드 | 뜻 |
|---|---|
| 403 `denied` | 복구할 수 없음. 계정·카드 유무를 가르지 않는 한 가지 답이다. 계정·출처별 시도 한도에 걸렸을 때와 첫 카드를 받을 수 없을 때도 같다. 화면 문구는 "복구할 수 없습니다"다 |
| 401 `ticket-expired` | `ticketId`가 없거나 이미 썼거나 기한이 지났다. challenge부터 다시 한다 |
| 403 `recovery-only` | 복구 로그인으로는 할 수 없는 요청 |
| 503 `unavailable` | 잠깐의 장애 또는 투표 노드의 복구 쓰기 한도(분당 30). 화면 문구는 "잠시 뒤 다시"다 |

## 비밀번호 설정과 바꾸기

기능 `account-self-password`가 모든 멤버에 있어야 한다(없으면 sfcd가 `feature-unavailable`로 거절한다). 새 비밀번호는 6자 이상이다(422 `password-too-short`). 비밀번호 원문은 이 요청 동안만 메모리에 있고 같은 opId로 다시 보내면 `op`만 온다. 켜져 있던 이전 비밀번호는 같은 변경에서 꺼지고, 그 비밀번호가 만든 세션만 끊긴다.

### `POST /me/password`

로그인한 계정이 자기 비밀번호를 정한다. 복구 로그인은 쓸 수 없다.

```json
{"opId":"…","expected":14,"password":"…","credential":"password-20261215090000","current":"…"}
```

- `credential`은 `password-` 뒤에 시각 14자리다. 브라우저가 정하고, 키 증명도 이 이름을 묶는다.
- 비밀번호가 이미 있는 계정은 `current`가 필요하다. 로그인과 같은 시도 예산으로 검사하고, 틀리면 로그인 거절과 같은 403 `denied`다.
- 비밀번호가 없는 계정(키만 있는 계정)은 `current` 대신 `key`(그 계정의 켜진 키 ID), `challenge`(hex 64, 새로 만든 32바이트), `proof`(hex 128)를 보낸다. `proof`는 그 키가 `sfc-self-password-1\0` + cluster ID 32 + revision uint64 LE + User·새 credential·키 ID 각각 [uint64 LE 길이 + UTF-8] + challenge 32에 한 Ed25519 서명이다(`access.SelfPasswordProofBytes`). 재사용은 계정 revision CAS가 막는다.

```json
{"op":{…,"state":"applied"},"credential":"password-20261215090000"}
```

### `POST /users/{u}/password`

시스템 관리자가 계정의 비밀번호를 정한다. 켜진 비밀번호가 있으면 같은 변경에서 바꾼다(잊은 비밀번호의 재설정). 현재 비밀번호는 필요 없다.

```json
{"opId":"…","password":"…"}
```

`sfcli user issue-password`와 같은 sfcd 호출(공급자 단계, 그다음 `issue-initial-credential`)을 쓰고 거절 문구도 같다. 응답은 위와 같다. 계정에 키나 비밀번호가 하나도 없으면 첫 카드가 필요하므로 초대 링크로 시작한다.
