# 진단과 debug 로그

sfcd의 진단과 debug 로그는 노드마다 그 노드의 node.yaml로만 켠다. 진단 기록은 Raft에 쓰지 않고 그 노드 sfcd의 메모리에만 둔다. 설계: devel/design/diagnostics.md.

## node.yaml

```yaml
diagnostics:
  enabled: true            # 깊은 진단 읽기와 debug 로그를 허용
  debug: [sfcp, network]   # debug로 남길 기능. all이면 전부
  size: 8MiB               # sfcd 메모리 로그 ring 크기
  last: true               # sfcd가 끝날 때 마지막 로그를 파일로 남김
```

| 칸 | 뜻 |
|---|---|
| `enabled` | `true`면 debug 로그와 깊은 진단 읽기를 허용한다. 블록이 없거나 `false`면 기본 진단 묶음과 info 이상의 로그만 있다. `false`인데 아래 칸이 있으면 sfcd가 node.yaml을 거절한다 |
| `debug` | debug로 남길 기능: `sfcp`, `raft`, `members`, `network`, `dns`, `egress`, `firewall`, `engine`, `ingress`, `vault`, `volume`, `registry`, `build`, `cd`, `cert`, `diag`, `web`, 또는 `all`. 다른 이름은 거절한다. `web`은 그 노드에 `cluster_apps.web.enabled: true`일 때만 뜻이 있고, 아니면 경고만 남긴다. `engine`을 넣으면 sfcd가 엔진(sfed)이 연결될 때와 reload 때 엔진 로그 수준도 debug로 올리고, 빼면 daemon.json 수준으로 되돌린다. 엔진의 debug 줄도 sfed 메모리에만 남는다 |
| `size` | 메모리 로그 ring 크기. 바이트 수 또는 `KiB`·`MiB`·`GiB`, 1MiB–64MiB, 기본 8MiB. 넘치면 오래된 줄부터 버린다 |
| `last` | `true`면 sfcd가 끝날 때 ring의 마지막 1MiB를 `<data>/logs/sfcd-last.jsonl`(0600)로 쓴다. 노드가 갑자기 죽은 뒤에 볼 수 있게 남기는 것이고, 기본은 쓰지 않는다. 다음 종료 때 덮어쓴다 |

## 켜고 끄기

node.yaml을 고친 뒤 `systemctl reload sfcd`를 실행한다. sfcd는 SIGHUP을 받으면 node.yaml을 다시 읽어 `diagnostics` 블록만 바로 적용한다. 다른 칸이 바뀌었으면 적용하지 않고 "sfcd를 다시 시작해야 적용됨" 경고를 남긴다. node.yaml이 잘못되었으면 지금 설정을 그대로 둔다.

원격으로 debug를 켜는 명령은 없다. node.yaml을 고칠 수 있는 그 노드의 root만 켤 수 있다.

## 어디에 남나

| 수준 | stderr(journald) | 메모리 ring |
|---|---|---|
| info, warn, error | 남는다 | 남는다 |
| debug | 남지 않는다 | 남는다 |

모든 줄에 기능 이름 `sub`가 붙는다. debug 줄은 기능마다 초당 200줄까지만 남기고, 넘친 수는 `dropped N debug lines` 한 줄로 알린다. debug 줄은 디스크와 journald에 쓰지 않으므로, 그 노드 root도 진단 읽기 권한이 있는 계정 없이는 볼 수 없다(`last: true`로 남긴 파일은 예외다).

## 누가 읽나

진단 기록은 그 노드의 진단 읽기 권한을 받은 계정만 읽는다. 시스템 관리자가 `sfcli diagnostics grant USER --node NODE`(또는 `--all`)로 준다. 시스템 관리자 자신도 권한을 받아야 한다. 자세한 쓰임은 [sfcli diagnostics](../cli/diagnostics.md)에 있다. `sfcli node diagnostics`(진단 묶음)와 `sfcli logs --node NODE --sfcd`(sfcd 로그 ring, [쓰임](../cli/logs.md#sfcd-로그))가 이 권한을 쓴다.
