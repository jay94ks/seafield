# 앱 사용 설명서

테넌트 사용자가 앱을 만들어 클러스터에 올리고 돌보는 방법이다. 이미지 빌드, 망 붙이기, 여러 노드에 걸친 배포, 여러 망이 모이는 컨테이너, 데이터·비밀값·인그레스까지 실제 순서대로 적었다. 노드 설치와 클러스터 운영은 [운영 설명서](operations.md), 명령 하나하나의 옵션은 [명령어별 사용 방법](commands.md)과 [sfcli 명령](../cli/README.md)에 있다.

앱은 테넌트 하나에 배포한 `app.yaml` 하나다. 파일 모양은 Docker Compose를 따르고, Seafield만의 설정은 `x-sfc` 키에 둔다. 망·볼륨·비밀값 같은 테넌트 자원은 app.yaml 밖에서 명령으로 먼저 만들고, app.yaml은 그 이름만 가리킨다.

| 하려는 일 | 절 |
| --- | --- |
| 처음 앱 하나 띄우기 | 1, 2 |
| 내 코드로 이미지 만들기 | 3 |
| 서비스를 여러 노드에 나눠 띄우기, 복제본 두기 | 4 |
| 컨테이너에 망 붙이기 | 5 |
| 한 컨테이너를 여러 망에 붙이기 | 6 |
| DB 데이터 두기, 백업, 다른 노드로 옮기기 | 7 |
| 비밀번호·토큰 넣기 | 8 |
| 도메인으로 열기 | 9 |
| 밖으로 나가는 연결과 DNS | 10 |
| 상태 검사와 시작 순서 | 11 |
| 로그·셸·재시작·되돌리기 | 12 |
| Git 브랜치에서 자동 배포 | 13 |
| 디버그 셸, 일회성 작업 | 14 |
| 배포가 거절됐을 때 | 15 |

## 1. 시작 전에

관리 PC에 `sfcli`를 설치하고 클러스터에 접속할 context를 만든다. 테넌트와 노드는 시스템 관리자가 준비한다.

```sh
# 관리 PC (테넌트 사용자)
sfcli context add prod sfcp://192.168.10.11:7443 --user alice --tenant shop
sfcli login
sfcli whoami                 # 쓸 수 있는 테넌트 확인
sfcli node list              # 이 테넌트가 쓸 수 있는 노드
```

시스템 관리자가 한 번 해 두는 일:

```sh
sfcli tenant create shop --nodes node-a,node-b,node-c
sfcli tenant member set shop alice --role manager
sfcli tenant quota set shop node-a --cpu 4 --memory 8GiB      # 선택. 없으면 노드 전체 한도를 나눠 쓴다
sfcli tenant trust add shop registry.shop.test:5443/shop/**    # 내장 registry를 쓸 때(3절)
```

- 앱 서비스는 테넌트가 쓸 수 있는 노드(`tenant create --nodes`, `tenant set`)에만 놓인다.
- 이미지는 테넌트의 신뢰 규칙(`sfcli tenant trust list shop`)에 맞아야 한다. 새 테넌트는 `docker.io/**`만 믿는다. 맞지 않으면 `IMAGE_NOT_TRUSTED`로 거절된다.
- 컨테이너의 CPU·메모리 상한(`cpus`, `mem_limit`)을 비우면 그 노드에서 테넌트 한도까지 쓴다. 테넌트 한도가 없으면 노드 전체 한도까지다.

## 2. 첫 앱

### 2.1 망 만들기

컨테이너는 망이 적어도 하나 있어야 뜬다. 망은 테넌트의 자원이라 app.yaml보다 먼저 `network.yaml`로 만든다.

```yaml
# network.yaml
version: 1
name: shop-net
members:
  node-a: {subnet: 10.240.10.0/24}
dns:
  zone: shop.sfc.test
```

```sh
sfcli network create -f network.yaml
sfcli network show shop-net
```

`members`에는 이 망을 열 노드와 그 노드의 컨테이너 주소 대역을 적는다. 대역끼리 겹치면 안 되고 `10.254.0.0/16`(시스템 망)과도 겹치면 안 된다. `dns`를 적으면 망 안 DNS가 켜져 컨테이너가 서로 이름으로 찾는다(5.4절).

### 2.2 app.yaml

```yaml
# app.yaml
name: hello
services:
  web:
    image: docker.io/hashicorp/http-echo:0.2.3
    command: ["-listen=:5678", "-text=hello"]
    user: "10001:10001"
    networks:
      app: {}
    x-sfc:
      node: node-a
      ready: {http: /, port: 5678}
networks:
  app:
    external: true
    name: shop-net
```

- `name`은 앱 이름이다. 테넌트 안에서 앱을 가리킬 때 이 이름을 쓴다.
- `networks`의 `app`은 이 파일 안에서 쓰는 별칭이고, `name: shop-net`이 2.1절에서 만든 망이다. 망은 언제나 `external: true`로 가리킨다. app.yaml이 망을 만들지는 않는다.
- `x-sfc.node`는 서비스를 띄울 노드다. sfcli로 배포할 때는 서비스마다 `node`나 `nodes`(4절)를 꼭 적는다. 없으면 `PLACEMENT_REQUIRED`다.
- `x-sfc.ready`는 준비 확인이다. 노드가 그 포트·경로에 GET을 보내 200을 받으면 준비된 것으로 본다(리다이렉트는 따라가지 않는다).

### 2.3 배포

```sh
sfcli app check              # 노드에 보내지 않고 문법만
sfcli app diff               # 배포하면 무엇이 바뀌는지
sfcli app deploy             # 올리고 모든 서비스가 healthy가 될 때까지 기다림
sfcli app show hello
sfcli app logs hello web
```

`-f FILE`을 빼면 이 디렉터리의 `app.yaml`을 읽는다. `deploy`는 기다리는 동안 healthy가 아닌 이유가 바뀔 때마다 한 줄씩 보여 준다. 컨테이너가 시작조차 못 하거나 30초 넘게 계속 0이 아닌 코드로 끝나면 기다리지 않고 이유를 적고 1로 끝난다. 배포는 남아 있으니 로그를 보고 app.yaml을 고쳐 같은 이름으로 다시 배포한다. Ctrl-C는 기다리기만 멈춘다.

같은 app.yaml을 고쳐 다시 `deploy`하면 바뀐 것만 적용한다. `diff`의 `interruption` 칸이 비어 있지 않으면 그 변경 동안 서비스가 잠깐 멈춘다(4.6절).

### 2.4 컨테이너 기본 규칙

Seafield는 모든 컨테이너를 좁은 권한으로 띄운다. Compose 파일을 그대로 가져오면 여기서 가장 자주 막힌다.

| 규칙 | 기본값과 할 일 |
| --- | --- |
| 사용자 | 0이 아닌 숫자 `UID:GID`로만 돈다. 이미지의 `USER`가 비었거나(root) 이름이면 `user: "10001:10001"`을 적는다. root가 꼭 필요하면 노드 설정과 관리자 허가가 있어야 한다(root 컨테이너) |
| 루트 파일시스템 | 기본 읽기 전용(`read_only: true`). 쓸 곳은 `tmpfs`나 볼륨으로 준다(예: `tmpfs: ["/tmp:size=16m,mode=1777"]`) |
| 권한 | `cap_drop: [ALL]`, `security_opt: [no-new-privileges:true]`가 기본이고 다른 값은 받지 않는다. 1024 아래 포트는 열 수 없으니 앱은 8080처럼 높은 포트에서 듣는다 |
| 이미지 `VOLUME` | 이미지가 선언한 `VOLUME` 경로마다 볼륨이나 tmpfs를 붙여야 한다. 이름 없는 저장소는 만들지 않는다 |
| 이미지 태그 | 태그는 태그 그대로 둔다. 배포가 컨테이너를 만들 때 그 태그를 digest로 풀어 쓴다 |
| 크기 | 서비스 128개, 서비스 하나에 망 16개·볼륨 64개·환경 변수 128개까지 |

`build:`, 호스트 경로 bind mount, `privileged` 같은 키는 받지 않는다. 이미지는 3절처럼 미리 만들어 둔다.

## 3. 앱 컨테이너 이미지 빌드

내 코드로 만든 이미지는 클러스터 안의 내장 registry에 두고 앱이 거기서 받게 한다. 빌드는 클러스터의 빌드 노드가 rootless BuildKit으로 한다. 관리 PC에 Docker가 없어도 된다.

### 3.1 내장 registry 만들기

registry는 노드에 고정된 볼륨 위에 놓인다. 시스템 관리자가 저장 디렉터리를 등록하고, 테넌트가 그 안에 볼륨과 registry를 만든다.

```sh
# 시스템 관리자: node-a의 /srv/sfc/disk1을 shop 테넌트가 쓰게 한다
sfcli node storage add node-a disk1 --path /srv/sfc/disk1 --tenants shop --capacity 200GiB

# 테넌트
sfcli volume register registry-data --node node-a --storage disk1 --path /srv/sfc/disk1/registry
sfcli registry create shop-registry --volume registry-data --authority registry.shop.test:5443 --max-size 50GiB
sfcli registry show shop-registry          # serving이면 준비됨
sfcli tenant trust add shop registry.shop.test:5443/shop/**   # 시스템 관리자 또는 신뢰 관리 권한자
```

`--authority`는 이미지 이름 앞부분(`registry.shop.test:5443/shop/web:1.0`의 `registry.shop.test:5443`)이 된다. 클러스터 안의 노드는 이 이름을 DNS로 찾지 않고 registry가 있는 노드로 바로 간다. 바깥(개발 PC의 `docker push`)에서도 쓰려면 3.6절처럼 인그레스에 연결한다.

### 3.2 빌드 정책

테넌트마다 한 번, 빌드를 어느 노드에서 얼마의 자원으로 하고 어디로 올리는지 정한다.

```yaml
# build-policy.yaml
version: 1
nodes: {node-a: disk1}          # 빌드 노드: 그 노드의 저장 디렉터리
concurrency: 2
timeout: 30m
cpus: 2
memory: 4GiB
workspace: 10GiB
cache: 20GiB
registry: shop-registry
platforms: [linux/amd64]
builder: registry.shop.test:5443/tools/buildkit:v0.35.1-rootless
cleanup: {threshold: 80%, unused: 14d}
```

```sh
sfcli build policy set -f build-policy.yaml
sfcli node list            # build 칸이 yes인 노드만 빌드한다
```

`builder`는 rootless BuildKit v0.35.1 이미지여야 하고, 테넌트가 그 registry를 믿어야 한다. 빌드 노드는 node.yaml에서 컨테이너와 빌드가 켜져 있어야 한다(`node list`의 `build` 칸이 `no (ENGINE_BUILD_OFF)`면 꺼진 것이다).

### 3.3 빌드 컨텍스트

컨텍스트는 빌드할 파일이 어디서 오는지다. 셋 중 하나를 고른다.

| 종류 | 쓸 때 | 새 버전 만들기 |
| --- | --- | --- |
| `upload` | 관리 PC의 소스를 ZIP으로 올린다 | `sfcli build context upload web web.zip` |
| `git` | Git 저장소의 브랜치를 따른다 | `sfcli build context upload web`(지금 commit), 또는 `automatic: true`로 새 commit마다 자동 |
| `draft` | 노드에서 파일을 바로 고친다 | `sfcli build draft put …` 뒤 `sfcli build draft freeze web` |

```yaml
# build-context.yaml
version: 1
kind: upload
node: node-a
dockerfile: Dockerfile
repository: shop/web            # registry 안의 저장소 이름
tags: [latest, "1.0"]
args: {NODE_ENV: production}
secrets:                        # 빌드 중에만 RUN --mount=type=secret,id=npm 으로 읽는다
  - {id: npm, source: npm-token, key: token}
```

```sh
sfcli build context create web -f build-context.yaml
cd ~/src/web && zip -r ../web.zip . && cd ..
sfcli build context upload web web.zip
sfcli build context ls web               # 올라간 파일 확인
```

### 3.4 빌드하고 확인하기

```sh
sfcli build run web --logs               # 최신 버전을 빌드하고 출력을 따라간다
sfcli build list web
sfcli build show BUILD                   # 결과 이미지 digest, 실패 원인
sfcli image list shop-registry shop/web  # 올라간 태그
```

실패하면 `build logs BUILD`가 실패한 단계를 `# failed 단계 (exit code N)`로 보여 준다. `queued`에서 움직이지 않으면 `build show`가 이유(할당량 부족, 동시 빌드 수, 캐시 정리 중)를 알려 준다.

### 3.5 Dockerfile 요령

2.4절의 규칙에 맞게 만들면 app.yaml이 짧아진다.

```dockerfile
FROM docker.io/library/node:22-slim
WORKDIR /app
COPY package*.json ./
RUN --mount=type=secret,id=npm,target=/root/.npmrc npm ci --omit=dev
COPY . .
USER 10001:10001          # 숫자 UID:GID. 이름(node)이나 root는 app.yaml에서 다시 적어야 한다
EXPOSE 8080               # 1024 아래 포트는 못 연다
CMD ["node", "server.js"]
```

- 쓰기가 필요한 경로(`/tmp`, 캐시, 소켓 디렉터리)는 app.yaml에서 `tmpfs`로 준다.
- `VOLUME`을 선언하면 그 경로에 볼륨이나 tmpfs를 꼭 붙여야 한다. 꼭 필요하지 않으면 선언하지 않는다.
- 비밀값을 `ARG`나 `ENV`로 넣지 않는다. 빌드 중에는 `secrets`, 실행 중에는 8절의 비밀값을 쓴다.

### 3.6 개발 PC에서 docker push로 올리기

빌드를 클러스터 밖에서 할 때는 registry를 인그레스에 연결하고 짧은 수명의 비밀번호로 `docker login`한다. 도메인과 인증서는 [운영 설명서 4.2절](operations.md#42-도메인과-인증서)로 먼저 준비한다.

```sh
sfcli ingress registry set registry.shop.test:5443 --registry shop-registry
sfcli registry login shop-registry --repository shop/web --push | \
  docker login registry.shop.test:5443 --username admin --password-stdin
docker push registry.shop.test:5443/shop/web:1.0
```

### 3.7 app.yaml에서 쓰기

```yaml
services:
  web:
    image: registry.shop.test:5443/shop/web:1.0
```

- 같은 태그에 새 이미지를 올린 뒤 같은 app.yaml로 다시 `app deploy`하면 새 digest로 컨테이너를 바꾼다. 태그를 바꿔 배포하면 어느 버전이 도는지 `app history`에서 알아보기 쉽다.
- 앱이 쓰는 이미지는 지워지지 않는다. 오래된 이미지는 `sfcli registry prune shop-registry --older-than 720h --keep 5 --dry-run`으로 보고 지운다.

## 4. 여러 노드에 걸친 앱

### 4.1 서비스마다 노드 정하기

서비스마다 `x-sfc.node`를 다르게 적으면 한 앱이 여러 노드에 걸친다. 서비스끼리는 망으로 이야기하므로, 그 망이 두 노드에 모두 열려 있어야 한다.

```yaml
# network.yaml: 두 노드에 연다
version: 1
name: shop-net
members:
  node-a: {subnet: 10.240.10.0/24}
  node-b: {subnet: 10.240.20.0/24}
dns:
  zone: shop.sfc.test
```

```yaml
# app.yaml
name: shop
services:
  web:
    image: registry.shop.test:5443/shop/web:1.0
    user: "10001:10001"
    tmpfs: ["/tmp:size=16m,mode=1777"]
    environment:
      DB_HOST: db                # 같은 앱의 서비스 이름으로 찾는다(4.4절)
    depends_on:
      db: {condition: service_healthy}
    networks:
      app: {}
    x-sfc:
      node: node-a
      ready: {http: /readyz, port: 8080}
  db:
    image: registry.shop.test:5443/shop/postgres:16
    user: "10001:10001"
    tmpfs: ["/tmp:size=32m,mode=1777", "/var/run/postgresql:size=4m,uid=10001,gid=10001,mode=0750"]
    volumes:
      - {type: volume, source: pgdata, target: /var/lib/postgresql/data}
    healthcheck:
      test: ["CMD", "pg_isready", "-h", "127.0.0.1"]
      interval: 5s
      retries: 12
      start_period: 30s
    networks:
      app: {}
    x-sfc:
      node: node-b
networks:
  app: {external: true, name: shop-net}
volumes:
  pgdata:
    x-sfc: {node: node-b, uid: 10001, gid: 10001, mode: "0700", size: 20GiB}
```

노드가 둘 이상인 망은 노드 사이 터널로 패킷을 나른다. 망의 MTU는 기본 1280이고, 더 크게 쓰려면 모든 노드의 노드망 MTU가 `mtu + 205` 이상이어야 한다([network.yaml](../cli/network.md#networkyaml)).

### 4.2 복제본

같은 서비스를 여러 노드에, 노드마다 여러 개 띄우려면 `node` 대신 `nodes`와 `per_node`를 쓴다.

```yaml
services:
  web:
    image: registry.shop.test:5443/shop/web:1.0
    user: "10001:10001"
    networks:
      app: {}
    x-sfc:
      nodes: [node-a, node-b, node-c]
      per_node: 2                     # 기본 1. 여기서는 모두 6개
      ready: {http: /readyz, port: 8080}
```

- `node`와 `nodes`는 함께 쓰지 못한다. `nodes`에 같은 노드를 두 번 적지 못한다.
- 서비스 하나와 앱 전체의 컨테이너 수는 각각 128개까지다(`REPLICA_LIMIT`).
- 복제본이 둘 이상이면 쓰기 볼륨을 붙이지 못하고(`REPLICA_SINGLE_WRITER_FORBIDDEN`, 읽기 전용 `read_only: true` 마운트는 된다) 고정 주소(`ipv4_address`)를 적지 못한다(`REPLICA_SHARED_STATIC_ADDRESS`). 상태는 DB 같은 단일 서비스에 두고, 복제본은 상태 없이 만든다.
- 같은 노드의 복제본은 같은 호스트 포트(`ports`의 고정 published)를 함께 쓰지 못한다(`HOST_PORT_CONFLICT`).
- 컨테이너 하나하나는 `sfcli app logs shop web --instance TASK`처럼 고른다. TASK는 `app show`에 나온다.

### 4.3 노드 배치를 바꿀 때

- 볼륨이 없는 서비스는 `node`를 바꿔 다시 배포하면 된다. 옛 노드의 컨테이너가 끝난 것을 확인한 뒤 새 노드에서 띄운다.
- `nodes`·`per_node`를 늘리거나 줄이면 늘거나 준 컨테이너만 바뀌고 남는 것은 그대로다.
- 볼륨이 있는 서비스를 옮기는 것은 7.3절의 `volume move`로 한다. 그냥 노드만 바꿔 배포하면 `VOLUME_MOVE_REQUIRED`로 거절한다.

### 4.4 서비스끼리 찾기

망에 `dns`가 있으면 컨테이너마다 이름이 생긴다.

| 이름 | 가리키는 것 |
| --- | --- |
| `<서비스>.<앱>.<zone>` (예: `db.shop.shop.sfc.test`) | 그 서비스의 모든 컨테이너. 복제본이면 모든 복제본의 주소가 함께 나온다 |
| `<별칭>.<zone>` (예: `aliases: [db]`면 `db.shop.sfc.test`) | 망 연결에 적은 별칭 |

컨테이너의 검색 영역은 기본으로 `<앱>.<zone>`, `<zone>`이라 같은 앱 안에서는 `db`만 적어도 된다. 다른 앱의 서비스는 `<서비스>.<그 앱>`이나 별칭으로 부른다. 앞선 컨테이너가 멈췄거나 아직 준비되지 않으면 그 주소는 답에서 빠진다.

### 4.5 인그레스와 복제본

인그레스 줄(9절)이 가리키는 서비스에 복제본이 여럿이면, 인그레스는 모든 복제본에 나눠 보내고 상태 검사(`health`)에 실패한 복제본은 뺀다. 줄의 `node`는 그 줄의 리스너(백엔드 연결과 상태 검사)가 도는 노드다. 그 리스너가 다른 노드의 복제본에는 망 터널로 보낸다. 줄마다 다른 노드를 적을 수 있고, 각 노드의 리스너는 그 노드를 적은 줄만 맡는다. 요청은 인그레스 트리를 거쳐 모든 인그레스 노드가 받아 그 줄의 리스너로 넘기므로, DNS에는 요청을 받을 인그레스 노드 주소를 적는다. 특정 노드에서만 받으려면 트리 배치(`sfcli ingress placement set`)를 쓴다. 인그레스 노드를 여러 대 두면 DNS에 그 노드 주소를 모두 적는다([인그레스 노드 여러 대](../reference/ingress-gateways.md#인그레스-노드-여러-대)).

### 4.6 갱신 순서와 끊김

이미지 같은 설정을 바꾸면 복제본을 노드 하나씩 바꾼다. 새 컨테이너가 healthy가 된 뒤 다음 노드로 가고, 처음 실패한 곳에서 멈춘다. 아직 바꾸지 않은 복제본은 옛 버전으로 계속 돈다.

`app diff`의 `interruption` 칸은 바꾸는 동안 서비스가 멈추는 이유다.

| 값 | 뜻 |
| --- | --- |
| (빈 칸) | 다른 복제본이 계속 받는다 |
| `SINGLE_INSTANCE` | 다른 노드에 복제본이 없다 |
| `VOLUME_WRITER` | 쓰기 볼륨을 넘겨받아야 해서 옛 컨테이너를 먼저 멈춘다 |
| `HOST_PORT` | 같은 호스트 포트를 넘겨받는다 |
| `STATIC_ADDRESS` | 같은 고정 주소를 넘겨받는다 |
| `VOLUME_MOVE` | 볼륨이 다른 노드로 간다 |

## 5. 컨테이너에 망 붙이기

### 5.1 망 정하기

망은 테넌트의 SFCP TUN 망이다. 망 하나가 여러 노드에 열리고, 노드마다 컨테이너 주소 대역이 따로 있다.

```yaml
# network.yaml
version: 1
name: shop-net
mtu: 1280
members:
  node-a: {subnet: 10.240.10.0/24, dynamic: 10.240.10.0/25}
  node-b: {subnet: 10.240.20.0/24, gateway: 10.240.20.1}
dns:
  zone: shop.sfc.test
  upstreams: [1.1.1.1]
```

| 키 | 뜻 |
| --- | --- |
| `members.NODE.subnet` | 그 노드 컨테이너의 주소 대역(IPv4, /29까지) |
| `members.NODE.gateway` | 대역의 게이트웨이. 기본은 대역의 첫 주소 |
| `members.NODE.dynamic` | 자동 배정 범위. 그 밖의 주소는 고정 주소(`ipv4_address`)로 쓴다 |
| `dns.zone` | 망 안 DNS의 영역 이름 |

`sfcli network update -f network.yaml`로 바꾼다. 노드를 더하거나 빼는 것은 남는 컨테이너를 끊지 않는다. 남는 노드의 대역이나 MTU를 바꾸면 그 망을 쓰는 앱을 먼저 멈춰야 한다([바꾸기](../cli/network.md#바꾸기)).

### 5.2 app.yaml에서 붙이기

```yaml
services:
  web:
    networks:
      app:                       # 이 파일 안의 별칭
        aliases: [web, www]      # 선택. 망 DNS에 더할 이름
      # 고정 주소가 필요하면: ipv4_address: 10.240.10.200 (dynamic 밖의 주소)
networks:
  app:
    external: true
    name: shop-net               # 실제 망 이름
```

- 서비스의 `networks`는 위쪽 `networks`에 적은 별칭만 쓴다(`NETWORK_BINDING_REQUIRED`).
- 위쪽 `networks`의 항목은 모두 `external: true`와 `name`이다. `driver`나 `x-sfc`를 적으면 `INVALID_FIELD`, `external`이 없으면 `MANAGED_NETWORK_REFERENCE_REQUIRED`다.
- 서비스가 놓인 노드가 그 망의 `members`에 있어야 한다.
- 주소를 적지 않으면 그 노드 대역의 `dynamic`에서 하나 받는다. 고정 주소는 복제본이 하나일 때만 쓴다.

### 5.3 DNS와 이름

- 별칭(`aliases`)은 망 연결 하나에 32개까지다. 다른 앱이나 서비스가 이미 쓰는 이름은 가져오지 못한다.
- `dns_search`로 검색 영역을, `dns`로 그 서비스만의 바깥 DNS 서버를 더할 수 있다. 컨테이너가 묻는 곳은 언제나 노드의 망 DNS이고, `dns`에 적은 주소는 그 뒤의 upstream이 된다(10.2절).

### 5.4 다른 테넌트와 잇기

테넌트의 망은 서로 닿지 않는다. 다른 테넌트의 서비스에 닿으려면 둘 중 하나를 쓴다.

| 방법 | 범위 | 명령 |
| --- | --- | --- |
| route | 노드 한 대의 정한 포트만 통과시킨다. 양쪽 테넌트가 승인한다 | `sfcli route propose to-db --from shop/shop-net@node-a --to db/db-net@node-a --tcp 5432` 뒤 양쪽 `sfcli route approve to-db` |
| 가상 브릿지 | 두 망을 통째로 잇는다 | `sfcli network bridge create link --network shop-net --to payments/ledger-net` 뒤 상대가 `approve`. 열리면 양쪽 망의 컨테이너가 서로 닿는다([가상 브릿지](../cli/network.md#가상-브릿지)) |

## 6. 여러 망이 모이는 컨테이너

서비스 하나는 망을 16개까지 붙일 수 있다. 바깥 요청을 받는 망과 DB가 있는 망을 나누고, 그 사이에 선 API 서비스만 두 망에 붙이는 식으로 쓴다.

```yaml
# 먼저 망 두 개를 만든다
# front.yaml: name: shop-front, members: node-a {subnet: 10.240.10.0/24}, dns.zone: front.shop.sfc.test
# back.yaml:  name: shop-back,  members: node-a {subnet: 10.241.10.0/24}, dns.zone: back.shop.sfc.test
name: shop
x-sfc:
  ingress:
    - node: node-a
      host: shop.example.com
      service: api
      port: 8080
      network: front               # 망이 둘 이상인 서비스는 인그레스가 들어올 망을 적는다
services:
  api:
    image: registry.shop.test:5443/shop/api:1.0
    user: "10001:10001"
    environment:
      DB_HOST: db.shop.back.shop.sfc.test
    networks:
      front: {aliases: [api]}
      back: {}
    x-sfc:
      node: node-a
      ready: {http: /readyz, port: 8080}
  db:
    image: registry.shop.test:5443/shop/postgres:16
    user: "10001:10001"
    networks:
      back: {aliases: [db]}        # db는 back 망에만 있어 바깥 망에서 보이지 않는다
    x-sfc:
      node: node-a
networks:
  front: {external: true, name: shop-front}
  back: {external: true, name: shop-back}
```

규칙:

- 서비스가 놓인 노드가 붙인 모든 망의 `members`에 있어야 한다.
- 별칭을 사전 순으로 놓았을 때 첫 망이 그 컨테이너의 **주 망**이다(위 예에서 `back`). 컨테이너는 만들 때 모든 망에 함께 붙어 뜬다.
- 인그레스 줄은 서비스 망이 하나면 `network`를 빼도 되고, 둘 이상이면 꼭 적는다(`INGRESS_NETWORK_REQUIRED`).
- 컨테이너의 DNS는 붙은 망들의 망 DNS를 차례로 쓴다. 이름은 망마다 그 망의 zone 아래에 생기므로, 다른 망의 서비스는 그 망의 이름(`db.shop.back.shop.sfc.test`)이나 별칭으로 부른다.
- 망 사이를 컨테이너가 이어 주지는 않는다. `front`의 다른 컨테이너가 `back`에 닿으려면 그 컨테이너도 `back`에 붙여야 한다.

다시 배포하며 망을 붙이거나 뗄 때:

| 바꾼 것 | 일어나는 일 |
| --- | --- |
| 주 망이 아닌 망을 더하거나 뺌 | 컨테이너를 그대로 두고 그 자리에서 붙이거나 뗀다. 프로세스는 계속 돈다 |
| 주 망을 바꾸거나 뺌, 망의 고정 주소를 바꿈 | 컨테이너를 새로 만든다 |
| 볼륨이 붙은 서비스의 망 변경 | 지금은 언제나 새로 만든다 |
| 망을 모두 뺌 | 거절한다. 망은 적어도 하나 있어야 한다 |
| 망 자체의 대역·MTU 변경(`network update`) | 그 망의 모든 컨테이너를 새로 만든다 |

## 7. 데이터: 볼륨

### 7.1 앱 볼륨

app.yaml의 `volumes`에 적은 볼륨은 그 앱의 볼륨이다(`앱/볼륨`). 처음 배포할 때 만들어지고, 앱을 내려도 지워지지 않는다.

```yaml
services:
  db:
    volumes:
      - {type: volume, source: pgdata, target: /var/lib/postgresql/data}
    x-sfc: {node: node-b}
volumes:
  pgdata:
    x-sfc:
      node: node-b       # 서비스의 노드와 같아야 한다
      uid: 10001         # 새 볼륨이면 uid·gid·mode를 꼭 적는다(VOLUME_X_SFC_REQUIRED)
      gid: 10001
      mode: "0700"
      size: 20GiB        # 예약할 공간. 노드에 볼륨 한도가 있으면 꼭 적는다
```

- 볼륨은 언제나 이름 있는 볼륨(`type: volume`)이다. 호스트 경로 마운트는 받지 않는다(`NAMED_VOLUME_REQUIRED`).
- 쓰기 볼륨은 한 번에 컨테이너 하나만 쓴다. 그래서 그 서비스를 바꿀 때는 옛 컨테이너를 먼저 멈춘다(`VOLUME_WRITER`).
- `sfcli volume show shop/pgdata`, `sfcli volume usage shop/pgdata`로 상태와 사용량을 본다.

### 7.2 미리 있는 디렉터리 쓰기

노드에 이미 있는 데이터는 테넌트 볼륨으로 올리고 `external: true`로 가리킨다.

```sh
sfcli volume register files --node node-a --storage disk1 --path /srv/sfc/disk1/files
```

```yaml
volumes:
  files: {external: true, name: files}
```

### 7.3 백업, 복원, 옮기기

```sh
sfcli app down shop                                        # 볼륨을 쓰는 컨테이너를 정상 종료
sfcli volume backup create shop/pgdata --max-size 30GiB
sfcli volume restore shop/pgdata b-20261207-030000 --to shop/pgdata2 --max-size 30GiB
sfcli volume move shop/pgdata -f app.yaml --max-size 30GiB --dry-run --save-plan move.json
sfcli volume move --plan move.json
```

- 볼륨 백업은 파일을 그대로 묶은 사본이다. DB 덤프가 아니라서 컨테이너가 정상 종료(종료 코드 0이나 SIGTERM의 143)한 뒤에만 받는다. 앱을 멈추지 못하면 DB 자체의 덤프 도구를 쓴다.
- 복원은 언제나 새 볼륨(`--to`)에 한다. app.yaml의 볼륨 이름을 새 것으로 바꿔 배포해야 쓰인다.
- `move`는 app.yaml에서 볼륨과 서비스의 `node`를 새 노드로 바꾼 뒤 쓴다. 앱을 멈추고 복사하고 새 노드에서 띄운다. 옛 사본은 원래 노드에 남으니 확인한 뒤 `sfcli volume delete shop/pgdata --retained 이동ID`로 지운다.
- 내린 앱을 오래 둘 때는 `sfcli app archive shop`으로 볼륨을 압축·봉인해 보관하고, 쓸 때 `sfcli volume unarchive`로 푼다.
- 컨테이너 없이 파일 하나를 넣고 뺄 때는 `sfcli volume files get|put`을 쓴다.

## 8. 비밀값

비밀값(Secret)은 테넌트의 Vault 트리에 둔다. app.yaml에는 값이 아니라 이름만 적는다.

### 8.1 만들고 값 넣기

```sh
sfcli secret init root                         # 테넌트에서 처음 한 번
sfcli secret group create common --parent root
sfcli secret create db --parent common --key DB_PASSWORD
sfcli secret put db --file DB_PASSWORD=./db-password.txt
```

앱 하나만 쓰는 값은 `--app shop`을 붙여 앱 범위에 둔다(`sfcli secret create db --app shop --key DB_PASSWORD`). 어떤 명령도 값을 다시 보여 주지 않는다.

### 8.2 app.yaml에서 쓰기

```yaml
services:
  web:
    secrets:
      - source: db-password          # 아래 secrets의 이름
        # target 기본: /run/secrets/db-password, uid·gid 기본 10001, mode 기본 0400
    environment:
      DB_PASSWORD_FILE: /run/secrets/db-password
    x-sfc:
      secrets:
        from: [db]                   # 값을 찾을 곳: secret·그룹 이름. 앞에 적은 것이 이긴다
        env:
          - {source: api-token, name: API_TOKEN}   # 파일 대신 환경 변수로
secrets:
  db-password:
    x-sfc: {key: DB_PASSWORD}        # from에서 찾을 키 이름
  api-token:
    x-sfc: {key: TOKEN}
```

- `x-sfc.secrets.from`의 이름은 범위를 적지 않으면 앱 범위, 테넌트, 클러스터 순서로 찾는다. `sfcli secret resolve db --app shop`이 어디서 가져오는지 보여 준다. 그룹은 `group/이름`으로 적는다.
- 파일(`/run/secrets/...`)로 받는 것을 권한다. 환경 변수는 프로세스 목록이나 덤프에 드러나기 쉽다.
- 그룹에 비밀번호를 걸어 두었으면(`sfcli secret group password`) 그 그룹을 쓰는 앱을 처음 배포할 때 비밀번호를 묻는다. 스크립트는 `--group-password-fd REALM/GROUP=FD`로 준다.
- 값을 바꾼 뒤(`secret put`) 컨테이너가 새 값을 읽게 하려면 앱을 다시 배포하거나 재시작한다.

## 9. 밖에서 들어오기: 인그레스와 포트

### 9.1 인그레스 줄

도메인으로 앱을 열려면 app.yaml에 `x-sfc.ingress` 줄을 적는다. 줄 하나가 주소 하나와 대상 하나다.

```yaml
x-sfc:
  ingress:
    - node: vps1                 # 이 줄의 리스너가 도는 노드. 줄마다 다르게 적을 수 있다
      host: shop.example.com
      path: /                    # 기본 /
      service: web
      port: 8080
      health: /readyz            # 이 경로가 실패하는 컨테이너에는 보내지 않는다
      gateway: external          # external(기본) | local
    - node: vps1
      host: shop.example.com
      path: /api
      service: api
      port: 8080
      limits: {timeout: 60s}       # 선택. 이 자리의 한도(기본 timeout 30s, body 8MiB, 동시 요청 64)
```

- `node`는 그 줄의 리스너(백엔드 연결과 상태 검사)가 도는 노드다. 그 노드의 게이트웨이를 클러스터에 둬야 한다(`sfcli ingress gateways set`). `node`를 적지 않은 줄은 첫 줄의 노드를 쓴다.
- 요청은 인그레스 트리를 거쳐 모든 인그레스 노드가 받아 그 줄의 리스너로 넘긴다. 도메인의 DNS는 요청을 받을 인그레스 노드의 공인 주소를 가리키게 한다. 특정 노드에서만 받으려면 `sfcli ingress placement set`을 쓴다.
- host는 시스템 관리자가 트리에 더한 도메인 아래여야 한다. 테넌트 도메인(`sfcli domain list`의 주인이 내 테넌트) 아래면 바로 열리고, 클러스터 도메인 아래면 시스템 관리자가 승인할 때까지 트래픽을 받지 않는다(`sfcli app show`가 `waiting for approval`을 보여 준다). 어느 도메인에도 들지 않으면 `INGRESS_DOMAIN_UNKNOWN`이다.
- 다른 앱이 이미 가진 host·경로는 받지 않는다. 한 앱 안에서 같은 host·path의 두 줄은 한 자리의 두 항목이 되고, 모두 `weight`를 적으면 그 비율로 나눈다(새 버전에 10%만 보내기 같은 데 쓴다).
- 포트를 적지 않으면 :80과 :443에서 받는다. 인증서가 있으면 :80은 :443으로 넘긴다. 인증서와 도메인 준비는 [운영 설명서 4절](operations.md#4-공인-ingress-노드)에 있다.
- 줄을 지우고 다시 배포하면 그 주소는 닫힌다. 그 노드의 마지막 줄이었어도 그 노드의 리스너까지 내려간다. 컨테이너, 망, 볼륨은 지우지 않는다. 첫 줄을 지우거나 줄 순서를 바꿔도 남는 노드의 리스너는 그대로다.
- 옛 리스너는 새로 만들거나 바뀐 리스너가 건강해진 뒤에 내려간다. 그래서 줄을 다른 노드로 옮겨도 그 주소는 끊기지 않는다. 새 리스너가 건강해지지 않으면 옛 것이 계속 받고, `sfcli app show`가 무엇을 기다리는지 보여 준다. 이때 고친 파일이나 되돌린 파일로 바로 다시 배포할 수 있다. 다만 같은 배포가 그 줄이 보내는 서비스의 컨테이너를 교체하면, 옛 리스너는 교체 전에 먼저 내려간다. 이때 그 줄을 다른 노드로 옮긴 것이라면 새 리스너가 뜰 때까지 그 주소만 잠깐 비고, 다른 줄은 끊기지 않는다.
- `prune`을 켜지 않은 CD 동기화는 지운 줄을 그대로 둔다. 닫으려면 `sfcli app deploy`를 한 번 한다.
- 배포 뒤 `sfcli ingress tree shop.example.com`으로 실제 자리와 상태를 본다. 들어가지 못한 줄은 `INGRESS_*` 코드로 이유가 나온다.

### 9.2 노드 포트 바로 열기

HTTP가 아닌 서비스(게임 서버, MQTT 등)는 Compose `ports`로 그 노드의 포트에 바로 연다.

```yaml
services:
  mqtt:
    ports:
      - "1883:1883"          # published:target, 기본 tcp
      - "5683:5683/udp"
```

같은 노드에서 같은 포트를 쓰는 다른 컨테이너가 있으면 `HOST_PORT_CONFLICT`다. 노드 방화벽을 켰다면 그 포트를 열어야 한다(`sfcli node firewall allow node-a tcp/1883`).

## 10. 밖으로 나가는 연결과 DNS

### 10.1 바깥 연결 허용 목록

앱이 클러스터 밖으로 나갈 수 있는 곳은 클러스터, 테넌트, 앱 세 단계의 허용 목록을 합친 것이고, 어느 단계의 금지 목록이든 이긴다.

```yaml
x-sfc:
  egress: [api.example.com, "*.stripe.com", 203.0.113.10]
```

- 앱 목록은 주소 하나와 도메인만 받는다. 범위(`1.1.1.0/24`, `0.0.0.0/0`)는 테넌트 목록에 넣는다(`sfcli egress allow add 0.0.0.0/0 --tenant shop`).
- `sfcli egress show --tenant shop --app shop`이 합친 결과를 보여 준다.
- 세 목록이 모두 비어 있으면 밖으로 나가는 연결은 모두 막힌다. 앱이 외부 API나 패키지 저장소에 닿아야 하면 먼저 목록에 넣는다.
- 도메인 항목은 노드가 그 이름을 풀어 나온 주소를 연다. 사설 대역은 클러스터 목록에서만 열린다([바깥 연결 허용 목록](../cli/cluster.md#바깥-연결-허용-목록)).

### 10.2 바깥 이름 확인(upstream DNS)

컨테이너는 언제나 노드의 망 DNS에 묻고, 망 DNS가 모르는 이름은 upstream에 묻는다. upstream은 클러스터, 테넌트, 앱 순서로 정한다.

```yaml
x-sfc:
  dns:
    upstreams: [1.1.1.1, "9.9.9.9:53"]   # 4개까지
    deny: [203.0.113.0/24]
```

실패 기록은 `sfcli dns status`, `sfcli dns failures --app shop`으로 본다.

## 11. 상태 검사와 시작 순서

| 키 | 하는 일 |
| --- | --- |
| `healthcheck` | Compose와 같다. 컨테이너 안에서 명령을 돌려 health를 정한다 |
| `x-sfc.ready: {http: /readyz, port: 8080}` | 노드가 그 HTTP 경로에 GET을 보내 200이면 준비된 것으로 본다. 이미지에 검사 도구가 없을 때 편하다 |
| `x-sfc.ready: healthcheck` | `healthcheck`를 준비 확인으로 쓴다 |
| `depends_on: {db: {condition: service_healthy}}` | db의 모든 컨테이너가 healthy가 된 뒤 시작한다. `service_healthy`는 상대에 `healthcheck`나 `ready`가 있어야 한다. 그 밖에 `service_started`(기본), `service_completed_successfully` |
| `stop_grace_period`, `stop_signal` | 멈출 때 기다리는 시간과 신호. DB는 넉넉히 준다(예: `2m`). 볼륨 백업·이동은 정상 종료여야 하므로 중요하다 |
| `x-sfc.lifecycle` | JavaScript 상태 검사 스크립트를 붙인다([lifecycle](../cli/lifecycle.md), 예: [lifecycle.example.app.yaml](../examples/php-mysql/lifecycle.example.app.yaml)) |

## 12. 운영

```sh
sfcli app list
sfcli app show shop                       # 배포 상태, health, 마지막 작업, 인그레스 host 상태
sfcli app logs shop web -f                # 마지막 200줄 뒤 계속
sfcli app exec shop web -i -t -- /bin/sh  # 실행 중인 컨테이너에서 명령 한 번
sfcli app top shop web --watch
sfcli app stats shop web
sfcli app restart shop web                # 같은 컨테이너를 제자리에서 재시작
sfcli app history shop                    # 배포한 버전 목록
sfcli app source shop --revision 3 > app.yaml   # 그 버전의 app.yaml 원문
sfcli app down shop                       # 컨테이너를 모두 멈추고 지운다(볼륨은 남는다)
sfcli events --app shop                   # 재시작·실패 같은 진단 이벤트
```

- **되돌리기**: 앞 버전의 원문을 `app source`로 꺼내 그대로 `app deploy -f`한다.
- **끊긴 명령**: `deploy`·`down`은 작업 ID를 남긴다. `sfcli op show ID`로 결과를 보고 `sfcli op resume ID`로 이어 간다. 같은 배포를 새로 보내지 않는다.
- **결과를 모름(종료 코드 4)**: 배포는 계속되고 있다. `op show`로 확인한다. 한 단계가 "sent but unknown"이면 `sfcli app resend shop`.
- **로그 보관**: `x-sfc.logs.keep: 7d`(앱 전체)나 서비스의 `x-sfc.logs.keep`으로 정한다. 좁은 범위가 이긴다. `sfcli app clear-logs shop`은 노드에 보관한 로그를 지운다.

## 13. Git 브랜치에서 자동 배포 (CD)

app.yaml에 `x-sfc.cd`를 적으면 그 앱은 Git 브랜치의 app.yaml을 따른다.

```yaml
x-sfc:
  cd:
    repository: https://git.example/team/shop.git
    branch: main
    path: deploy/app.yaml
    credential: git-readonly   # 비공개 저장소를 읽을 노드 자격 이름
    poll: 1m
    sync: manual               # manual: 새 commit마다 승인 | auto: 바로 배포
    drift: report
    prune: false
```

```sh
sfcli app deploy -f app.yaml       # 처음 한 번. 이 파일이 첫 실행이고 그 뒤 Git을 따른다
sfcli cd show shop                 # 지금 후보 commit과 실행 중인 commit
sfcli cd diff shop                 # 후보가 바꾸는 것
sfcli cd approve shop              # sync: manual일 때
sfcli cd pause shop                # 잠깐 멈추기
```

- 정책을 바꾸려면 블록만 고친 파일을 `app deploy`한다. 블록을 뺀 파일을 배포하면 CD가 꺼진다(확인을 묻는다).
- 승인 대기는 `sfcli approval list`에도 모인다.

## 14. 단독 컨테이너

디버그 셸이나 일회성 작업처럼 앱에 넣고 싶지 않은 컨테이너 하나는 서비스 하나짜리 app.yaml로 띄운다.

```yaml
# debug.yaml
services:
  debug:
    image: docker.io/library/busybox:1.37
    user: "10001:10001"
    networks:
      app: {}
networks:
  app: {external: true, name: shop-net}
```

```sh
sfcli standalone run debug -f debug.yaml --node node-a --mode shell   # 기본 1시간 뒤 지워지는 임시
sfcli standalone attach debug -i -t
sfcli standalone extend debug 2h
sfcli standalone keep debug --restart on-failure                      # 영구로 바꾸기
sfcli standalone remove debug
```

임시(temp) 단독 컨테이너는 루트 파일시스템이 쓰기 가능하고 터미널을 붙일 수 있다. 아무도 붙어 있지 않은 채 `--grace`(기본 10분)가 지나거나 수명(최대 24시간)이 다 되면 지워진다.

## 15. 배포가 거절됐을 때

거절은 `코드: 경로` 모양으로 나온다. 경로가 고칠 곳이다.

| 코드 | 고칠 것 |
| --- | --- |
| `PLACEMENT_REQUIRED` | 서비스에 `x-sfc.node`나 `nodes`를 적는다 |
| `NUMERIC_USER_REQUIRED`, `NONROOT_USER_REQUIRED` | `user: "10001:10001"`처럼 0이 아닌 숫자 UID:GID |
| `IMAGE_NOT_TRUSTED` | `sfcli tenant trust add TENANT REGISTRY/REPO` |
| `NETWORK_BINDING_REQUIRED` | 서비스가 쓴 망 별칭을 위쪽 `networks`에 적는다 |
| `MANAGED_NETWORK_REFERENCE_REQUIRED` | 위쪽 `networks` 항목에 `external: true`와 `name` |
| `INGRESS_NETWORK_REQUIRED` | 망이 둘 이상인 서비스의 인그레스 줄에 `network` |
| `INGRESS_DOMAIN_UNKNOWN` | 시스템 관리자에게 도메인 등록을 요청한다 |
| `INGRESS_GATEWAY_REQUIRED` | 게이트웨이가 켜진 노드에 배치(placement)를 두거나, 그 노드의 게이트웨이(external·local)를 켜고 클러스터에 둔다(`sfcli ingress gateways set`, [운영 설명서 4.1](operations.md#41-가입)) |
| `NODE_ADMISSION_REQUIRED` | 두 검사 중 하나다. 그 노드가 지금 일을 받는지(드레인 중이거나, 지운 이름이면 같은 이름 노드가 다시 가입한 뒤 배포) 보고, 아니면 그 노드를 테넌트의 허용 노드에 넣는다 |
| `REPLICA_SINGLE_WRITER_FORBIDDEN` | 복제본 서비스의 볼륨을 `read_only: true`로, 또는 복제본을 하나로 |
| `REPLICA_SHARED_STATIC_ADDRESS` | 복제본 서비스의 `ipv4_address`를 뺀다 |
| `VOLUME_X_SFC_REQUIRED` | 새 볼륨의 `x-sfc`에 `uid`·`gid`·`mode` |
| `VOLUME_MOVE_REQUIRED` | 볼륨 있는 서비스는 `sfcli volume move`로 옮긴다 |
| `HOST_PORT_CONFLICT` | 그 노드에서 다른 포트를 쓰거나 다른 노드로 |
| `INVALID_FIELD` | 받지 않는 키(`build`, 호스트 경로 마운트, 망의 `driver` 등)를 뺀다 |

배포는 받았는데 컨테이너가 뜨지 않으면 `sfcli op show ID`나 `app deploy`의 마지막 줄에 이유가 나온다. "cannot start: the image runs as root or a named user"는 `user`, "the image declares a VOLUME the service does not mount"는 그 경로에 볼륨이나 tmpfs를 붙이라는 뜻이다. 그 밖에는 [운영 설명서 5절](operations.md#5-문제-해결)을 본다.
