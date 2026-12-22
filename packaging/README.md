# 설치 패키지

Seafield Cluster의 deb·tar.gz를 만드는 정의다. 0.1.0은 rpm을 내지 않는다(Jay 2026-12-09). `rpm/` 정의는 0.1.0 뒤에 다시 검토할 때까지 남겨 두고, `make packages`와 릴리스는 쓰지 않는다. 설계는 설치 패키지 설계(`devel/design/install-packages.md`)에 있다. 모든 빌드는 Docker 컨테이너 안에서 하고, 나온 패키지 파일만 꺼낸다. 빌드 이미지는 배포하지 않지만 그 Dockerfile은 여기 있으니 누구나 같은 패키지를 다시 만들 수 있다.

```sh
make notices                       # dist/THIRD_PARTY_NOTICES (go-licenses)
make webbundle VERSION=v0.1.0      # 선택: sfc-web-image 패키지용 서명 묶음 (SFC_RELEASE_KEY 필요)
make packages  VERSION=v0.1.0      # dist/ 에 .deb, .tar.gz, 바이너리 manifest (GOARCH 하나)
# 프록시 뒤라면 docker 옵션을 더한다: make packages PKGDOCKERFLAGS="--network host ..."
```

릴리스 후보 전체(서명한 sfc-web 묶음, deb·tar.gz, THIRD_PARTY_NOTICES, SPDX SBOM, FEATURES.txt·FEATURES.md, 서명한 바이너리 manifest, SHA256SUMS와 SHA256SUMS.sig)는 한 명령으로 만든다. 태그도 업로드도 하지 않는다.

```sh
SFC_RELEASE_KEY=$(cat release.key) make candidate VERSION=v0.1.0-rc.1
# 시험 키로 리허설할 때: 내장 키 대신 그 공개 키로 확인한다
SFC_RELEASE_KEY=$(cat test.key) make candidate VERSION=v0.1.0-rc.1 SFC_VERIFY='-pub test.pub'
```

`make packages`는 `GOARCH`(기본: 이 컴퓨터) 플랫폼의 컨테이너에서 돈다. 다른 아키텍처는 그 아키텍처의 컴퓨터에서 만든다(릴리스 workflow는 arm64 runner를 쓴다).

## 패키지

| 패키지 | 담는 것 | 의존 |
|---|---|---|
| `sfcli` | `/usr/bin/sfcli`, `/usr/share/sfc/SKILL.md` | 없음 |
| `sfcd` | `/usr/lib/sfc/bin/`의 `sfcd`, `sfed`, `sfe-runc`, `sfe-init`(tini, 컨테이너 `init: true`용), 전용 `containerd`·`containerd-shim-runc-v2`·`runc`, `/usr/bin/sfcd` 링크, 유닛 `sfcd.service`·`sfed.service`, node.yaml 예시, 오류 페이지 그림 `/usr/share/sfc/static/img/` | `sfcli` 같은 버전 |
| `sfc-vpn` | `/usr/lib/sfc/bin/sfvd`(VPN 데몬), 유닛 `sfvd.service`. deb·tar.gz만(rpm 없음) | 없음(사용자는 필수 패키지 `passwd`의 `useradd`로 만든다). `sfcd`는 Recommends(다른 버전과도 계약 버전만 맞으면 된다) |
| `sfc-web-image` | `/usr/lib/sfc/images/sfc-web/` (서명된 OCI layout) | `sfcd` 같은 버전 |

- `sfc-vpn`은 `sfcd`·`sfed`와 따로 설치·업그레이드·다시 시작한다. 설치·업그레이드는 `sfvd`만 다시 시작하고(`try-restart`, 돌고 있을 때만) `sfcd`·`sfed`는 건드리지 않으며, `sfcd` 패키지도 `sfvd`를 건드리지 않는다(컨테이너 시험이 두 방향을 모두 확인한다). `sfvd`는 `sfvd` 사용자(패키지가 만든다)로 돌고, 필요한 capability(`CAP_NET_BIND_SERVICE`만, 커널 TUN을 쓰지 않으므로 `CAP_NET_ADMIN`과 `/dev/net/tun`은 없다)만 가지며, 서버 키는 `/var/lib/sfvd`(0700)에 있다. purge도 그 디렉터리와 사용자는 지우지 않는다(키를 잃으면 그 노드 입구의 모든 클라이언트가 설정을 다시 받아야 한다). `sfcd`와 계약 버전이 다르면 `sfcd`가 `sfvd`의 요청을 이유(두 버전)와 함께 거절하고, `sfvd`는 그 이유를 한 번 로그하며 계속 묻는다. 그 노드의 VPN 자리만 서비스되지 않고 다른 것은 그대로다.
- Docker Engine, 시스템 `containerd`·`runc` 패키지에 의존하지 않는다. sfed는 `/usr/lib/sfc/bin`의 containerd·runc만 쓴다(sfed.service의 `PATH`, `SFE_RUNC`).
- 패키지는 다른 패키지를 지우거나 바꾸지 않는다. `Conflicts`·`Breaks`·`Replaces`·`Obsoletes`가 없고, 설치 스크립트는 패키지 관리자를 부르지 않는다. 호스트가 지키라는 기본 패키지(`iproute2`, `isc-dhcp*`, `initscripts`, `systemd-resolved`, `dhcpcd-base`, `systemd-networkd`)와 그에 의존하는 패키지를 지우지 않고, 없으면 새로 깔지도 않는다. `check-scripts.sh`가 빌드 때마다 확인한다.
- 처음 설치할 때 유닛을 켜거나 시작하지 않는다. 업그레이드 때는 돌고 있는 것만 다시 시작한다(`systemctl try-restart sfed sfcd`). 제거하면 sfcd를 멈추고 `sfcd engine-stop`으로 그 서버의 컨테이너와 sfed를 멈춘 뒤 두 유닛을 끈다. purge(deb)나 erase(rpm)도 `/etc/sfc`, `/var/lib/sfc`, `/etc/sfe`, `/var/lib/sfe`는 지우지 않는다.
- sfed는 다시 시작해도 컨테이너를 살려 둔다(`live-restore`, sfed.service `KillMode=process`). 그래서 `systemctl stop sfed`만으로는 containerd shim과 컨테이너, 그 Volume 마운트가 남는다. 서버를 지우거나 재초기화하기 전에는 `systemctl stop sfcd` 뒤 `sudo sfcd --config /etc/sfc/node.yaml engine-stop`을 쓴다. 엔진으로 컨테이너를 멈추고(`--timeout`, 기본 30초), sfed를 멈추고, 남은 엔진 shim(`-address /run/sfe/…`)과 엔진 컨테이너의 cgroup을 죽이고, `/run/sfe`, `/var/lib/sfe`, `<data>/workload` 아래 마운트를 푼다. 죽인 컨테이너의 실패한 scope(`docker-<id>.scope`)는 `systemctl reset-failed`로 치운다. 엔진이 이미 잊은 옛 컨테이너의 scope는 `systemctl reset-failed 'docker-*.scope'`로 한 번 치우면 된다. Docker의 shim·컨테이너는 건드리지 않는다.
- deb의 sfcd는 `/etc/needrestart/conf.d/sfc.conf`(conffile)를 넣어 needrestart가 apt 뒤에 sfed와 sfcd를 스스로 다시 시작하지 않게 한다. sfed를 다시 시작하면 그 서버의 컨테이너(sfc-web 같은 클러스터 앱 포함)가 모두 멈추기 때문이다. 라이브러리 업그레이드 뒤에는 운영자가 때를 골라 직접 다시 시작한다.

## 바이너리 manifest

`sfc-binaries_<버전>_linux_<arch>.json`은 패키지가 설치하는 실행 파일 전부(`sfcd`, `sfcli`, `sfvd`, `sfed`, `sfe-runc`, `sfe-init`, `containerd`, `containerd-shim-runc-v2`, `runc`)의 sha256 digest다. 릴리스 키가 SHA256SUMS와 같은 방식으로 서명해 `.json.sig`를 붙인다(`tools/clusterapp-bundle sign-file`). 노드에 깔린 바이너리가 그 릴리스의 것인지 소스 트리에서 확인할 수 있다.

```sh
go run ./tools/clusterapp-bundle verify-binaries -builtin \
  -manifest sfc-binaries_v0.1.0_linux_amd64.json -dir /usr/lib/sfc/bin,/usr/bin
```

tar.gz로 깔았으면 `-dir /usr/local/lib/sfc/bin,/usr/local/bin`이다. 맞지 않는 파일은 `CHANGED`, 없는 파일은 `MISSING`으로 나오고 명령이 실패한다.

## tar.gz

`sfc_<버전>_linux_<arch>.tar.gz`는 `/usr/local` 아래 그대로의 트리다.

```sh
sudo tar -C /usr/local --strip-components=1 -xzf sfc_v0.1.0_linux_amd64.tar.gz
sudo cp /usr/local/share/sfc/systemd/sfcd.service /usr/local/share/sfc/systemd/sfed.service /etc/systemd/system/
sudo systemctl daemon-reload
```

`sfcd`는 자기 실행 파일 위치로 cluster app image 묶음을 찾는다(`/usr/lib/sfc/bin` → `/usr/lib/sfc/images`, `/usr/local/lib/sfc/bin` → `/usr/local/lib/sfc/images`).

## 손으로 둔 설치를 deb로 옮기기

`/usr/local`에 바이너리를 두고 `/etc/systemd/system`에 유닛을 둔 노드(tar.gz나 손으로 설치)는 [migrate-to-deb.sh](migrate-to-deb.sh)로 deb로 옮긴다. 노드의 신원과 클러스터 상태(`/etc/sfc`, `/var/lib/sfc`, `/etc/sfe`, `/var/lib/sfe`)는 그대로 두고, 컨테이너는 sfed의 live-restore로 계속 돈다.

```sh
sudo ./migrate-to-deb.sh DEB_DIR          # 미리 보기
sudo ./migrate-to-deb.sh --yes DEB_DIR    # 백업 → 정지 → 옛 파일 제거 → dpkg -i → check → 시작 → 확인
sudo ./migrate-to-deb.sh --rollback /var/backups/sfc-migrate-<시각>
```

## 파일

| 파일 | 하는 일 |
|---|---|
| [versions.env](versions.env) | 함께 넣는 containerd·runc 태그와 커밋 |
| [builder/Dockerfile](builder/Dockerfile) | 빌드 이미지(Go, cgo, libseccomp) |
| [build.sh](build.sh) | sfcd·sfcli, Seafield Engine(`seafield/prepare.sh`·`build.sh`), containerd·runc를 정적으로 빌드하고 엔진 쪽 라이선스를 모은다 |
| [layout.sh](layout.sh) | 패키지 하나의 파일을 접두어(`/usr`, `/usr/local`)에 맞춰 놓는다 |
| [systemd/](systemd) | 유닛 원본. `@LIBDIR@`를 `layout.sh`가 채운다 |
| [deb/](deb) | deb 이미지, `dpkg-deb`로 만드는 스크립트, 설명, maintainer script, lintian |
| [rpm/](rpm) | rpm 이미지, spec, `rpmbuild -bb` 스크립트, rpmlint (0.1.0에서는 쓰지 않는다) |
| [tar.sh](tar.sh) | tar.gz |
| [check-scripts.sh](check-scripts.sh) | 패키지 정의가 다른 패키지를 지우지 않는지 확인 |
| [man/](man) | `sfcli(1)`, `sfcd(8)` |
| [test.sh](test.sh), [test-in-container.sh](test-in-container.sh) | 설치 시험 |

## 서명

릴리스의 `SHA256SUMS`는 릴리스 키(cluster app 묶음 서명과 같은 Ed25519 키)로 서명해 `SHA256SUMS.sig`(서명 hex 한 줄)로 함께 올린다. 확인:

```sh
go run ./tools/clusterapp-bundle verify-file -builtin -file SHA256SUMS
sha256sum --ignore-missing -c SHA256SUMS
```

Go 없이 `openssl`(3.0 이상)로 확인하려면 hex를 바이너리로 바꾼다. 공개키는 `74217e280459642c3d18ff6bc66e1f09a04797681cbf4c39131bd6b1df55aa7c`(hex)이다.

```sh
unhex() { python3 -c 'import sys,binascii;sys.stdout.buffer.write(binascii.unhexlify(sys.stdin.read().strip()))'; }
printf '302a300506032b6570032100%s' 74217e280459642c3d18ff6bc66e1f09a04797681cbf4c39131bd6b1df55aa7c | unhex > release.der
unhex < SHA256SUMS.sig > SHA256SUMS.sig.bin
openssl pkeyutl -verify -pubin -keyform DER -inkey release.der -rawin -in SHA256SUMS -sigfile SHA256SUMS.sig.bin
```

## 시험

```sh
packaging/test.sh dist 0.1.0 0.1.1 amd64
```

깨끗한 컨테이너(deb: Ubuntu 24.04·26.04, Debian trixie / tar.gz: Ubuntu 24.04 / rpm은 `SFC_TEST_RPM=1`일 때만 Fedora 43, Rocky 10)에서 두 버전을 설치·업그레이드·제거·purge하고, 파일 위치, 링크, 유닛 경로, `sfcli --help`의 SKILL.md 위치, 운영자 상태(`/etc/sfc`, `/var/lib/sfc`, `/var/lib/sfe`)가 남는지, 다른 패키지 목록이 그대로인지 확인한다. 패키지 파일만으로 설치하므로 네트워크가 필요 없다.
