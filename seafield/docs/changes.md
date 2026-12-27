# 바꾼 것·지운 것

업스트림 `docker-v29.10.1` 대비. 패치 번호는 [series](../series) 순서다.

| 패치 | 바뀐 것 | 업스트림과 다른 동작 |
|---|---|---|
| prune + 0001 | 외부 로그 드라이버 제거: awslogs, etwlogs, fluentd, gcplogs, gelf, journald, splunk, syslog | `--log-driver`로 이 이름을 주면 "plugin not found"로 거절. 남은 것은 `json-file`, `local` |
| prune + 0002 | Swarm 모드 없음. swarm·checkpoint·plugin API 라우터 제거 | `/swarm`, `/services`, `/nodes`, `/tasks`, `/secrets`, `/configs`, `/plugins`, `/containers/{id}/checkpoints`는 404. `info`의 Swarm은 항상 `inactive`. swarm 범위 네트워크·볼륨은 조회되지 않고 만들 수 없음 |
| 0003 | 수신은 unix 소켓만 | `-H tcp://…`, `fd://` 등은 시작 거부. TLS 옵션은 쓸모없음 |
| 0003 | 소켓 권한 root `0600` | `--group`(기본 `docker`)은 무시됨. root 아닌 사용자는 접속 불가 |
| 0003 | 접속마다 상대 확인 | 허용 목록에 없는 실행 파일의 접속은 요청을 읽기 전에 끊김. [더한 것](additions.md#접속-상대-확인) |
| 0004 | 이벤트를 받을 때마다 Seafield 이벤트 열에도 기록 | 기존 `/events` API는 그대로. [더한 것](additions.md#번호-붙은-이벤트-열) |
| 0005 | 컨테이너 cgroup 알림을 이벤트로 | `/events`에 `seafield.memory`, `seafield.pressure` 동작이 더 나온다. [더한 것](additions.md#cgroup-알림-이벤트) |
| 0006, 0010, 0012 | 로그 드라이버 `seafield-queue` 추가 | 엔진은 로그를 보관하지 않는다(sfcd가 가져가 ack하면 지움). `/events`에 데이터 없는 `seafield.logs` 이벤트가 더 나온다. 이 드라이버에서는 `docker logs`(`/containers/{id}/logs`)가 "does not support reading"으로 거절된다. [더한 것](additions.md#로그-queue) |
| 0007 | 내장 볼륨 드라이버 `sfc` 등록(상대 확인 코드는 `daemon/seafield/peer`로 옮김) | `volume ls`에 `sfc` 드라이버 볼륨이 함께 보인다. sfcd가 없으면 그 드라이버의 호출만 실패한다. [더한 것](additions.md#내장-볼륨-드라이버-sfc) |

| 0008 | 빌드는 BuildKit만. classic builder를 띄우지 않음 | `version=2`가 아닌 `/build`는 "seafield builds only with BuildKit"으로 거절. `commit`·`import`의 `--change` 해석은 그대로 |
| 0008 | `features.buildkit: false`면 이 노드는 빌드하지 않음 | 업스트림은 classic builder로 바꾸지만 Seafield는 BuildKit을 띄우지 않고 `/build`, `/build/prune`, `/session`, `/grpc`를 내지 않는다(404). `system df`에 빌드 캐시가 빠진다. sfc `node.yaml`의 노드별 빌드 끄기가 이 값을 쓴다 |
| 0009 | 볼륨 마운트 설정에 컨테이너 ID를 함께 넘김(`mounts.WithContainer`), 볼륨 래퍼에 `Unwrap`·`MountFor` | 다른 드라이버의 동작은 같다. `sfc` 드라이버만 컨테이너별로 마운트한다. [더한 것](additions.md#내장-볼륨-드라이버-sfc) |
| 0011 | bridge 드라이버를 `sfc` 이름으로도 등록(`bridge.Wrappers`), endpoint에 host 쪽 veth 이름 기록, Join에 컨테이너 ID 전달 | `bridge` 네트워크의 동작은 같다. [더한 것](additions.md#내장-네트워크-드라이버-sfc) |
| 0014 | 클러스터의 `pkg/sfcp/wire`·`enginemux` 사본(`daemon/seafield/sfcp`). `seafield/sfcp-copy.sh check`로 같은지 확인 | 동작 변화 없음 |
| 0015 | 엔진 쪽 HTTP 추가 경로(`/seafield/events`, `/seafield/logs/…`)를 없애고 엔진 전용 SFCP 세션으로 옮김 | 0004·0012가 더한 HTTP 경로는 404. [sfcd 소켓](sfcd-socket.md) |
| 0016 | 복원 때 sfcd 세션을 기다리고, 그 전에 시작 못 한 재시작 정책 컨테이너를 세션이 올라오면 다시 시작 | 업스트림은 복원 시작 실패를 다시 하지 않는다. [더한 것](additions.md#복원-때-sfcd-기다리기) |
| 0013 | v1 플러그인 찾기를 끔(`/run/docker/plugins`, `/etc/docker/plugins`, `/usr/lib/docker/plugins`) | 같은 서버의 Docker용 플러그인이 붙지 않는다. `--volume-driver`·`--authorization-plugin` 등으로 외부 플러그인 이름을 주면 "plugin not found". 플러그인 설치 API는 0002에서 이미 없음 |
| 0017 | 이미지는 sfcd에서만 받는다(engine socket purpose 37). registry host·endpoint·login·search를 모두 끔 | `pull`은 `name@sha256:…`만 받는다(tag는 "pull needs name@sha256"으로 거절, 이름만 주는 전체 tag pull도 없음). `push`, `login`, `search`는 "the engine does not use registries"로 거절. BuildKit도 registry에 접속하지 않는다. `registry-mirrors`, `insecure-registries`는 쓸모없음. containerd 이미지 저장소에서만 받는다(graphdriver 저장소의 pull은 거절). [더한 것](additions.md#이미지-원천) |
| 0018 | 0014 사본 갱신(`CheckPeerExe`) | 동작 변화 없음 |
| 0019 | `--version`이 엔진 이름을 찍고, 소켓 그룹 기본값을 없앰 | `sfed --version`은 "Seafield engine (sfed) version …". `--group`(`group`) 기본값이 `docker`에서 없음으로 바뀌어 소켓 그룹은 root다(0003대로 mode 0600). |
| 0020 | 기본 runtime(`runc`, `io.containerd.runc.v2`)의 실행 파일이 sfed 옆의 `sfe-runc`. exec마다 하위 cgroup에서 돌고, `exec_die` 속성이 늘어남 | 컨테이너 실행은 같다. `runc exec`만 `--cgroup sfe-exec-<exec ID>`가 붙는다. `exec_die`는 첫 프로세스가 끝난 뒤 남은 프로세스를 최대 2초 더 기다린다(업스트림도 출력 스트림을 2초 기다린다). `sfe-runc`가 없으면 경고 한 번 남기고 업스트림처럼 `runc`를 쓴다. `docker info`의 runtime 경로가 `sfe-runc`로 보인다. [더한 것](additions.md#exec-프로세스-묶음-감독) |
| 0021 | gzip 레이어를 풀 때 외부 `unpigz`·`igzip`을 쓰지 않음(시작할 때 `CONTAINERD_DISABLE_PIGZ`·`CONTAINERD_DISABLE_IGZIP`·`MOBY_DISABLE_PIGZ`를 `1`로, 이미 정한 값은 그대로) | 업스트림은 `unpigz`가 있으면 쓰고 그 경로를 프로세스가 끝날 때까지 기억한다. 엔진이 도는 중에 pigz 패키지가 지워지면 그 뒤 pull이 모두 "fork/exec /usr/bin/unpigz: no such file or directory"로 실패했다. 이제 Go 내장 gzip만 쓰므로 서버에 pigz가 없어도 된다. 엔진이 띄우는 containerd도 같은 환경을 물려받는다. 큰 레이어 풀기는 조금 느릴 수 있다 |
| 0022 | vendor에 `github.com/google/nftables` v0.3.0(과 `mdlayher/netlink`)을 더함 | 동작 변화 없음 |
| 0023 | 내장 DNS(127.0.0.11)의 컨테이너 netns NAT 규칙을 `iptables`·`nft` 실행 파일 없이 netlink(nftables)로 넣음(`daemon/seafield/dnsnat`). 표 `ip docker-dns`, 사슬 `dns-dnat`(output, dstnat)·`dns-snat`(postrouting, srcnat) | 업스트림은 `iptables`나 `nft`를 실행하고, 둘 다 없으면 "setting up DNAT/SNAT rules failed: (iptables not found)"로 그 컨테이너의 내장 DNS를 띄우지 못한다. 그러면 사용자 망의 모든 컨테이너가 이름을 못 푼다(lab jay2~4에서 패키지 정리 뒤 실제로 일어남). 이제 서버에 두 도구가 없어도 된다. IPv4만인 것은 업스트림과 같다 |
| 0024 | `iptables`·`ip6tables`가 true이거나 `firewall-backend`가 설정되면 시작을 거부함. 두 플래그의 기본값도 false | 이 설정들만이 엔진이 `iptables`·`ip6tables`·`nft` 실행 파일을 부르는 남은 경로(bridge 방화벽 규칙, DOCKER-USER, nftables 백엔드)다. 방화벽은 sfcd가 netlink로 다루므로 그 길을 아예 막는다. sfcd가 쓰는 daemon.json은 이미 false라 바뀌는 것 없음 |
| 0025 | 엔진이 git을 직접 받지 않음: 원격 git 빌드 문맥(`docker build <git 주소>`, BuildKit `context`)과 Dockerfile `ADD <git 주소>`(BuildKit git 소스)를 invalid-argument로 거절하고 Git 빌드 문맥을 쓰라고 안내(`daemon/seafield/nogit`) | 두 경로 모두 서버의 `git` 실행 파일을 부르고 sfcd의 인증 프로필과 바깥 연결 규칙을 거치지 않는다. Git 빌드 문맥은 sfcd가 go-git으로 받아 압축본으로 넘기므로 바뀌는 것 없음. Jay 2026-11-29 00:10 KST 결정 |
| 0026 | 컨테이너별 embedded DNS upstream을 purpose 39 `set-upstreams`로 바꿈(Mode default·servers·none, `ip:port`, 최대 8개). 설정은 `config.v2.json`의 `SeafieldDNS`에 저장해 엔진 재시작 뒤에도 유지. 받기 전에는 업스트림처럼 `HostConfig.Dns`·resolv.conf를 씀 | 업스트림 embedded DNS의 바깥 서버는 최대 3개이고 컨테이너 `--dns`·호스트 resolv.conf에서만 온다. upstream 질의는 컨테이너 netns 안에서 나가 출발 주소가 컨테이너 IP. [sfcd 소켓](sfcd-socket.md) |
| 0027 | embedded DNS가 바깥 서버에 물은 결과를 `seafield.dns` 이벤트로 냄(attrs `upstream`, `result` ok·nxdomain·servfail·refused·timeout·error, `rtt_ms`, `count`). 컨테이너·upstream·결과별로 1초 묶음, 첫 실패는 바로 | 질의 이름은 넣지 않음. 캐시하지 않고 TTL은 그대로 넘김 |
| 0028 | purpose 40: `log-level`로 엔진 로그 수준을 재시작 없이 바꾸고(`Until`이면 그때 되돌림), `logs`로 엔진 자체 로그 링(2000줄, 줄당 16KiB)을 읽음 | debug 줄은 링에만 쌓이고 stderr(journald)에는 설정한 수준(기본 info) 이상만 나감 |
| 0029 | `docker top`이 `ps`를 부르지 않고 `/proc`을 읽음. 인자는 `""`, `-ef`, `-o`·`-eo` 필드 pid·ppid·uid·user·gid·comm·args·cmd·command·stat·rss·vsz·nlwp만 | 다른 `ps` 인자(`aux` 등)는 invalid-argument |
| 0030 | root 컨테이너 막기: daemon.json `seafield-root-containers`(기본 false)가 아니면 UID 0이거나 no-new-privileges 없는 컨테이너를 만들기·시작(복원·재시작 포함)에서 거절. true여도 ALL 또는 MKNOD·NET_RAW를 버려야 함. CapAdd와 privileged는 언제나 거절. 이름 사용자는 시작 때 이미지 `/etc/passwd`로 UID를 봄. sfcd 이미지 빌드 컨테이너(`org.sfc.key` `image-build/`·`image-build-cache-prune/`, 숫자 UID, seccomp·apparmor unconfined만)는 no-new-privileges 없이 허용. exec도 privileged는 거절, UID 0은 같은 조건 | 업스트림은 모두 허용. SIGHUP reload로 바뀌며, 키가 없으면 false. 설계는 cluster `devel/design/root-containers.md` |
| 0031 | 엔진이 `modprobe`를 부르지 않음(ioctl로만 시도하고 안 되면 경고), GPU 장치 드라이버(nvidia·amd) 등록 안 함, `userns-remap`·`rootless`·overlay2 아닌 `storage-driver`는 시작 거부 | 이 경로들은 Seafield가 함께 배포하지 않는 외부 프로그램을 부른다. `--gpus`는 장치 드라이버 없음으로 실패 |
| 0032 | `sfc` 드라이버의 Get이 not-found 말고 다른 이유(sfcd 세션 없음, not-ready 등)로 실패하면 net.Error로 돌려줌 | 업스트림 볼륨 저장소는 net.Error가 아닌 Get 실패를 "볼륨 없음"으로 보고 기록을 지운다. 엔진 부팅 때 sfcd가 아직 답하지 못하면 모든 `sfc` 볼륨 기록이 지워지고 "failed to prepare mountpoints … no such volume"이 남던 것이 이제는 경고만 남기고 기록을 둔다 |
| 0033 | die 이벤트에 `seafield.stopped-by`: 엔진이 지켜보지 못한 사이 끝난 컨테이너 표시. `shutdown`은 정상 종료가 멈춘 것(live-restore 끈 경우만), `restore`는 엔진이 다시 뜰 때 이미 끝나 있고 종료 상태가 남지 않은 것(엔진이 꺼진 사이 스스로 끝남, shim이 죽음, 서버 재부팅. exitCode 255)이나 복원 때 엔진이 멈춘 것(live-restore 끈 경우). 엔진이 도는 동안 끝났거나 shim이 종료 상태를 남긴 컨테이너는 이 속성이 없음 | 업스트림은 복원 때 끝나 있던 컨테이너에 die 이벤트를 내지 않는다. Seafield는 그때도 die를 낸다(이벤트 열 32에 남음) |
| 0034 | `--init`(compose `init: true`)이 찾는 init 실행 파일 이름이 `docker-init`이 아니라 `sfe-init`. sfcd 패키지가 tini v0.19.0을 `/usr/lib/sfc/bin/sfe-init`으로 넣는다(sfed.service `PATH`) | 같은 서버의 Docker Engine `docker-init`을 집어 쓰지 않는다. 컨테이너 안에서는 업스트림처럼 `/sbin/docker-init`. daemon.json `init-path`·`default-init`은 그대로 쓸 수 있다. `docker info`의 `InitBinary`가 `sfe-init`으로 보인다 |
| 0035 | 번호 붙은 이벤트 열(0004)의 저장 goroutine이 50ms마다 깨지 않고, 쌓을 이벤트가 생길 때만 깨어남 | 동작은 같다. 쉬는 엔진의 CPU가 업스트림 수준으로 내려간다(클라우드 측정: 0.42% → 업스트림 0.01%대) |
| 0036 | purpose 32에 op `head`: 구독 없이 사건 열의 `Boot`와 끝 번호만 답함 | 새 op만 더함. `subscribe`는 그대로 |
| 0037 | 망 `connect`·`disconnect` 사건에 그 컨테이너의 `org.sfc.*` 라벨을 함께 실음 | 업스트림은 `container`(ID), `name`, `type`만 싣는다. 다른 라벨은 싣지 않는다. 컨테이너 사건(`start`, `die`, `health_status` 등)은 업스트림도 컨테이너 라벨을 모두 싣는다 |
| 0038 | purpose 41 `update`: 컨테이너를 다시 만들지 않고 healthcheck와 local·json-file 로그의 `max-size`·`max-file`을 바꿈. 설정(`config.v2.json`, `hostconfig.json`)에 저장해 inspect에 보이고, 돌고 있으면 건강 검사를 새 값으로 다시 시작하고 로그는 다음 쓰기부터 새 한도로 순환 | 업스트림 `docker update`는 자원 한도와 재시작 정책만 바꾼다. 다른 로그 드라이버·옵션은 바꾸지 않는다 |
| 0039 | 복원 전에 sfcd 세션을 30초 기다리지 않고 sfcd 소켓에 대한 첫 dial 결과만 기다림(최대 5초, 보통 수 ms). sfcd가 떠 있으면 세션이 바로 붙고, 아직 시작 중이면(소켓 없음·거절) 바로 API를 엶 | sfcd는 엔진이 `_ping`에 답한 뒤에야 엔진 소켓을 열기 때문에, 같이 시작하면 서로 30초씩 기다렸다(sfcd는 exit 1 뒤 재시작). 실패한 재시작 정책 컨테이너는 0016의 restartBlocked가 세션이 붙을 때 다시 띄운다 |
| 0040 | 복원 때 같은 주소 pool을 가리키는 네트워크가 둘이면 끝점이 있는 네트워크, 그다음 새 네트워크가 pool을 가짐(순서 고정). 진 네트워크는 기억해 두고, 지워도 pool을 풀지 않고, 컨테이너를 붙이면 Conflict로 거절하고, inspect `Status.IPAM.Subnets`에 그 subnet이 없음 | 업스트림은 복원 순서가 무작위이고, 진 네트워크가 같은 pool ID를 그대로 들고 있어서 그것을 지우면 이긴 네트워크의 pool이 풀려 새 컨테이너가 붙지 못한다(lab jay4, 2026-12-07) |
| 0042 | 소프트 메모리 한도: 라벨 `seafield.memory.high`·`seafield.memory.swap.high`(바이트)를 만들 때 cgroup v2 `memory.high`·`memory.swap.high`로 넣고, purpose 41 `update`의 `MemoryHigh`·`MemorySwapHigh`로 돌고 있는 컨테이너에도 쓴다. 값은 라벨에 남아 재시작 뒤에도 유지된다. `memory.swap.high`는 커널 5.8 이상에서만 쓰고 그 전에는 버린다(sfcd가 `memory-swap`으로 막음). 0이거나 숫자가 아닌 값은 만들기를 거절 | 엔진 API에 `memory.high` 필드가 없다. `memory.high`는 한도에서 회수·지연만 하고 죽이지 않으며, `memory.max`(API 한도)는 그대로다 |
| 0044 | 이벤트 저장소의 개수·바이트 합계를 `events.db`에 적어 시작할 때 레코드를 읽지 않음. 합계가 없으면 writer가 저장을 계속하며 세고, 압축도 writer가 함 | 시작할 때 파일 전체를 읽으면 차가운 디스크에서 API가 늦게 열린다 |
| 0045 | 첫 dial에서 sfcd가 없었으면 복원 중의 sfcd 호출은 세션을 기다리지 않고 바로 `not-ready` | sfcd는 엔진이 답한 뒤에야 소켓을 열어 복원 중에는 세션이 생기지 않는다 |

## 패치하지 않고 설정으로 하는 것

노드 패키지의 `daemon.json`이 준다. 업스트림 옵션 그대로다. 견본은 [packaging](../packaging/).

| 설정 | 값 | 이유 |
|---|---|---|
| `data-root` | `/var/lib/sfe` | Docker(`/var/lib/docker`)와 겹치지 않게 |
| `exec-root`, `pidfile` | `/run/sfe`, `/run/sfe/sfed.pid` | 같은 이유 |
| `hosts` | `unix:///run/sfe/sfed.sock` | 같은 이유 |
| `userland-proxy` | `false` | 포트 공개는 sfcd(ingress)가 다룸 |
| `bridge` | `none` | 기본 bridge(`docker0`) 없음 |
| `iptables`, `ip6tables` | `false` | 방화벽 규칙은 sfcd가 netlink로 다룸. true면 sfed가 시작을 거부(0024) |
| `log-driver` | `seafield-queue` | 로그는 sfcd가 보관 |
| `log-opts` | `{"cache-disabled": "true"}` | 엔진이 따로 읽기용 사본(dual logging)을 남기지 않게 |
| `live-restore` | `true` | 엔진을 다시 시작해도(설정 적용 등) 컨테이너는 계속 돈다 |
| `seafield-root-containers` | node.yaml `containers.root`가 허용할 때만 `true`(없으면 false) | root 컨테이너 허용(0030). sfcd가 씀 |

전용 containerd는 dockerd가 `exec-root` 아래에 직접 띄우는 것을 쓴다(시스템 containerd를 공유하지 않음).
