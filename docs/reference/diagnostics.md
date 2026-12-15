# 진단과 debug 로그

sfcd의 진단과 debug 로그는 노드마다 그 노드의 node.yaml로만 켠다. 진단 기록은 Raft에 쓰지 않고 그 노드 sfcd의 메모리에만 둔다. 설계: devel/design/diagnostics.md.

## node.yaml

```yaml
diagnostics:
  enabled: true            # 깊은 진단 읽기와 debug 로그를 허용
  debug: [sfcp, network]   # debug로 남길 기능. all이면 전부
  size: 8MiB               # sfcd 메모리 로그 ring 크기
  last: true               # sfcd가 끝날 때 마지막 로그를 파일로 남김
```

| 칸 | 뜻 |
|---|---|
| `enabled` | `true`면 debug 로그와 깊은 진단 읽기를 허용한다. 블록이 없거나 `false`면 기본 진단 묶음과 info 이상의 로그만 있다. `false`인데 아래 칸이 있으면 sfcd가 node.yaml을 거절한다 |
| `debug` | debug로 남길 기능: `sfcp`, `raft`, `members`, `network`, `dns`, `egress`, `firewall`, `engine`, `ingress`, `vault`, `volume`, `registry`, `build`, `cd`, `cert`, `diag`, `web`, 또는 `all`. 다른 이름은 거절한다. `web`은 그 노드에 `cluster_apps.web.enabled: true`일 때만 뜻이 있고, 아니면 경고만 남긴다. `engine`을 넣으면 sfcd가 엔진(sfed)이 연결될 때와 reload 때 엔진 로그 수준도 debug로 올리고, 빼면 daemon.json 수준으로 되돌린다. 엔진의 debug 줄도 sfed 메모리에만 남는다 |
| `size` | 메모리 로그 ring 크기. 바이트 수 또는 `KiB`·`MiB`·`GiB`, 1MiB–64MiB, 기본 8MiB. 넘치면 오래된 줄부터 버린다 |
| `last` | `true`면 sfcd가 끝날 때 ring의 마지막 1MiB를 `<data>/logs/sfcd-last.jsonl`(0600)로 쓴다. 노드가 갑자기 죽은 뒤에 볼 수 있게 남기는 것이고, 기본은 쓰지 않는다. 다음 종료 때 덮어쓴다 |

## 켜고 끄기

node.yaml을 고친 뒤 `systemctl reload sfcd`를 실행한다. sfcd는 SIGHUP을 받으면 node.yaml을 다시 읽어 `diagnostics` 블록만 바로 적용한다. 다른 칸이 바뀌었으면 적용하지 않고 "sfcd를 다시 시작해야 적용됨" 경고를 남긴다. node.yaml이 잘못되었으면 지금 설정을 그대로 둔다.

원격으로 debug를 켜는 명령은 없다. node.yaml을 고칠 수 있는 그 노드의 root만 켤 수 있다.

## 어디에 남나

| 수준 | stderr(journald) | 메모리 ring |
|---|---|---|
| info, warn, error | 남는다 | 남는다 |
| debug | 남지 않는다 | 남는다 |

모든 줄에 기능 이름 `sub`가 붙는다. debug 줄은 기능마다 초당 200줄까지만 남기고, 넘친 수는 `dropped N debug lines` 한 줄로 알린다. debug 줄은 디스크와 journald에 쓰지 않으므로, 그 노드 root도 진단 읽기 권한이 있는 계정 없이는 볼 수 없다(`last: true`로 남긴 파일은 예외다).

### 기능마다 남는 debug 줄

debug 줄을 쓰는 기능은 아직 아래뿐이다. 다른 기능은 켜도 debug 줄이 없고 info 이상만 남는다. 모든 줄은 오류 글, 설정 내용(Spec), 프레임 칸, endpoint를 넣지 않고 정해진 결과 낱말(`ok`, `refused`, `failed`, `admission` …)만 쓴다.

| 기능 | debug 줄 |
|---|---|
| `sfcp` | `SFCP served`(이 노드가 답한 요청: transport, peer key 앞 8바이트, purpose, kind, 걸린 시간, 결과. 엔진 socket이면 `op`), `SFCP call`(보낸 요청), `SFCP dial`, `SFCP session started/ended`(quic과 관리 socket. 세션이 새로 열리거나 닫힐 때만 나오므로, debug를 켜기 전에 열린 member 세션은 보이지 않는다), `SFCP mesh tick`(이을 peer 수, 이어진 수, 거는 중인 수. debug를 켠 뒤 첫 tick, 그 뒤로는 바뀔 때나 30초마다. inbound-only 노드는 그렇다는 줄) |
| `network` | 망 journal의 `journal step`(key, generation, 진행 작업이 어떻게 바뀌었나, 결과), `TUN reconcile`(망 수, journal 수, 걸린 시간, 결과), `TUN path offer`(peer 이름, MTU, 결과) |
| `volume`, `vault`, `engine` | 그 기능 journal의 `journal step`. `engine`은 클러스터 앱 컨테이너 journal이다 |

엔진 socket 요청이 실패하면 info 경고 `SFCP server failure: transport=engine stage=handler ...` 줄 끝에 `op=`가 붙어 어느 작업인지 보인다.

## 누가 읽나

진단 기록은 그 노드의 진단 읽기 권한을 받은 계정만 읽는다. 시스템 관리자가 `sfcli diagnostics grant USER --node NODE`(또는 `--all`)로 준다. 시스템 관리자 자신도 권한을 받아야 한다. 자세한 쓰임은 [sfcli diagnostics](../cli/diagnostics.md)에 있다. 이 권한을 쓰는 명령은 세 가지다. `sfcli node diagnostics`(진단 묶음), `sfcli logs --node NODE --sfcd`(sfcd 로그 ring, [쓰임](../cli/logs.md#sfcd-로그)), `sfcli node inspect`(아래)다.

## 노드 하나 들여다보기

`sfcli node inspect NODE TOPIC`은 그 노드가 지금 보는 것을 topic 하나씩 읽는다. 기록은 그 노드 메모리에서 바로 읽고, Raft에는 아무것도 쓰지 않는다.

| topic | 내용 |
|---|---|
| `status` | 빌드 버전, 기능 집합, 시작 시각, 그 노드 시계(이 컴퓨터와의 차이를 함께 보인다), 아는 리더, 읽은 Raft index, 켜진 debug 기능, 그 노드에서 도는 부분(network, workload, ingress) |
| `refusals` | 최근 거절 기록(아래 "거절 이유"). 많으면 `--after N`으로 이어 읽는다. 기록은 256건뿐이라, 서명이 틀린 요청이 많이 오면 그 거절로 차서 앞선 거절이 밀려난다(`Gap`). 그런 요청은 계정을 모르므로 actor가 비어 있다. debug 줄도 기능마다 초당 200줄까지만 남는다 |
| `events` | 그 노드에 관한 최근 사건 기록 100건(진단 묶음과 같은 줄) |
| `waits` | 그 노드의 깨움 구독(무엇을 기다리는지, 깨운 횟수, 마지막 시각)과 사건 루프 단계(마지막으로 돈 이유, 걸린 시간, 다음 기한, 오류). 안전 패스가 이유 없이 바꾼 것을 찾으면 `missed reason`으로 보인다. 단계가 이유를 빠뜨렸다는 뜻이다 |
| `problems` | 그 노드에서 지금 실패하고 있는 사건 루프 단계(R18 `problems` 표): 단계 이름(`waits`와 같은 이름), 이 원인을 처음 본 시각, 마지막 실패 시각, 횟수, 오류 한 줄(2KiB까지). 풀린 단계는 빠진다. 실패하는 단계가 너무 많아 답 한 번(96KiB)에 다 들어가지 않으면 오류 한 줄을 256바이트로 줄이고, 그래도 넘치면 뒤 항목을 빼고 뺀 개수(`Omitted`)를 알려 준다. 메모리에만 있어서 sfcd를 다시 시작하면 비어 있다가 다음 실패부터 다시 찬다. 이 topic을 모르는 옛 sfcd에 물으면 sfcli가 그렇다고 알려 준다 |
| `journal` | 그 노드 sfcd가 연 자원 journal의 모든 항목: journal 파일, key, 원하는 것과 적용된 것(있음/없음, generation), 진행 중인 작업(apply/remove, 단계), 붙잡은 수, 멈춤·불확실 표시. 설정 내용(Spec)과 checkpoint는 넣지 않는다. 많으면 `--after N`(행 수)으로 이어 읽는다 |
| `net` | 그 노드 sfcd가 도는 망 namespace(호스트), 또는 `--container C`로 고른 그 노드 컨테이너의 namespace를 netlink로 읽은 것: 링크(종류·상태·MTU·master·주소), 모든 표의 경로, 정책 규칙(fwmark 포함), 이웃, 허용 목록 sysctl(`ip_forward`, `rp_filter`, `forwarding`, conntrack 수와 한도 …). 외부 도구를 부르지 않는다. 응답 한도를 넘으면 이웃, 경로 순으로 줄이고 그렇다고 알린다. **`diagnostics.enabled: true`인 노드에서만** 읽힌다 |
| `nft` | 그 노드의 nftables 규칙 전체: table, chain(종류·hook·우선순위·정책), 규칙마다 handle과 식. `--table T`로 table 하나만, `--grep TEXT`로 그 글이 든 규칙만 본다. mark는 `--grep 0x5fc0e9e5`처럼 nft(8)가 쓰는 대로 주면 커널이 들고 있는 바이트 순서로도 찾는다. iptables-legacy 표가 있으면 읽지 못한다는 것만 알린다. 응답 한도를 넘으면 뒤 규칙부터 줄이고 그렇다고 알린다. **`diagnostics.enabled: true`인 노드에서만** 읽힌다 |
| `conntrack` | 그 노드가 추적하는 연결(netlink conntrack): 처음 방향과 응답 방향의 주소·port, TCP 상태, mark, zone, 남은 시간. `--src`, `--dst`(주소나 prefix), `--proto`, `--mark 0xV[/0xM]`, `--zone`으로 거른다. 한 번에 2000건까지 읽고 응답에 맞게 자르며 `--after N`으로 이어 읽는다. 표의 크기·한도와 커널의 drop·early_drop·insert_failed·invalid 수도 함께 보인다. **`diagnostics.enabled: true`인 노드에서만** 읽힌다 |
| `container` | `--name APP`으로 고른 클러스터 앱(`web`, 또는 컨테이너 이름 `sfc-cluster-app-web`)의 컨테이너를 그 노드 엔진에서 읽은 것: 이미지, entrypoint·command, working dir, user, 읽기 전용 root, 권한(cap·보안 옵션), 메모리·CPU, 종료 신호, 로그 드라이버, mount(종류와 대상만, 호스트 경로 없음), 망과 주소, DNS, port, 상태(실행·종료 코드·시작·끝 시각). 환경변수는 **이름만** 보이고 값은 노드 밖으로 나가지 않는다. 컨테이너가 고정 이름과 `org.sfc.cluster-app` 표시를 함께 가져야 읽힌다. 클러스터 앱이 아닌 이름은 거절하며, 테넌트 앱 컨테이너는 `sfcli app inspect`로 본다. 비교할 선언이 없어 drift는 보이지 않는다. 진단 묶음(`node diagnostics --dir`)에는 들지 않는다 |

기본 출력은 표다. `-o json`은 노드가 보낸 결과를 그대로 보인다. 이 sfcli가 모르는 새 칸도 버리지 않는다. `net`, `nft`, `conntrack`처럼 깊은 topic은 그 노드 node.yaml에 `diagnostics.enabled: true`가 없으면 "꺼져 있음"으로 답한다(sfcli는 무엇을 고치면 되는지 함께 알린다). 컨테이너 namespace는 sfcd가 엔진에 그 컨테이너를 물어, sandbox와 실행 중인 process가 같은 namespace(호스트가 아닌)를 가리키는지 확인한 뒤에만 읽는다. sockets, dns, engine 같은 topic은 다음 단계에서 더한다.

중계하는 서버는 진단 결과를 너그럽게 읽는다. 자기가 모르는 칸이 있어도 거절하지 않고 넘긴다. 진단 묶음의 `Omitted`에 모르는 코드가 와도 그대로 보인다. 그래서 빌드가 다른 서버를 거쳐도 진단은 읽힌다.

## 거절 이유

sfcd가 요청을 거절하면 응답에 이유(`Refusal`)를 함께 보낸다. sfcli는 오류 줄 끝 괄호 안에 그 이유를 보인다. 예: `user request: denied (NO_GRANT: this account has no diagnostics-read grant for this server ...; on control/diagnostics-read jay2)`. 지금 이유를 다는 곳은 로그인 세션 검사(`SESSION_EXPIRED`, `SESSION_REVOKED`, `CLOCK_SKEW`와 시계 차이, `ACCOUNT_CHANGED`, `CREDENTIAL_DISABLED`, `APPROVAL_NEEDED`, `REQUEST_SIGNATURE`, `SESSION_INVALID`)와 진단 읽기(`NO_GRANT`, `NOT_MEMBER`), 없는 대상(`NOT_FOUND`, `NOT_RUNNING`)이다.

| 코드 | 뜻 |
|---|---|
| `NOT_FOUND` | 요청이 가리킨 것이 (아직) 없다. 바깥 연결 목록(`sfcli egress`)에서 없는 테넌트를 가리키면 시스템 관리자에게만 이 이유를 보인다(다른 계정은 그냥 `denied`). 컨테이너 exec·attach·로그에서 이름에 맞는 컨테이너가 아직 배치되지 않았을 때, 레지스트리 로그인(`sfcli registry login`, 이미지 pull·push)이 없는 레지스트리를 가리킬 때(그 범위에서 pull할 수 있는 세션에만)도 쓴다. 볼륨 사용량·백업 사전 확인(`sfcli volume usage`, 백업)이 없는 볼륨을 가리킬 때도 쓴다(그 테넌트를 읽을 수 있는 세션에만). 시스템 관리자가 없는 사용자 이름의 자격을 물을 때, 비밀값 쓰기 계획이 아직 vault가 없는 realm을 가리킬 때(`sfcli secret init`), 서버 저장 경로 용량 측정이 없는 저장 경로를 가리킬 때(시스템 관리자에게)도 쓴다. 예: `user request: denied (NOT_FOUND: this tenant does not exist (sfcli tenant create); on tenant build)` |
| `NOT_RUNNING` | 컨테이너는 배치됐지만 아직 시작되지 않았다(또는 멈췄다). 적용이 끝나 running이 된 뒤 다시 하면 된다. 레지스트리 로그인에서는 그 레지스트리가 멈춤(`sfcli registry start`), 아직 서버에서 시작 안 함, 지우는 중, 마지막 변경이 아직 반영 안 됨 가운데 무엇인지 이유에 적는다(권한 검사를 지난 세션에만). 볼륨에서는 그 볼륨을 가진 서버가 지금 멤버가 아니거나 볼륨이 아직 놓이지 않았다는 뜻이다(`sfcli node list`). 서버 저장 경로에서는 그 경로를 비우는 중이거나 닫혔거나, 그 서버가 지금 멤버가 아니라는 뜻이다. 비밀값 승인 계획에서는 그 승인을 확인할 서버(검증기)가 꺼졌거나 지금 쓸 수 있는 멤버가 아니라는 뜻이다. 컨테이너 exec·attach에서 그 컨테이너를 돌리는 서버가 지금 멤버가 아닐 때도 쓴다. 볼륨 파일 전송(`sfcli volume files get·put·ls·rm`)에서는 그 볼륨을 가진 서버가 지금 멤버가 아니라는 뜻이다. 이미지 내용 읽기에서는 이미지를 가진 원천(레지스트리나 외부 원천)이 아직 준비되지 않았거나 레지스트리가 멈췄다는 뜻이고 원천 이름을 이유에 적는다. 예: `user request: unavailable (NOT_RUNNING: the container has not started yet (or has stopped); wait until its status is running; on build standalone builder)` |
| `SOURCE_OFF` | 이미지의 원천(레지스트리나 외부 원천)이 이 테넌트에 꺼졌거나 지워졌다. 기다려도 풀리지 않는다. 관리자가 다시 켜거나 더해야 한다(`sfcli registry external`). 이미지 내용 읽기에서 그 테넌트 이미지를 읽을 수 있는 세션에만 붙고, 원천 이름을 이유에 적는다 |

`NOT_FOUND`와 `NOT_RUNNING`은 그 테넌트를 읽을 수 있는 세션에만 붙는다. 컨테이너 exec·attach는 이때 `denied` 대신 `unavailable`로 답하므로, 스크립트는 잠시 뒤 다시 시도해도 된다.

변경 작업(`sfcli op show`와 각 변경 명령)이 거절되면 다음 이유가 붙는다.

| 코드 | 뜻 |
|---|---|
| `REVISION_DIFFERS` | 변경을 준비한 뒤 그 책이 바뀌었다. 책 이름, 보낸 revision, 지금 revision을 보인다. 예: `rejected: the record changed (revision differs); read it again (REVISION_DIFFERS: ...; on control/catalog (sent revision 41, now 44))` |
| `RECORD_CHANGED` | 책은 그대로인데 변경이 가리킨 항목이 바뀌었거나 맞지 않는다. 보낸 항목 revision을 보인다 |
| `VOLUME_NOT_READY` | 레지스트리를 만들려는데 가리킨 볼륨이 아직 만들어지는 중이다(결과 코드 `REGISTRY_VOLUME_NOT_READY`). 볼륨 이름을 보이며, 준비됨이 되면 다시 만든다 |
| `CLOCK_SKEW` | 변경에 서명한 컴퓨터의 시계, 또는 로그인을 발급한 서버의 시계가 이 서버보다 클러스터 허용 시차(기본 60초, `sfcli cluster clock-skew`)를 넘게 앞선다. 차이와 허용값을 보인다. 예: `clock skew: this change was signed by a computer whose clock is 90s ahead of this server's, and the cluster allows 60s ...; signed 1m30s ahead of this server's clock`. 시계가 늦은 쪽은 sfcli가 서명하기 전에 알아채고 `clock skew: this computer's clock is 1m30s behind the cluster's, and the cluster allows 1m0s` 오류로 멈춘다 (설계) |
| `SIGNED_IN_FUTURE` | 옛 서버가 `CLOCK_SKEW` 대신 보내는 코드 |
| `OPERATION_STALE` | 서버 시계로 5분보다 오래전에 서명한 변경이다. 다시 준비해야 한다 |

볼륨 사용량·백업 사전 확인, 서버 저장 경로 용량 측정, 비밀값 승인 계획(조각을 읽는 사이 계획이 바뀜), 볼륨 파일 전송(계획한 뒤 볼륨이 바뀌었거나 앱이 멈춤)도 `RECORD_CHANGED`를 단다. 서버가 잰 뒤 더 새로 읽어 보니 그 볼륨이나 저장 경로가 바뀌었거나 없어진 경우로, 다시 물으면 된다.

REVISION_DIFFERS와 RECORD_CHANGED는 sfcli가 자기가 서명한 revision과 서버가 답한 revision을 견주어 판단한다. 저장 형식이나 wire는 바뀌지 않는다.

SFCP 연결에서 frame이 거절되면, 거절한 서버의 `sfcp` 경고 줄 끝에 `why=`가 붙는다. 값은 다음 중 하나다.

- `unknown-purpose`: 모르는 purpose
- `wrong-channel`: 잘못된 통로
- `not-authenticated`: 인증 전
- `purpose-denied`: 이 상대에게 허용되지 않은 purpose
- `feature-missing`: 공통 기능 부족
- `unknown-peer`: 멤버도 가입 승인된 키도 아님
- `local-only`: unix 소켓이 나르지 않는 purpose
- `handshake-again`: 두 번째 handshake
- `bad-proof`: handshake 증명 실패

요청한 쪽은 그대로 `SFCP identity or purpose denied`를 받는다.

이미지 빌드가 `queued`에서 멈춰 있으면 `sfcli build show`가 기다리는 이유를 보인다. 할당량, 빌드 슬롯, 같은 캐시 정리, 빌드 서버 시계 같은 것이다.

서버마다 최근 거절 256건을 메모리에만 남긴다(시각, method, 계정, 코드, 이유). `diagnostics.debug`에 `diag`가 있으면 거절마다 debug 줄도 남는다. 이유 기록이 없는 거절(예: 사용자 요청의 앞단 검사)도 `refused 메서드: 코드: 어느 검사가 무엇을 기대했고 실제는 무엇인지`로 한 줄 남고, 그 어느 쪽도 아닌 거절은 `answered "코드" without a recorded reason, sent from 함수(파일:줄)`로 보낸 자리를 남긴다. 비밀, 입력값, 오류 글은 넣지 않는다.

sfc-web은 node.yaml이 아니라 환경 변수 `SFC_WEB_LOG=debug`로 켠다. 켜면 거절된 API 요청(상태 400 이상)마다 `api request refused`가 메서드, 경로 패턴(`/api/v1/things/{id}`처럼 쓴 그대로가 아니라 틀), 상태, 클라이언트가 받은 오류 코드와 메시지와 함께 남는다. 요청 본문, 쿼리, 경로 값은 남지 않는다.

## 메모리 증거(노드 로컬)

sfcd의 Go 힙(사용 중)이 1GiB를 넘으면, 그다음 +512MiB 단계마다 `<state>/profiles/`에 `heap-<시각>.pb.gz`와 `goroutine-<시각>.pb.gz`(Go pprof, `go tool pprof`로 연다)를 쓴다. 5분에 한 번까지만 쓰고 가장 최근 6개 파일만 남기며, 쓸 때마다 `diag` 로그에 경로가 한 줄 남는다. 힙이 1GiB 밑으로 내려가면 단계는 처음부터 다시 센다. 네트워크로 보내지 않고 진단 묶음(`node diagnostics`)도 바뀌지 않는다. 파일은 운영자가 SSH로 가져간다.
