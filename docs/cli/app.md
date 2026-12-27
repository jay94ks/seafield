# app: app.yaml로 앱 배포하고 돌보기

앱은 tenant 하나에 배포한 app.yaml 하나다. 명령은 현재 context의 tenant(또는 `--tenant`)에서 일한다. `-f FILE`을 생략하면 이 디렉터리의 `app.yaml`(또는 `compose.yaml`)을 읽는다.

```sh
sfcli app check                         # 노드 없이 문법만 확인
sfcli app diff                          # 배포하면 무엇이 바뀌는지
sfcli app deploy                        # 배포하고 모든 서비스가 healthy가 될 때까지 기다림
sfcli app list
sfcli app show shop
sfcli app logs shop web -f
sfcli app exec shop web -i -t -- /bin/sh
sfcli app restart shop web
sfcli app down shop
```

## 배포와 내리기

| 명령 | 하는 일 |
|---|---|
| `app check [-f FILE]` | 노드에 보내지 않고 파일을 읽어 본다. `-o json`이면 정규화한 앱을 출력한다 |
| `app diff [-f FILE] [--save PLAN]` | 노드가 계획한 변경 목록. `interruption` 칸은 바꿔 끼우는 동안 서비스가 멈추는 이유다(`VOLUME_WRITER` 쓰기 Volume, `HOST_PORT` 노드 포트, `STATIC_ADDRESS` 고정 주소, `VOLUME_MOVE` Volume이 다른 노드로 감, `SINGLE_INSTANCE` 다른 노드에 복제본 없음). 비어 있으면 다른 복제본이 계속 받는다. `--save`는 고정한 계획을 파일로 남긴다. ingress 규칙이 인증서 자동화 경로(`/.well-known/acme-challenge` 이하)를 쓰면 무시된다는 경고를 stderr에 쓴다([자세히](../reference/ingress-gateways.md#인증서-자동화-경로)). 클러스터 수준 도메인 아래라 시스템 관리자 승인을 기다릴 route host도 stderr에 알린다([승인](domain.md)). 표 아래 `Ingress tree:` 절은 배포가 인그레스 트리에 더하는(`+`), 바꾸는(`~`), 지우는(`-`) slot과 항목(`service:port weight`)이다. 그대로인 slot은 적지 않는다. 손으로 만든 slot이 그 주소에 있으면 배포가 `INGRESS_MANUAL_CONFLICT`로 멈춘다고 알린다. JSON은 `IngressSlots`(`Change`, `Address`, `Entries`, `Before`, `Manual`)다 |
| `app deploy [-f FILE \| --plan PLAN] [--force]` | 계획하고 올리고 배포를 시작한 뒤 healthy까지 기다린다. `--plan`은 `diff --save`로 남긴 계획을 그대로 배포한다. 자동화 경로 경고는 diff와 같다. 같은 테넌트의 다른 앱이 같은 노드·게이트웨이에서 쓰는 host+prefix면 `INGRESS_ROUTE_TAKEN`으로 멈추고, `--force`면 두 앱이 함께 받는다(`--plan`에는 `diff --save --force`로 준다, [게이트웨이](../reference/ingress-gateways.md)). Git을 따르는 앱이면 파일의 `x-sfc.cd`로 정책만 바꾸거나, 블록이 없으면 확인 뒤 CD를 끈다([cd](cd.md#appyaml-x-sfccd)) |
| `app down APP` | 앱의 컨테이너를 모두 멈추고 지운다(확인 질문). 다 지워질 때까지 기다린다 |
| `app archive APP [--store NAME] [--no-compress]` | 내린 앱의 볼륨을 모두 압축·봉인해 보관하고 비운다. 되살리기는 `volume unarchive`. [볼륨 보관](volume.md#내린-앱의-볼륨-보관하기) |
| `app resend APP [STEP]` | 배포가 `unknown`이면, 보냈지만 도착했는지 모르는 단계를 한 번 더 보낸다(확인 질문). 같은 명령이라 이미 도착했으면 두 번 적용되지 않는다. 그런 단계가 하나면 STEP을 빼도 된다 |
| `app list` | tenant의 앱 목록 |
| `app show APP` | 배포 상태, health, 마지막 작업, CD. route host가 클러스터 도메인 아래면 그 host의 상태(`waiting for approval`, `denied`, `approved`)도 보여 준다. 테넌트 자기 도메인 아래 host는 늘 열려 있어 적지 않는다. `-o json`은 `route_hosts: [{host, state}]`([host 승인](domain.md)). app.yaml의 `errors` 규칙은 `error rule 주소` 줄에 조건과 대상을 보이며, 대상이 없으면 `(target not there)`가 붙는다(`-o json`은 `ErrorRules`). 엔진이 멈춘 뒤(노드 재부팅 등) 다시 시작한 컨테이너가 있으면 `after restart` 줄에 `started N of 3 times after the server restart`와 다음 시각 또는 `handed over to the automatic response`를 보인다. 웹이 그 넘김을 가져갔으면 뒤에 `(the web took it over)`가 붙는다(`-o json`은 `StartTries`). 컨테이너를 돌리는 서버가 보고하지 않으면 적지 않는다. 끝나지 않은 배포는 `--operation` 없이도 기다리는 이유(`waiting`)를 보여 준다. `--operation`을 주면 현재 작업이 왜 기다리는지·실패했는지(`waiting`, `cannot start`, 단계별 결과 코드·이유(정해진 코드가 있는 이유는 `result code 51 [APP_EXECUTION_NOT_RUNNING]: …`처럼 코드가 붙는다) 또는 owner가 보고한 실패)를 함께 보여 주고 JSON에는 `execution`으로 담는다. `waiting` 줄에는 서버가 보고한 이유가 붙는다: 시작할 수 없는 단계는 `it cannot start: no space left on device`, 켜진 뒤 끝나는 새 컨테이너는 `the new container exits right after start: code 137 (killed, usually out of memory), restarted 5 times`. 서버 보고가 아직 오지 않았으면 붙지 않는다. 옛 컨테이너를 먼저 내려야 하는 교체는 서버에 새 이미지가 생길 때까지 옛 컨테이너를 두고 `the old container keeps running until the server has image IMAGE`로 보이며, 뒤에 서버의 지금 상태가 붙는다: 받는 중이면 `(it is getting it, for at least 12m0s)`(답하는 leader가 처음 본 때부터). 모든 member에 기능 `image-progress`가 있으면 받은 양이 이어진다: `…: 412 of at least 980 MiB, 3 of 7 layers`(아직 크기를 모르는 layer가 있으면 `at least`), 다 받은 뒤에는 `downloaded, unpacking, 5 of 7 layers done`, 60초 넘게 아무것도 움직이지 않으면 끝에 `, no data for 2m0s`. 숫자는 10초에 한 번 바뀐다. 컨테이너를 만들면서 이미지를 받는 단계는 `waiting` 줄에 `STEP on NODE is getting its image: …`로 같은 내용을 보인다, 받지 못하면 `(it cannot pull IMAGE: 코드)`, 서버는 받았다고 답했는데 배포가 아직 기다리면 `(it has it; the leader (NODE) has not taken the answer yet)`, 이번 작업에 대한 답이 없으면 `(no answer from it; its last report came T ago)` 또는 `(no answer from it: no report from it at all)`(아래) |
| `app history APP [--after CURSOR]` | 배포한 버전 목록(최근 것부터) |
| `app source APP [--revision N] [--section S]` | 노드가 보관한 그 버전의 app.yaml 원문 |

`deploy`와 `down`은 시작할 때 작업 ID를 보여 주고 `sfcli op` 목록에 적는다.

- `--no-wait`: 노드가 받기만 하면 돌아온다.
- `--wait-timeout 15m`: 기다리는 시간. 넘기면 종료 코드 4로 돌아오지만 배포는 계속된다.
- 새 컨테이너를 옛 컨테이너 옆에 띄울 수 없는 교체(volume, 고정 주소 등)는 새 이미지가 서버에 있어야 옛 컨테이너를 내린다(기능 `app-image-first-v1`). 그 서버가 받기를 5초부터 두 배씩, 최대 5분 간격으로 다시 시도하는 동안 옛 컨테이너는 계속 응답한다. 없는 태그, 레지스트리 오류, 만료된 토큰, 디스크 부족은 모두 기다리며, 배포 스스로 실패하지 않는다. 내용을 고친 새 배포가 첫 wave를 이어받고, `app down`도 된다. 서버가 옛 컨테이너를 내리기 전에는 받을 수 없는 이미지(그 서버에 옛 컨테이너가 없거나, 옛 바인딩에 없는 자격 증명이 필요한 경우)는 확인 없이 지나가고 leader 로그에 남는다.
- 기다리는 동안 healthy가 아닌 이유가 바뀔 때마다 `waiting: TASK_EXITED api on node-b (exit 2)`처럼 한 줄씩 적는다. 컨테이너가 시작조차 못 하거나(`TASK_FAILED`) 30초 넘게 계속 0이 아닌 코드로 끝나면(`TASK_EXITED`) 기다리지 않고 그 이유를 적은 뒤 종료 코드 1로 돌아온다(결과를 모르는 4가 아니다). 배포는 그대로이니 `sfcli app logs APP SERVICE`로 원인을 보고 app.yaml을 고쳐 다시 배포하거나 `sfcli app down APP`으로 내린다.
- 새 ingress 줄의 상태 확인이 통과하지 않아 기다리면 `waiting: listener … is not healthy: mnn.example/mnn-s2 -> garage-s2:3900: GET / answered 403 (backend …)`처럼 줄, 서비스와 포트, 확인의 응답을 적는다.
- Ctrl-C는 기다리기만 멈추고 배포를 멈추지 않는다.
- 끊긴 작업은 `sfcli op show ID`로 확인하고 `sfcli op resume ID`로 같은 작업을 이어 간다. 새 배포를 보내지 않는다.
- `--id ID`로 ID를 직접 정할 수 있다. 같은 ID로 다시 실행하면 새로 보내지 않고 그 작업을 이어 가거나 결과를 보여 준다.
- 비밀번호가 걸린 Group의 승인이 필요하면 터미널에서 묻는다. 스크립트는 `--group-password-fd REALM/GROUP=FD`로 열린 파일 서술자에서 읽게 한다. 둘 다 없거나 `SFC_NONINTERACTIVE=1`이면 묻지 않고 실패한다.
- 배포의 한 단계를 보낸 직후 leader가 바뀌면, 노드는 그 단계가 도착했는지 모르니 배포를 `unknown`으로 두고 스스로 다시 보내지 않는다. `sfcli op show ID`가 그 단계를 "sent but unknown"으로 보여 주면 `sfcli app resend APP`로 같은 단계를 다시 보낸다. 이미 도착했던 단계는 결과만 거둬들인다.
- 노드가 배포의 한 단계를 거절하면 어느 단계를 왜 거절했는지 보여 주고 종료 코드 3으로 끝난다.
- 컨테이너는 0이 아닌 숫자 UID:GID로만 돈다. 이미지의 `USER`가 비어 있거나(root) 이름이면 서비스에 `user: "10001:10001"`처럼 적어야 한다. 그러지 않으면 그 노드가 이미지를 받은 뒤 Task를 만들지 않고, 배포는 `failed`로 끝난다. `sfcli op show ID`(또는 deploy 결과)는 "<task> on <server> cannot start: the image runs as root or a named user; ..."처럼 이유를 보여 준다. 이미지가 `VOLUME`을 선언했는데 서비스가 그 경로에 volume이나 tmpfs를 마운트하지 않아도 같은 방식으로 `failed`가 된다(`the image declares a VOLUME the service does not mount; …`). Seafield는 이름 없는 저장소를 만들지 않는다. 경로는 그 서버의 sfcd 로그 `app task … cannot start:` 줄에 나온다. 이미지 실행 설정이 지원되지 않는 다른 경우도 같은 방식으로 `failed`가 되고, 어느 부분인지는 같은 로그 줄에 나온다(digest가 고정된 이미지와 같은 설정은 다시 시도해도 바뀌지 않는다). 고친 뒤 같은 이름으로 다시 배포한다. 실패한 배포의 단계가 모두 끝났으면(보내는 중인 단계가 없으면) 새 배포가 그것을 넘겨받아, 시작하지 못한 Task를 정리하고 새로 만든다. `app down`은 필요 없다. 실패한 배포에 아직 보내는 중인 단계가 있으면 새 배포는 거절되고, `sfcli op show ID`가 그 배포와 기다릴지 내릴지를 알려 준다.

### 웹 UI route

웹 UI(sfc-web)로 가는 route는 인그레스 트리의 slot이다. 대상은 `cluster-app/web`이다(`sfcli ingress slot add sfc.example.com/ --target cluster-app/web`). `cluster-app/NAME` 이름의 파일이나 앱 이름은 `app diff`·`deploy`·`down`이 받지 않는다.

## 컨테이너

| 명령 | 하는 일 |
|---|---|
| `app logs APP CONTAINER` | [`sfcli logs --app APP --container CONTAINER`](logs.md)의 별칭. 마지막 200줄, `-f`는 Ctrl-C까지 새 줄을 계속 출력 |
| `app top APP SERVICE` | 프로세스 목록. `--watch [--interval 2s]`는 반복 |
| `app stats APP SERVICE` | CPU·메모리 사용. `--watch` |
| `app inspect APP SERVICE [--history N]` | 컨테이너 설정과 최근 수명 이벤트 |
| `app exec APP SERVICE [-i] [-t] -- COMMAND...` | 실행 중인 컨테이너에서 명령을 한 번 실행. 끊기면 다시 실행하지 않는다. 같은 `--id`로 다시 부르면 그 실행의 결과만 본다 |
| `app restart APP SERVICE` | 컨테이너를 제자리에서 다시 시작(확인 질문). 로그와 writable layer는 남는다 |
| `app clear-logs APP [SERVICE]` | 노드마다 보관한 로그를 지운다(확인 질문). SERVICE를 빼면 앱 전체. 컨테이너는 그대로 돈다. 지운 로그는 되살릴 수 없다 |

### 노드 재부팅 뒤

엔진이 멈출 때(엔진 정지, 노드 재부팅) 돌고 있던 컨테이너만 다시 시작한다. 그전에 끝났거나 사용자가 멈춘 컨테이너는 그대로 둔다. 처음 시작하고, 5분 뒤와 10분 뒤에 그때 0이 아닌 코드로 멈춰 있으면 다시 시작한다(그 시각에 돌고 있으면 그 차례는 넘어간다). 마지막 차례 뒤에도 처음 시작에서 15분 안에 0이 아닌 코드로 멈춰 있으면 `task-start-gave-up` 이벤트 하나를 남기고 더 시작하지 않는다. 0으로 끝났거나 15분 뒤에 돌고 있으면 끝난 것으로 본다. 그 사이에 사용자가 다시 시작하거나 멈추거나 새로 배포하면 횟수를 버린다. restart 정책이 있는 단독 컨테이너는 그 정책을 따르고, 정책이 없는 것만 위와 같다.

### 기다릴 서비스 (`x-sfc.wait_for`)

서비스가 같은 테넌트의 어느 서비스를 기다리는지 적는다. 모든 노드가 `app-wait-for`를 알기 전에는 이 항목이 있는 파일을 `FEATURE_UNAVAILABLE`(`app-wait-for`)로 거절한다.

이 항목이 있는 서비스는 노드 재부팅 뒤뿐 아니라 컨테이너가 0이 아닌 코드로 끝난 뒤에도 sfcd가 다시 시작한다(앱 배포가 진행 중일 때 끝난 것은 빼고). 다시 시작하기 전에 적힌 서비스마다 살아 있는 Task가 하나 이상 있는지 본다. 보고가 끊긴 서버의 Task는 세지 않는다.

- 기다리는 동안은 시도로 세지 않는다. 모두 갖춰지면 5초 안에 시작하고, 그 시각이 T0이다. 그 뒤의 차례와 넘기기는 위 [노드 재부팅 뒤](#노드-재부팅-뒤)와 같다.
- 메모리 부족으로 두 번 잇따라 끝나면 더 시작하지 않고 바로 `task-start-gave-up`으로 넘긴다.
- 서로를 기다리는 서비스만 남으면 Task 키가 가장 작은 것이 먼저 시작한다.
- 기다리기 시작할 때와 끝날 때 `task-start-waiting` 이벤트를 하나씩 남긴다. `app show`의 `after restart` 줄에 무엇을 기다리는지 나온다.
- 사용자가 멈추거나 다시 시작하거나 새로 배포하면 기다리던 시작을 버린다.

```yaml
services:
  api:
    x-sfc:
      wait_for:
        - {app: data, service: postgres}              # 조건을 빼면 service_healthy
        - {service: cache, condition: service_started}   # app을 빼면 이 앱
```

- 서비스마다 8개까지다. 배포, `app restart`, `app up`, 손으로 하는 시작은 이것 때문에 기다리지 않는다.
- 계획에서 거절한다: 자기 자신(`WAIT_FOR_SELF`), 한 파일 안의 순환(`WAIT_FOR_CYCLE`), health check가 없는 같은 파일의 서비스를 `service_healthy`로 기다림(`WAIT_FOR_NEEDS_HEALTHCHECK`), 그 밖의 잘못된 항목(`INVALID_WAIT_FOR`).
- 아직 없는 앱이나 서비스는 거절하지 않는다. `app diff`와 `app deploy`가 경고하고 `app show`의 `wait for` 줄에 없다고 나온다.

모든 컨테이너 명령은 `--instance TASK`로 서비스의 여러 Task 중 하나를 고르고, `--max-bytes N`으로 출력 크기를 줄인다. `-o json`은 logs·top·stats의 구조화된 결과를 준다. 자세한 동작은 [컨테이너 운영](../reference/container-operations.md)에 있다.

`exec`는 결과를 되찾을 수 있게 실행마다 이 컴퓨터에 기록을 남긴다. 끝난 실행을 이 컴퓨터가 보면(종료 코드를 받았거나, 같은 `--id`로 다시 불러 끝났다고 들었으면) 그 기록을 지운다. 노드가 기록을 이미 지웠다고(`EXEC_RECORD_EXPIRED`) 답해도 지운다. 그 뒤 같은 `--id`는 다시 쓸 수 없다. 결과를 못 본 기록이 사용자마다 256개 쌓이면 새 `exec`는 한도 초과로 거절되고 3으로 끝난다. 그때 `sfcli manage prune`이 노드에 상태를 물어 끝났거나 노드에서 만료된 실행의 기록을 지운다(`exec_removed`, `exec_kept`).

`restart`는 노드가 받으면 돌아오고, 진행은 `sfcli op show ID`로 본다. 서버가 볼륨을 열지 못해 재시작이 끝나지 않으면 `op show`에 `a volume of it cannot be opened: …`가 붙는다. 돌고 있는 앱의 볼륨 디스크가 빠지면 `app show`에 `disk` 줄로 `its disk is not there`가 보이고, 디스크를 다시 마운트하면 `its disk is back`과 함께 재시작을 알려 준다(기능 `app-volume-wait-v1`). 서비스는 계속 떠 있다. `clear-logs`는 작업 기록이 없는 요청 하나다. 노드마다 결과(`ok`, `denied`, `unreachable`, `unavailable`)와 지운 줄 수를 보여 주고, 지우지 못한 노드가 있으면 "N대 중 M대 지움"을 알리고 1로 끝난다. 같은 명령을 다시 실행하면 나머지 노드도 지운다.

## 종료 코드

| 코드 | 뜻 |
|---|---|
| 3 | 노드가 거절했다(권한, 충돌) |
| 4 | 결과를 아직 모른다. `sfcli op show ID`로 확인한다 |

`sfcli compose`는 `sfcli app`으로 바뀌었다. 옛 명령은 시험(tests/kvm)을 옮기는 마지막 정리 때까지 도움말 없이 남아 있다.
