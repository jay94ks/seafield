# sfcli dns: 바깥 이름 확인 서버 상태, 실패 기록, 도메인의 DNS 레코드

`status`와 `failures`는 앱 컨테이너가 묻는 바깥 이름 확인 서버(upstream DNS)가 노드마다 어떻게 답하는지 본다. 상태는 각 노드의 메모리에, 실패 기록은 각 노드의 저장소에 있다. 이 둘은 읽기만 한다. `records`는 클러스터가 등록된 도메인마다 간직하는 DNS 레코드를 보고 바꾼다(아래). 목록을 바꾸는 방법은 단계 설정 설계를 따른다.

## 이름을 찾는 순서

앱 컨테이너가 이름을 물으면 클러스터가 먼저 자기 이름으로 답할 수 있는지 본다. 순서는 다음과 같다.

1. `<이름>.<앱>.<zone>`: 묻는 앱 자신의 서비스 이름.
2. `<이름>.<zone>`: 같은 zone의 다른 이름.
3. 위에서 답을 못 찾은 이름만 upstream DNS로 보낸다.

- 한 단어 이름(`coord`)과 상대 이름(`coord.hsim-compute`)에 모두 적용한다.
- 클러스터 안 이름(`sfc.lan`과 그 역방향 zone)은 upstream으로 보내지 않는다. 답이 없으면 그 자리에서 NXDOMAIN/NODATA로 답한다.
- 이 순서는 `dns-short-name` 기능 뒤에 있다. 모든 노드가 이 기능을 지원하는 빌드를 돌릴 때 켜지고, 그 전에는 이전 동작(위 1·2 없이 upstream)이 유지된다.

`--tenant T`를 주면 그 테넌트의 앱만 본다(그 테넌트의 Read). 주지 않으면 클러스터 전체(모든 테넌트와 클러스터 앱)를 보며, 클러스터를 읽을 수 있는 사용자만 쓸 수 있다. context의 기본 테넌트는 범위를 정하지 않는다.

| 명령 | 하는 일 |
|---|---|
| `sfcli dns status [--node NODE]` | 노드 × upstream마다 상태를 보인다. 상태는 `ok`, `failing N`(마지막 답 뒤 실패한 질의 수), `not used yet` 셋이다. 마지막 답과 실패 시각, 실패 종류, 최근 응답 시간도 보인다 |
| `sfcli dns failures [--node NODE] [--app APP] [--upstream ADDR:PORT] [--kind KIND] [--since T] [--until T] [--limit N] [--after CURSOR]` | 실패 기록을 최신 순으로 보인다. 같은 실패가 이어지면 한 줄로 묶고 횟수를 적는다. 질의한 이름은 남기지 않는다 |

- `--kind`는 `timeout`, `refused`, `servfail`, `network` 가운데 하나다.
- `--since`·`--until`은 RFC3339 시각이나 지금부터 거슬러 간 기간(`24h`)이다.
- `--app`은 `--tenant`가 있어야 한다.
- 한 쪽은 `--limit`줄(기본 50, 최대 100)이다. 다음 쪽은 끝에 찍힌 `--after CURSOR`로 읽는다(`-o json`에서는 `Next`).
- 표 끝의 "Failed queries by kind"는 거르기에 맞는 기록 전체의 종류별 실패 수다. 그 쪽에 보인 줄만 센 값이 아니다.
- 답하지 않은 노드는 stderr에 `note: no answer from ...`으로 알린다. 그 노드의 줄은 빠진다.

## 도메인의 DNS 레코드: `sfcli dns records`

클러스터가 등록된 도메인마다 간직하는 레코드(이름과 종류 `host-v4`, `host-v6`, `cname`, `txt`, `mx`, 값 하나 이상)를 보고 바꾼다. 값은 손으로 쓴 것(`--value`)이거나 노드의 바깥 주소에서 가져온 것(`--node`, 시스템 관리자)이다. 레코드는 이름과 종류로 찾고 ID는 입력하지 않는다(`-o json`에만 보인다). `@`는 도메인 자신이다. 공급자(DNS 서비스)에 게시하는 일은 sfc-web이 하므로 이 명령은 클러스터가 간직한 내용만 바꾸고, 공급자가 연결되어 있지 않으면 밖으로 나가는 것이 없다.

| 명령 | 하는 일 |
|---|---|
| `sfcli dns records list [DOMAIN]` | 도메인의 레코드와 지금 풀린 값. DOMAIN이 없으면 레코드가 있는 도메인과 개수 |
| `sfcli dns records set DOMAIN NAME KIND --value V... [--node N...] [--ttl S] [--priority P] [--replace] [--plan]` | 레코드를 만들거나, 있으면 값을 정확히 준 값들로 바꾼다 |
| `sfcli dns records remove DOMAIN NAME KIND` | 레코드를 지운다 |
| `sfcli dns records slot add DOMAIN NAME KIND --value V \| --node N` | 값 하나를 더한다 |
| `sfcli dns records slot remove DOMAIN NAME KIND --value V \| --node N [--priority P]` | 값 하나를 뺀다. 마지막 값은 뺄 수 없다(레코드를 지운다). 같은 값이 우선순위만 달리 둘 이상이면 `--priority`로 고르게 하고, 안 주면 목록을 보이며 거절한다 |
| `sfcli dns records clear DOMAIN [--yes]` | 도메인이 떠난 뒤 남은 레코드를 지운다 |

- `set`은 같은 내용이면 아무것도 보내지 않고 `unchanged`라고 답한다. 새 레코드의 TTL은 300초이고(`--ttl`은 5~3600초, 그 밖은 거절), 있던 레코드는 `--ttl`을 주지 않으면 TTL을 지킨다. `mx`의 우선순위 기본은 10이고 `--priority 0`은 0이다(mx가 아닌 종류에 주면 거절).
- 노드에서 가져온 값이 `set`으로 사라지게 되면 목록을 보이며 거절한다. 다시 `--node`로 주거나 `--replace`를 준다.
- `--plan`은 서버에 변경을 확인만 하고 쓰지 않는다. `--if-revision N`은 도메인 레코드가 아직 그 revision일 때만 쓴다(주지 않으면 방금 읽은 값).
- `clear`는 도메인이 지워졌거나 다른 주인에게 넘어가 레코드가 도메인을 떠난 경우에만 받아들여진다(그 레코드는 보이기만 하고 풀리거나 게시되지 않는다). 도메인 이름을 다시 입력하게 하며 `--yes`가 대신한다. 도메인이 아직 갖고 있는 레코드는 `remove`로 지운다.
