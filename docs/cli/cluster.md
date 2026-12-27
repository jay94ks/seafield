# sfcli cluster: 돌아가는 클러스터

클러스터 전체의 합의 상태와 노드 사이 연결을 보고 손본다. 이 컴퓨터의 접속 설정은 `sfcli context`가 맡는다.

| 명령 | 하는 일 |
|---|---|
| `cluster status` | 리더, term, 투표 멤버·quorum·응답 수, 노드별 역할·빌드 버전·적용 index·지연. 노드 버전이 섞여 있으면 "Versions are mixed: 0.1.0 ×2, 0.1.1 ×2" 한 줄을 더 보인다. 팔로워는 자기와 리더만 세므로, 접속한 노드가 리더가 아니면 context에 있는 리더 주소로 다시 묻는다. 리더 주소가 없거나 리더에 닿지 못하면 팔로워가 본 값을 그대로 보이고 그 이유를 한 줄 알린다(`--writes`는 오류로 끝난다)(시스템 관리자) |
| `cluster upgrade status` | 업그레이드 중 확인용. 접속한 노드와 그 빌드, 버전이 섞였는지, 클러스터 전체가 지금 쓸 수 있는 기능(모든 노드의 교집합), 노드별 빌드·기능과 다른 노드보다 모자란 기능(`lacks`)을 보인다. 아직 보고가 없는 노드는 모자라다고 하지 않는다. `-o json` 지원(시스템 관리자) |
| `cluster status --writes` | 리더가 지금 term에 Raft 로그에 쓴 항목 수를 종류별로 보여 준다. 가만히 있는 클러스터는 늘지 않아야 한다. 리더만 세므로, 접속한 노드가 리더가 아니면 context에 있는 리더 주소로 다시 묻는다(시스템 관리자) |
| `cluster mesh [--node NODE] [--all]` | 노드 사이 링크 상태. 기본은 테넌트가 쓰는 노드만 |
| `cluster reconnect NODE PEER` | `mesh`에서 끊긴 NODE→PEER 링크를 다시 맺고 끝날 때까지 따라간다(시스템 관리자) |
| `cluster compact [--nodes a,b] [--minimal [--retain N]] [--parallel]` | 노드의 복제 로그를 snapshot으로 줄인다. 기본은 투표 멤버를 하나씩, 리더는 마지막(시스템 관리자) |
| `cluster backup create --out FILE (--backup-key-file F \| --backup-password-file F)` | 클러스터 상태와 비밀 항목(인증서 키, 볼트 값, credential, 공급자 키), 그리고 만든 voter가 가진 인증서 본문(봉인된 채로)을 암호화한 파일 하나로 받는다(시스템 관리자). 본문이 없는 레코드 수는 요약의 `certificates missing`에 나온다. 인증서는 `sfcli certificate export`로 꺼내고, `sfcd restore`는 본문을 새 리더에 되돌린다. 키 파일이나 비밀번호 파일을 주지 않으면 터미널에서 비밀번호를 두 번 묻는다 |
| `cluster backup verify FILE (--backup-key-file F \| --backup-password-file F)` | 노드 없이 백업 파일을 끝까지 풀어 서명·snapshot·인증서 구간을 확인한다 |
| `cluster backup keygen --out F` | 새 백업 키 파일(32바이트, hex, mode 0600)을 만든다 |
| `cluster import --check BUNDLE_DIR` | 옛 클러스터에서 `cluster export`로 받은 번들을 클러스터에 붙지 않고 끝까지 확인한다(항목 해시·매니페스트 해시). 종류별 개수, snapshot 인덱스와 시각, 봉인된 비밀이 든 항목 수를 찍는다. 봉인된 상자는 열지 않고 아무것도 쓰지 않는다. `cluster import --dry-run BUNDLE_DIR`은 번들을 읽은 뒤 이 클러스터에 이미 채택된 것을 물어, 재등록 순서대로 채택할 항목과 같은 내보내기에서 이미 채택돼 건너뛸 항목을 찍는다. `--dry-run`은 채택할 볼륨을 가진 노드마다 "옛 클러스터가 멈췄는가"도 묻는다(읽기 전용, 기록 없음). 옛 sfcd가 돌고 있거나 옛 루트가 없거나 읽을 수 없거나 노드가 답하지 않으면 그 노드를 `NOT STOPPED`로 사유와 함께 나열하고 오류로 끝난다. 이미 채택된 볼륨에는 묻지 않는다. 아무것도 바꾸지 않으며, 다른 내보내기로 채택된 항목이나 번들에 없는 채택 항목이 있으면 오류로 멈춘다. `cluster import BUNDLE_DIR`(둘 다 없이)는 확인을 받은 뒤 종류 순서대로 이 클러스터에 재등록(adopt)한다. 이미 같은 내보내기에서 채택된 항목은 건너뛰고(`ADOPT_ALREADY`도 성공), 다시 실행하면 멈춘 곳부터 이어 간다. 이 빌드에서 채택할 수 있는 종류는 tenants, nodes, volumes(옛 볼륨을 가진 노드에 서명된 확인을 먼저 받아 `adopt-volume`에 실어 보내며, 노드가 확인하지 못하면 아무것도 만들지 않고 멈춘다. 앱이 관리하던 볼륨은 엔진 볼륨을, 테넌트의 고정 디렉터리는 채택한 저장소 루트 아래 그 경로를 확인한다(디렉터리를 만들거나 권한·소유자를 바꾸지 않고, 루트를 벗어나는 링크는 거절). 서버의 클러스터 이미지 저장소는 노드가 새로 만들므로 채택하지 않고 경고만 낸다. 같은 노드에 옛 클러스터가 멈췄는지도 먼저 묻는다. 옛 상태 루트는 내보낸 항목이 모르므로 가져오는 쪽이 정하며 기본은 `/var/lib/sfc`(소켓은 `/run/sfc/mgmt.sock`)다. 루트가 없거나 읽을 수 없거나 돌고 있거나 답이 없으면 "멈춤"으로 읽지 않고 노드가 준 사유와 함께 "멈춘 뒤(또는 옛 루트를 알려 준 뒤) 다시 실행"을 알리며 멈춘다. 옛 루트를 바꾸는 옵션은 `--old-root DIR`(모든 노드), `--old-root-node NODE=DIR`(한 노드, 반복), `--old-socket PATH`(반복)이며 `--dry-run`과 실제 가져오기에서만 받는다(`--check`는 클러스터에 붙지 않으므로 받지 않는다). 경로는 노드 기준의 절대 경로여야 한다), secrets(객체를 채택한 뒤 봉인된 값을 일반 값 쓰기로 올린다. 외부 제공자가 가진 것은 값이 없다. 값 쓰기가 끊겨도 다시 실행하면 같은 쓰기를 이어 가므로 `--dry-run`은 비밀을 늘 "채택할 것"으로 보인다), certs(리더가 봉인을 열어 기록을 준비하고 `create-cert-record`로 그대로 올린다. 이미 올라간 것은 다시 올리지 않는다), storage, networks(TUN 망: 멤버 노드가 먼저 가입해 있고 테넌트가 채택돼 있어야 하며, 노드 쿼터·풀 규칙은 새 클러스터 것이라 어기면 사유와 함께 이 항목만 거절한다. 터널 주소와 소유 키는 새 클러스터가 채운다), domains(ingress 트리의 도메인: 소유 테넌트가 먼저 채택돼 있어야 하고, 이미 있는 호스트는 거절한다), users, user-credentials, group, 호스팅·외부 registries, apps(앱의 문서를 업로드한 뒤 `adopt-app`으로 등록한다. 등록된 앱은 내려간 상태이며 배포해야 올라간다. 문서가 이름으로 가리키는 노드·볼륨·외부 망·비밀이 없으면 빠진 것을 모두 적어 거절하고 올린 업로드를 버린다)이며(nodes는 같은 이름으로 새 클러스터에 이미 가입을 마친 노드만 채택되고, 아니면 거절 사유와 함께 "가입 뒤 다시 실행"을 알리며 멈춘다)(호스팅 registry는 옛 클러스터에서 켜져 있던 것만 채택 뒤 `start-registry`까지 보내 서비스가 되게 하고, 꺼져 있던 것은 꺼진 채로 두며 경고를 낸다), `--dry-run`과 가져오기 결과에는 번들의 도메인에 속하지 않는 호스트, 올라가 있던 앱, 서버가 정해지지 않은 서비스를 함께 적는다. `--only KIND[,KIND]`는 고른 종류만 계획·채택하고 나머지는 건드리지 않는다. 노드가 처음 실행 때 스스로 만든 `default` 저장소 루트는 이미 있어도 그대로 두고 경고만 낸다 |
| `cluster import-recipients show --out FILE` | 이 클러스터를 가져오기에 열고(닫혀 있으면 기록되는 변경, 새 epoch), 투표자들의 공개 봉인 키를 각자 키를 낼 때 서명한 보고와 함께 FILE에 쓰고 지문을 보인다. 옛 클러스터의 `cluster export`에 `--import-recipients FILE`과 `--import-recipients-fingerprint`로 주고, 두 쪽이 보이는 지문이 같은지 확인한다. 이미 열려 있으면 쓰지 않고 같은 투표자 목록을 다시 보인다(시스템 관리자) |
| `cluster import-recipients revoke` | 가져오기를 닫는다. 투표자는 그 epoch의 창이 열려 있는 동안에만 상자를 열므로 이 창을 위해 내보낸 번들은 더 가져올 수 없다. 가져오기가 끝났거나 파일이 새어 나갔을 수 있을 때 쓴다. 닫혀 있으면 아무것도 하지 않는다(시스템 관리자) |
| `cluster cli-policy` | 노드 자신의 키로 관리 명령을 내는 것을 막았는지 본다 |
| `cluster cli-policy block\|allow` | 막거나 푼다. 바꿀 때 등록된 사용자 승인 세션이 필요하다 |
| `cluster access-policy show` | access 토큰(refresh·외부 토큰 교환으로 받는 JWT)과 refresh 토큰의 수명, 기본값인지, 정책 revision |
| `cluster access-policy set [--access-token-lifetime D] [--refresh-token-lifetime D]` | 준 수명만 바꾼다. D는 초, 기간(`90m`, `24h`), 또는 `default`. access 5분–24시간(기본 1시간), refresh 1시간–30일(기본 1일), refresh는 access보다 짧을 수 없다(바꾼 뒤 결과로 검사). 새 값은 그 뒤에 내주는 토큰부터 쓰고, 이미 나간 토큰은 제 만료까지 간다.(시스템 관리자) |

- `status`는 연결한 노드가 마지막으로 적용한 상태다. quorum 읽기를 기다리지 않으므로 STALE 열을 먼저 본다.
- 리더에서 본 팔로워 행은 그 노드와 복제 연결이 살아 있고 이번 term의 report가 있으면 STALE이 아니다. 아무도 지켜보지 않는 노드는 report를 5분마다 보내므로 APPLIED 옆의 `(Ns ago)`가 2분을 넘을 수 있다.
- 클러스터에서 뺀 노드(`node remove`)는 ROLE에 `removed`·`retired`로 나오고, `waiting`이나 STALE로 세지 않는다. 기록만 남은 노드라 기다릴 대상이 아니다. `node list`도 같다.
- `reconnect`와 `compact`는 계획을 먼저 보여 준다. `--dry-run`은 계획만, `--no-wait`은 접수만 하고 나간다. 끊기면 `sfcli op show ID`.
- `compact --minimal`은 설정된 보존 개수보다 늘리지 않는다.
- `backup create`는 먼저 `cluster-backup` 작업(누가, 언제)을 클러스터에 기록하고, 그 작업으로 voter에게서 파일을 받는다. 접속한 노드가 voter가 아니면 리더에게 넘긴다. 백업 키는 이 컴퓨터를 떠나지 않는다.
- cron이나 systemd timer에서는 `SFC_NONINTERACTIVE=1`, `SFC_WALLET_PASSWORD_FILE`, `--backup-key-file`로 묻지 않고 돈다. 다 받고 확인한 뒤에만 `--out` 이름으로 바꾸므로 중간에 끊겨도 반쪽 파일이 남지 않는다.
- 백업 키와 백업 파일은 클러스터 밖에 둔다. 둘을 함께 가진 사람은 클러스터의 인증서 키와 저장한 자격 증명을 모두 열 수 있다.

자세한 동작은 [클러스터 백업](../reference/cluster-backup.md), [합의 로그 유지보수](../reference/raft-maintenance.md), [터널 재연결](../reference/tunnel-reconnect.md), [노드 관측](../reference/node-observations.md).

## 방화벽

`sfcli firewall`은 node.yaml `firewall.managed: true`인 모든 노드에 같이 걸리는 클러스터 방화벽이다. 기본 정책과 공통 규칙(ID `c1`, `c2`, …)을 Raft에 두고, 각 노드는 자기 규칙 아래에 이것을 적용한다. 시스템 관리자 명령이다. 자세한 동작: [노드 방화벽](../reference/node-firewall.md#클러스터-방화벽).

| 명령 | 하는 일 |
|---|---|
| `firewall show` | 클러스터 정책, revision, 규칙(필수 먼저) |
| `firewall allow\|deny tcp/PORT\|udp/PORT\|icmp\|any [--from PREFIX]... [--required] [--comment TEXT]` | 규칙 하나 추가. `--required`면 노드 규칙보다 먼저 판정해 어느 노드도 덮어쓸 수 없다 |
| `firewall update RULE [--action] [--match] [--from]... [--from-anywhere] [--required=true\|false] [--comment]` | 준 칸만 바꾼다 |
| `firewall remove RULE...` | 규칙 빼기 |
| `firewall policy return\|drop` | 정책을 따르는(`inherit`) 노드의 안 걸린 연결. `drop`이면 한 번 묻는다(`-y`로 넘김) |

```sh
sfcli firewall allow tcp/22 --from 192.168.1.0/24 --required --comment "로컬 망 SSH"
sfcli firewall deny tcp/2375 --required --comment "엔진 API 막기"
sfcli firewall policy drop
```

읽은 revision을 붙여 보내므로 그 사이 다른 사람이 바꿨으면 거절된다. 변경은 Raft 기록과 이벤트 `cluster-firewall-changed`로 남는다.

## 바깥 연결 허용 목록

`sfcli egress`는 테넌트 앱이 밖으로 나갈 수 있는 대상의 허용·금지 목록이다. 클러스터 목록과 테넌트마다의 목록이 있고, 앱 목록은 app.yaml `x-sfc.egress`에 둔다. 앱은 세 허용 목록 중 하나에 들고 어느 금지 목록에도 걸리지 않는 대상에만 나갈 수 있다. 목록이 모두 비어 있으면 모두 막힌다. 클러스터 목록은 시스템 관리자가, 테넌트 목록은 그 테넌트의 망 관리(`network`) 권한이 있는 사람이 바꾼다. 보기는 클러스터 목록은 로그인한 누구나, 테넌트 목록은 그 테넌트를 읽을 수 있는 사람이 한다.

| 명령 | 하는 일 |
|---|---|
| `egress show [--tenant T [--app A] \| --cluster \| --cluster-app NAME]` | 그 단계 목록, 물려받은 목록, 금지로 빠진 항목, revision. `--app`은 그 앱의 `x-sfc.egress` 목록과 위 단계 목록을 합친 결과(읽기만) |
| `egress allow add\|remove ENTRY... [--tenant T \| --cluster \| --cluster-app NAME]` | 허용 항목 더하기·빼기 |
| `egress deny add\|remove ENTRY... [--tenant T \| --cluster]` | 금지 항목 더하기·빼기. 금지는 어느 허용보다 앞선다 |

항목은 IPv4 주소(`9.9.9.9`), 범위(`1.1.1.0/24`, `0.0.0.0/0`은 공개 인터넷 전체), 도메인(`api.example.com`, `*.example.com`은 그 아래 이름 전부)이다. 범위(`0.0.0.0/0` 포함)는 클러스터·테넌트 목록에만 넣을 수 있다. 앱 목록(app.yaml `x-sfc.egress`, 단독 컨테이너 파일 포함)은 주소 하나와 도메인만 받고, 범위를 쓰면 배포가 `INVALID_FIELD`(`INVALID_ENTRY`)로 거절된다. 한 앱이나 단독 컨테이너만 공개 인터넷 전체로 내보내려면 그 테넌트 목록에 `0.0.0.0/0`을 넣거나(그 테넌트의 모든 앱이 열림), 앱 목록에 필요한 주소·도메인을 하나씩 적는다. 사설 대역은 클러스터 목록에만 넣을 수 있고, 시스템 대역·예약 대역·테넌트 망 대역은 어디에도 넣을 수 없다. 같은 단계나 윗 단계 금지가 다 덮는 허용 항목은 `ENTRY_DENIED`로 거절한다.

```sh
sfcli egress allow add api.example.com 1.1.1.0/24 --tenant shop
sfcli egress allow add api.anthropic.com --cluster-app web
sfcli egress deny add *.ads.example --cluster
```

클러스터 앱(sfc-web, 이름 `web`, `sfc-web`도 받음)은 `--cluster-app NAME`으로 자기 허용 목록을 둔다. 목록이 비어 있으면 공개 주소가 모두 열리고(`show`에 `automatic`), 항목이 하나라도 있으면 그 주소·도메인만 열린다. 앱 목록과 같이 주소 하나와 도메인만 받고 사설 주소와 금지 목록은 받지 않는다. 클러스터 금지 목록은 걸리고 클러스터 허용 목록은 걸리지 않는다. 시스템 관리자가 바꾼다. 도메인은 클러스터 단계 upstream DNS로 sfcd가 풀어 연다.

읽은 revision을 붙여 더할·뺄 항목만 보내므로 그 사이 바뀌었으면 거절된다. 변경은 이벤트 `cluster-egress-changed`, `tenant-egress-changed`로 남는다. 목록은 테넌트 앱 컨테이너마다 노드 커널 규칙으로 걸리고, 도메인 항목은 노드의 도메인 캐시가 푼 주소를 연다.

## 내보내기 번들 확인

```
$ sfcli cluster import --check ./bundle
bundle b1: verified (digest 3f9a…)
snapshot index 9, taken at 100 (unix ms) 1970-01-01T00:00:00Z
  nodes      0
  domains    1
  secrets    1
  ...
1 item(s) carry a sealed secret; this check does not open them
```

번들이 매니페스트와 어긋나면(항목이 바뀌었거나 모르는 파일이 있으면) 오류로 끝나며 어떤 항목도 가져가지 않는다.
