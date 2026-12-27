# sfcli node: 노드

클러스터의 노드를 보고, 넣고, 빼고, 손본다. 조회 일부(`list`, `disks`, `storage list`)는 테넌트 사용자도 쓸 수 있고, 나머지는 시스템 관리자 명령이다.

바꾸는 명령은 모두 같은 규칙을 따른다.

- 작업 ID는 CLI가 만든다(`--id`로 직접 줄 수 있다). 노드 쪽 작업 ID도 같은 값이다. 끊기면 `sfcli op show ID`, `sfcli op resume ID`로 이어 간다([op](op.md)).
- revision은 보내기 직전에 CLI가 읽는다. 스크립트는 `--if-revision N`으로 "그 revision일 때만"을 걸 수 있다.
- 위험한 변경(demote, drain, isolate, remove, rotate-key, images delete, storage remove)은 영향을 보여 주고 y/N을 묻는다. `-y`는 묻지 않고, `--dry-run`은 보여 주기만 한다.
- 오래 걸리는 변경(drain, isolate, restore, remove, rotate-key, images delete)은 끝날 때까지 진행을 보여 준다. Ctrl-C나 `--no-wait`이면 작업은 노드에서 계속되고 CLI만 나간다.

## 보기

| 명령 | 하는 일 |
|---|---|
| `node list` | 테넌트가 쓸 수 있는 노드와 상태, 빌드 가능 여부(`build` 칸: `yes`, 또는 `no (ENGINE_BUILD_OFF/WORKLOAD_OFF/UNKNOWN)`). 테넌트가 정해지지 않았으면 `--all`과 같다 |
| `node list --all` | 모든 노드의 가입 상태, 투표 여부, 생명주기, 배치 상태(open/cordoned), 진행 중 작업 |
| `node show NODE` | 한 노드의 전체 기록(가입 정보, 생명주기, 마지막 관측). `-o json`이면 모든 값. 노드가 켠 cluster app(sfc-web 등)은 `Summary.Admin.Host.ClusterApps`에 이름·고정 이미지 digest·상태·시스템 망 주소·제어 정책으로 보인다. `starting`에 머물면 `Reason`이 막힌 이유를 말한다: `not-work-server`, `no-server-address`, `no-server-quota`, `server-quota-owner`, `server-network-limit`, `no-free-system-pool`(시스템 망에 들어가지 못함). 같은 이유가 sfcd 로그에 `system network: node … cannot join the system network: …`로 한 번 남는다 |
| `node ledger` | 요청 원장이 지금 붙들고 있는 로그인 수와 한도(4096)를 보인다. 시스템 관리자에게만 보인다(다른 계정이나 이 sfcli보다 오래된 서버는 보이지 않는다고 답한다). 로그인은 변경에 서명하면 원장 epoch가 회전할 때까지 원장에 남고, 한도에 닿으면 새 로그인의 변경이 모두 거절된다 |
| `node disks [NODE] [--all]` | 디스크 크기·여유·용도 |
| `node tenants NODE` | 테넌트별 CPU·메모리 사용량과 할당 |
| `node diagnostics NODE [--out FILE \| --dir DIR] [--cpu-profile 20s]` | 비밀이 없는 진단 묶음(tar.gz)을 새 파일로 저장. `--dir DIR`이면 새 디렉터리를 만들어 묶음과 함께 그 노드가 답하는 inspect topic을 모두(각 첫 쪽) `DIR/<topic>.json`으로, 받은 시각·빌드·읽지 못한 topic과 이유를 `DIR/index.json`으로 저장한다(모두 0600). 조사의 첫 수집(W2)에 쓴다. 그 노드의 진단 읽기 권한(`sfcli diagnostics grant`)이 있는 계정만 쓴다. 시스템 관리자도 권한을 받아야 한다. heap 프로파일(`profile-heap.pb.gz`, 마지막 GC 기준 사용 중·할당 표본. 묶음에 들어가든 빠지든 같은 요청에서 노드의 `<data>/profiles/heap-<시각>-diag.pb.gz`(0600, 자동 메모리 프로파일과 같은 디렉터리·같은 보관 6개)에도 써 두고 그 경로를 `status.json`의 `HeapProfilePath`에 적는다. SSH로 가져간다)과 goroutine 프로파일(`profile-goroutine.pb.gz`)이 늘 들어가고(묶음에 빠져도 `status.json`의 `Goroutines`와 `GoroutineTop`(같은 스택에 선 goroutine 무리의 수와 맨 위 함수, 큰 것 20개)로 누수를 볼 수 있다), `status.json`의 `ObservationReads`(사용자 메서드별로 그 핸들러가 노드 관찰을 읽은 횟수, 프로세스 시작 뒤 누적. 어느 질의가 계속 읽는지 본다), `--cpu-profile`을 주면 그 노드의 sfcd CPU 프로파일(`profile-cpu.pb.gz`, 20초까지, 요청 하나가 SFCP 30초 기한 안에 끝나야 해서)도 넣는다(묶음에 빠져도 노드의 `<data>/profiles/cpu-<시각>-diag.pb.gz`(0600, 가장 최근 3개, heap·goroutine 파일과 따로 센다)에 써 두고 그 경로를 `status.json`의 `CPUProfilePath`에 적는다). 더 길게 재려면 `--cpu-profile 20s`를 여러 번 받고 `go tool pprof a.pb.gz b.pb.gz c.pb.gz`로 합쳐 연다. 명령이 찍는 결과의 `Digest`는 16진 문자열이고 묶음 바이트는 찍지 않는다(파일에 저장됨). 둘 다 Go pprof 형식이라 `go tool pprof`로 연다. 한도(압축 64KiB)를 넘으면 goroutine 프로파일, 그다음 heap 프로파일 순으로 빠진다. 무엇이 빠졌는지는 `Omitted`에 나온다: `events-gap`(노드 사건 기록 자체에 빠진 사건이 있음, 예: 엔진 사건을 받기 전), `events-older`(최근 100개만 담음), `events-unavailable`(사건 기록을 읽지 못함), `profile-goroutine`·`profile-heap`·`profile-cpu`(한도를 넘어 뺌). 하나라도 있으면 `Truncated`가 켜진다 |
| `node inspect NODE TOPIC [--after N] [--name APP] [--container C] [--table T] [--grep TEXT] [--src A] [--dst A] [--proto P] [--mark M] [--zone Z]` | 그 노드가 지금 보는 것 한 가지(`status`, `refusals`, `events`, `journal`, `net`, `nft`, `conntrack`, `waits`, `container`, `problems`)를 읽는다. `container --name APP`은 그 노드의 클러스터 앱 컨테이너 설정과 상태를 읽는다(예: `sfcli node inspect node-b container --name web`). 테넌트 앱 컨테이너는 `sfcli app inspect`로 본다. `net`, `nft`, `conntrack`은 그 노드 node.yaml에 `diagnostics.enabled: true`가 있어야 한다. `net --container C`는 그 컨테이너의 망 namespace를, `nft --table T --grep TEXT`는 고른 규칙만, `conntrack --src --dst --proto --mark --zone`은 고른 연결만 읽는다. 진단 읽기 권한이 있는 계정만 쓴다. `-o json`은 결과를 받은 그대로 보인다. 자세한 것은 [진단](../reference/diagnostics.md#노드-하나-들여다보기) |
| `node engine NODE [--disk]` | 그 노드의 컨테이너 엔진: 버전, node.yaml 설정과 적용된 값(다르면 다시 시작 필요), 이벤트 열, 이미지·볼륨·네트워크 수, 컨테이너별 OOM, 압박, 로그 대기열(담긴 크기와 상한, 읽히기 전에 버린 줄). `--disk`는 엔진이 쓰는 디스크(이미지·컨테이너·볼륨·빌드 캐시)도 묻는다. 시스템 관리자만 |
| `node engine-set NODE [--build on\|off] [--quiet D] [--wait D] [--size N]` | 그 노드 node.yaml의 `engine` 항목 네 개 중 준 것만 바꾼다. 다른 줄과 주석은 그대로다. 읽은 뒤 파일이 바뀌었으면 거절한다. 적용은 엔진을 다시 시작해야 한다. 시스템 관리자만 |
| `node engine-restart NODE` | 그 노드의 컨테이너 엔진을 다시 시작한다. 먼저 진행 중인 빌드와 exec 수를 보여 주고 확인을 받는다. 컨테이너는 계속 돈다(live-restore). 한 번에 하나만. 시스템 관리자만 |
| `node logs NODE NAME` | 그 노드의 클러스터 앱(예: `web`) 로그. `--container C`는 그 노드가 보관한 아무 컨테이너 로그. [`sfcli logs --node`](logs.md)의 별칭(시스템 관리자) |
| `node images NODE` | 노드에 캐시된 컨테이너 이미지와 쓰는 곳 |

## 노드 넣기

```sh
# 새 노드에서: sfcd identity create DIR(이미 있으면 sfcd identity show DIR)로 공개키를 확인한다
sfcli node add node-b --endpoint 10.0.0.12:7443 --public-key 3f1a...   # 64자 hex
sfcli node invite node-b --out node-b.invitation.json
# 새 노드에서: sfcd join --invitation node-b.invitation.json
sfcli node list --all
sfcli node promote node-b       # 투표 멤버로
```

초대는 지금 리더가 서명한다(접속한 노드가 요청을 리더에게 넘긴다). 그 리더를 context가 신뢰하지 않아도, 접속한 노드의 멤버 목록에 같은 키와 주소의 투표 멤버로 있으면 `invite`가 받아들인다. 둘 다 아니면 서명한 노드 이름과 키 앞부분을 보여 주며 멈추니, 그 노드를 확인하고 `sfcli context trust`로 신뢰시킨다.

### 가입 전 노드 취소하기

`add`만 하고 아직 가입하지 않은 노드(`invited`)는 `sfcli node remove NODE`로 초대를 취소한다. 그 이름·키·주소가 풀려서 같은 이름으로 다시 `add`할 수 있다. 키나 주소를 잘못 넣었으면 `sfcli node add NODE --replace --endpoint ... --public-key ...`로 초대를 취소하고 바로 다시 등록한다.

- `sfcd join`을 했지만 결과를 모르는 노드: 리더가 커밋된 Raft 구성(읽기 장벽 뒤)에 그 노드가 없으면 "추가되지 않음"으로 정리한다. 그러면 다시 `sfcd join`을 하거나 `node remove`로 취소할 수 있다. 정리 중이면 `remove`가 잠시 뒤 다시 하라고 알려 준다.
- Raft에 learner로 들어갔지만 설치 확인(ack)을 끝내지 못한 노드: `node remove`가 가입 포기(`abort-node-join`)를 보낸다. 리더가 Raft에서 빼고, 커밋된 구성에서 빠진 것을 본 뒤 항목을 지운다. 그 뒤로 다른 노드 기록이 바뀌었어도 포기할 수 있다(기능 `member-abort-join-v1`: 모든 서버가 그 기능을 가질 때만 받는다. 설치 확인을 못 한 learner는 기능 계산에서 빠진다). 그 노드가 아직 돌고 있으면 먼저 그 노드의 sfcd를 멈춘다. 포기한 뒤에는 설치 확인을 받지 않는다. 클러스터가 만든 VPS의 만들기가 실패하면 리더가 바로 지운다(기능 `member-vps-fail-delete-v1`, [vps](vps.md)).
- 셋 다 끝나면 이름·키·주소가 풀려 같은 이름으로 다시 `add`할 수 있다. 가입을 마친 노드는 `drain`·`remove`로 뺀다.
- `remove`(또는 `--force`)로 뺀 노드의 이름은 `node cleanup NODE`로 남은 기록을 정리한 뒤에 다시 쓸 수 있다. 정리하지 않은 이름으로 `add`하면 `node cleanup first`로 거절한다. 같은 이름으로 다시 들어온 서버는 새 키를 가진 새 가입(incarnation)이다. `node list`는 `node-b (join #2)`처럼 몇 번째 가입인지 보이고, 옛 서버의 키와 기록은 이력으로 남아 옛 서명이 계속 검증된다. 쿼터는 노드 이름을 따라 새 서버가 이어받는다. 저장 경로는 이어받지 않는다: 새 서버는 자기 `default` 저장 경로를 새로 등록하고(옛 `default`는 새 generation으로 바뀐다), 옛 서버의 다른 저장 경로와 그 위의 볼륨은 쓸 수 없는 채로 남는다(명시적인 adopt 명령으로만 이어받는다). 주소(endpoint)는 정리 전에도 다시 쓸 수 있다. `node list`는 뺀 노드의 MEMBER를 `removed`·`retired`로, VOTER를 `-`로 보이고, `node show`는 맨 앞 `state`에 그 상태를 적는다.
- 등록되지 않은 이름이면 `remove`는 "등록되지 않은 노드"라고 알려 준다.

`add`의 작업 ID가 초대의 join ID가 된다. 노드는 투표하지 않는 멤버로 들어오고 `promote`로 투표 멤버가 된다. `demote`는 반대이며, 남는 투표 멤버와 quorum을 먼저 보여 준다.

## 노드 빼기

```sh
sfcli node cordon node-c '디스크 교체'   # 새 컨테이너를 놓지 않는다. 돌던 것은 그대로
sfcli node drain node-c         # 옮길 수 있는 컨테이너를 다른 노드로 옮기고 끝날 때까지 기다린다
sfcli node remove node-c        # 비어 있으면 클러스터에서 뺀다
```

- `drain`은 옮길 컨테이너 수, 옮길 수 없는 컨테이너, 막는 이유를 먼저 보여 준다. 옮길 수 없는 컨테이너가 있으면 멈춘다. `--leave-blocked`는 옮길 수 있는 것만 옮긴다.
- `remove`는 남는 투표 멤버 수와 막는 이유(`LAST_VOTER`, `QUORUM_LOSS` 등)를 보여 준다. 막히면 아무것도 보내지 않고 종료 코드 3으로 끝난다.
- `remove --force`는 다시 돌아오지 않는 노드를 뺀다. 그 노드의 컨테이너·볼륨 기록은 지우지 않고 남겨 둔다.
- `cleanup NODE`는 `remove --force`로 뺀 노드가 남긴 기록 가운데 다른 노드를 막는 것(그 노드의 망 멤버와 TUN·bridge source, 그 노드가 소유한 앱 단계)을 "버림"으로 기록하고 뺀다. 닫힘으로 꾸미지 않는다. `--dry-run`은 남은 기록과 각각의 처리(abandon·blocked·kept)를 보여 준다. quota·저장 경로·배치처럼 노드 이름을 따르는 기록과 볼륨 데이터는 남는다. 주소가 아직 쓰이는 멤버, 비밀·볼륨·수명 검사가 걸린 앱 단계는 blocked로 남고 이유를 보여 준다. 정리한 앱은 내리면(down) 노드 서명 없이 끝까지 내려간다.
- `isolate`는 데이터를 둔 채 노드를 클러스터 일에서 뺀다. `restore`로 되돌린다. 격리가 아직 끝나지 않은(isolating) 노드에 `restore`를 내면 그 격리를 취소한다. 격리는 그 노드의 일이 모두 끝나야 닫히고, 무엇을 기다리는지는 그 노드의 sfcd 로그에 한 번씩 남는다.
- `cordon`의 사유는 선택이며 한 줄, 256자 이하다. `node list --all`의 배치 칸(`cordoned: 사유`)과 `node show`의 `Scheduling.Reason`에 보인다.
- `uncordon`은 배치를 다시 허용한다.
- isolate·restore·remove는 시작한 관리자의 권한으로 계속 진행된다. 그 권한이 사라져(계정 비활성, 역할 회수) 멈췄으면 `node renew NODE`로 지금 관리자가 같은 작업을 이어 간다. 새 작업을 만들지 않는다.

## 재부팅 전에 비우기

```
sfcli node pause node-c          # 앱과 단독 컨테이너를 순서대로 멈춘다(볼륨이 있는 것은 마지막)
sfcli node resume node-c         # 멈춘 것을 다시 시작한다
```

아무것도 다른 노드로 옮기지 않는다. 멈춘 컨테이너는 노드가 다시 켜지면, `node resume`을 하면, 또는 재부팅 없이 마지막 정지 뒤 30분이 지나면 다시 시작한다. `--hold`를 주면 30분 규칙을 쓰지 않는다. 비우는 동안 그 노드에는 새 컨테이너를 놓지 않는다. 비우기 전에 이미 끝났거나 사람이 멈춘 컨테이너는 다시 시작하지 않는다. `cordon`은 그대로 남는다.

컨테이너는 게이트웨이와 DNS 이름에서 먼저 빠지고, 처리 중인 요청이 끝나기를 기다린 뒤 멈춘다. 멈추는 순서는 볼륨이나 고정 주소가 없는 것 먼저이고, 그 안에서는 `depends_on` 하는 쪽이 먼저다.

비우는 동안 그 노드에서 무언가를 시작하거나 멈춰야 하는 배포는 거절되지 않고 기다린다(`node paused until …`). 다른 노드의 컨테이너는 그대로 서비스하고, 비우기가 끝나면 이어진다.

`node pause`는 진행을 보여 주며 최대 10분 기다린다. 다 멈추면 재부팅해도 된다고 알려 주고, 10분이 지나면 남은 것과 이유를 보여 준 뒤 종료 코드 0으로 끝난다.

`node drain`은 재부팅에 쓰지 않는다. 볼륨을 다른 노드로 옮길 수 있다.

## 주소 바꾸기

가입한 노드의 IP나 포트가 바뀌면 빼지 않고 주소만 바꾼다. 노드에서 sfcd를 멈추고 node.yaml의 `listen`을 고친 뒤 `sfcd set-listen`을 하고, `sfcli node set-endpoint NODE HOST:PORT`로 클러스터에 알린 다음 sfcd를 켠다. 이름·키·투표 여부·컨테이너는 그대로다. 명령은 리더가 새 주소를 Raft 구성에 넣을 때까지 기다린다(그동안 단계 `moving`). 자세한 절차: [가입한 노드의 주소 바꾸기](../reference/server-endpoint-move.md).

## 키 바꾸기

`node rotate-key NODE`는 노드에 새 신원 키를 준다. 새 키가 설치될 때까지 따라간다. 요청 시각과 단계는 `node show`의 `Identity`(`RequestedAt`, `Phase`)에 보인다. 단계가 `Activated`가 되는 순간 옛 키는 접속·보고에 더는 쓰이지 않고, 그 노드가 원래 가진 컨테이너·볼륨은 그대로 새 키가 이어받는다. 키가 새어 나갔다고 의심될 때 쓴다. 노드 디스크 자체를 잃었다면 키 회전 대신 `node remove`로 빼고 다시 가입시킨다([보안](../mechanisms/security.md#설치-키-회전)).

## 셸

| 명령 | 하는 일 |
|---|---|
| `node shell NODE` | 노드의 셸 계정으로 대화형 셸을 연다. 끊기면 세션은 닫히고 새로 열지 않는다 |
| `node shell policy` | 클러스터 기본값, 노드별 설정, 허용 목록 |
| `node shell policy --enable\|--disable [--max-sessions N] [--idle 30m]` | 클러스터 기본값 |
| `node shell policy NODE --shell on\|off\|inherit [--sudo]` | 노드별 설정 |
| `node shell grant USER NODE...` | 사용자가 셸을 열 수 있는 노드를 정확히 그 목록으로 바꾼다. `--revoke`는 허용을 없앤다 |
| `node shell sessions [--state open\|closed] [--node NODE]` | 세션 목록 |
| `node shell close SESSION` | 열린 세션을 닫는다 |

동작과 보안 규칙은 [노드 셸](../reference/node-shell.md).

## 노드 키

노드의 root `authorized_keys`에 공개키 한 줄(이름 `seafield-node-key`, 노드당 하나)을 잠시 넣는다. 그 노드의 셸이 허용돼 있어야 하고(셸의 우회로라서 같은 토글을 따른다), 시스템 관리자가 승인해야 노드가 넣는다. 승인이나 마지막 연장 승인에서 7일이 지나면 노드가 지우고, 철회·거절되거나 셸이 꺼지면 바로 지운다. 지우는 데는 승인이 필요 없다. Raft에는 요청과 결정만 남고 넣었다·지웠다는 남지 않는다.

| 명령 | 하는 일 |
|---|---|
| `node key request NODE --public-key FILE\|-` | 키를 요청한다. 승인은 `sfcli approval approve node-key NODE/ID` |
| `node key extend NODE ID` | 승인된 키의 연장을 요청한다(요청한 사람). 승인 대기 메뉴에 뜨고, 시스템 관리자가 승인하면 그때부터 7일. 그동안 키는 원래 만료까지 그대로 |
| `node key revoke NODE ID` | 키를 바로 지우게 한다(요청한 사람 또는 시스템 관리자) |
| `node key status NODE` | 노드가 지금 키를 넣어 두었는지, 지문과 만료를 묻는다(SFCP purpose 27) |

## 이미지 캐시

`node images delete NODE sha256:... [...]`는 아무 컨테이너·배포도 쓰지 않는 이미지 1~8개를 지운다. 하나라도 쓰이고 있으면 보내지 않는다. 자세한 규칙은 [노드 이미지 캐시](../reference/node-image-cache.md).

## 이미지 합치기

시스템 관리자만 쓴다.

- `node image-merge list`는 노드마다 같은 이미지 blob 합치기가 켜졌는지(`on`/`off`) 보여 준다. JSON에는 책의 revision도 있다.
- `node image-merge set NODE on|off`는 한 노드의 합치기를 켜거나 끈다. 지금 상태와 같으면 보내지 않는다. `--if-revision`을 주면 책이 그 revision일 때만 바뀐다.
- 끄면 새로 합치지 않는다. 이미 합친 blob은 그대로 두고 계속 제공한다.
- `node image-merge blobs NODE`는 그 노드 클러스터 이미지 저장소의 blob(digest, 크기, 참조 수, 폐기 예정 시각)과 합계(stderr: 저장한 크기, 아낀 크기, 예약)를 보여 준다. 어느 테넌트·repository가 참조하는지는 보이지 않는다. 저장소가 없으면 그렇게 알린다.
- 참조가 없는 blob은 7일 뒤 저절로 지워진다. `node image-merge discard NODE [DIGEST...] --now`는 묻고 나서 바로 지운다. DIGEST가 없으면 기다리는 것 전부다. 참조가 남은 blob은 지우지 않는다. `--now` 없이는 보내지 않고 7일 뒤 자동 폐기를 안내한다.

자세한 규칙은 [클러스터 이미지](../reference/cluster-images.md).

## 저장 디렉터리

볼륨과 내장 registry를 둘 수 있는 노드의 기존 디렉터리다. sfc는 디렉터리를 만들거나 포맷·마운트·삭제하지 않는다. 아래의 기본 저장 경로만 예외로 노드가 디렉터리를 만든다.

**기본 저장 경로.** 노드는 클러스터에서 처음 돌 때(init·join 뒤) 스스로 `default` 저장 경로를 한 번 등록한다. 경로는 node.yaml `data` 옆의 `<data>-storage`(보통 `/var/lib/sfc-storage`)이고, 모든 테넌트가 쓸 수 있고, 용량 한도가 없다. 데몬 상태 디렉터리 밖에 두므로 상태를 지워 다시 init해도 그 안의 파일은 남는다. 다른 저장 경로처럼 `set`으로 바꾸고 `drain`·`remove`로 뺄 수 있고, 한 번 뺀 뒤에는 재시작하거나 다시 join해도 다시 만들지 않는다. 그 파일시스템이 ext4가 아니면 등록하지 않는다(로그에 남긴다). 기본 저장 경로는 보통 데몬 상태(Raft·bbolt)와 같은 파일시스템에 있어서, 볼륨이 디스크를 채우면 데몬 쓰기도 함께 막힌다. 운영 데이터는 별도 디스크에 저장 경로를 따로 등록하고, 기본 저장 경로에는 `node storage set NODE default --capacity SIZE`로 한도를 거는 것을 권한다. 등록된 저장 경로는 노드를 클러스터에서 빼기 전에 비워야 하므로, 기본 저장 경로도 `node storage drain`·`remove`를 먼저 한다.

**용량 한도**(`--capacity`)는 그 저장 경로에 등록한 고정 볼륨들의 예약 크기(`volume register --size`) 합의 상한이다. 한도가 있는 저장 경로에는 `--size`를 준 볼륨만 등록되고, 지금 예약된 합보다 낮게 줄일 수는 없다. 파일시스템 quota가 아니다. 저장 경로마다 볼륨 개수 상한은 없다.

| 명령 | 하는 일 |
|---|---|
| `node storage list [NODE]` | 테넌트가 쓸 수 있는 디렉터리 |
| `node storage list [NODE] --all` | 모든 디렉터리와 설정 |
| `node storage show NODE NAME` | 한 디렉터리 |
| `node storage space [NODE]` | 지금 관측한 파일시스템별 여유 공간(예약이 아니다). 노드가 경로를 쓰지 못하면 이유를 적고 멈춘다(예: `path-missing`: 디렉터리가 없음) |
| `node storage add NODE NAME --path DIR [--tenants a,b \| --all-tenants] [--capacity SIZE] [--allow-system-disk]` | 등록. 테넌트를 주지 않으면 아무도 못 쓴다. `--capacity`의 기본은 `unlimited`. 없는 디렉터리는 노드가 만든다. 경로가 따로 마운트한 디스크가 아니라 시스템 디스크 위(노드의 `/` 마운트 안)이면 데이터가 쌓여 시스템 디스크가 찰 수 있어 경고하고 터미널에서는 "Go ahead?"를 묻는다(`-y`나 `--allow-system-disk`는 묻지 않는다). 터미널이 아니거나 `SFC_NONINTERACTIVE=1`이면 `--allow-system-disk` 없이는 거절한다. 노드의 마운트를 읽지 못하면 추측하지 않고 막지 않는다 |
| `node storage set NODE NAME [--add-tenants a,b] [--remove-tenants c] [--all-tenants=true\|false] [--capacity SIZE\|unlimited]` | 쓸 수 있는 테넌트와 용량 한도. 바뀌는 것만 보낸다. 이미 허용된 테넌트를 더하거나 없는 것을 빼면, 모든 테넌트가 허용된 동안 목록을 고치면 거절된다. `--all-tenants=false`는 `--add-tenants`로 새 목록을 시작한다 |
| `node storage archive-default NODE NAME [--clear]` | 내린 앱의 볼륨을 보관할 때 쓸 이 노드의 기본 보관 위치. 노드마다 하나이고, 새로 정하면 앞의 것은 풀린다. `--clear`는 NAME을 기본에서 뺀다. 기본이 없으면 그 노드의 `default` 저장 경로에 보관한다. drain하는 디렉터리는 기본이 될 수 없고, drain하면 기본에서 빠진다 |
| `node storage drain NODE NAME` | 새 볼륨을 두지 않는다 |
| `node storage remove NODE NAME` | 비운 디렉터리를 등록에서 뺀다 |

### 디스크 이름으로 경로 쓰기 (`<disk>:/경로`)

`--path`에는 절대 경로 말고 `<disk>:/경로`(또는 디스크 전체인 `<disk>:`)를 쓸 수 있다. `<disk>`는 `node disk`로 관리하는 파티션 이름이나 묶음(bundle) 이름이고, 노드가 지금 그 디스크가 마운트된 곳 아래의 경로로 푼다. 클러스터에는 쓴 그대로 저장되므로 디스크를 다른 곳에 다시 마운트해도 따라간다. 이 이름은 관리 디스크만 가진다. 직접 마운트한 디스크는 절대 경로를 쓴다.

- 같은 노드의 두 경로가 겹치는지는 쓴 글자로 비교한다. `disk2:/a`와 `/var/lib/sfc-disks/disk2/a`처럼 다른 모양이 같은 곳이면 노드가 겹침을 알고 거절한다.
- 이름이 없거나 그 디스크가 마운트되어 있지 않으면 노드는 이유를 한 번 기록하고 그 디렉터리를 쓰는 단계를 기다린다. 등록한 내용은 바뀌지 않으며 마운트되면 이어진다.
- 새 기능 `storage-disk-names`가 모든 노드에 있어야 받는다. 같은 모양이 `backup-store add --path`에도 통한다.

## 방화벽

node.yaml `firewall.managed: true`인 노드로 들어오는 연결 규칙을 다룬다. 운영자 iptables·nftables 규칙은 그대로 두고 그 앞에서 판정한다. 시스템 관리자 명령이다. 자세한 동작: [노드 방화벽](../reference/node-firewall.md). 모든 노드에 같이 걸리는 클러스터 값은 [`sfcli firewall`](cluster.md#방화벽)이다.

| 명령 | 하는 일 |
|---|---|
| `node firewall show NODE` | 정책(지금 적용 중인 값), 잠금 규칙, 클러스터 필수 규칙, 노드 규칙(필수 규칙에 일부 가려지면 표시), 클러스터 일반 규칙, 노드에 원래 있던 들어오는 연결 규칙(nft 표현식, 읽기만). 다른 방화벽이 컨테이너·TUN 전달 경로를 막을 수 있으면 맨 위에 `warning` 줄과 고치는 법(제어하지 않는 노드에도). 앱 컨테이너가 자기 gateway의 53이 아닌 포트로 연 연결은 `gateway` 줄로 보임(기록만 하고 막지 않음, IPv4·IPv6 각각 256가지까지, 제어하지 않는 노드에도) |
| `node firewall allow\|deny NODE tcp/PORT\|udp/PORT\|icmp\|any [--from PREFIX]... [--comment TEXT]` | 규칙 하나 추가. 포트 범위는 `tcp/30000-30100`. deny가 allow보다 먼저 |
| `node firewall update NODE RULE [--action] [--match] [--from]... [--from-anywhere] [--comment]` | 준 칸만 바꾼다 |
| `node firewall remove NODE RULE...` | 규칙 빼기 |
| `node firewall policy NODE inherit\|return\|drop` | 안 걸린 연결: `inherit`(기본, 클러스터 값 따름), `return`(노드의 원래 규칙으로), `drop` |
| `node firewall log NODE [--before REVISION]` | 바꾼 기록, 최신부터 |

## 노드 전체 한도

한 노드에서 모든 테넌트가 함께 쓸 수 있는 양이다. 테넌트 한도([`tenant quota set`](tenant.md))는 이 값 안에서만 정할 수 있으므로, 노드마다 먼저 정해 둔다. 시스템 관리자 명령이다.

| 명령 | 하는 일 |
|---|---|
| `node quota show NODE` | 지금 한도. `-o json`이면 모든 값 |
| `node quota set NODE --cpu 8 --memory 16GiB [--swap 8GiB]` | CPU 코어 수(소수 가능), 메모리(RAM), 그 위에 더 쓸 swap |

관리자가 한도를 정하지 않은 노드는 가진 것을 모두 쓴다. 그 노드의 기본 한도는 CPU와 메모리(RAM과 swap)를 sfc가 따로 세지 않고, 나머지 한도는 위 괄호 안의 값이다. 기본 한도는 Raft에 쓰지 않고 구성원 정보로 모든 노드가 같게 계산한다(`show`의 `set by`가 `server default`, revision 0). 관리자가 `set`을 하면 그 값으로 바뀐다. swap을 일부만 쓰게 하려면 `--swap`으로 정한다(예: swap 16G 중 8G만: `--memory 7262MiB --swap 8GiB`). 작업이 예약할 수 있는 메모리는 `--memory`와 `--swap`의 합이다.

`set`은 그 밖의 한도도 받는다. 주지 않은 값은 지금 값을 유지하고, 처음 정할 때는 괄호 안의 값으로 시작한다.

| 옵션 | 뜻 |
|---|---|
| `--networks N` | 관리 망 수 (4096, 사실상 제한 없음) |
| `--consumers N` | 관리 망·DNS에 붙는 컨테이너 수 (65536, 사실상 제한 없음) |
| `--packet-queue N`, `--packet-queue-bytes SIZE` | TUN 망마다 쌓아 둘 패킷 수와 크기. 둘 다 0이거나 둘 다 0보다 크다 (4096, 8MiB) |
| `--ingress-instances N`, `--ingress-listeners N` | ingress 인스턴스·리스너 수 (16, 64) |
| `--ingress-requests N`, `--ingress-connections N` | 동시에 처리할 ingress 요청·연결 수 (2048, 16384) |
| `--ingress-buffer SIZE` | ingress 버퍼 (128MiB, 요청 하나에 64KiB) |

관리자가 처음 정할 때는(기본 한도 위에서도) `--cpu`와 `--memory`가 꼭 필요하다. `--swap`을 주지 않으면 지금 값(처음이면 0)을 유지한다. 이미 쓰고 있는 양보다 작게 줄이면 노드가 거절한다. 노드 전체 한도를 줄여도 테넌트 한도는 저절로 줄지 않는다.

## 종료 코드

0 성공, 1 실패(노드 거절 포함), 2 잘못된 명령줄, 3 막혀서 보내지 않음(blocker, 사용 중인 이미지), 4 결과를 모름(`sfcli op show ID`로 확인).
