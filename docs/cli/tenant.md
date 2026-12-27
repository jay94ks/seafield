# sfcli tenant: 테넌트

테넌트(tenant)와 그 구성원, 쓸 수 있는 노드, 노드별 한도를 다룬다. 만들기·지우기·노드 지정·한도는 시스템 관리자만 한다.

| 명령 | 하는 일 |
|---|---|
| `sfcli tenant list` | 내가 속한 테넌트 목록(시스템 관리자는 전부) |
| `sfcli tenant show TENANT` | 상태, 쓸 수 있는 노드, 구성원 |
| `sfcli tenant status TENANT` | 테넌트 기록(단계·revision·신뢰 규칙)과, 지우는 중이면 남은 자원과 닫은 노드 수(시스템 관리자). 지우지 않은 빌드 정책·컨텍스트·빌드 기록·업로드, 진행 중인 캐시 정리와 registry 작업도 남은 항목으로 보이며 항목마다 지우는 명령을 적는다 |
| `sfcli tenant create TENANT [--nodes a,b]` | 테넌트를 만들고 쓸 노드를 정한다 |
| `sfcli tenant set TENANT --nodes a,b` | 쓸 수 있는 노드 목록을 통째로 바꾼다(빈 값이면 없음) |
| `sfcli tenant delete TENANT [--no-wait]` | 종료 절차 전체: 새 작업을 막고, 남은 자원이 없어지고 노드가 닫았다고 알리면 끝낸다 |
| `sfcli tenant members [TENANT]` | 구성원과 역할 |
| `sfcli tenant member set TENANT USER --role manager\|viewer` | 구성원을 더하거나 역할을 바꾼다 |
| `sfcli tenant member remove TENANT USER` | 구성원을 뺀다 |
| `sfcli tenant resources [TENANT] [--all]` | 한도, 망, route. `--all`은 모든 테넌트와 노드 전체 한도(시스템 관리자). `-o json`은 `{tenant, network_revision, quota_revision, items}`이고 두 revision은 망·한도 변경이 확인하는 값이다 |
| `sfcli tenant quota show [TENANT]` | 노드마다 그 테넌트의 한도, 예약해 둔 사용량(실행·정리 중인 Task와 관리 registry의 예약 합), 남은 양, 망 수. `-o json`은 `{tenant, servers: [{node, limit, used, free, reservations, networks}]}`. 그 테넌트의 한도가 없는 노드(노드 전체 한도를 나눠 씀)는 한도 칸이 `shared`다. 배포는 노드 전체 한도([`sfcli node quota show`](node.md#노드-전체-한도))에도 들어가야 한다 |
| `sfcli tenant quota set TENANT NODE --cpu 1.5 --memory 4GiB [--consumers N] [--packet-queue N --packet-queue-bytes SIZE]` | 그 노드에서 쓸 CPU 코어 수와 메모리. `--consumers`는 관리 망·DNS에 붙을 수 있는 컨테이너 수, `--packet-queue`·`--packet-queue-bytes`는 TUN 망 하나에 쌓아 둘 수 있는 패킷 수와 크기(모두 노드 한도 이하) |
| `sfcli tenant trust list TENANT` | 이 테넌트의 컨테이너가 이미지를 받아도 되는 곳(신뢰 규칙) |
| `sfcli tenant trust add\|remove TENANT REGISTRY/REPOSITORY` | 신뢰 규칙을 더하거나 뺀다. `REGISTRY/**`는 그 registry의 모든 저장소, `REGISTRY/PREFIX/**`는 PREFIX 경로 아래 모든 저장소다(경로 조각 단위: `vt/**`는 `vt/a`·`vt/a/b`와 맞고 `vtx/a`·`vt`와는 맞지 않는다). 접두어 규칙은 모든 멤버가 `image-trust-prefix-v1`을 가질 때만 더할 수 있고, 아니면 `FEATURE_UNAVAILABLE`로 거절된다 |

TENANT를 생략할 수 있는 명령은 `--tenant`나 context의 테넌트를 쓴다. 이름은 소문자로 시작하고 a-z·0-9·`-`로 63자까지다.

## 지우기

`tenant delete`는 아무것도 대신 지우지 않는다. 남은 앱·망·registry·volume·백업을 나열하며 기다린다. 각자의 명령으로 지우면 이어서 진행한다. 빌드 정책·컨텍스트·빌드 기록·업로드나 진행 중인 작업이 남아 있으면 시작이 거절되고 거절에 남은 것과 지우는 명령이 붙는다(`sfcli build delete`, `sfcli build context delete`, `sfcli build policy delete`). `--no-wait`이나 Ctrl-C로 멈추면 `sfcli op resume ID`로 끝낸다. `sfcli op show ID`는 진행 상태만 묻고 아무것도 보내지 않는다.

## 한도

테넌트에 그 노드의 한도를 정하지 않으면, 한도가 없는 테넌트들이 그 노드의 노드 전체 한도를 함께 나눠 쓴다(`quota show`의 한도 칸이 `shared`). 그래서 새 테넌트도 허용 노드에서 바로 망·앱·저장소를 만들 수 있다. 노드 전체 한도를 다 쓰면 `rejected: the node's network limit ... is used up`처럼 다 쓴 한도를 알려 준다. 테넌트 몫을 따로 떼려면 `quota set`으로 정한다.

`quota set`은 노드 전체 한도([`sfcli node quota set`](node.md#노드-전체-한도)로 정함) 안에서만 정할 수 있다. 처음 정할 때 망 수·연결 수 같은 다른 한도는 노드 전체 한도를 따르고, 바꿀 때는 지금 값을 유지한다. 연결 수는 `--consumers`로, 패킷 큐는 `--packet-queue`와 `--packet-queue-bytes`를 함께 줘서 바꾼다. 연결 수가 0이면 그 노드에서 앱 컨테이너가 시작되지 않고 배포가 planned에 머문다. 패킷 큐가 0이거나 TUN 패킷 하나(망 MTU + 120바이트)보다 작아도 TUN 망을 쓰는 앱은 planned에 머문다. 이때 `sfcli op show`가 그 이유를 알려 준다.

## 이미지 신뢰

앱의 이미지는 테넌트의 신뢰 규칙 하나와 맞아야 한다. 맞는 규칙이 없으면 `app diff`·`app deploy`가 `IMAGE_NOT_TRUSTED`(경로 `services.NAME.image`)로 거절된다. 새 테넌트는 `docker.io/**`로 시작한다. 규칙을 바꾸는 것은 테넌트의 신뢰 관리 권한(시스템 관리자 포함)이 있어야 한다.

## 동시 변경

바꾸는 명령은 지금 revision을 읽고 그 값으로 보낸다. 다른 사람이 먼저 바꾸면 거절된다. `--if-revision N`은 그 revision일 때만 바꾼다(새로 만들 때 0).
