# 외부 공급자 계정

Hostinger, iwinv, ACME CA 계정을 한곳에서 연결한다(화면: 설정 › 외부 공급자, 설계 provider-accounts). 키는 투표 서버가 봉인해 sfcd에만 두고, 웹은 보관하지 않는다. 모두 시스템 관리자만 쓴다.

| 요청 | 본문 | sfcd |
|---|---|---|
| `GET /system/providers?feature=` | | `{revision, accounts, vendors}`. `feature`(`dns`, `vps-managed`, `vps-owned`, `acme`)를 주면 그 기능을 켠 계정만(공통 선택 다이얼로그의 "공급자 계정") |
| `POST /system/providers` | `{opId, name, vendor, features, token? \| accessKey?, secretKey?, tokenExpires?, email?, agreeTos?}` | 투표 서버가 키를 봉인한 뒤 `put-provider-account` |
| `POST /system/providers/{name}/rotate-key` | `{opId, token? \| accessKey?, secretKey?, tokenExpires?, expected?}` | 새 키로 봉인한 뒤 `put-provider-account` |
| `PATCH /system/providers/{name}` | `{opId, features?, tokenExpires?, expected?}` | `put-provider-account`(키 없이) |
| `DELETE /system/providers/{name}` | `{opId, expected?}` | `remove-provider-account` |

- 계정: `{name, vendor, features, keyHint, sshPublic?, tokenExpires?, acme?: {email, accountURL?, eab?, agreedAt?}, uses?: [{account, feature, owner, ref}], addedBy, addedAt, updatedBy, updatedAt}`. `uses`는 웹이 쓰고 있다고 알린 DNS 도메인과 인증서다.
- `vendors`: `[{id, features, key}]`. `key`는 연결할 때 받을 것이다. `token`은 API 토큰 하나(`token`), `key-pair`는 `accessKey`와 `secretKey`, `acme`는 없음 또는 EAB 키 ID(`accessKey`)와 HMAC 키(`secretKey`).
- 지금 공급자: `hostinger`(`dns`, `vps-owned`, token), `iwinv`(`vps-managed`, key-pair), `letsencrypt`·`letsencrypt-staging`(`acme`).
- `features`는 공급자가 주는 것만 받는다. `vps-managed`와 `vps-owned`는 함께 켤 수 없다(422).
- ACME 계정은 `agreeTos:true`가 있어야 한다. 계정 키는 봉인하는 투표 서버가 만든다.
- `dns` 기능은 연결과 키 바꾸기 때 웹이 DNS 어댑터로 토큰을 먼저 시험한다(실패하면 봉인하지 않고 그 DNS 오류 코드, 예: 502 `dns-auth-failed`). `tokenExpires`를 보내지 않으면 공급자가 알려 준 만료를 넣는다.
- `tokenExpires`는 공급자 토큰이 끝나는 unix 초다(0은 모름). 웹이 14일, 3일, 1일 전에 계정을 연결한 사람에게 알린다(알림 종류 `provider-token`, 링크 `/system/providers`).
- 웹이 쓰는 DNS·ACME 키는 [자동 작업 계정](19-ui-c1.md)의 빌리기 키로 빌려 메모리에만 최대 10분 둔다. 계정 목록 revision이 바뀌면(키 바꾸기, 기능 끄기, 지우기, 사용 표시) 다음에 쓸 때 다시 빌린다.
- 키를 바꾸면 VPS 계정은 SSH 키가 새로 생겨 등록한 SSH 키 ID가 쓰이지 않게 되고, ACME 계정은 CA에 다시 등록한다.
- 이미 있는 이름은 409 `exists`, 32개를 넘으면 409 `limit`, 바뀌는 것이 없으면 409 `unchanged`다.
- 쓰는 곳(VPS 서버, 붙인 보유 VPS, 웹의 DNS 도메인·인증서)이 남은 기능은 끌 수 없고 계정도 지울 수 없다(409 `in-use`).
- 키는 작업 원본에도, 같은 `opId`를 다시 보낼 때 비교하는 digest에도 들어가지 않는다. 봉인은 웹이 붙은 서버가 투표 서버일 때만 된다. 아니면 `unavailable`이다.
- VPS 계정의 트래픽 단가·감시·SSH 키 ID는 [VPS](54-vps.md)의 `PATCH /system/vps/accounts/{account}`에서 바꾼다.
