# sfcli diagnostics: 진단 기록 읽기 권한

어느 계정이 어느 노드의 진단 기록(진단 묶음 `node diagnostics`, sfcd 로그 ring `logs --node NODE --sfcd`, 거절 기록, inspect 주제)을 읽을 수 있는지 보고 바꾼다. 권한은 시스템 관리자가 준다. 시스템 관리자도 권한을 받아야 읽을 수 있고, 노드의 root도 이 권한 없이는 읽지 못한다. 권한 목록만 Raft에 있고 기록 자체는 각 노드 메모리에만 있다.

debug 로그를 켜는 것은 이 명령이 아니라 각 노드의 `/etc/sfc/node.yaml` `diagnostics`와 `systemctl reload sfcd`다([진단 참조](../reference/diagnostics.md)).

| 명령 | 하는 일 |
|---|---|
| `diagnostics grants` | 계정별로 읽을 수 있는 노드를 보여 준다. `all nodes`는 나중에 추가될 노드까지 포함한다 |
| `diagnostics grant USER --node NODE [--node NODE...]` | 그 계정에 노드들의 진단 읽기를 허락한다 |
| `diagnostics grant USER --all` | 모든 노드(나중에 추가될 노드 포함)를 허락한다 |
| `diagnostics revoke USER --node NODE... \| --all` | 준 권한을 거둔다. `--all`은 `--all`로 준 권한만 거둔다 |

바꾸는 명령은 지금 목록의 revision을 읽고 그 revision과 바꿀 쌍만 보낸다. 그사이 다른 변경이 들어가면 거절되니 다시 실행한다. 이미 있는 권한을 또 주거나 없는 권한을 거두면 거절된다. 권한을 받을 계정은 활성 계정이어야 한다. `--id ID`로 작업 ID를 정하면 같은 ID로 다시 실행해 결과를 이어 볼 수 있다.

```
sfcli diagnostics grant alice --node node-b --node node-c
sfcli diagnostics grants
sfcli diagnostics revoke alice --node node-c
```
