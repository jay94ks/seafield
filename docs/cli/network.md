# sfcli network: 망

테넌트의 SFCP TUN 망 하나를 `network.yaml` 파일 하나로 만들고 바꾼다. 같은 파일을 다시 적용하면 아무것도 바뀌지 않는다. 명령은 `--tenant`나 context의 테넌트에서 동작한다.

| 명령 | 하는 일 |
|---|---|
| `sfcli network list [--all]` | 망 목록. `--all`은 모든 테넌트(시스템 관리자) |
| `sfcli network show NAME` | 노드별 주소, MTU, DNS, 진행 중인 변경. `state`의 `configured`는 클러스터에 망이 정해졌다는 뜻이고, 각 노드가 망을 열었는지는 아니다 |
| `sfcli network create -f network.yaml` | 망을 만들고, 파일에 `dns`가 있으면 DNS도 켠다 |
| `sfcli network update -f network.yaml [--no-wait]` | 망을 파일대로 바꾼다 |
| `sfcli network delete NAME [--no-wait]` | 쓰는 컨테이너가 없어지면 망을 지운다 |
| `sfcli network users NAME` | 망을 쓰는 앱과 컨테이너 |
| `sfcli network system show` | 클러스터 앱용 시스템 망: 주소 범위, 쓰는 노드, 멤버(시스템 관리자) |
| `sfcli network bridge list` | 내 망이 한쪽인 가상 브릿지 |
| `sfcli network bridge create NAME --network NET --to [TENANT/]NET` | 두 망을 가상 브릿지로 잇는다 |
| `sfcli network bridge approve OWNER/NAME` | 다른 테넌트가 내 망으로 만든 브릿지를 승인한다 |
| `sfcli network bridge close [OWNER/]NAME` | 브릿지를 닫는다(양쪽 누구나) |
| `sfcli network transit-permit grant --rate RATE [--control] [--network TENANT/NAME]... [--flows N] RELAY MEMBER MEMBER... [--if-revision N]` | RELAY 노드가 MEMBER끼리의 모든 쌍 사이를 `--control`(SFCP 세션)과 `--network`(그 망의 사용자 패킷, 반복 가능)로 나르게 한다(시스템 관리자). 그 RELAY의 기존 허가를 바꾼다. **`--rate`는 필수이고 기본값이 없다**: 이 허가 아래 모든 세션을 합친 상한(`10Mbit`·`500Kbit`·`2Gbit`는 비트/초, `1MB`·`64KB`는 바이트/초). 허가를 낮추면 열려 있는 세션에도 다음 데이터그램부터 적용된다. `--flows`는 릴레이의 흐름 표(기본 65536)를 더 낮춘다(이미 둔 흐름도 오래 조용한 것부터 걷어낸다). `--control`과 `--network` 중 하나는 있어야 한다. `--network`의 허가는 경유 세션의 양 끝이 `Packet` 프레임마다 판정한다(그 망의 태그만 통과, 다른 purpose는 `--control`이 있어야 통과). 사용자 패킷을 plane에서 경유로 내보내는 경로는 아직 이 빌드에 없다. MEMBER는 둘 이상, 중복·RELAY 자신 불가, 모두 현재 구성원 |
| `sfcli network transit NETWORK off\|auto\|exit [EXIT-NODE...] [--if-revision N]` | 망의 사용자 패킷이 중계를 쓸 수 있는지 정한다(`set-network-transit`, 망의 모든 노드에 같은 값, 주소·장치·멤버 revision은 그대로, `ManageNetwork`). `off`(기본)는 중계 없음, `auto`는 그 망을 허가에 적은 중계 아무거나, `exit`는 적은 출구 노드를 순서대로 첫 번째 살아 있는 것만 쓰고 전부 죽으면 닫는다(다른 길로 새지 않는다). 관리자의 경유 허가가 그 망을 적어 둔 중계 안에서만 고르며 허가를 넓히지 않는다. 사용자 패킷 경유 경로가 이 빌드에 아직 없어 값은 저장되지만 아직 나르지는 않는다. 설정이 이미 같으면 거절하고, 변경이 진행 중인 망은 거절한다. `network update -f`는 이 값을 건드리지 않는다 |
| `sfcli network transit-permit revoke RELAY [--if-revision N]` | 허가를 거두고, 그 허가가 허용하던 열린 경유 세션을 닫는다 |
| `sfcli network transit-permit ls` | 중계와 각 중계가 나르는 구성원, 상한(`rate`, `flows`), 나르는 것(`carries`: `control`과 망). 더는 구성원이 아닌 노드는 `gone` 열에 나온다 |

`-f -`는 표준 입력에서 읽는다.

## network.yaml

```yaml
version: 1
name: shop-net
gateway: nat          # 생략 가능. 지금은 nat만
mtu: 1280             # 생략 가능. 노드 1대면 1500, 2대 이상이면 1280
toggles:              # 생략 가능. 망 옵션 켜기·끄기, 적지 않은 것은 지금 값 그대로
  local: false        # true면 이 망은 노드 한 대에만 둔다
packet_queue:         # 생략 가능. 이 망의 TUN 패킷 큐, 노드·테넌트 한도보다 낮게만
  packets: 1024
  bytes: 2MiB
members:
  node-a: {subnet: 10.240.10.0/24, dynamic: 10.240.10.0/25, tunnel: 10.240.30.1/32}
  node-b: {subnet: 10.240.20.0/24, gateway: 10.240.20.1, tunnel: 10.240.30.2}
dns:                  # 생략하면 DNS 없음
  zone: shop.sfc.test
  ttl: 10s            # 생략 가능(처음 만들 때 10s). 1s~1h, 초 단위. 캐시 TTL 상한
  upstreams: [1.1.1.1, 9.9.9.9:53]   # 생략 가능. 4개까지
  reverse: false
```

| 필드 | 뜻 |
|---|---|
| `version` | 1 |
| `toggles.NAME` | 망 옵션 하나를 켜거나(`true`) 끈다(`false`). 적지 않은 옵션은 만들 때 꺼져 있고, 바꿀 때 지금 값을 그대로 둔다. 장치와 주소는 그대로라 아무것도 끊기지 않는다. 지금 있는 옵션은 아래 표 |
| `packet_queue` | 이 망의 TUN 패킷 큐 크기. `packets`(1~65536)와 `bytes`(1B~64MiB)를 둘 다 적는다. 모든 노드에 똑같이 적용되고, 노드마다 실제 큐는 노드 한도·테넌트 한도·이 값 중 가장 낮은 것이다(테넌트 한도가 없으면 노드 한도). 노드나 테넌트 한도보다 크면 `PACKET_QUEUE_OVER_LIMIT`으로 거절한다. `{}`는 설정을 지워 한도만 쓰게 하고, 바꿀 때 키를 적지 않으면 지금 값을 그대로 둔다 |
| `name` | 망 이름. 소문자로 시작하고 a-z·0-9·`-`로 63자까지 |
| `mtu` | 컨테이너가 보는 MTU. 1280~9000. 노드가 2대 이상이면 노드 사이 터널이 이 크기를 실어야 하므로, 모든 노드의 노드망 MTU가 `mtu + 205` 이상이어야 한다(IPv6 기준, `network show`의 `underlay_mtu`). 노드망이 1500이면 1295까지 쓸 수 있다. 넘으면 create·update가 경고한다 |
| `members.SERVER.subnet` | 그 노드의 컨테이너 주소 대역. IPv4, /29까지 |
| `members.SERVER.gateway` | 대역의 게이트웨이 주소. 생략하면 대역의 첫 주소 |
| `members.SERVER.dynamic` | 자동 배정할 범위. 대역 안이어야 한다. 생략하면 따로 정하지 않는다 |
| `dns.zone` | 이 망의 관리 DNS가 맡을 영역 이름 |

대역끼리는 겹치면 안 된다. 노드 사이 터널 주소는 적지 않는다: 노드마다 클러스터에 들어올 때 정해진 노드 주소(`10.254.240.0/20` 안)를 모든 망에서 쓴다. 모르는 필드(`tunnel` 포함)는 오류다. DNS의 캐시·연결 한도는 고정 기본값을 쓰고, 이미 있는 망은 지금 값을 유지한다.

### 망 옵션(toggles)

| 이름 | 켜면 | 규칙 |
|---|---|---|
| `local` | 망을 노드 한 대에만 둔다(다른 노드와 잇지 않음) | 켜려면 노드가 한 대여야 한다. 켜져 있으면 노드를 더할 수 없다(파일에 노드를 더하면 `local: false`를 함께 적는다). 끄기는 언제든 된다 |
| `bridge-inbound` | 다른 테넌트가 이 망으로 가상 브릿지를 만들 수 있다 | 노드 수와 상관없다. 끄면 새 브릿지와 아직 승인되지 않은 브릿지의 승인을 막는다. 이미 열린 브릿지는 그대로다 |

`sfcli network show`의 `toggles`는 모든 옵션과 지금 값을 보여 준다. `packet_queue`는 이 망에 적은 값이고, `members[].packet_queue`는 그 노드의 TUN이 실제로 받는 큐(노드·테넌트·망 값 중 가장 낮은 것)다.

## 바꾸기

- DNS만 바뀌면 바로 적용한다. `dns`를 지우면 DNS를 끈다.
- `packet_queue`는 `set-network-packet-queue`로 모든 노드에 바로 바꾼다. 장치와 주소는 그대로고, 노드마다 TUN의 패킷 처리만 새 큐로 잠깐 다시 연다(노드·테넌트 한도를 바꿀 때와 같다).
- 옵션은 `set-network-toggle`로 바로 바꾼다. 새 값이 지금 노드 수에 맞으면 노드를 바꾸기 전에, 아니면(노드를 빼고 `local`을 켜기) 노드를 바꾼 뒤에 한다.
- 노드만 더하거나 빼고 남는 노드의 주소가 그대로면 한 노드씩 바꾼다. 더할 노드는 하나씩 붙이고(join), 뺄 노드는 새 사용을 막은 뒤(drain) 그 노드가 망을 쓰는 컨테이너가 없다고 알리면 뗀다(leave). 남는 노드의 컨테이너는 끊기지 않는다(경로만 바뀐다). 빼는 노드를 쓰는 앱만 먼저 멈춘다. 더하기를 빼기보다 먼저 한다. 빼는 중인 노드가 있으면 그 노드를 먼저 끝낸다.
- 파일에 `mtu`가 없으면 바꾸기는 지금 MTU를 그대로 쓴다. 다만 노드 한 대에서 쓰던 1500처럼 터널에 맞지 않는 MTU는 노드가 둘 이상이 될 때 기본값(1280)으로 바뀐다. MTU가 바뀌면 아래처럼 망 전체를 바꾼다.
- 남는 노드의 주소나 MTU가 바뀌면 망을 잠시 쓸 수 없다. 노드마다 변경을 예약하고(plan) 새 사용을 막은 뒤(drain), 그 노드가 망을 쓰는 컨테이너가 없다고 알리면 닫고(fence), 마지막에 새 망을 한 번에 적용한다(같은 노드면 commit, 노드가 바뀌면 reconfigure). 앱을 먼저 멈춘다. 명령은 무엇을 기다리는지 보여 주며 기다린다.
- `--no-wait`은 기다릴 필요 없는 단계만 보내고 돌아온다. 멈춘 작업은 `sfcli op resume ID`로 이어 간다. 파일은 끝날 때까지 `~/.sfc/network/ID.yaml`에 두고 이어 갈 때 그 파일을 쓴다. `sfcli op show ID`는 다음 단계만 알려 주고 아무것도 보내지 않는다.
- 단계마다 지금 상태에서 정해지는 고정 ID를 쓴다. 응답을 못 받고 다시 실행해도 같은 단계를 두 번 하지 않는다.

`delete`는 DNS를 먼저 끄고, 모든 노드에서 새 사용을 막는다. 그 뒤 각 노드는 자기 쪽에서 쓰는 컨테이너가 없어지면 스스로 빠지고(sfcd가 자기 closure로 보낸다), 마지막 노드가 빠지면 망이 지워진다. 그래서 새 사용을 다 막은 뒤에는 명령이 끊겨도 삭제는 클러스터에서 끝까지 진행된다. `update`로 노드를 뺄 때도 같다. 노드 배정이 철회된 망도 이렇게 지울 수 있다. 기다리기와 이어 가기는 `update`와 같다.

## 시스템 망

`sfc-system`은 클러스터 앱(node.yaml `cluster_apps`)이 쓰는 망이고, 손으로 만들거나 바꾸지 않는다. sfcd가 관리한다.

- 어느 노드가 클러스터 앱을 켜면 그 노드 하나로 망을 만들고, 다른 작업 노드를 하나씩 붙인다.
- 같은 클러스터 앱은 클러스터에서 한 노드만 돌린다. 다른 노드가 이미 돌리고 있으면 나중에 켠 노드는 거부되고(`refused`, 이미 도는 노드를 함께 보여 줌), 그 노드의 sfcd를 다시 올릴 때까지 그대로다. 저절로 옮기지 않는다. 옮기려면 돌리던 노드의 node.yaml에서 앱을 끄고 그 노드의 sfcd를 다시 올린 뒤, 새 노드의 sfcd를 다시 올린다. 앱 주소는 클러스터 공용 주소로, 어느 노드가 돌리든 같다(sfc-web은 `10.254.0.2`). 다른 노드의 시스템 망이 이 주소를 돌리는 노드로 보내고, 그 노드가 컨테이너(그 노드 시스템 망 서브넷의 `.2`, Docker는 `.128/25`만 나눠 줌)로 넘긴다. node.yaml `cluster_apps.web.port`를 주면 돌리는 노드 주소의 그 포트로 웹에 바로 들어오고, 지우면 닫힌다.
- 클러스터 앱을 켠 노드가 하나도 없으면 각 노드가 자기를 비우고 뗀다. 마지막 노드가 빠지면 망이 지워진다. 클러스터에서 빠진 노드는 쓰는 노드로 치지 않는다.
- 범위는 `10.254.0.0/16`으로 고정이고 바꿀 수 없다. 나눠 쓰는 방식은 아래와 같다. MTU는 1280이다.

| 대역 | 쓰임 |
|---|---|
| `10.254.0.0/24` | 클러스터 공용 주소(cluster app마다 하나, sfc-web은 `10.254.0.2`) |
| `10.254.1.0/24` ~ `10.254.239.0/24` | 클러스터 앱을 쓰는 노드마다 시스템 망 서브넷 하나. 높은 쪽부터 씁니다 |
| `10.254.240.0/20` | 노드 주소. 노드를 클러스터에 더할 때 하나 정해지고 뺄 때 돌려받는다(4094개). 모든 TUN 망에서 그 노드의 터널 주소다 |

- 테넌트 망의 서브넷은 이 범위와 겹칠 수 없다. 만들기, 노드 더하기, 바꾸기 모두 sfcd가 거절하고, `create`·`update`는 보내기 전에 알려 준다.
- 빈 서브넷이 없으면 노드 로그에 "no free system pool"이 남는다.

## 가상 브릿지

가상 브릿지는 망 두 개를 통째로 잇는다. 양쪽 망의 모든 노드 컨테이너가 서로 닿고, 망에 노드가 더해지거나 빠지면 따라간다. 노드 한 대의 정한 포트만 통과시키는 테넌트 간 연결은 [route](route.md)를 쓴다.

```
sfcli network bridge create link --network shop-net --to shop-db
sfcli network bridge create pay --network shop-net --to payments/ledger-net --direction out --protocol tcp --ports 5432
sfcli network bridge approve shop/pay        # payments 테넌트에서
sfcli network bridge close link
```

- 망은 같은 테넌트끼리도 브릿지 없이는 서로 닿지 않는다. 한 서버에 같이 있어도 마찬가지다.
- 같은 테넌트의 두 망은 그 테넌트 관리자가 바로 잇는다.
- 다른 테넌트 망은 그 망이 `bridge-inbound`를 켜 두어야 하고, 그쪽 관리자가 `approve`하면 열린다. 그때까지 `list`의 `state`는 내 쪽에서 `waiting-peer`, 상대 쪽에서 `waiting-me`다.
- `--direction`은 `both`(기본), `out`(이 망에서만 연결을 시작), `in`(상대 망에서만 시작)이다. 반대쪽은 그 연결의 응답만 돌아간다.
- `--protocol tcp|udp`와 `--ports`로 좁힐 수 있다. 없으면 모든 프로토콜과 포트다.
- 같은 두 망 사이에는 브릿지가 하나뿐이다(`bridge-exists`). 방향을 바꾸려면 닫고 다시 만든다.
- 망이 바뀌는 중이면 만들기와 승인이 거절된다(`network-changing`). 상대 테넌트 망이 없거나, 브릿지를 받지 않거나, 바뀌는 중이면 모두 `peer-closed`다.
- 브릿지가 걸린 망은 마지막 노드를 뺄 수 없다(`bridge-attached`). 망을 지우기 전에 브릿지를 닫는다.
- `close`하면 `closing`이 되고, 걸린 노드가 모두 자기 쪽을 정리했다고 보고하면 사라진다. 기다리던 브릿지는 바로 사라진다.
- 주소가 겹치는 두 망은 잇지 않는다. 도메인 이름(관리 DNS)은 넘기지 않으며, `sfc-system`은 잇지 않는다.
- `list`는 상대 망을 이름으로만 보여 준다. 상대 망의 주소는 보이지 않는다.
