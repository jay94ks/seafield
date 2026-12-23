# 운영 설명서

이미 Seafield Cluster를 쓰기로 정한 운영자가 노드를 설치하고, 버전을 올리고, 백업하고, 장애에서 되살리는 방법이다. 처음 클러스터를 만드는 자세한 단계는 [클러스터 시작하기](../ko/start/cluster.md)에 있고, 여기서는 운영에 필요한 순서와 판단 기준을 모은다.

| 항목 | 내용 |
| --- | --- |
| 지원 OS | Linux만. 공식 지원은 Ubuntu LTS 24.04와 26.04이고, 중간 릴리스(예: 26.10)는 지원하지 않는다 |
| 설치 방법 | GitHub Releases의 deb(이 설명서의 기준). tar.gz도 함께 나온다([설치 패키지](../../packaging/README.md)) |
| 관리 PC | `sfcli`만 설치한다. Windows PC는 WSL의 Ubuntu에 설치한다 |
| 컨테이너 엔진 | `sfcd` 패키지에 든 Seafield Engine(`sfed`)을 쓴다. Docker는 필요 없다 |

앱을 만들고 올리는 방법은 [앱 사용 설명서](apps.md), 명령마다의 쓰임은 [명령어별 사용 방법](commands.md)에 따로 있다.

읽는 순서: 처음이면 1(설치)부터, 새 릴리스가 나오면 2(업그레이드), 운영을 시작하면 바로 3(백업·복구)의 운영 지침, 공인 IP로 앱을 열려면 4, 문제가 생기면 5를 본다.

## 1. 설치

노드 하나는 deb 세 개(`sfcli`, `sfcd`, 웹을 띄울 노드만 `sfc-web-image`)를 설치하고, `node.yaml`을 쓰고, `init` 또는 `join`을 한 뒤 서비스를 켜면 된다. 패키지는 서비스를 켜지도, 설정을 만들지도 않는다.

### 1.1 준비

| 항목 | 요구 |
| --- | --- |
| OS·커널 | Ubuntu 24.04 또는 26.04 LTS. 커널 6.5 이상, cgroup v2 (두 버전의 기본 커널이 만족한다) |
| 노드 사이 | UDP 7443(node.yaml `listen`의 포트)을 양방향으로 연다. SFCP는 QUIC다 |
| 시계 | 모든 노드와 관리 PC를 NTP로 맞춘다. 허용 시차는 기본 60초다(5.3절) |
| 권한 | 설치·`init`·`join`은 root로 한다. 데몬도 root로 돈다 |
| 메모리 | 1GB RAM 노드는 swap을 더한다(예: swap 4GB) |

### 1.2 받기와 서명 확인

GitHub Releases(jay94ks/seafield)에서 deb와 `SHA256SUMS`, `SHA256SUMS.sig`를 같은 디렉터리에 받는다. 노드에는 Go가 없으므로 `openssl`(3.0 이상)로 서명을 확인한다. 공식 릴리스 공개 키는 `74217e280459642c3d18ff6bc66e1f09a04797681cbf4c39131bd6b1df55aa7c`(hex)이다.

```sh
unhex() { python3 -c 'import sys,binascii;sys.stdout.buffer.write(binascii.unhexlify(sys.stdin.read().strip()))'; }
printf '302a300506032b6570032100%s' 74217e280459642c3d18ff6bc66e1f09a04797681cbf4c39131bd6b1df55aa7c | unhex > release.der
unhex < SHA256SUMS.sig > SHA256SUMS.sig.bin
openssl pkeyutl -verify -pubin -keyform DER -inkey release.der -rawin -in SHA256SUMS -sigfile SHA256SUMS.sig.bin
sha256sum --ignore-missing -c SHA256SUMS
```

`Signature Verified Successfully`와 각 파일의 `OK`가 나와야 설치한다.

### 1.3 패키지 설치

```sh
sudo apt install ./sfcli_0.1.0_amd64.deb ./sfcd_0.1.0_amd64.deb
sudo apt install ./sfc-web-image_0.1.0_amd64.deb   # 웹 UI(sfc-web)를 띄울 노드만
```

관리 PC에는 `sfcli`만 설치한다. 설치하면 다음이 놓인다.

| 무엇 | 경로 |
| --- | --- |
| CLI | `/usr/bin/sfcli` |
| 데몬과 엔진(sfcd, sfed, 전용 containerd·runc) | `/usr/lib/sfc/bin/`, `/usr/bin/sfcd`는 링크 |
| systemd 유닛 | `sfcd.service`, `sfed.service` (꺼진 채) |
| node.yaml 예시 | `/usr/share/doc/sfcd/examples/` |
| 웹 이미지 | `/usr/lib/sfc/images/sfc-web/` (릴리스 키로 서명됨) |
| 운영자가 만드는 곳 | `/etc/sfc/`(설정·신원), `/var/lib/sfc/`(클러스터 상태), `/var/lib/sfe/`(엔진 상태) |

- 패키지는 Docker, 시스템 containerd·runc에 의존하지 않고, 다른 패키지를 지우지도 새로 깔지도 않는다. 호스팅이 지키라는 기본 패키지(`iproute2`, `isc-dhcp*`, `initscripts`, `systemd-resolved`, `dhcpcd-base`, `systemd-networkd`)를 건드리지 않는다. 이 설명서의 어떤 절차도 `apt autoremove`를 쓰지 않는다.
- Docker를 따로 설치해도 소켓·상태·bridge 이름이 겹치지 않게 만들었지만, 함께 쓰는 환경은 시험하지 않는다. 생기는 문제는 운영자가 감수한다. Seafield 컨테이너는 `docker ps`에 보이지 않는다.
- 손으로 설치한 노드(`/usr/local`)를 deb로 옮길 때는 [migrate-to-deb.sh](../../packaging/migrate-to-deb.sh)를 쓴다. 신원과 상태는 그대로 두고 컨테이너는 계속 돈다.

### 1.4 첫 노드와 가입

순서는 [클러스터 시작하기](../ko/start/cluster.md) 1·2절과 같다. 요약하면 다음과 같다.

1. 첫 노드: `sfcli identity create /etc/sfc/admin-identity`로 관리자 키를 만들고, `/etc/sfc/node.yaml`을 쓴다. node.yaml에 `containers`, `ingress`, `cluster_apps.web` 가운데 하나라도 켰으면 엔진을 먼저 켠다: `sudo systemctl enable --now sfed`. `check`·`init`·`join`은 엔진에 닿지 못하면 멈춘다. 그다음 `sfcd --config /etc/sfc/node.yaml check`, `sfcd ... init --admin-public-key <HEX> --request-id init-<노드>`를 한다. 출력의 `cluster`, `node_key`를 보관한다.
2. 서비스를 켠다: `sudo systemctl enable --now sfed sfcd`. `init`과 `join`은 끝나는 명령이라 서비스로 돌리지 않는다.
3. 관리 CLI: `sfcli key import`, `sfcli context add`, `sfcli enroll admin`, `sfcli login`.
4. 다른 노드: 그 노드에서 `sfcli identity create /var/lib/sfc/identity` → 관리 CLI에서 `sfcli node add`·`node invite` → 그 노드에서 (엔진을 쓰는 노드면 `systemctl enable --now sfed` 먼저) `sfcd join` → `systemctl enable --now sfed sfcd` → `sfcli node promote`(투표 멤버로 쓸 때).

투표 멤버는 3대(또는 그 이상의 홀수)를 권한다. quorum은 `floor(voters/2)+1`이다. 4 voter도 견디는 장애는 1대로 3 voter와 같다.

노드 설정 가운데 운영에 자주 쓰는 칸:

| 칸 | 뜻 |
| --- | --- |
| `listen` | 다른 노드가 닿는 이 노드의 주소:포트 |
| `bind` | `listen` 주소가 서버에 없을 때(NAT 뒤 공인 IP) 실제로 열 주소. 없으면 30초 기다린 뒤 모든 인터페이스에 연다 |
| `dial` | `false`면 다른 노드로 접속하지 않고 들어온 연결만 쓴다(4절의 공인 노드) |
| `containers.enabled` | 앱 컨테이너를 돌리는 노드 |
| `ingress.enabled` | 인그레스 게이트웨이를 여는 노드. 앱의 인그레스 줄이 이 노드를 쓰려면 게이트웨이를 클러스터에도 둔다(4.1의 `ingress gateways set`) |
| `cluster_apps.web.enabled` | 이 노드에서 sfc-web을 돌린다. 클러스터에 한 노드만 |
| `firewall.enabled`, `firewall.open` | sfcd가 이 노드의 들어오는 방화벽을 다룬다(1.5) |
| `diagnostics` | debug 로그와 깊은 진단(5.2) |

### 1.5 방화벽

두 방법 가운데 하나를 고른다.

- **운영자가 관리:** node.yaml에 `firewall` 블록을 두지 않는다. sfcd는 iptables를 건드리지 않는다. 운영자는 SFCP UDP 7443과, 인그레스 노드면 그 수신 포트(보통 TCP 80·443, HTTP/3면 UDP 443)를 연다.
- **sfcd가 관리:** `firewall.enabled: true`. sfcd가 `filter` 테이블에 `SFC-INPUT` 체인을 만들어 `INPUT` 맨 위에 걸고, SFCP 포트·인그레스 포트·`firewall.open`(기본 `tcp/22`)을 늘 연다. 규칙은 `sfcli node firewall`(노드 하나)과 `sfcli firewall`(모든 노드 공통)로 다룬다. 운영자의 기존 iptables 규칙은 지우지 않는다. 자세한 동작은 [노드 방화벽](../reference/node-firewall.md).

```yaml
firewall:
  enabled: true
  open:
    - tcp/22 from 192.168.1.0/24   # SSH는 로컬 망에서만
```

iptables-legacy 노드에서는 sfcd 관리가 거절된다. Ubuntu 24.04·26.04 기본인 iptables-nft를 쓴다. VPS의 SSH를 공인 IP로 관리한다면 `from` 없이 연다. 정책을 `drop`으로 바꾸기 전에 `sfcli node firewall show`로 필요한 포트가 열렸는지 본다.

### 1.6 DHCP 주소

부팅 직후 DHCP가 아직 `listen` 주소를 붙이지 않았으면 sfcd는 그 주소가 붙을 때까지 기다렸다가 연다. 따로 대기 설정(drop-in)은 필요 없다. 그래도 노드 주소는 공유기에서 고정 할당(DHCP 예약)해 둔다. 주소가 바뀌면 5.4의 주소 바꾸기 절차가 필요하다.

### 1.7 제거

`sudo apt remove sfcd`는 sfcd를 멈추고 `sfcd engine-stop`으로 그 노드의 컨테이너와 엔진을 멈춘다. `purge`도 `/etc/sfc`, `/var/lib/sfc`, `/etc/sfe`, `/var/lib/sfe`는 지우지 않는다. 클러스터 상태와 신원이 들어 있어서 지우면 되돌릴 수 없기 때문이다. 노드를 클러스터에서 먼저 뺀 뒤(`sfcli node drain`·`node remove`) 운영자가 직접 지운다.

## 2. 업그레이드

같은 major 안의 업그레이드(예: 0.1.0 → 0.1.1, 0.1.9 → 0.2.0)는 클러스터를 다시 만들지 않고 노드를 한 대씩 바꾼다. 버전이 섞인 동안에도 클러스터는 그대로 동작한다. major가 다른 노드끼리는 연결하지 않으므로, major 업그레이드는 그 릴리스 설명을 따른다. 기능 집합의 app/compat 버전이 다른 빌드(예: 0.1.x와 0.2)도 같은 클러스터에 두지 않는다. 그 노드는 시작·복원·가입을 모두 거절당하고, 운영 데이터는 export해 새 클러스터에 다시 등록한다. 동작의 자세한 설명은 [업그레이드](upgrade.md).

### 2.1 기능과 버전

- 새 빌드가 더한 동작은 기능(예: `network-transit-v1`)으로 알린다. 클러스터는 모든 노드가 가진 기능만 쓴다. 그래서 마지막 노드를 바꿀 때까지 새 기능은 쓰이지 않는다. 꺼진 노드도 셈에 들어간다.
- 릴리스마다 `FEATURES.md`(기능 집합의 변화)가 함께 나온다. 업그레이드 전에 새 기능이 있는지 본다.

### 2.2 절차

1. `sfcli cluster status`로 리더가 있고 투표 멤버가 모두 응답하는지 본다.
2. 새 기능이 있는 릴리스면 백업을 받는다: `sfcli cluster backup create --out cluster-before-0.1.1.sfcbak --backup-key-file backup.key`.
3. 노드마다 새 deb의 sfcd로 미리 돌려 본다(dry run). 저장된 상태의 사본을 새 빌드로 읽어 보며, 노드는 그대로 돌아도 되고 아무것도 바뀌지 않는다.

   ```sh
   dpkg-deb -x sfcd_0.1.1_amd64.deb /tmp/sfcd-0.1.1
   sudo /tmp/sfcd-0.1.1/usr/lib/sfc/bin/sfcd --config /etc/sfc/node.yaml upgrade-dry-run
   ```

   `can start on …`이면 진행하고, `would not start on …`이면 그 빌드를 설치하지 않고 릴리스 문제로 알린다. 도는 중 복사한 사본은 드물게 깨질 수 있으니, 실패하면 그 노드의 sfcd를 멈추고 한 번 더 돌려 확인한다.
4. 노드 한 대씩 설치한다. 리더는 마지막에 바꾼다(`cluster status`의 Leader).

   ```sh
   sudo apt install ./sfcli_0.1.1_amd64.deb ./sfcd_0.1.1_amd64.deb [./sfc-web-image_0.1.1_amd64.deb]
   ```

   패키지는 돌고 있던 `sfed`·`sfcd`만 다시 시작한다. 엔진이 다시 시작하는 동안에도 컨테이너는 계속 돈다(live-restore). 리더인 sfcd는 멈출 때 다른 투표 멤버에게 리더를 넘기므로(최대 10초) 쓰기가 오래 멈추지 않는다.
5. `sfcli node show <노드>`가 새 버전과 Ready를 보이면 다음 노드로 간다. 진행 중에는 `sfcli cluster upgrade status`로 노드별 버전·기능과 모자란 기능(`LACKS`)을 본다.
6. 모든 노드를 바꾼 뒤 `cluster upgrade status`에 섞인 버전 줄이 없고 `LACKS`가 모두 `-`인지 본다. 관리 PC의 `sfcli`도 같은 버전으로 올린다.

- `sfc-web-image`만 올려도 sfcd를 다시 시작하지 않는다. sfcd가 묶음 digest가 바뀐 것을 보고 웹 컨테이너를 다시 만든다.
- apt 뒤 needrestart가 sfed·sfcd를 스스로 다시 시작하지 않게 막아 두었다. sfed를 다시 시작하면 그 노드의 모든 컨테이너가 멈추기 때문이다. 라이브러리 업그레이드 뒤에는 운영자가 때를 골라 `systemctl restart sfed sfcd`를 한다.

### 2.3 되돌리기

새 기능이 있는 릴리스는 마지막 노드를 바꾸면 클러스터가 그 기능을 쓰기 시작한다. 그 기능을 쓴 기록이 하나라도 남으면 옛 빌드로 돌아갈 수 없다(옛 빌드는 그런 기록을 만나면 멈춘다).

- 되돌릴 수 있는 때는 옛 빌드 노드가 하나라도 남아 있는 동안이다. 걱정되면 한 대만 바꾼 채 써 보고 나머지를 바꾼다.
- 새 기능이 없는 릴리스는 언제든 옛 deb를 다시 설치해 되돌릴 수 있다.
- 새로 가입하는 노드는 지금 클러스터와 같거나 더 새로운 빌드로 설치한다. 클러스터가 쓰는 기능을 모르는 빌드는 가입이 거절된다(`version`). 백업 복원도 같다.

## 3. 백업·복구

클러스터 상태는 Raft로 모든 투표 멤버에 복제되므로, 노드 하나를 잃는 것은 복구 절차가 필요 없다. 복구 절차가 필요한 것은 투표 멤버의 과반이나 전부가 **돌아오지 않을 때**뿐이다. 정전이나 재부팅처럼 잠시 멈춘 것은 노드가 돌아오면 그대로 이어지므로 아무것도 하지 않는다.

### 3.1 무엇을 백업하나

| 무엇 | 방법 | 어디에 두나 |
| --- | --- | --- |
| 클러스터 상태 + 마스터 키 | `sfcli cluster backup create` (암호화된 `.sfcbak` 하나) | 클러스터 밖 두 곳(관리 PC와 오프라인 사본) |
| 백업 키 | `sfcli cluster backup keygen --out backup.key` | 백업 파일과 다른 곳. 둘을 함께 가진 사람은 인증서 키와 저장된 자격 증명을 모두 열 수 있다 |
| 내장 registry 이미지 | `sfcli registry export NAME --out FILE` (OCI tar) | 클러스터 밖 |
| 볼륨 데이터 | `sfcli volume backup`은 같은 노드에 사본을 둔다. 노드를 없애기 전에 `volume move`나 `volume files get`으로 옮긴다 | 운영자가 정한다 |
| sfc-web 봉인 키 파일(node.yaml `cluster_apps.web.seal`) | 처음 만들 때 사본을 둔다. 없으면 웹 자동 백업을 열 수 없다 | 클러스터 밖 |
| 관리자 wallet(`~/.sfc/wallet.bin`)과 비밀번호 | 관리 PC 백업 | 복구한 클러스터에 로그인할 때 필요 |

클러스터 백업에는 노드 신원 키, 노드 로컬 기록, 볼륨, 컨테이너 엔진 상태(이미지·컨테이너·로그), registry blob, sfc-web 데이터가 들어가지 않는다.

**노드의 `/var/lib/sfc`를 파일 단위로 백업해서 되돌리지 않는다.** 클러스터는 그 사이 앞으로 갔기 때문에 옛 기록으로 되돌린 노드는 실제 컨테이너·볼륨과 어긋난다. 노드를 잃으면 새 신원으로 다시 가입한다.

### 3.2 정기 백업

클러스터가 스스로 주기 백업을 하지는 않는다. 운영자가 systemd timer나 cron으로 부른다. 권장 주기는 매주, 그리고 구성원·테넌트·인증서를 바꾼 뒤다. 묻지 않고 돌게 하려면 환경 변수 두 개와 키 파일을 쓴다.

```ini
# /etc/systemd/system/sfc-backup.service (관리 PC, 관리 계정 admin)
[Service]
Type=oneshot
User=admin
Environment=SFC_NONINTERACTIVE=1
Environment=SFC_WALLET_PASSWORD_FILE=/home/admin/.sfc/pw
ExecStart=/bin/sh -c 'sfcli cluster backup create --out /srv/sfc-backup/cluster-$(date +%%Y%%m%%d).sfcbak --backup-key-file /home/admin/.sfc/backup.key'

# /etc/systemd/system/sfc-backup.timer
[Timer]
OnCalendar=weekly
Persistent=true
[Install]
WantedBy=timers.target
```

- 비밀번호 파일과 키 파일은 mode 0600이다.
- 받은 파일은 끝까지 확인한 뒤에만 `--out` 이름으로 바뀌므로, 끊겨도 반쪽 파일이 남지 않는다. 보관 전에 가끔 `sfcli cluster backup verify FILE --backup-key-file backup.key`로 연다.
- 백업은 시스템 관리자만 받을 수 있다. 계정이나 자격의 허용 동작 목록을 정해 두었다면 `cluster-backup`을 넣는다.
- 클러스터 버전을 올린 뒤에는 새 백업을 받는다. 새 기능을 쓰기 시작한 클러스터의 백업은 그 기능을 모르는 빌드로 복원할 수 없다.

자세한 동작: [클러스터 백업](../reference/cluster-backup.md).

### 3.3 상황별 복구

| 상황 | 쓸 절차 |
| --- | --- |
| 노드 하나를 잃음, 과반은 남음 | `sfcli node remove --force NODE`로 빼고, 새 머신을 **새 이름·새 신원**으로 `add`·`invite`·`join`·`promote`한다. 그 노드의 볼륨은 잃는다 |
| 투표 멤버 과반을 영구히 잃음 | 남은 투표 멤버에서 `sfcd recover` (3.4) |
| 투표 멤버를 모두 잃음 | 새 노드에서 `sfcd restore` (3.5) |
| 잘못 바꾼 상태를 예전 시점으로 | 지원하지 않는다. 각 기능의 되돌리기(앱 버전 등)를 쓴다 |

### 3.4 정족수 복구 (`sfcd recover`)

남은 투표 멤버 **각각**에서, **같은 `--voters` 목록과 같은 `--request-id`**로 실행한다.

```sh
sudo systemctl stop sfcd
sudo sfcd --config /etc/sfc/node.yaml recover --voters node-a --request-id recover-20261207
sudo systemctl start sfcd
```

1. 명령이 로컬 Raft 구성, 마지막 log index, 복구 뒤 voter, 잃을 노드를 보여 준다. 마지막 log index를 입력해 확인한다(묻지 않는 실행은 `--confirm-index N`).
2. 다음 `sfcd` 시작 때 계획이 실행되고, 목록에 없는 노드는 `retired`가 된다. 따로 `node remove --force`를 할 필요가 없다.
3. 클러스터가 다시 쓰기를 받으면 새 노드를 평소대로 가입시킨다.

- 다른 목록으로 두 노드에서 돌리면 클러스터가 둘로 갈라진다.
- 잃었다던 노드가 돌아와도 그대로 켜지 않는다. 옛 기록으로 과반을 이루면 옛 구성으로 따로 돈다. **켜기 전에** `/var/lib/sfc`를 지우고 새 이름으로 다시 가입한다.

자세한 동작: [정족수 복구](../reference/quorum-recovery.md).

### 3.5 전체 복구 (`sfcd restore`)

새 노드 한 대에서, sfcd를 켜기 전에 한 번 실행한다.

```sh
sudo sfcd --config /etc/sfc/node.yaml restore --backup cluster-20261207.sfcbak --backup-key-file backup.key --request-id restore-1
sudo systemctl enable --now sfed sfcd
sfcli context trust CONTEXT sfcp://<새 노드>:7443 --key <새 노드 키>
sfcli login
```

- node.yaml의 `id`는 백업에 없는 **새 이름**이어야 한다. `listen`은 옛 노드 주소여도 된다. `data`는 비어 있어야 한다.
- 명령은 클러스터 ID와 잃을 노드 목록을 보여 주고 클러스터 ID 앞 8자리를 입력받는다(묻지 않는 실행은 `--confirm-cluster XXXXXXXX`).
- 이 노드 혼자 리더가 되어 시작한다. 관리자는 같은 wallet으로 다시 로그인하고, 다른 노드는 새로 가입시킨다. 앱은 가입한 노드에 배치 규칙대로 다시 놓이고, 이미지는 그때 다시 받는다. 내장 registry 이미지는 `sfcli registry import`로 다시 올린다.
- 백업 뒤에 바뀐 상태와 노드와 함께 잃은 볼륨은 돌아오지 않는다.
- 옛 노드를 옛 상태로 다시 켜지 않는다. 같은 백업은 한 노드에서만 복원한다.

자세한 동작: [전체 복구](../reference/cluster-restore.md).

## 4. 공인 ingress 노드

NAT 뒤의 노드들에서 도는 앱을 인터넷에 열려면, 공인 IP를 가진 서버(예: VPS)를 투표하지 않는 멤버로 가입시켜 인그레스 게이트웨이로 쓴다. 정족수는 내부 노드들로 유지한다.

### 4.1 가입

공인 노드의 node.yaml은 다른 노드로 접속하지 않고(`dial: false`) 들어온 연결만 양방향으로 쓴다. 내부 노드들이 먼저 접속해 오므로, 공인 노드가 내부 노드의 사설 주소로 닿을 필요가 없다.

```yaml
version: 1
id: vps1
data: /var/lib/sfc
listen: "203.0.113.10:7443"   # 내부 노드가 닿는 공인 주소
dial: false
containers:
  enabled: false
ingress:
  enabled: true
  gateways:
    external:
      enabled: true
      addresses: [203.0.113.10]
      ports: [80, 443]
      listeners:
        - {id: public-http, address: "203.0.113.10:80"}
        - {id: public-https, address: "203.0.113.10:443", tls: true, http3: true}
firewall:
  enabled: true                  # SSH(tcp/22)는 기본으로 열린다
```

- 공인 IP가 인터페이스에 없고 NAT로 들어오는 VPS라면 `bind`에 실제로 열 사설 주소를 쓴다. 쓰지 않으면 30초 뒤 모든 인터페이스에 연다.
- 가입 순서는 1.4와 같다(`node add` → `invite` → `sfcd join` → `enable --now`). `promote`는 하지 않는다. `node list --all`에서 MEMBER `ready`, VOTER `no`면 끝이다.
- 앱 배포는 클러스터에 둔 게이트웨이 설정을 본다. node.yaml의 `gateways`만으로는 `sfcli ingress gateways show vps1`이 `From: file`로 보이고, 그 노드를 적은 앱 인그레스 줄은 `INGRESS_GATEWAY_REQUIRED`로 거절된다. 같은 내용을 클러스터에 둔다: node.yaml의 `gateways` 블록을 `version: 1`과 함께 `gateways.yaml`로 저장하고 `sfcli ingress gateways set vps1 -f gateways.yaml`.
- 그 노드를 거쳐 로그인해도 된다. 투표하지 않는 노드는 개인 키 로그인을 리더에게 넘기고, CLI는 세션을 발급한 노드를 trust에 더한다.
- 1GB RAM VPS는 swap을 더한다. 호스팅이 지키라는 기본 패키지는 지우지 않는다(1.3).

게이트웨이 설정의 규칙은 [공유 HTTP 게이트웨이](../reference/ingress-gateways.md).

### 4.2 도메인과 인증서

1. 도메인의 DNS A 레코드를 공인 노드 주소로 둔다.
2. 도메인을 인그레스 트리에 더한다(시스템 관리자).

   ```sh
   sfcli ingress domain add example.com                 # 클러스터 도메인
   sfcli ingress domain add shop.example --owner shop   # 테넌트 shop의 도메인
   ```

   클러스터 도메인 아래 host는 테넌트가 `sfcli ingress domain request HOST`로 요청하고 시스템 관리자가 `sfcli ingress domain approve HOST`로 승인해야 서비스된다. 도메인 주인은 `sfcli ingress domain assign DOMAIN --owner T` 또는 `--cluster`로 바꾼다.
3. 인증서를 둔다. 손으로 받은 인증서는 `sfcli certificate import --chain chain.pem --key key.pem`으로 올린다. Let's Encrypt를 쓰려면 `sfcli provider account add le --vendor letsencrypt --features acme --email EMAIL --agree-tos`로 계정을 연결하고, sfc-web의 인증서 화면에서 발급한다. sfc-web이 ACME HTTP-01 응답기를 스스로 등록하려면 웹의 설정 › 자동 작업 계정이 먼저 있어야 한다.

### 4.3 앱 연결

- 앱은 app.yaml의 `x-sfc.ingress` 줄로 연결한다. 배포하면 트리에 자동 slot이 생긴다. 줄의 host는 트리에 더한 도메인 아래여야 한다.
- 손으로 연결할 때는 `sfcli ingress slot add shop.example.com/ --target app/shop/web:8080`처럼 slot을 더한다. sfc-web은 `--target cluster-app/web`이다.
- 평문 80을 443으로 보내려면 `sfcli ingress port set HOST:80 --upgrade`.
- 특정 노드에서만 열려면 `sfcli ingress placement set ADDR --on vps1:external`. TLS 키도 그 노드에만 간다.
- 상태는 `sfcli ingress tree`로 본다. 들어가지 못한 앱 줄은 표 아래에 `INGRESS_*` 코드와 이유가 나온다.

명령 전체는 [sfcli ingress](../cli/ingress.md), [sfcli domain](../cli/domain.md).

### 4.4 sfc-web을 인그레스 뒤로 옮기기

처음에는 node.yaml `cluster_apps.web.port`(예: 8080)로 sfc-web을 그 노드 주소의 평문 HTTP로 연다. 도메인과 인증서가 준비되면 `slot add admin.example.com/ --target cluster-app/web`으로 연결하고, HTTPS로 열리는 것을 확인한 뒤 node.yaml에서 `port`를 지우고 sfcd를 다시 시작한다. 관리 화면은 `sfcli ingress placement set`이나 로컬 게이트웨이(`local`)로 범위를 좁히는 것을 권한다.

## 5. 문제 해결

먼저 `sfcli cluster status`(리더, 투표 멤버 응답, 지연)와 `sfcli node list --all`(노드 상태)을 본다. 그래도 원인이 안 보이면 아래 표를 보고, 그다음 5.2의 진단을 모은다.

### 5.1 증상별

| 보이는 것 | 뜻과 할 일 |
| --- | --- |
| `clock skew: this computer's clock is … behind the cluster's` 또는 거절 코드 `CLOCK_SKEW` | 이 컴퓨터나 노드의 시계가 허용 시차를 넘게 어긋났다. 그 기계의 NTP를 고친다(5.3) |
| sfcd 로그 `… Majors differ, so it is not connected` | 다른 major의 빌드를 설치했다. 같은 major의 deb로 바꾼다 |
| sfcd가 시작하지 않고 `this installation holds app/compat v1 state and this build is app/compat v2; compatibility is broken, …` | 이 상태 디렉터리는 다른 app/compat 버전의 빌드가 만들었다. 호환이 끊긴 업그레이드라 제자리에서 올리지 않는다. 옛 빌드로 운영 데이터를 export하고 새 클러스터에 다시 등록한다. 상태 디렉터리를 지우거나 새 `init`으로 덮지 않는다 |
| sfcd 로그 `SFCP peer … is app/compat vN; this node is app/compat vM. Compatibility is broken, so it is not connected` | 상대 노드의 app/compat 버전이 다르다. 한 클러스터에는 같은 버전의 노드만 가입하고 연결된다(양쪽에서 거절). 0.1.x 노드는 0.2 클러스터에 가입하지 못한다. 그 노드의 데이터를 export해 새 클러스터에 다시 등록한다 |
| 옛 빌드 노드가 `Raft entry uses a feature this build does not have`로 멈춤 | 클러스터가 이미 새 기능을 쓴다. 그 노드를 새 빌드로 올린다 |
| 요청이 `a cluster member does not have a feature this command uses`로 거절됨 | 아직 올리지 않은 노드가 있다. `sfcli cluster upgrade status`로 찾는다 |
| `sfcli node invite`가 서명한 노드 이름과 키 앞부분을 보이며 멈춤 | context가 그 노드를 모른다. 노드를 확인하고 `sfcli context trust`로 더한다 |
| `sfcd join`이 timeout 또는 `unavailable` | 초대·키·DB는 보존된다. 같은 초대로 다시 실행한다. 끝내 안 되면 `sfcli node remove`로 취소하고 다시 `add` 한다. 새 `init`으로 대신하지 않는다 |
| 모든 sfcli 명령이 `lstat … no such file` | `SFC_WALLET_PASSWORD_FILE`이 없는 파일을 가리킨다. 파일을 두거나 `unset`한다 |
| 명령이 종료 코드 4(결과 모름)로 끝남 | 새로 보내지 않는다. 출력된 작업 ID로 `sfcli op show ID`, `sfcli op resume ID` |
| `node show`의 클러스터 앱이 `starting`에 머물고 `Reason`이 있음 | `Reason`이 말하는 것(노드 주소, 한도, 시스템 망)을 채운다. 노드 한도는 `sfcli node quota set` |
| sfcd가 종료 코드 70으로 멈추고 다시 시작하지 않음 | 다시 시작해도 풀리지 않는 엔진·저장 실패다. `journalctl -u sfcd -u sfed`를 보고 상태 디렉터리를 지우지 않은 채 진단을 모은다 |
| `firewall`이 `apply-failed`이고 iptables-legacy를 말함 | `update-alternatives --set iptables /usr/sbin/iptables-nft`로 바꾸거나 `firewall.enabled`를 끈다 |
| `sfcli node firewall show` 맨 위에 `warning` | 다른 방화벽(ufw 등)이 컨테이너·TUN 전달 경로를 막을 수 있다. 같은 줄의 고치는 법을 따른다 |
| 노드가 다시 붙을 때 상대 로그에 `SFCP server failure … cause=admission purpose=5` 한 번 | 재접속 직후 첫 보고 하나가 거절된 것이다. 반복되지 않으면 무시한다 |
| 아무도 보지 않는 노드의 APPLIED 옆 `(Ns ago)`가 2분을 넘음 | 정상이다. 그런 노드는 5분마다 보고한다. STALE 열을 먼저 본다 |

### 5.2 진단 모으기

진단은 노드 단위다. 클러스터 전체 진단 명령은 없고, Raft에도 쓰지 않는다.

1. 읽을 계정에 권한을 준다. 시스템 관리자 자신도 받아야 한다: `sfcli diagnostics grant admin --all`.
2. 처음 수집: `sfcli node diagnostics NODE --dir ./diag-NODE`. 비밀 없는 진단 묶음과 그 노드가 답하는 inspect topic을 파일로 모은다. sfcd가 바쁜 것 같으면 `--cpu-profile 20s`를 더한다.
3. 그때그때 보기: `sfcli node inspect NODE status|refusals|events|problems|journal|waits`. 거절 이유는 `refusals`에 코드와 함께 남는다.
4. sfcd 로그: `sfcli logs --node NODE --sfcd`(메모리 ring), 노드에서는 `journalctl -u sfcd -u sfed`(info 이상). 클러스터 앱 로그는 `sfcli node logs NODE web`.
5. 더 깊이 볼 때만 그 노드 node.yaml에 아래를 넣고 `sudo systemctl reload sfcd`를 한다. 망 문제는 `inspect NODE net|nft|conntrack`으로 본다. 다 보면 블록을 지우고 다시 reload한다.

```yaml
diagnostics:
  enabled: true
  debug: [sfcp, network]   # 볼 기능만. all은 전부
  last: true               # sfcd가 죽어도 마지막 1MiB를 <data>/logs/sfcd-last.jsonl에 남김
```

조사를 위해 노드에 따로 도구를 설치하지 않는다. 필요한 것은 위 명령으로 읽힌다. 자세한 것은 [진단과 debug 로그](../reference/diagnostics.md).

### 5.3 시계 오차 허용

한 기계가 찍고 다른 기계가 검사하는 시각(로그인 세션 발급, 서명된 변경, 노드 보고)은 모두 클러스터의 허용 시차 하나로 검사한다. 기본값은 **60초**다.

- 60초인 이유: 경험상 1분이면 시계 차이뿐 아니라 트래픽이 몰릴 때 생기는 패킷 전달 지연까지 막는다.
- 넘으면 그 요청은 실패한다. 오류는 어느 쪽이 몇 초 앞섰는지 늦었는지와 클러스터의 허용값을 말한다. 클러스터는 시각을 보정하지 않으므로, 고치는 방법은 그 기계의 NTP를 맞추는 것이다.
- 시계를 제대로 맞출 수 없는 특수한 망(느리거나 끊기는 위성·폐쇄망 등)에 설치한 클러스터만 허용값을 바꾼다. 범위는 5초에서 300초다. 시스템 관리자 명령이며 웹 화면에는 이 설정이 없다.

```sh
sfcli cluster clock-skew        # 지금 허용값, 이 컴퓨터가 몇 초 앞섰는지/늦었는지
sfcli cluster clock-skew 90s    # 허용값 바꾸기 (5s~300s)
```

### 5.4 노드 주소가 바뀌었을 때

가입한 노드의 IP나 포트가 바뀌면 빼고 다시 넣지 않고 주소만 바꾼다. 이름·키·투표 여부·컨테이너는 그대로다.

```sh
# 옮긴 노드에서 (sfcd만 멈춘다. sfed는 켜 둔다)
sudo systemctl stop sfcd
sudo vi /etc/sfc/node.yaml                      # listen을 새 주소로
sudo sfcd --config /etc/sfc/node.yaml set-listen
# 관리 PC에서
sfcli node set-endpoint node-c 192.168.1.113:7443
# 옮긴 노드에서
sudo systemctl start sfcd
sfcli node show node-c                          # Endpoint가 새 주소, 단계 active
```

아직 가입하지 않은 노드(`invited`)는 `sfcli node add NODE --replace --endpoint … --public-key …`로 다시 등록한다. 자세한 것은 [가입한 노드의 주소 바꾸기](../reference/server-endpoint-move.md).
