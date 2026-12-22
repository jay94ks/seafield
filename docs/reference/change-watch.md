# 변경 감시 (ChangeWatch)

sfcd가 적용한 클러스터 변경 가운데 **그 세션이 읽을 수 있는 기록이 무엇인지만** 알려 주는 오래 사는 스트림이다. 내용은 보내지 않는다. 받는 쪽은 바뀐 기록을 그 기록의 평소 조회로 읽는다(읽기 권한도 그 조회가 다시 판단한다). 설계: 웹 UI 실시간 반영.

## 연결

- purpose **ChangeWatch=22**. 그 노드 자신의 연결(Unix `sfcdp.sock` 또는 직접 QUIC)에서만 받는다. 다른 노드로 중계하지 않는다: 모든 노드가 같은 변경을 적용하므로 가까운 노드를 감시하면 된다.
- 스트림 하나가 연결 하나를 끝까지 쓴다. 여러 감시를 동시에 열려면 연결(transport)을 따로 연다.
- 요청 frame(kind 1): `Envelope{Session, Body, Signature}`, Body는 `ChangeWatchRequest{Schema:1, From, Nonce, Topics}`. `Topics`는 변경에 더해 받을 사건 주제다(`report`, 알림 하나 `alarm/<이름>`, 모든 알림 `alarm/`. 모르는 주제는 무시). 보낸 뒤 쓰기 쪽을 닫는다.
- 응답 frame(kind 2): `ChangeWatchReply{Schema:1, Code, Index, Resync, Refs, Events, EventsLost}`. 세션이 끝날 때(`ExpiresAt`)까지 이어진다.

## 응답

| 필드 | 뜻 |
|---|---|
| `Code` | `ok`면 계속된다. 그 밖(`denied`: 세션이 더는 유효하지 않음, `unavailable`)은 스트림의 끝 |
| `Index` | 이 노드가 적용한 Raft index. 여기까지의 변경을 모두 보냈다 |
| `Resync` | `From` 이후 변경을 이 노드가 더는 기억하지 않는다(재시작, 4096개 적용보다 오래됨, 한 번에 512개보다 많음). 다시 읽고 이 `Index`부터 이어 간다 |
| `Refs` | 바뀐 기록 `{Kind, Tenant, Name, Deleted}` |
| `Events` | 요청한 주제의 사건 `{Topic, Kind, Node, Source, Tenant, App, Note}`(Note는 알림의 짧은 글, 256B까지). 번호가 없고 이어 받지 않는다. 사건 frame의 `Index`는 앞 frame과 같다 |
| `EventsLost` | 사건을 일부 놓쳤다(감시가 밀림, 한 번에 512개보다 많음). 그 주제로 보이는 것을 한 번 다시 읽는다 |

- 알림은 보낸 노드가 감시자에게 보내기로 고른 것(Scope.Web)만 오고, Tenant가 있으면 그 테넌트 Read, 없으면 ManageCluster가 있어야 받는다. Node는 보낸 노드다. 저장·재전송이 없어 놓친 알림은 다시 받지 않는다.
- `From`이 0이면 지금부터 감시한다. 첫 frame은 시작 `Index`다.
- 바뀐 것이 없으면 20초마다 `Refs` 없는 frame을 보내 스트림이 살아 있음을 알린다.
- frame마다 그 세션과 카탈로그를 다시 확인한다. 세션이 폐기되면 `denied`로 끝나고, 테넌트 권한이 빠지면 그 테넌트의 기록은 그때부터 오지 않는다.

## 기록 종류

| Kind | Tenant | Name | 읽는 조회 | 받는 세션 |
|---|---|---|---|---|
| `app` | 테넌트 | 앱 이름 | `apps` | 그 테넌트 Read |
| `volume` | 테넌트 | 볼륨 키 | `volumes` | 그 테넌트 Read |
| `network` | 테넌트, 시스템 네트워크 구성원은 `""` | 네트워크 ID (그 네트워크가 끝인 브리지 변화도 이 행을 움직인다) | `resources` | 테넌트 Read, `""`는 ManageCluster |
| `book` | `""` | 정책 책 키(`control/egress`, 보관함 `control/vault` 등; 보관함은 개정 번호만, 이름·값 없음) | 책마다 다름 | ManageCluster 또는 어느 테넌트든 Read (책이 움직였다는 사실만, 내용 없음) |
| `route` | 연결의 출발·도착 테넌트 각각 | `<출발 테넌트>/<연결 ID>` | `resources` | 그 테넌트 Read |
| `tenant-limit` | 테넌트, 전체 한도는 `""` | `<테넌트>/<노드>` | `resources` | 그 테넌트 Read, `""`는 ManageCluster |
| `tenant` | 테넌트 | 테넌트 ID | `tenants` | 그 테넌트 Read 또는 ManageCluster |
| `tenant-members` | 테넌트 | 테넌트 ID (멤버십과 계정 상태를 접은 값) | `tenant-members` | 그 테넌트 ManageMembers |
| `user` | `""` | 계정 ID | `users` | ManageCluster |
| `own-account` | `""` | 계정 ID | `users` | 그 계정으로 로그인한 세션만 (공개 기록과 세션 철회의 digest) |
| `node` | `""` | 노드 ID | `members` | ManageCluster |
| `registry` | 테넌트 | Registry ID | `registries` | 그 테넌트 Read 또는 ManageRegistry |
| `registry-maintenance` | 테넌트 | Registry ID (그 Registry의 정리·가지치기 작업이 바뀜) | `registries`, `registry-maintenance-status` | 그 테넌트 Read 또는 ManageRegistry |
| `ingress` | 테넌트, 클러스터 부분은 `""` | 바뀐 부분: `block/<ID>`, `balance/<앱>/<경로>`, `drain/<앱>/<노드>`, `gateway/<노드>`, `cluster-app-route/<앱>`, `history` | `ingresses` | 테넌트 Read, `""`는 ManageCluster |
| `dns` | 테넌트 | 네트워크 ID (관리 DNS 설정) | `network-dns-names` | 그 테넌트 Read |
| `certificate` | `""` | 인증서 ID | `certificates` | ManageCluster |
| `domain` | `""` | 도메인 이름 | `certificates` | ManageCluster |
| `host-grant` | 테넌트 | `<테넌트>/<host>` (route host 승인·거절 결정) | `ingress-host-requests` | ManageCluster, 또는 그 테넌트 Read |
| `acme-responder` | `""` | `acme-responder` | `certificates` | ManageCluster |
| `port-permit` | 허가받은 테넌트 | `<노드>/<포트 범위>` | `port-permits` | ManageCluster |
| `transit-permit` | (없음) | `<중계 노드>` | `transit-permits` | ManageCluster |
| `raft-compact` | `""` | 압축 작업의 operation | `raft-maintenance` | ManageCluster |
| `build-cache` | 테넌트 | 정리 작업 operation, 자동 정리는 캐시 ID | `build-cache` | 그 테넌트 Read, 또는 ManageRegistry |
| `build`, `build-context`, `build-policy`, `build-upload` | 테넌트 | 빌드 작업·컨텍스트·정책·올림 ID | `image-builds` | 그 테넌트 Read, 또는 ManageRegistry |
| `vps` | `""` | `account/<이름>` 또는 `server/<이름>` | `vps` | ManageCluster |
| `node-shell` | `""` | `policy` 또는 `node/<노드>` (셸 정책, 노드별 준비 상태) | `node-shell-policy` | ManageCluster. 셸 범위가 있는 세션은 `policy`만 |
| `node-shell-session` | `""` | 세션 ID, `User` = 연 사용자 | `node-shell-sessions` | ManageCluster, 또는 셸 범위가 있는 그 사용자 |

ingress 매핑(앱별 공개 경로)은 앱 목표에서 나오므로 `app` 기록이 바뀔 때 같이 바뀐다. 노드가 잰 수치(요청 수·지연·차단 적용 상태)와 관리 DNS의 노드별 반영 상태는 기록이 아니라서 여기로 오지 않는다.

기록 종류는 늘어날 수 있다. 모르는 Kind는 무시한다.

## 사건 주제

`report`: 노드 보고를 받아 저장한 값이 실제로 바뀌었다(같은 바이트 재보고·오래된 표본·30초 갱신은 사건이 아니다). 보고는 정식 구성원 노드 모두에 도착하므로 어느 노드를 감시해도 같다. 값은 싣지 않는다.

| Kind | 대상 | 받는 세션 |
|---|---|---|
| `node-observation` | `Node`의 관측 `Source`가 구조적으로 바뀜(상태·health·용량·버전; 측정 수치만 바뀌면 오지 않는다). 같은 구조는 60초마다 다시 오고 `Note`에 구조 요약(16자 hex)이 실린다. 작업(Task)·사용량·레지스트리 가져오기면 `Tenant`/`App`도 | `Tenant`가 있으면 그 테넌트 Read, 없으면 ManageCluster |
| `node-measured` | `Node`의 관측 `Source`의 측정 수치(CPU·메모리·디스크 사용량, 링크 RTT·손실, 합의 위치, 볼륨 스캔)가 바뀜. 수치를 싣는 보고에만 온다 | `node-observation`과 같다 |
| `node-report` | `Node`의 작업량 보고 | ManageCluster |
| `diagnostic` | `Node`의 사건 묶음 | ManageCluster |

`engine`: 이 노드 Seafield 엔진의 사건. 다른 노드의 엔진 사건은 0.1.0에서는 오지 않는다(다른 노드는 `report`로 따라간다).

| Kind | 대상 | 받는 세션 |
|---|---|---|
| `engine.container` | `Node`의 `Container`, 작업이면 `Tenant`/`App`. `Reasons` ⊆ start, stop, die, oom, pressure, health | `Tenant`가 있으면 그 테넌트 Read, 없으면 ManageCluster |
| `engine.node` | `Node`의 엔진. `Reasons` ⊆ boot, lag(사건을 놓침: 엔진 화면을 모두 다시 읽음), build | ManageCluster |

`login`: 계정에 로그인 기록이 하나 늘었다(어느 서버가 판정했든). 이 주제를 요청한 세션 계정의 것만 오고, 권한과 상관없이 다른 계정에는 가지 않는다. 서버는 이 주제를 요청한 watch가 열려 있는 동안만 다른 서버들의 `lgn/<계정>/#` 알림을 구독하고 닫히면 거둔다(상시 구독 없음). 알림은 값 없이 "늘었다"는 사실만이며, 놓치면 다음 읽기가 메운다.

| Kind | 대상 | 받는 세션 |
|---|---|---|
| `login-record` | 기록을 남긴 `Node` | 그 계정으로 로그인한 세션만 |
