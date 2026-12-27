# 클러스터 시작하기

> 영문 원문 [docs/start/cluster.md](../../start/cluster.md)의 기계번역입니다.

서버 한 대로 클러스터를 만들고, 두 번째 서버를 더한 뒤, 다시 빼는 순서입니다.
영문 안내서의 명령은 변경이 있을 때마다 시험이 실행하므로 현재 버전과 맞습니다.

이 안내서는 개발 중인 다음 버전(`main`)의 것입니다. 릴리스 버전은
[`release/0.1.2.x`](https://github.com/jay94ks/seafield/tree/release/0.1.2.x) 브랜치의 안내서를 보세요.

예시는 첫 서버(`node-a`)에 `192.0.2.11`, 두 번째 서버(`node-b`)에 `192.0.2.12`를
씁니다. 실제 주소로 바꿔 쓰세요. `<NAME>`처럼 쓴 값은 앞 명령이 출력한 값으로
바꿉니다.

## 준비

- **UDP 7443**으로 서로 닿는 Linux 서버 두 대.
- 각 서버에 같은 버전의 `sfcli`, `sfcd` 패키지
  ([패키지](../../../packaging/README.md)):

  ```sh
  sudo apt install ./sfcli_<VERSION>_amd64.deb ./sfcd_<VERSION>_amd64.deb
  ```

- root 셸. 패키지를 설치해도 아무것도 시작되지 않습니다.

`node.yaml`의 `listen`은 다른 서버가 이 서버에 접속하는 주소입니다. 서버에 그
주소가 없으면(NAT 뒤의 공인 주소) `sfcd`는 30초 기다린 뒤 같은 포트를 모든
인터페이스에 엽니다. 열 주소를 직접 정하려면 `bind`를 씁니다.

예시는 컨테이너를 끕니다. 서버에서 앱을 실행하려면 `containers.enabled: true`를
둡니다.

## 1. 첫 서버 시작

`node-a`에서 관리자 키를 만듭니다. 명령은 공개키를 출력합니다.

```sh
sfcli identity create /etc/sfc/admin
```

`/etc/sfc/node.yaml`을 작성합니다.

```yaml
version: 1
name: node-a
data: /var/lib/sfc
listen: "192.0.2.11:7443"
socket: /run/sfcdp.sock
containers:
  enabled: false
```

파일을 검사하고 클러스터를 만듭니다. `init`은 클러스터 ID(`cluster`)와 이 서버의
키(`node_key`)를 출력합니다. 둘 다 적어 두세요.

```sh
sfcd --config /etc/sfc/node.yaml init --admin-public-key <ADMIN_PUBLIC_KEY> --request-id init-node-a
```

서비스를 시작합니다.

```sh
systemctl enable --now sfed sfcd
```

## 2. 로그인

관리자 키를 wallet에 넣습니다. 처음 넣을 때 wallet을 만들며 새 비밀번호를
묻습니다.

```sh
sfcli key import cluster-admin /etc/sfc/admin/key.pem
sfcli context add lab unix:///run/sfcdp.sock --user admin --wallet-key cluster-admin --key <NODE_A_KEY>
```

context는 클러스터에 접속하는 방법입니다. `--key`를 주면 `sfcli`가 응답한 서버가
방금 만든 서버인지 확인합니다. 다른 컴퓨터에서는 접속 주소로
`sfcp://192.0.2.11:7443`을 씁니다.

첫 관리자를 등록하고 로그인합니다.

```sh
sfcli enroll admin --key cluster-admin
sfcli login
sfcli whoami
sfcli node list
```

`node list`에서 `node-a`가 active voter로 보입니다. 로그인은 몇 분 뒤 만료됩니다
(`whoami`가 시각을 보여 줍니다). 만료되면 `sfcli login`을 다시 실행합니다.

## 3. 서버 추가

다른 서버에서는 `init`을 실행하지 않습니다. 만든 클러스터에 가입시킵니다.

`node-b`에서 키를 만들고 `/etc/sfc/node.yaml`을 작성합니다. 개인키는 서버 밖으로
나가지 않습니다.

```sh
sfcli identity create /var/lib/sfc/identity
```

```yaml
version: 1
name: node-b
data: /var/lib/sfc
listen: "192.0.2.12:7443"
socket: /run/sfcdp.sock
containers:
  enabled: false
```

`node-a`에서 `node-b`를 등록하고 초대 파일을 만듭니다.

```sh
sfcli node add node-b --endpoint 192.0.2.12:7443 --public-key <NODE_B_PUBLIC_KEY>
sfcli node invite node-b --out node-b.invitation.json
```

초대 파일을 `node-b`로 복사합니다.

```sh
scp node-b.invitation.json node-b:/etc/sfc/
```

`node-b`에서 가입하고 서비스를 시작합니다. 초대에 서명한 키는 `node-a`의
키입니다.

```sh
sfcd --config /etc/sfc/node.yaml join --cluster <CLUSTER_ID> --source-public-key <NODE_A_KEY> --invitation /etc/sfc/node-b.invitation.json
```

```sh
systemctl enable --now sfed sfcd
```

새 서버는 아직 투표하지 않습니다. `node list --all`에 `ready`로 보이면
승격합니다.

```sh
sfcli login
sfcli node list --all
sfcli node promote node-b
sfcli node list --all
```

변경에는 투표 서버의 과반수가 필요합니다. 두 대면 둘 다 켜져 있어야 합니다.
세 대면 한 대가 꺼져도 되므로, 같은 방법으로 세 번째 서버를 더하세요.

## 4. 서버 제거

제거가 끝날 때까지 대상 서버를 켜 둡니다. 그 서버의 앱은 먼저 멈추거나
옮기세요. 서버 제거는 앱을 옮기지 않고, 그 서버의 볼륨은 그 서버에 남습니다.

제거 뒤 남는 구성을 먼저 확인하고 서버를 제거합니다.

```sh
sfcli login
sfcli node remove node-b --dry-run
sfcli node cordon node-b
sfcli node drain node-b
sfcli node remove node-b
sfcli node list --all
```

`node-b`가 `removed`로 보이면 서비스를 멈춥니다.

```sh
systemctl disable --now sfcd sfed
```

명령이 중간에 끊겼으면 다시 보내지 마세요. 출력된 작업 ID로 확인하고 이어서
진행합니다.

```sh
sfcli op show <OPERATION_ID>
sfcli op resume <OPERATION_ID>
```

## 다음

- [예제 앱 배포](../../examples/README.md)
- [모든 명령과 옵션](../../reference/cli/README.md)
