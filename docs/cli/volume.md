# sfcli volume: 볼륨

볼륨은 앱 데이터를 한 노드에 담는다. 앱 볼륨의 이름은 `앱/볼륨`이고, `volume register`로 노드의 기존 디렉터리를 올린 테넌트 볼륨은 `볼륨`만 쓴다. 테넌트는 `--tenant`가 먼저고, 없으면 지금 context의 테넌트를 쓴다.

## 보기

| 명령 | 하는 일 |
|---|---|
| `sfcli volume list [--all]` | 테넌트의 볼륨. `--all`은 모든 테넌트(시스템 관리자) |
| `sfcli volume show 앱/볼륨` | 한 볼륨의 노드, 상태, 예약 크기, 쓰는 서비스, 남은 옛 사본 |
| `sfcli volume usage 앱/볼륨` | 노드가 지금 재어 본 실제 사용량. 등록한 볼륨은 이름만 적으며, 디스크 전체 크기는 나오지 않습니다(0으로 표시) |
| `sfcli volume users 앱/볼륨` | 이 볼륨을 쓰는 앱·서비스 |

`show`의 사용량은 노드가 주기적으로 잰 값이다. 값이 없으면 "모름"이지 0이 아니다. `usage`는 그 자리에서 한 번 더 잰다.

## 만들기와 지우기

```sh
sfcli volume create shop/data --node node-a --uid 10001 --gid 10001
sfcli volume delete shop/data
sfcli volume register files --node node-a --storage disk1 --path /srv/files
sfcli volume register data --node node-a --storage disk1   # <root>/tenants/<테넌트>/data, 없으면 노드가 만든다
sfcli volume unregister files
```

- `register`: 저장 위치에 용량이 정해져 있으면 `--size`가 꼭 있어야 한다. 빠뜨리면 보내기 전에 알려 준다. 서버가 거절하면 이유가 함께 온다(`--size` 필요, 남은 용량 부족, 같은 이름의 볼륨, 다른 볼륨과 겹치는 경로, 볼륨 개수 한도, 복원이 잡고 있는 이름).
- `create`: `--mode`(기본 0750), `--generation`(기본은 1, 지웠거나 취소한 이름이면 다음 번호), `--size`(예약할 공간)를 더 받는다. UID와 GID는 0이 아닌 값을 직접 정한다.
- `delete`: 볼륨과 데이터를 지운다. 아직 만들어지는 중이면 만들기를 취소한다. 서비스가 쓰는 동안은 노드가 거절한다.
- `delete 앱/볼륨 --retained 이동ID`: 이동이 끝난 뒤 원래 노드에 남은 옛 사본만 지운다. 볼륨은 그대로다.
- `register`는 `sfcli node storage`로 등록한 저장 위치 안의 디렉터리를 볼륨으로 올린다. 파일은 그 자리에 있고, `unregister`도 파일을 지우지 않는다. `--path`는 저장 위치 안의 절대 경로이거나, 테넌트 디렉터리(`<저장 위치>/tenants/<테넌트>/`) 기준 상대 경로다. 상대 경로는 `..` 없이 깨끗해야 하고 단계마다 영문자·숫자·`.`·`_`·`-`만 쓰며 8단계까지다. `--path`를 주지 않으면 볼륨 이름을 상대 경로로 쓴다. 상대 경로의 디렉터리가 없으면 노드가 저장 위치 안에서 만들고(`tenants`는 0711, 나머지 0755), 이미 있는 디렉터리는 건드리지 않는다. Raft에는 쓴 그대로의 경로가 남고 풀이는 저장 위치 정의로 결정되며, 만든 디렉터리는 `unregister`로도 지워지지 않는다. 상대 경로는 모든 멤버가 `volume-register-paths` 기능을 가진 클러스터에서만 받는다(절대 경로는 그대로다). 볼륨을 다른 노드로 옮겨도 이 디렉터리의 데이터는 따라가지 않는다. `--root-generation`을 주지 않으면 테넌트의 저장 위치 목록(`sfcli node storage list`)에서 그 저장 위치의 지금 세대를 읽어 쓴다. 그 사이 저장 위치가 다시 등록됐으면 노드가 거절한다. 등록이 `Reserved`나 `Creating`에서 멈추면 `sfcli volume unregister 볼륨`(또는 `volume delete`)이 만들기를 취소한다. 취소한 generation은 다시 쓰지 않으니 같은 이름은 다음 번호로 다시 등록한다.
- `register`에 서버에 없는 폴더를 적으면 등록은 만들어지는 중에 머물고, `volume list`의 상태 칸에 `the folder is not there on server …`가 붙는다(기능 `app-volume-wait-v1`). 폴더를 만들거나 `sfcli volume unregister`로 등록을 취소한다.
- 저장 위치의 디스크를 뺐다가 다시 마운트하면 노드를 재부팅하지 않고, 그 볼륨을 쓰는 서비스를 `sfcli app restart`로 다시 시작한다. 장치 이름이 바뀌어도 된다. 그 볼륨을 쓰는 다른 컨테이너가 아직 돌면 먼저 멈춰야 한다. 같은 파일 시스템(UUID)을 가진 장치가 둘이면(디스크 복제본) 어느 쪽도 받지 않는다. 원본 대신 옛 복제본 하나만 꽂으면 구별하지 못한다.

**받음과 끝남은 다르다.** 노드가 변경을 받으면 `accepted`이고, 실제 노드에서 디렉터리를 만들거나 지우고 확인을 받아야 `done`이다. 명령은 끝날 때까지 기다리며 단계를 보여 준다. `--no-wait`이면 받은 뒤 바로 돌아오고, 나중에 `sfcli op show ID`로 확인한다.

**generation**은 같은 이름의 볼륨을 몇 번째로 만들었는지다. 취소하거나 지운 generation은 다시 쓰지 않는다. `--generation`을 주지 않으면 다음 번호를 쓴다. 지운 볼륨의 이름을 다시 쓰려면 모든 서버에 `deleted-name-reuse` 기능이 있어야 한다. 새 볼륨은 지운 볼륨의 데이터를 이어받지 않는다(등록한 디렉터리는 고른 경로를 그대로 쓴다). 지운 볼륨의 backup은 남고 `volume list`에 `Deleted, N backups kept`로 보이며, `volume restore`로 이름을 정한 새 볼륨에 되살린다. 이동이 남긴 사본이 있으면 먼저 지운다.

## 백업과 복원

```sh
sfcli volume backup create shop/data --max-size 10GiB
sfcli volume backup list shop/data
sfcli volume backup show shop/data b-20261124-230000
sfcli volume backup cancel shop/data b-20261124-230000
sfcli volume backup delete shop/data b-20261124-230000
sfcli volume restore shop/data b-20261124-230000 --to shop/data2 --max-size 10GiB
sfcli volume restore list
sfcli volume restore show r-20261125-010000
sfcli volume restore cancel r-20261125-010000
```

- `backup create`는 `--name`(기본 `b-날짜-시각`, UTC), `--max-entries`(기본 100000)를 더 받는다. `--max-size`는 사본에 잡아 둘 공간이고 꼭 적어야 한다.
- `backup create --store 이름`은 볼륨이 있는 노드의 다른 [백업 저장소](backup-store.md)에 백업을 둔다. 주지 않으면 그 노드의 `default` 저장소(노드의 기본 백업 디렉터리)다. 저장소에 보존 개수(`keep`)가 있으면 새 백업이 끝날 때 같은 볼륨의 오래된 백업부터 지워지고, `backup list`에 `Deleting (retention)`으로 보인다. 복원 중인 백업은 지우지 않는다.
- 고른 저장소의 디렉터리를 그 노드가 만들거나 쓸 수 없으면 백업은 `backup-store-unavailable`로 실패한다.
- 백업은 볼륨 파일을 그대로 묶은 사본이다. **DB 덤프가 아니다.** 볼륨을 쓰던 컨테이너가 정상으로 멈춘 상태여야 받는다(노드가 확인한다). 정상의 뜻은 이동과 같다. 종료 코드 0이거나, sfc가 보낸 정지 신호로 끝난 경우(SIGTERM이면 143)다.
- 복원은 **언제나 새 볼륨**(`--to`)에 한다. 원래 볼륨을 덮어쓰지 않는다. 새 볼륨은 백업과 같은 노드에 생기고, 앱의 app.yaml에서 새 이름을 가리키게 바꿔 배포해야 쓰인다. `--size`는 새 볼륨의 예약 크기이고 `--max-size`보다 작을 수 없다.
- 복원이 끝나면 파일이 확인된 상태다. 그 안의 DB가 정상으로 뜨는지는 앱을 띄워 봐야 안다.

## 공간 한도 (시스템 관리자)

```sh
sfcli volume backup limits [--node node-a] [--all]
sfcli volume backup limits set --node node-a --max-size 100GiB --max-backups 20 --staging-size 20GiB --staging-backups 2
sfcli volume resize shop/data --size 20GiB
```

- 한 노드에서 백업이 쓸 공간은 클러스터 전체(`--all`) 한도와 테넌트 한도가 둘 다 있어야 쓸 수 있다. 한도가 없으면 백업을 받지 않는다.
- `limits set`에서 빠진 옵션은 지금 값을 그대로 둔다. `--staging-*`은 진행 중인 백업·복원이 잠깐 쓰는 공간이다.
- `--volume-size`와 `--volumes`는 그 노드의 볼륨들이 예약할 공간과 개수를 묶는다. `--all`로 정하면 노드 전체 한도이고, `--tenant`로 정하면 그 테넌트만의 한도다. 자기 한도가 없는 테넌트는 노드 전체 한도를 나눠 쓴다. 테넌트 한도는 `--no-volume-limit`로 없앨 수 있고, 노드 전체 한도는 한 번 정하면 값만 바꿀 수 있다. 0은 새 예약을 막는다. 노드 전체 한도가 생기면 그 노드의 `volume create`에는 `--size`가 꼭 있어야 한다.
- `limits` 표의 `volume-space`·`volumes` 칸은 그 행의 볼륨 한도다. 테넌트 행에 자기 한도가 없고 노드 전체 한도가 있으면 `node-wide`, 둘 다 없으면 `-`이다. 테넌트 행의 `GlobalPresent`·`GlobalOriginal`(JSON)은 노드 전체 행이 있는지를 말할 뿐, 그 테넌트의 값이 아니다.
- `resize`는 볼륨의 예약 크기를 늘린다. 줄이지는 못한다. 예약은 클러스터가 세는 값이지 파일시스템 quota가 아니다.

## 다른 노드로 옮기기

```sh
sfcli volume move shop/data -f app.yaml --max-size 10GiB --dry-run --save-plan move.json
sfcli volume move --plan move.json
```

app.yaml에서 볼륨의 노드를 바꾼 뒤 `move`를 쓴다. 앱을 멈추고, 볼륨을 새 노드로 복사하고, app.yaml대로 다시 배포한다. 복사는 앱이 정상 종료했을 때만 시작한다. 정상 종료란 스스로 종료 코드 0으로 끝났거나, sfc가 보낸 정지 신호로 유예 시간 안에 끝난 경우다(예: SIGTERM이면 143). 유예가 지나 강제 종료(137)됐거나 OOM이면 복사하지 않는다. 옛 사본은 원래 노드에 남는다. 확인한 뒤 `volume delete 앱/볼륨 --retained 이동ID`로 지운다.

- `--dry-run --save-plan 파일`로 계획을 먼저 보고 저장한 뒤, `--plan 파일`로 바로 그 계획을 실행한다. 계획에는 끝나는 시각이 있고, 지나면 다시 만든다.
- 새 노드에 볼륨 예산이 있으면 볼륨의 예약 크기를 거기서 다시 잡는다. 노드 전체 한도(`--all`)가 없으면 계획이 `TARGET_VOLUME_LIMIT_MISSING`, 노드 전체나 테넌트 자기 한도에 남은 공간이나 개수가 모자라면 `TARGET_VOLUME_LIMIT_FULL`, 한도를 정한 뒤 노드 키가 바뀌었으면 `TARGET_VOLUME_LIMIT_OWNER_CHANGED`로 멈추고, CLI가 `volume backup limits --node 노드 set --volume-size … --volumes …`를 안내한다.
- 복사하는 동안 원래 노드의 백업 공간(`--max-size`, `--max-backups`)과 새 노드의 진행 중 공간(`--staging-size`, `--staging-backups`)도 이동 크기(`--max-size`)만큼 잡는다. 둘 다 테넌트 한도와 클러스터 한도(`--all`)가 있어야 한다. 모자라면 계획이 `SOURCE_BACKUP_LIMIT_TENANT|_CLUSTER` 또는 `TARGET_STAGING_LIMIT_TENANT|_CLUSTER`로 멈춘다.
- `--transfer-timeout`(기본 15m, 1s–24h)은 복사가 걸려도 되는 가장 긴 시간이다. 늘려 주지 않는다.
- 계획의 `StoragePreflight`는 새 노드의 남은 공간을 잰 값이다. `State`는 `available`(충분), `insufficient`(모자람), `stale`(오래된 값), `unknown`(모름) 중 하나다. 모름을 0이나 충분으로 읽지 않는다. 이 값은 공간을 잡아 두지 않으며, 새 노드가 준비할 때 다시 확인한다.
- app.yaml이 Secret 그룹 승인을 더 요구하면 그 자리에서 비밀번호를 묻는다. 스크립트에서는 `--group-password-fd 영역/그룹=FD`(여러 번 가능)로 열린 파일 설명자에서 읽게 한다. 승인이 실패해도 받은 이동은 남고, `sfcli op resume ID`로 이어 간다.
- 진행은 `sfcli volume show 앱/볼륨`의 이동 단계로 본다.
- `sfcli volume move cancel 앱/볼륨`은 새 노드가 넘겨받기 전의 이동을 멈춘다. 두 노드가 준비한 것을 지우고 볼륨은 원래 노드에 남는다. 취소는 아무것도 복사하지 않으므로, 앱이 강제 종료됐어도 끝난다. 복사를 시작하기 전에 계획이 끝나면 이동은 이어 갈 수 없다. 복사가 검증된 뒤에는 계획이 끝나도 새 노드에서 앱을 띄운다. `sfcli op show`가 그렇게 알려 주면 취소하고 계획을 다시 만든다. 새 노드는 끝난 계획을 다시 시도하지 않는다.

## 내린 앱의 볼륨 보관하기

```sh
sfcli volume archive admin-key --key-file archive.key   # 처음 한 번 (시스템 관리자)
sfcli volume archive shop/data [--store slow1] [--no-compress] [--max-size 10GiB]
sfcli app archive shop [--store slow1] [--no-compress]
sfcli volume archive list [shop/data]
sfcli volume archive show shop/data [보관이름]
sfcli volume unarchive shop/data [보관이름]
sfcli volume archive cancel shop/data [보관이름]
sfcli volume archive discard shop/data [보관이름]
sfcli volume archive open 묶음디렉터리 --key-file archive.key --out data.tar   # 클러스터 없이
```

내린 앱의 볼륨을 한 파일(묶음)로 묶어 같은 노드의 저장 경로에 두고, 볼륨 디렉터리를 비운다. 묶음은 tar를 zstd로 압축하고(`--no-compress`면 압축하지 않음) 클러스터 키와 관리자 키에 봉인한다. 내려도 저절로 보관하지 않는다. 이 명령이나 웹의 "보관"으로만 보관한다.

- 앱이 내려가 있고 마지막 writer가 정상 종료했어야 한다(`move`와 같은 기준). 아니면 노드가 거절하고 데이터는 그대로다.
- `--store`는 볼륨이 있는 노드의 저장 경로 이름이다. 빠지면 그 노드의 기본 보관 위치(`node storage archive-default`), 그것도 없으면 `default` 저장 경로다. 묶음 크기는 그 저장 경로의 사용량에 들어간다.
- `--max-size`(기본: 볼륨의 예약 크기)는 묶을 수 있는 가장 큰 양이다. 보관하는 동안 저장 경로에 그만큼(조금 더) 잡고, 끝나면 실제 묶음 크기로 바꾼다. 볼륨의 예약 크기는 원래 노드에 그대로 남는다. 되살릴 자리를 지키기 위해서다.
- 보관 이름은 `--name`(기본 `날짜-시각`)이다. `app archive`는 앱의 준비된 볼륨마다 같은 이름으로 보관하고, 이미 보관된 볼륨은 건너뛴다.
- 보관된 볼륨은 `volume list`에서 `Archived`다. 이름·세대·노드가 그대로라서 그 동안 다른 것이 쓰거나 지울 수 없다.
- `unarchive`는 같은 볼륨에 묶음을 풀고 파일을 묶음과 맞춰 본 뒤 묶음을 지운다. 그다음 `sfcli app deploy`로 앱을 다시 띄운다. 풀다가 실패하면 볼륨은 다시 비고 묶음은 남는다(`Archived`, 이유 표시).
- `cancel`은 묶는 중(`Packing`)에만 된다. `discard`는 묶음을 지운다. 볼륨은 빈 채로 풀리고, 그다음 `volume delete`로 지울 수 있다.
- `admin-key`는 새 묶음이 함께 봉인될 관리자 키를 정한다. 키 파일은 `sfcli cluster backup keygen --out 파일`로 만들고, 공개 반쪽만 보낸다. 키 파일은 클러스터 밖에 둔다. 옵션 없이 쓰면 클러스터 키와 관리자 키의 공개값을 보인다. 관리자 키가 없으면 보관을 받지 않는다.
- `open`은 클러스터를 통째로 잃었을 때 쓴다. 로그인하지 않고 이 컴퓨터의 파일만 읽는다. 묶음 디렉터리는 노드 저장 경로의 `.sfc-archive/테넌트/앱/볼륨/보관이름`이고, 안의 `data.mdbk`와 `manifest`를 그대로 복사해 온다. 관리자 키 파일로 봉인을 풀고, 압축을 풀고, manifest와 통째로 맞춰 본 뒤 `--out`에 tar 파일로 쓴다(이미 있으면 쓰지 않는다). 맞지 않으면 쓴 것을 지우고 실패한다. 파일은 `tar -xpf 파일`로 푼다(소유자를 지키려면 root로). 묶음을 쓴 노드 키를 보여 주니 그 노드와 맞는지 확인한다.

## 파일 넣고 빼기

```sh
sfcli volume files ls shop/data conf/
sfcli volume files get shop/data conf/app.ini ./app.ini --max-size 1MiB
sfcli volume files put shop/data ./app.ini conf/app.ini --overwrite
sfcli volume files rm shop/data conf/old.ini
sfcli volume files grant shop/data conf/ bob
sfcli volume files revoke shop/data conf/ bob
sfcli volume files grants [shop/data]
```

컨테이너 없이 파일 하나씩 옮긴다. 경로는 볼륨 안의 상대 경로이고 디렉터리는 `/`로 끝난다. 테넌트 관리자가 아니면 그 디렉터리의 권한(`grant`)이 있어야 한다. 파일 내용은 작업 기록에 남지 않는다. `ls`에 디렉터리를 주지 않거나 `/`를 주면 볼륨 맨 위를 보여 준다(맨 위는 디렉터리 권한(`grant`)만 가진 사용자에게는 보이지 않는다). 읽기(`ls`·`get`)는 서비스가 볼륨에 쓰는 중에도 된다(그 서비스가 쓰는 도중의 파일은 덜 쓴 내용일 수 있다). 바꾸기(`put`·`rm`)는 읽기 전용이라도 볼륨을 붙인 서비스가 있으면 거절하고, 명령은 "volume … is in use"로 끝난다. 읽기가 도는 동안에는 새 쓰기 서비스가 볼륨을 붙이지 못한다. 자세한 제약은 [볼륨 파일](../reference/volume-files.md)에 있다.

## 종료 코드

0 성공, 1 실패, 2 잘못된 명령줄, 3 노드가 거절했거나 실패로 끝남, 4 결과를 아직 모름(`sfcli op show ID`로 확인).
