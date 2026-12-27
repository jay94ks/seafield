# sfcli secret: Secret과 그룹

테넌트마다 Vault 트리가 하나 있다. 트리는 그룹과 secret으로 이루어진다. 그룹 비밀번호는 그 그룹의 secret을 쓰는 앱을 승인할 때 쓴다.

secret 값과 그룹 비밀번호 검증 값을 두는 곳은 두 가지다.

- **내장 vault(`builtin`)**: 따로 설정하지 않아도 된다. 값은 값마다 다른 데이터 키로 봉인되어 voter들의 로컬 저장소(`<state>/vault/builtin.db`)에 놓이고, voter 과반이 보관해야 쓰기가 끝난다. Raft에는 값이 아니라 digest와 보관한 voter만 남는다. 한 secret revision의 값 합계는 64KB까지다.
- **바깥 Vault**: secret이 바깥 Vault의 객체 하나를 가리키고, 쓰기 노드가 그 객체에 써 넣는다. 쓰기 프로필(`secret profile set`)과 쓰기 노드의 node.yaml `vaults` 설정이 있어야 한다.

`--profile`을 적지 않으면 트리에 켜진 바깥 프로필이 하나일 때 그것을, 없을 때 `builtin`을 쓴다. 둘 이상이면 `--profile`을 적어야 한다.

테넌트는 `--tenant`가 먼저고, 없으면 지금 context의 테넌트를 쓴다. `--all`은 클러스터 자체의 트리다(시스템 관리자).

## 보기

| 명령 | 하는 일 |
|---|---|
| `sfcli secret list` | 트리의 그룹과 secret |
| `sfcli secret show 이름` | 그룹이나 secret 하나 |
| `sfcli secret usages 이름` | 이 그룹이나 secret을 쓰는 앱·서비스 |
| `sfcli secret write list` | 값·비밀번호 쓰기와 그 상태 |
| `sfcli secret approvals [--app 앱]` | 앱이 그룹 비밀번호로 받은 승인 |
| `sfcli secret resolve 이름 --app 앱` | 앱이 범위 없이 적은 이름을 어느 범위에서 가져오는지 |

어떤 명령도 secret 값이나 비밀번호를 보여 주지 않는다.

## 트리 만들기

```sh
sfcli secret init root
sfcli secret group create common --parent root
sfcli secret create api-token --parent common --key TOKEN
sfcli secret create db-password --parent common --profile values --object values/shop/db --key DB_PASSWORD
sfcli secret group reorder common db-password --after other
sfcli secret group approval-age common 720h
```

- `init`은 트리와 맨 위 그룹을 만든다. 한 번만 한다.
- `create`는 secret을 만든다. 첫 예처럼 내장 vault에 두는 secret은 `--object`를 받지 않는다(secret 이름이 곧 저장 이름이다). 바깥 Vault의 `--object`는 쓰기 노드가 닿는 바깥 Vault의 mount 안 전체 경로다. 쓰기 노드의 node.yaml `vaults` 항목 `prefix`로 시작해야 한다. 위 예는 `prefix: values/shop`, `mount: secret`이고 값은 `secret/data/values/shop/db`에 놓인다. `--key`는 그 안의 값 이름이다(여러 번). 값은 아직 없다. `put`으로 쓴다.
- prefix는 쓰기 노드에만 있으므로 `create`는 이를 검사하지 못한다. prefix 밖의 경로면 `put`이 아무것도 쓰지 않고 `notapplied`로 끝나며, 쓰기 노드 로그에 이유가 남는다. `sfcli secret write abandon ID`로 그 쓰기를 끝낸 뒤 경로를 고친 secret을 다시 만든다.
- `group reorder GROUP ENTRY`는 항목 하나를 `--after`로 준 항목 바로 뒤로, 주지 않으면 맨 앞으로 옮긴다. 옮긴 항목만 보내고, 순서가 그대로인 이동은 거절된다. 앱은 같은 이름의 값을 먼저 나오는 항목에서 가져온다.
- `group approval-age`는 비밀번호로 받은 승인이 유지되는 시간이다.
- `group registry-shared GROUP on|off --all`은 클러스터 Vault 그룹에만 쓴다. 켜면 그 아래 secret은 이미지 저장소 자격 증명으로만 쓰인다. 클러스터 소유 외부 저장소가 그 비밀을 고를 때만, 그 저장소를 거치는 모든 테넌트의 이미지 pull이 테넌트 허용(`--grant-tenant`) 없이 쓸 수 있다. 테넌트 소유 외부 저장소가 같은 비밀을 가리키면 거절된다. 어떤 앱도 env·파일·빌드 입력으로 고를 수 없다. 시스템 관리자만 바꾼다.

## 값과 비밀번호 쓰기

```sh
sfcli secret put db-password --file DB_PASSWORD=./db-password.txt
printf %s "$PASSWORD" | sfcli secret put db-password DB_PASSWORD
sfcli secret group password common --profile auth --password-file ./common.txt
```

- `put 이름 [키...]`은 적은 키를 쓴다. 키를 적지 않으면 그 secret의 모든 키를 쓴다. 값은 `--file 키=경로`, 남은 키가 하나이고 표준 입력이 터미널이 아니면 표준 입력, 그 밖에는 보이지 않는 입력 칸에서 읽는다. `SFC_NONINTERACTIVE=1`이면 묻지 않고 실패한다. 바이트를 그대로 쓰며 줄바꿈도 지우지 않는다.
- **바깥 Vault의 객체는 통째로 바뀐다.** 적지 않은 키는 그 객체에서 빠진다.
- `group password`는 `--password-file`, 터미널이 아닌 표준 입력, 보이지 않는 입력 칸(두 번 묻는다) 순서로 비밀번호를 읽는다. 클러스터에는 비밀번호 대신 검증 값만 남는다. `--profile`은 처음 정할 때만 적는다. 비밀번호를 바꾸면 옛 비밀번호로 받은 승인은 더 쓰이지 않는다. 검증 값은 `groups/<테넌트>/<그룹>/<세대>` 경로에 놓이므로(클러스터 범위는 `groups/_cluster/...`), verifier를 쓰는 profile의 `prefix`는 `groups/<테넌트>`이나 `groups`여야 한다.
- 바깥 Vault에는 각 값이 원래 바이트의 base64로 저장되고, `_sfc_receipt` 항목이 함께 놓인다. Vault를 직접 읽으면 base64를 풀어야 원래 값이 나온다.
- 쓰기는 준비, 보내기, 쓰기 노드에서 저장, 확인, 게시 순서로 간다. 명령은 끝까지 기다린다. 응답을 놓쳤으면 `sfcli op resume ID`나 같은 `--id`로 다시 실행한다. 쓰기 노드에 닿았을지도 모르는 값은 다시 보내지 않는다. 같은 `--id`로 다시 실행하면 처음 값으로 그 쓰기를 이어 가고, 그때 준 값은 쓰지 않는다(명령이 그렇게 알린다). 새 값을 쓰려면 다른 `--id`로(또는 `--id` 없이) 실행한다.
- 저장되지 않은 쓰기는 `secret write abandon ID`로 포기한다. 끝난 쓰기 기록은 `secret write clear`로 정리한다. 저장된 값은 그대로다.

## 쓰는 사람과 정리

```sh
sfcli secret acl common --allow-service shop/web --deny-user bob
sfcli secret move db-password --parent db-admin
sfcli secret revoke db-password
sfcli secret retire db-password
```

- `acl`은 적은 이름만 더하거나 뺀다. 더하기는 `--allow-user`·`--allow-service`·`--deny-user`·`--deny-service`·`--grant-tenant`, 빼기는 같은 이름 앞에 `remove-`를 붙인다(`--remove-deny-user bob`). 이미 있는 이름을 더하거나 없는 이름을 빼면 그사이 바뀐 것으로 보고 실패한다. 서비스는 `앱/서비스`로 적는다. `--grant-tenant`는 `--all`일 때 그 트리를 쓸 테넌트이다.
- `revoke`는 새로 쓰는 것을 막는다.
- `retire`는 막아 둔 뒤 아무도 쓰지 않는 그룹이나 secret을 지운다.

## 앱 범위 (`--app`)

앱마다 그 앱만 쓰는 secret을 테넌트 트리의 `apps` 그룹 아래에 둘 수 있다. `--app 앱`을 붙이면 짧은 이름으로 다룬다. 저장되는 ID는 `a<세대>--<앱>--<이름>`이다(예: `a1--shop--db`).

```sh
sfcli secret group create cfg --app shop
sfcli secret create db --app shop --parent cfg --key DB_PASSWORD
sfcli secret put db --app shop --file DB_PASSWORD=./db.txt
sfcli secret list --app shop
sfcli secret resolve db --app shop
sfcli secret purge --app shop
```

- `--app`은 `list`, `show`, `create`, `group create`, `put`, `usages`, `revoke`, `retire`가 받는다. `--all`과 함께 쓰지 못한다.
- `create`와 `group create`는 `--parent`를 적지 않으면 앱 범위 바로 아래에 만든다. 앱 범위가 아직 없으면 그 만들기가 범위를 연다. `--parent`도 짧은 이름이다.
- 다른 앱이나 테넌트의 그룹으로 옮기거나, 범위 밖 이름을 범위 안에 만드는 것은 노드가 거절한다(`SECRET_APP_SCOPE`). `app`, `tenant`, `cluster`, `group`, `apps`와 `a<숫자>--`로 시작하는 이름은 사람이 만들 수 없다(`SECRET_NAME_RESERVED`).
- `resolve 이름 --app 앱`은 app.yaml이 범위 없이 적은 이름을 어디서 가져오는지 보여 준다. 앱 범위, 테넌트, 클러스터 순서로 찾아 처음 나온 것을 쓰고(`used`), 뒤에 나온 것은 가려진다. 이름만 보이고 값은 보이지 않는다. 클러스터 트리를 읽을 권한이 없으면 그 줄에 그렇게 적는다.
- `purge --app 앱`은 앱을 완전히 지울 때 그 앱 범위의 그룹과 secret을 모두 막고(`revoke`) 지운다(`retire`). 항목을 그룹보다 먼저, 한 번에 하나씩 보낸다. 확인은 처음에 한 번만 묻는다. 앱이 아직 그 secret을 쓰고 있으면 아무것도 바꾸지 않고 거절한다(종료 코드 3). 내장 vault 값은 쓰는 곳이 없어지면 voter에서 지워진다. **바깥 Vault의 객체는 지우지 않는다.** 중간에 멈췄으면 같은 명령을 다시 실행하면 남은 것부터 이어 간다.
- 지운 범위는 ID가 묘비로 남는다. 같은 앱 이름으로 다시 만들면 세대가 올라(`a2--shop--…`) 옛 승인이 되살아나지 않는다.

## 쓰기 노드와 승인 서버 (시스템 관리자)

```sh
sfcli secret profile set values --node node-a --values
sfcli secret profile set auth --node node-a --verifiers
sfcli secret profile set values --node node-a --values --disable
sfcli secret issuer enable node-a
sfcli secret issuer disable node-a
```

- 쓰기 프로필은 어느 노드가 바깥 Vault에 쓰는지다. 그 노드의 node.yaml에 그 프로필의 바깥 Vault 설정이 있어야 한다. 프로필은 트리에 붙으므로 `secret init`을 먼저 한다. `--values`는 secret 값을, `--verifiers`는 그룹 비밀번호 검증 값을 쓴다.
- 승인 서버(`issuer`)는 그룹 비밀번호를 확인하고 승인에 서명한다.
- 내장 보관함(바깥 Vault 없음)의 그룹 비밀번호는 voter가 확인하므로, 승인 서버도 voter로 켠다. voter마다 켜 두면 어느 voter가 검증 값을 갖고 있어도 승인할 수 있다(`sfcli secret issuer enable node-b` 등). 켜진 승인 서버가 없으면 그룹 승인을 계획하는 단계에서 거절된다.
- 그룹 승인에는 그 테넌트가 그 노드에 한도를 갖고 있어야 한다([`sfcli tenant quota set`](tenant.md)).

## 승인 철회

```sh
sfcli secret approvals revoke 승인ID
```

- 그 승인이 속한 보관함(테넌트)의 비밀값 관리자가 철회한다. 클러스터 보관함의 승인은 시스템 관리자가 철회한다.

## 공통

바꾸는 명령은 모두 `--id`, `--if-revision`, `--dry-run`을 받는다. 실행 전에 무엇이 바뀌는지 보여 주고 확인을 묻는다(`-y`면 묻지 않는다). 작업 기록에는 이름과 대상만 남고 값과 비밀번호는 남지 않는다.

## 종료 코드

0 성공, 1 실패, 2 잘못된 명령줄이나 빠진 입력, 3 노드가 거절했거나 실패로 끝남, 4 결과를 아직 모름(`sfcli op show ID`로 확인).
