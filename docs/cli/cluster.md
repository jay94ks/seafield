# sfcli cluster: 돌아가는 클러스터

클러스터 전체의 합의 상태와 노드 사이 연결을 보고 손본다. 이 컴퓨터의 접속 설정은 `sfcli context`가 맡는다.

| 명령 | 하는 일 |
|---|---|
| `cluster status` | 리더, term, 투표 멤버·quorum·응답 수, 노드별 역할·빌드 버전·적용 index·지연. 노드 버전이 섞여 있으면 "Versions are mixed: 0.1.0 ×2, 0.1.1 ×2" 한 줄을 더 보인다. 팔로워는 자기와 리더만 세므로, 접속한 노드가 리더가 아니면 context에 있는 리더 주소로 다시 묻는다. 리더 주소가 없거나 리더에 닿지 못하면 팔로워가 본 값을 그대로 보이고 그 이유를 한 줄 알린다(`--writes`는 오류로 끝난다)웹 데몬(sfwd)을 돌리는 노드는 `Web daemon <노드>: up (sfwd <버전>)` 또는 `absent since <시각>` 줄이 따로 나온다(모든 노드가 `member-web-daemon-v1`을 가진 뒤).(시스템 관리자) |
| `cluster upgrade status` | 업그레이드 중 확인용. 접속한 노드와 그 빌드, 버전이 섞였는지, 클러스터 전체가 지금 쓸 수 있는 기능(모든 노드의 교집합), 노드별 빌드·기능과 다른 노드보다 모자란 기능(`lacks`)을 보인다. 아직 보고가 없는 노드는 모자라다고 하지 않는다. `-o json` 지원(시스템 관리자) |
| `cluster status --writes` | 리더가 지금 term에 Raft 로그에 쓴 항목 수를 종류별로 보여 준다. 가만히 있는 클러스터는 늘지 않아야 한다. 리더만 세므로, 접속한 노드가 리더가 아니면 context에 있는 리더 주소로 다시 묻는다(시스템 관리자) |
| `cluster mesh [--node NODE] [--all]` | 노드 사이 링크 상태. 기본은 테넌트가 쓰는 노드만 |
| `cluster reconnect NODE PEER` | `mesh`에서 끊긴 NODE→PEER 링크를 다시 맺고 끝날 때까지 따라간다(시스템 관리자) |
| `cluster compact [--nodes a,b] [--minimal [--retain N]] [--parallel]` | 노드의 복제 로그를 snapshot으로 줄인다. 기본은 투표 멤버를 하나씩, 리더는 마지막(시스템 관리자) |
| `cluster backup create --out FILE (--backup-key-file F \| --backup-password-file F)` | 클러스터 상태와 마스터 키를 암호화한 파일 하나로 받는다(시스템 관리자). 키 파일이나 비밀번호 파일을 주지 않으면 터미널에서 비밀번호를 두 번 묻는다 |
| `cluster backup verify FILE (--backup-key-file F \| --backup-password-file F)` | 노드 없이 백업 파일을 끝까지 풀어 서명·snapshot·마스터 키를 확인한다 |
| `cluster backup keygen --out F` | 새 백업 키 파일(32바이트, hex, mode 0600)을 만든다 |
| `cluster export --out DIR --import-key KEY --import-key-fingerprint FP` · `cluster export --out DIR --import-recipients FILE --import-recipients-fingerprint FP` · `cluster export --check` | 옛 클러스터(0.1.2.44)의 운영 데이터를 새 클러스터가 재등록(adopt)할 번들 디렉터리로 내보낸다(시스템 관리자). 클러스터에는 아무것도 쓰지 않고, 스냅샷은 메모리에서만 읽는다. 비밀 값과 인증서 키는 새 클러스터의 가져오기 키로만 열리는 봉투로 나가며 평문은 번들·디스크·로그에 없다. `--import-key`는 새 클러스터가 더는 내주지 않는 옛 단일 키 방식이며 새 클러스터로 옮길 때는 `--import-recipients`를 쓴다. 가져오기 키와 지문이 맞지 않으면 읽기 전에 거절한다. `--import-recipients`(새 클러스터의 `cluster import-recipients show --out FILE`이 내주는 파일)는 새 클러스터의 투표 노드 목록 파일을 받아 값마다 투표 노드별 봉투(각자의 봉인 키로만 열리고 가져오기 창에 묶임)를 만든다. 파일의 서명과 지문이 맞지 않으면 어느 부분인지 밝히지 않고 거절하며, `--import-key`와 함께 쓸 수 없다. 내보내는 동안 무언가 바뀌면 아무것도 쓰지 않고 실패한다(다시 실행). `--check`는 아무것도 쓰지 않고 종류별 개수를 찍으며 봉인과 1:1 다시 읽기 확인까지 끝까지 돌린다(`--import-key`가 없으면 메모리에서 만든 일회용 키로 봉인하고 버린다. 새 클러스터가 아직 없어도 미리 시험할 수 있다), 첫 거절에서 멈추지 않고 거절되는 항목을 모두 `refused:` 줄로, 버려지거나 주의가 붙는 항목(독립 컨테이너 기록, overlay가 붙은 앱)을 `note:` 줄로 찍는다. 아직 읽지 못하는 종류가 있는 빌드는 시작 전에 거절한다. 앱은 제출 문서와 overlay·로컬 서비스 문서를 함께 싣고, 원본 문서가 없는 앱은 선언 전체를 잃으므로 이름으로 거절한다. 배포 ID가 앱 이름과 다르면 그 ID를, 지속 배포(CD)를 쓰는 앱이면 정책·일시정지·승인자도 함께 싣는다. 클러스터 이미지 저장소는 내보내지 않으므로, 저장소에 registry가 가리키는 blob이 남았거나 병합이 켜져 있거나 저장소를 읽을 수 없는 서버는 서버와 registry 이름을 적어 거절한다. 병합을 끄고(`node image-merge set NODE off`) 그 registry를 멈춰 blob을 되채운 뒤(`node image-merge blobs NODE`로 확인) 다시 켜고 내보낸다 |
| `cluster exportable [on\|off]` | 클러스터를 내보낼 수 있는지(`seal-export`·`snapshot-export`·`cluster export`)를 보이거나 바꾼다. 기본 off이고 off이면 내보내기는 `export-disabled`로 거절된다. 내보내는 동안만 켜고 끝나면 바로 끈다. 모든 노드가 `member-exportable-v1`을 가진 뒤에만 바꿀 수 있고, 바꿀 때마다 이벤트 `exportable-changed`가 남는다.(시스템 관리자) |
| `cluster vps-create-timeout [분\|default]` | VPS 만들기를 기다리는 시간을 보이거나 바꾼다. 기본 10분, 1~1440분. 이 시간 안에 공인 IP를 가진 실행 상태가 되지 않은 서버는 실패로 보고 지우고, 만들기 응답을 잃은 서버의 삭제도 같은 시간만큼 기다린다. 모든 노드가 `member-vps-create-timeout-v1`을 가진 뒤에만 바꿀 수 있고, 바꿀 때마다 이벤트 `vps-create-timeout-changed`가 남는다.(시스템 관리자) |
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

