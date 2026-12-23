# 백업 저장소

백업 저장소는 볼륨 백업을 두는 곳이다. 이 버전의 저장소는 모두 **한 노드의 디렉터리**(종류 `node-path`)이고, 볼륨 백업은 그 볼륨이 있는 노드의 저장소에 둔다. S3 같은 바깥 저장소는 0.1.1에서 더한다.

노드마다 `노드/default` 저장소가 있다. 그 노드의 기본 백업 디렉터리(sfcd 상태 디렉터리 안)이고 지울 수 없다. 누가 쓸지와 보존 개수는 바꿀 수 있다.

```sh
sfcli backup-store list                      # 모든 저장소(시스템 관리자)
sfcli backup-store list --usable-by shop     # shop 테넌트가 고를 수 있는 저장소
sfcli backup-store show node-b/disk2
sfcli backup-store add node-b/disk2 --path /mnt/disk2/backups --all-tenants --keep 7
sfcli backup-store add node-b/team --path /mnt/disk2/team --allow-tenant shop --allow-tenant payments
sfcli backup-store set node-b/disk2 --keep 14
sfcli backup-store set node-b/default --all-tenants=false --add-tenant shop
sfcli backup-store set node-b/team --remove-tenant payments
sfcli backup-store remove node-b/team
sfcli volume backup create shop/data --max-size 10GiB --store disk2
```

| 명령 | 하는 일 |
|---|---|
| `list [--usable-by T]` | 저장소 목록. 테넌트 없이는 시스템 관리자만 읽고 경로·허용 테넌트·남은 백업 수와 크기를 함께 보인다. `--usable-by`는 그 테넌트의 데이터 저장소 관리자가 고를 수 있는 저장소만 보인다 |
| `show 노드/이름` | 저장소 하나(시스템 관리자) |
| `add 노드/이름 --path DIR [--all-tenants \| --allow-tenant T]... [--keep N]` | 노드의 디렉터리를 저장소로 더한다(시스템 관리자) |
| `set 노드/이름 [--all-tenants=true\|false] [--add-tenant T]... [--remove-tenant T]... [--keep N]` | 준 것만 바꾼다(시스템 관리자) |
| `remove 노드/이름` | 남은 백업이 없는 저장소를 지운다(시스템 관리자). 디렉터리의 파일은 노드에 그대로 남는다 |

- `--path`는 절대 경로다. 시스템 디렉터리(`/etc`, `/usr`, `/run` 등), sfcd 상태 디렉터리(`/var/lib/sfc`, `/var/lib/sfc-storage`), 그 노드의 저장 경로(`sfcli node storage`) 안이나 위, 같은 노드의 다른 저장소 안이나 위는 받지 않는다(`BACKUP_STORE_PATH_RESERVED`). 한 번 정한 경로는 바꾸지 않는다. 옮기려면 새 저장소를 더한다.
- 노드는 그 저장소에 처음 백업을 둘 때 디렉터리를 0700으로 만든다. 만들 수 없거나 다른 클러스터·노드가 쓰던 디렉터리면 그 백업은 `backup-store-unavailable`로 실패한다.
- `--keep N`은 볼륨마다 남길 Ready 백업 수다. 새 백업이 Ready가 될 때 넘친 만큼 오래된 것부터 지운다(복원 중인 백업은 빼고). 0은 모두 남긴다.
- 테넌트를 빼도 이미 그 저장소에 있는 백업은 그대로다. 새 백업만 막힌다.
- 백업이 남아 있는 저장소는 지울 수 없다(`BACKUP_STORE_IN_USE`). 백업을 먼저 지운다.
- 바꿀 때마다 이벤트 `backup-stores-changed`가 남는다.

## 디스크 이름으로 경로 쓰기

`backup-store add --path`에는 절대 경로 대신 `<disk>:/경로`(관리 디스크나 묶음 이름)를 쓸 수 있다. 쓴 그대로 저장되고 노드가 지금의 마운트로 푼다. 디스크가 없거나 마운트되어 있지 않으면 노드가 이유를 한 번 기록하고 그 저장소를 쓰는 단계를 기다린다. 자세한 규칙은 [노드 저장소](node.md)의 "디스크 이름으로 경로 쓰기"에 있다. 새 기능 `storage-disk-names`가 모든 노드에 있어야 받는다.
