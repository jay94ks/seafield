# sfcli build: 이미지 빌드

빌드는 세 단계다.

1. **정책** 한 번: 테넌트의 빌드가 어느 노드에서, 얼마의 CPU·메모리·공간으로, 어느 registry로 올라가는지 정한다.
2. **컨텍스트**: 빌드할 파일이 어디서 오는지 정한다. ZIP 올리기(`upload`), Git 저장소(`git`), 여기서 고치는 초안(`draft`) 셋 중 하나다. 파일 묶음을 저장할 때마다 번호가 붙은 **버전**이 하나 생긴다.
3. **빌드**: 컨텍스트의 버전 하나로 이미지를 만든다.

```sh
sfcli build policy set -f build-policy.yaml
sfcli build context create web -f build-context.yaml
sfcli build context upload web web.zip
sfcli build run web --logs
```

## 정책

| 명령 | 하는 일 |
|---|---|
| `sfcli build policy show` | 지금 정책을 아래 파일 모양으로 출력한다. `-o json`은 기록 그대로다 |
| `sfcli build policy set -f build-policy.yaml` | 정책을 정하거나 바꾼다(바꿀 때는 묻는다) |
| `sfcli build policy delete` | 정책을 지운다(묻는다). 컨텍스트를 먼저 지우고, 열린 업로드가 없어야 한다. 정책이 가리키던 registry를 이미 지웠어도 된다. 끝난 빌드 기록과 이미지는 남는다 |

```yaml
# build-policy.yaml
version: 1
nodes: {node-a: data}        # 빌드 노드: 그 노드의 저장 경로(sfcli node storage)
concurrency: 2               # 동시에 도는 빌드 수 (1-32)
timeout: 30m                 # 빌드 하나의 최대 시간 (최대 24h)
cpus: 2                      # 빌드 하나가 쓰는 CPU 수
memory: 4GiB
workspace: 10GiB             # 컨텍스트 하나를 펼친 최대 크기
cache: 20GiB                 # 노드별 빌드 캐시 목표 크기
registry: shop-registry      # 만든 이미지를 올릴 내장 registry
platforms: [linux/amd64]
builder: registry.example/moby/buildkit:v0.35.1-rootless   # 태그 그대로 저장한다
cleanup: {threshold: 80%, unused: 14d}   # 캐시가 80%를 넘거나 14일 안 쓰이면 정리
```

- `builder`는 rootless BuildKit v0.35.1 이미지여야 한다. 태그는 digest로 고정하지 않고 적힌 그대로 저장한다. 빌드를 시작할 때마다 sfcd가 그 태그를 저장소에서 한 번 해석하고, 그 digest를 빌드 노드로 받아 그 빌드의 컨테이너를 만든다. 그 digest는 그 빌드 기록에만 남는다. `repo@sha256:…`로 적으면 그 이미지만 쓴다. 저장소에 닿지 않거나 저장소에 그 태그가 없으면, 그 빌드 노드가 그 태그로 마지막에 받은 이미지로 빌드하고 빌드 기록에 그렇게 남긴다. 그 사본도 없으면 빌드는 `SOURCE_FETCH`로 실패한다. 신뢰나 권한이 막은 경우에는 사본을 쓰지 않는다. 어느 쪽이든 그 registry를 테넌트가 믿어야 한다(`sfcli tenant trust add`).
- `cleanup.unused`는 `14d`처럼 일 단위로 적는다(`336h`도 받는다). `threshold`는 `%`를 붙인다.
- `secrets[].source`는 app.yaml과 같은 모양이다. 이름만 적으면 테넌트 Secret, `cluster/이름`은 클러스터 Secret이다.
- 빌드 노드의 저장 경로는 `sfcli node storage`로 등록한 것을 볼륨과 함께 쓴다. 노드 기본 저장 경로(`default`)도 고를 수 있다.

## 컨텍스트와 버전

| 명령 | 하는 일 |
|---|---|
| `sfcli build context list` · `show CONTEXT` | 목록과 설정. `show -o yaml`은 build-context.yaml 모양 |
| `sfcli build context create CONTEXT -f build-context.yaml` | 컨텍스트를 만들거나 설정을 바꾼다(바꿀 때는 묻는다) |
| `sfcli build context delete CONTEXT` | 컨텍스트를 지운다. 버전이 남아 있으면 먼저 `--version`으로 지운다 |
| `sfcli build context delete CONTEXT --version N` | 버전 하나를 지운다. 그 버전으로 만든 빌드가 남아 있으면 먼저 `sfcli build delete`로 지운다 |
| `sfcli build context upload CONTEXT FILE.zip` | upload 컨텍스트: ZIP(최대 500MB)을 새 버전으로 올린다 |
| `sfcli build context upload CONTEXT` | git 컨텍스트: 설정한 ref의 지금 commit을 새 버전으로 저장한다 |
| `sfcli build context check CONTEXT` | git 컨텍스트의 저장소를 읽을 수 있는지, Dockerfile과 FROM 이미지가 괜찮은지 본다. 실패하면 종료 코드 3 |
| `sfcli build context versions CONTEXT` | 남아 있는 버전, 최신부터 |
| `sfcli build context ls CONTEXT [--version N]` | 버전의 파일 목록(기본 최신 버전) |
| `sfcli build context cat CONTEXT PATH [--version N] [-O FILE]` | 버전의 파일 하나 |

```yaml
# build-context.yaml
version: 1
kind: git                    # upload, git, draft
node: node-a                 # 정책의 빌드 노드 중 하나
dockerfile: Dockerfile       # 기본 Dockerfile
args: {NODE_ENV: production}
secrets:                     # 빌드 중에 RUN --mount=type=secret,id=npm 으로 읽는다
  - {id: npm, source: npm-token, key: token}     # 테넌트 Secret
  - {id: ca, source: cluster/corp-ca, key: pem}  # 클러스터 Secret
repository: shop/web         # 정책 registry 안의 repository
tags: [latest]
platforms: [linux/amd64]     # 기본은 정책의 platforms
git:                         # kind git에만
  repository: https://git.example/shop/web.git
  ref: main
  path: web                  # 저장소 안의 하위 경로
  credential: git-read       # 노드의 Git 자격 증명 이름
  automatic: true            # 새 commit이 보이면 버전을 저장하고 빌드한다
```

컨텍스트 이름은 처음 정한 `kind`와 노드(저장 경로)를 지운 뒤에도 그대로 가진다. 둘 중 하나를 바꾸려면 새 이름으로 만든다.

ZIP 올리기가 중간에 끊기면 같은 명령을 같은 `--id`로 다시 실행하거나 `sfcli op resume ID`로 이어 보낸다. 이미 받은 조각은 다시 보내지 않는다.

## 폴더를 바로 빌드하기

`sfcli build FOLDER -t REPOSITORY[:TAG]`는 컨텍스트를 만들지 않고 폴더를 빌더 노드로 보내 빌드한다. 옵션은 `sfcli build --help`가 보여 준다.

클러스터의 모든 노드가 이 기능(`app-folder-build`)을 가진 버전이어야 한다. 아니면 명령은 아무것도 보내지 않고 거절하며, 계정이 노드 목록을 볼 수 있으면 기능이 없는 노드를 알려 준다.

빌더 노드는 폴더 빌드가 남긴 것을 스스로 지운다.

- 캐시와 지난번에 보낸 폴더: `cleanup.unused` 동안 새 빌드가 없거나, 저장 경로를 비우는 중이거나, 정책이 그 노드·저장 경로·builder를 더는 쓰지 않을 때. `unused`가 없으면 기간으로는 지우지 않는다.
- 끝난 빌드의 기록과 로그: 테넌트마다 최신 128개를 남긴다.

지운 것은 이유와 함께 빌더 노드의 sfcd 로그에 남는다.

## 초안(draft)

kind draft 컨텍스트는 파일을 노드에서 바로 고친 뒤 얼려(freeze) 버전으로 저장한다.

| 명령 | 하는 일 |
|---|---|
| `sfcli build draft ls CONTEXT` | 초안의 파일 목록과 지금 revision |
| `sfcli build draft cat CONTEXT PATH [-O FILE]` | 파일 하나 |
| `sfcli build draft put CONTEXT PATH [LOCAL-FILE] [--executable]` | 파일을 쓴다. LOCAL-FILE이 없으면 여기의 PATH 파일 |
| `sfcli build draft rm CONTEXT PATH` | 파일이나 디렉터리를 지운다 |
| `sfcli build draft mv CONTEXT PATH NEW-PATH` | 옮긴다 |
| `sfcli build draft freeze CONTEXT` | 지금 파일들을 새 버전으로 저장한다 |

편집(`put`·`rm`·`mv`)은 작업 기록에 남지 않는 바로 끝나는 호출이다. 같은 `--id`로 다시 하면 한 번만 적용된다. 큰 파일의 `put`이 끊기면 같은 `--id`로 다시 실행하면 남은 조각만 보낸다. `--if-revision N`은 초안이 아직 그 revision일 때만 바꾼다.

## 빌드

| 명령 | 하는 일 |
|---|---|
| `sfcli build run CONTEXT [VERSION] [--logs] [--no-wait] [--group-password-fd REALM/GROUP=FD ...]` | 버전(기본 최신) 하나를 빌드하고 끝날 때까지 기다린다. 빌드 이름은 작업 ID다. 보호된 Vault 비밀을 쓰면 Group 비밀번호를 터미널에서 묻거나 `--group-password-fd`로 읽는다. 컨텍스트의 노드가 빌드하지 않는다고 새로 보고했으면(`node list`의 `build` 칸) 시작하지 않고 `build-disabled`로 끝난다. 시작할 수 없으면 `conflict (코드)`와 할 일을 한 줄로 보여 준다: `BUILD_REGISTRY_STOPPED`(정책의 저장소가 멈춤, 빌드는 그 저장소로 올리므로 먼저 `sfcli registry start`), `BUILD_REGISTRY_NOT_STARTED`(아직 serving 전), `BUILD_REGISTRY_UNKNOWN`, `BUILD_JOB_EXISTS`(같은 `--id`), `BUILD_CONTEXT_GONE`, `BUILD_POLICY_MISSING`, `BUILD_BUILDER_IMAGE_HELD`(빌드 노드 이미지 캐시에서 builder 이미지를 지우는 중), `BUILD_QUEUE_FULL`(끝나지 않은 빌드 128개), `BUILD_TAG_MAINTENANCE`(쓸 태그에 이미지 삭제·GC 대기) |
| `sfcli build list [CONTEXT]` | 빌드 목록, 최신부터 |
| `sfcli build show BUILD` | 빌드 하나의 상태와 결과 이미지. 실패한 빌드는 코드 뒤 괄호에 빌드 노드가 본 원인 한 줄을 보여 준다(예: `failed: SOURCE_FETCH (…)`, URL의 사용자 정보·쿼리는 지운다). base 이미지를 다른 노드의 외부 원천 reader로 받다 실패하면 원인에 그 reader 노드와 답을 적고, 막힌 단계는 그 노드의 sfcd 로그(`sfcli logs --node NODE --sfcd --sub build`)에 남는다. `queued`에서 시작하지 못하는 빌드는 그 이유를 보여 준다: 할당량 부족(노드 전체나 테넌트 할당량에 빌드 정책의 CPU·메모리가 남지 않았거나 테넌트 할당량이 그 노드에 없음), 동시 빌드 수가 다 참, 같은 빌드 캐시 정리 중, 빌드 노드 시계가 뒤처짐. 로컬 폴더 빌드(`sfcli build 폴더`)는 기록을 남기지 않아 여기에 없다. 결과와 원인은 빌드가 끝날 때 출력되고, 원인은 빌드 노드의 sfcd 로그에도 남는다. 엔진 호출이 실패하면 원인에 어느 단계인지와 엔진의 답을 적는다 |
| `sfcli build logs BUILD [-f] [--tail]` | 빌드 출력. `-f`는 끝날 때까지 계속 읽는다. 실패한 빌드는 실패한 단계를 `# failed 단계 (exit code N)`로 보여 주고, 그 단계의 출력이 바로 위에 있다. 빌드 노드의 sfcd 로그에는 `queued`에서 기다리는 이유가 바뀔 때마다 한 줄씩 남는다 |
| `sfcli build cancel BUILD` | 대기 중이거나 도는 빌드를 취소한다 |
| `sfcli build delete BUILD` | 끝난 빌드의 기록을 지운다 |

컨텍스트가 보호된 Vault 비밀을 쓰면 `run`이 그 Group 비밀번호를 묻는다. 기다리다 Ctrl-C를 누르면 기다리기만 멈춘다. 빌드는 노드에서 계속되고 `sfcli build logs BUILD -f`나 `sfcli op show BUILD`로 다시 본다.

## 빌드의 네트워크

빌드는 테넌트의 컨테이너로 다룬다. 빌드마다 그 빌드 노드에만 있는 네트워크(`198.18.0.0/16`에서 잡은 `/29`)를 만들고, 빌드가 끝나면 지운다.

- `RUN`이 바깥에 닿는 범위는 그 테넌트의 바깥 연결 규칙을 그대로 따른다(클러스터와 테넌트의 `sfcli egress` 목록. 앱 목록은 쓰지 않는다). 허용 목록이 비어 있으면 `apt-get`이나 `npm install`은 막힌다. `sfcli egress allow add 도메인 --tenant 테넌트`로 연다. 막힌 곳이 있어 실패한 빌드는 원인에 막힌 주소와 여는 명령을 적는다. 허용해도 열리지 않는 주소(예약·클러스터 안의 주소, 금지 목록)는 명령 대신 `[…]` 안에 이유를 적는다.
- 빌드가 실패하면 원인 뒤에 그 빌드가 거절당한 주소와 포트(TCP·UDP, 앞의 3개)와 여는 명령을 덧붙인다. 빌드 중에 푼 도메인이 있으면 이름을 함께 적는다. 노드의 포트로 간 연결은 여기에 나오지 않는다.
- 도메인은 sfcd의 resolver로 푼다. 공개 이름만 풀리고, 목록에 있는 도메인은 푼 주소가 그때 열린다.
- 앱의 네트워크, 다른 테넌트, 다른 빌드, 노드의 포트에는 닿지 않는다.
- `FROM` 이미지를 받는 것과 만든 이미지를 올리는 것은 sfcd가 하므로 목록에 없어도 된다.
- 빌드 도중 sfcd가 다시 시작하면 그 빌드는 `BUILD_FAILED`(`the builder server restarted`)로 끝나고, 컨테이너와 네트워크는 정리된다.

## 빌드 캐시

| 명령 | 하는 일 |
|---|---|
| `sfcli build cache list [CONTEXT] [--node NODE]` | 노드·컨텍스트별 캐시와 크기 |
| `sfcli build cache show CACHE --node NODE` | 캐시 하나의 항목 |
| `sfcli build cache prune [CONTEXT] [--node NODE] [--cache CACHE] [--entry ID] [--unused-days N]` | 캐시를 비운다. 물어본 뒤 캐시마다 작업 하나를 보낸다(`ID-1`, `ID-2`, ...) |

## 종료 코드

0 성공, 1 실패(빌드 실패 포함), 2 잘못된 명령줄, 3 `context check` 실패, 4 결과를 아직 모름(`sfcli op show ID`로 확인).

노드 쪽 동작(버전이 어떻게 만들어지고 지켜지는지, 빌드가 어떤 자격으로 이미지를 받고 올리는지)은 [빌드 컨텍스트](../reference/image-build-contexts.md)와 [빌드 작업](../reference/image-build-jobs.md)에 있다.
