# sfcli image: registry 안의 이미지

| 명령 | 하는 일 |
|---|---|
| `sfcli image list REGISTRY [REPOSITORY] [--external]` | REPOSITORY가 없으면 repository 목록, 있으면 그 안의 이미지(tag·digest·크기) |
| `sfcli image show IMAGE` | 이미지를 digest로 해석하고 platform과 신뢰 여부를 보여 준다 |
| `sfcli image resolve IMAGE` | digest로 고정한 이름(`name@sha256:...`)만 출력한다. 스크립트용 |
| `sfcli image pull-content IMAGE@DIGEST --kind manifest\|config\|layer [--digest D] [-O FILE]` | manifest, config, layer 하나를 받는다. 실패하면 만들던 파일을 지운다 |
| `sfcli image push IMAGE[:TAG] --registry NAME [--repository R] [--dry-run]` | 이 컴퓨터 Docker의 이미지를 sfcd를 거쳐 내장 registry에 올린다 |
| `sfcli image usages IMAGE` · `usages --source NAME` | 그 이미지(또는 외부 출처)를 쓰는 앱, 작업, 빌드 |
| `sfcli image delete REGISTRY REPOSITORY:TAG\|REPOSITORY@DIGEST [--external] [--dry-run]` | tag 하나나 digest 하나를 지운다. 앱이 쓰는 이미지는 지우지 않는다 |

`delete`는 이미지를 목록에서 지울 뿐 공간은 비우지 않는다. 공간은 `sfcli registry gc REGISTRY`가 비운다. 여러 이미지를 조건으로 지울 때는 `sfcli registry prune`을 쓴다.

```sh
sfcli image list shop-registry shop/web
sfcli image resolve registry.shop.test:5443/shop/web:latest
sfcli image delete shop-registry shop/web:old && sfcli registry gc shop-registry
```

`pull-content`는 터미널에 바이너리를 찍지 않는다. `-O FILE`(새 파일, 0600)이나 파이프로 받는다. 큰 layer는 `--timeout`을 늘린다.

## push

```sh
sfcli image push shop/web:v2 --registry shop-registry
```

- 이 컴퓨터에는 registry의 DNS 이름도 인증서도 필요 없다. 연결한 sfcd가 registry에 쓴다. 권한은 `registry login --push`와 같다(registry 관리).
- 이미지는 컨테이너 엔진(`DOCKER_HOST`)에서 읽는다. 저장소는 IMAGE에서 registry 주소를 뺀 경로(`--repository`로 바꾼다), 태그는 IMAGE의 태그(없으면 `latest`)다.
- 올리는 동안 사용자 캐시 폴더(`XDG_CACHE_HOME`, 보통 `~/.cache`)에 이미지의 임시 사본을 둔다. 시작 전에 빈 공간을 확인하고, 명령이 어떻게 끝나든 지워진다. 그 크기는 `--dry-run`에도 나온다.
- 계획(`add`·`same`·`move`)을 먼저 보여 준다. `move`는 그 태그를 쓰는 앱을 함께 보이고 확인을 받는다(`-y`로 건너뜀).
- registry에 이미 있는 layer는 보내지 않으므로, 끊기면 같은 명령을 다시 돌린다. 32MiB보다 큰 layer는 registry가 받은 데까지(32MiB 단위) 남아 있어 그 뒤부터 보낸다. 이어 보낼 위치는 사용자 캐시 폴더에 적는다. 이 기능이 없는 sfcd에는 layer를 통째로 보낸다.
- 엔진이 내주는 platform 하나를 올리고 어느 것인지 보여 준다.
