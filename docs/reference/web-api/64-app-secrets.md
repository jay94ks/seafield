# 앱 범위 비밀값과 값 생성기

설계는 app-secrets다(S5, 웹). 코드는 [vault_apps.go](../../../internal/web/server/vault_apps.go)와 [vault_generate.go](../../../internal/web/server/vault_generate.go)에 있다. sfcd에 새 작업은 없다. 웹은 짧은 이름을 저장 ID로 바꿔 지금 쓰는 보관함 작업(`vault-create`·`vault-revoke`·`vault-retire`, 값 넣기)을 그대로 부른다. 범위 규칙은 sfcd가 검사한다.

## 저장 ID

앱 범위 객체는 테넌트 트리 맨 위의 예약 Group `apps` 아래에 있다.

| 객체 | ID |
|---|---|
| 앱 범위 Group | `a<세대>--<앱>` (예: `a1--shop`) |
| 앱 범위 Secret·Group | `a<세대>--<앱>--<이름>` |

지금 세대는 `apps` 아래에서 retired가 아닌 `a<n>--<앱>` Group의 n이다. 그런 Group이 없으면 retired인 것 중 가장 큰 n에 1을 더한 값이고, 하나도 없으면 1이다. 첫 객체를 만들면 sfcd가 `apps`와 범위 Group을 함께 연다.

## 끝점

| 끝점 | 본문 · 응답 |
|---|---|
| `GET /t/{t}/vault/apps/{app}` | `{app, generation, group, status, items, collection}`. `group`은 지금 범위 Group의 ID다. 아직 없으면 `""`이고, 이때 `generation`은 다음에 열릴 세대다. `items`는 retired가 아닌 범위 안 객체이고, 보관함 목록 행에 `name`(짧은 이름)과 `parentName`(부모 Group의 짧은 이름, 범위 Group 바로 아래면 `""`), `shadows`(같은 이름·종류의 살아 있는 객체가 있어 이 객체가 가리는 위 범위 `tenant`·`cluster`. 읽을 수 없는 트리는 빠진다)를 더한 것이다. 행의 `revision`은 객체 revision이다. 쓰는 앱·서비스·방식은 [`GET /t/{t}/vault/usages?id=`](24-ui-50-60-61.md)로 읽는다. 값 넣기·ACL·비밀번호 등은 행의 `path`·`id`로 지금 끝점(`/t/{t}/vault/value`, `/vault/acl` …)을 부른다 |
| `POST /t/{t}/vault/apps/{app}` | `{opId, name, kind:"secret"\|"group", parent?, profile?, object?, keys?}` → `vault-create`. 객체 ID는 `a<세대>--<앱>--<name>`이다. `parent`는 같은 범위 Group의 짧은 이름이고, 없으면 범위 Group 바로 아래다. 예약 이름(`app`, `tenant`, `cluster`, `group`, `apps`)이거나, `--`가 들어 있거나, 전체가 63자를 넘으면 422 `invalid`다. sfcd 거절은 op `errorCode` `SECRET_NAME_RESERVED`·`SECRET_APP_SCOPE`다 |
| `GET /t/{t}/vault/apps/{app}/resolve?secret=NAME` (또는 `group=NAME`) | 범위를 적지 않은 참조를 sfcd가 계획할 때처럼 앱, 테넌트, 클러스터 순서로 찾는다. `{name, group, steps:[{scope, id?, found, kind?, status?, readable}], chosen, code}`. `chosen`은 처음 찾은 범위이고 없으면 `""`이다. `code`는 `""`, `SECRET_NOT_FOUND`, `SECRET_APP_SCOPE` 중 하나다. 처음 찾은 곳의 종류가 다르면 거기서 멈추고 `SECRET_NOT_FOUND`다. 테넌트 단계는 `apps` 아래를 빼고 본다. 이 세션이 읽을 수 없는 트리(테넌트 관리자에게 클러스터 트리)는 `readable:false`다. 값은 읽지 않는다 |
| `POST /t/{t}/vault/apps/{app}/purge` | `{opId}` → 부모 op `app-secrets-purge`. 범위 Group에 살아 있는 사용(`vault-usages`의 `live`)이 있으면 아무것도 바꾸지 않고 409 `in-use`다. 범위가 없으면 아무것도 하지 않고 바로 `applied`다(`sfcli secret purge --app`와 같다). 그다음 범위 안 객체(범위 Group 포함)를 모두 `vault-revoke`하고, 아래에 남은 것이 없는 revoking 객체부터(잎부터) `vault-retire`한다. 한 번에 원본 하나씩 보내고, 보낼 때마다 트리를 다시 읽는다. 단계 원본은 `<opId>.<n>`이다. 범위 Group이 retired가 되면 `applied`이다. 바깥 Vault의 값은 지우지 않는다. 다음에 만드는 객체는 새 세대가 된다 |

같은 opId로 이어 갈 때마다 살아 있는 사용을 다시 확인한다. 그사이 사용이 생겼으면 409 `in-use`다.

purge의 부모 op `errorCode`:

- `continue`(`running`): 한 요청에 원본을 64개까지 보낸다. 같은 opId로 다시 보내면 잇는다.
- `step-unknown`(`unknown`): 단계 원본의 결과를 모른다. `/ops/<opId>.<n>/result`로 정한 뒤 다시 보낸다.
- `purge-stuck`(`failed`): 쓰기가 걸려 있는(`pendingWrite`) 객체처럼 더 나아갈 수 없는 것이 남았다.
- 단계 원본이 적용되지 않으면 그 원본의 `errorCode`다.

부모 op에는 원본이 없어서 `/ops/{opId}/result`·`resume`은 409 `job`이다.

## 값 생성기

`POST /t/{t}/vault/value`(와 `/vault/value`)에 `generate:{키: 생성 규칙}`을 줄 수 있다. sfc-web 데몬이 값을 만들어 입력한 값과 함께 같은 쓰기 절차로 보내고, **값을 보낸 그 요청의 응답에만** `generated:{키: {value, public?}}`로 한 번 싣는다. 같은 opId로 다시 보내 결과만 확인하는 요청에는 싣지 않는다. 만든 값은 bbolt·로그·op digest·AI 대화 어디에도 남지 않는다. 같은 키를 `values`와 `generate`에 함께 주면 400이다. `generate`는 32개 키까지다.

| `kind` | 선택 | 값 |
|---|---|---|
| `hex` | `bytes` 1–1024(기본 32) | 소문자 hex |
| `string` | `length` 1–4096(기본 32), `alphabet` `alnum`(기본)·`alpha`·`digits`·`base64url` | 문자열 |
| `password` | `length` 8–256(기본 24), `symbols`(기본 true) | 소문자, 대문자, 숫자(와 기호)가 하나씩은 들어간다 |
| `aes-key` | `bits` 128·192·256(기본) | base64 |
| `chacha20-key` | | 32바이트, base64 |
| `hmac-key` | `bytes` 16–128(기본 32) | base64 |
| `ed25519`, `ecdsa`(`curve` `p256`(기본)·`p384`·`p521`), `rsa`(`bits` 2048·3072(기본)·4096) | | PKCS#8 PEM 개인 키. `public`에 PKIX PEM 공개 키 |
| `uuid` | | 무작위 UUID v4 |

잘못된 규칙은 400이고, 메시지에는 틀린 선택만 적는다.

### 공개 키 다시 보기

`GET /t/{t}/vault/public?id=객체ID`(클러스터 보관함은 `GET /vault/public?id=`) → `{object, keys:{키: {kind, public, at}}}`. 키 쌍(`ed25519`·`ecdsa`·`rsa`)을 생성해 쓴 Secret의 공개 키를 다시 읽는다. 공개 키는 비밀이 아니어서 웹 bbolt(`vault-public-keys`)에 객체·키별로 남는다. 개인 키는 남지 않는다. 웹으로 그 Secret에 값을 다시 쓰면 그 쓰기에서 생성한 키 쌍의 공개 키만 남는다(입력한 값으로 바꾼 키의 공개 키는 지운다). 보관함 목록을 읽을 수 있는 사람만 읽는다(아니면 403, 없는 객체는 404). 지금 Secret의 키 이름에 없는 키와, retired 객체의 공개 키는 보이지 않는다. CLI로 바꾼 값은 웹이 알 수 없으니, 그 뒤의 공개 키는 맞지 않을 수 있다.

## 실시간 반영과 AI

새 live 종류는 없다. 보관함이 바뀌면 오는 기존 ref로 다시 읽는다. AI 도구는 읽기 두 개(`app_secrets`, `app_secret_resolve`)뿐이다. 만들기·purge·값 쓰기는 AI에 내지 않는다(`hideSecret`).

가짜 어댑터: 첫 앱 범위 객체를 만들면 `apps`와 범위 Group 행을 함께 만든다.
