# node.yaml memory: sfcd·sfed 상한과 워크로드 예산

sfcd와 sfed는 `sfc-daemons.slice` 한 slice 안에서 돈다(패키지의 유닛 파일이 `Slice=`로 지정한다). sfcd가 시작할 때와 30초마다 이 slice의 `memory.high`를 아래 값으로 쓴다. 유닛 파일을 손으로 고칠 필요가 없다.

```yaml
memory:
  daemons: 10%        # 기본: 노드 물리 메모리의 10%
  # daemons: 512MiB   # 또는 크기(KiB/MiB/GiB/TiB). 최소 128MiB
```

- `memory.high`는 한도이자 회수 지점이다. 넘으면 커널이 slice의 파일 페이지(fsm.db, raft.db의 mmap 포함)를 먼저 회수하고 할당을 늦춘다. `memory.max`는 쓰지 않아서 데몬이 이 값 때문에 죽지 않는다.
- 값은 백분율(`10%`, 0 초과 100 이하) 또는 크기다. 잘못된 값은 node.yaml을 읽을 때 거부한다.
- 실제 값과 현재 사용량은 `sfcli node diagnostics`의 `status.json` 안 `DaemonMemory`에 있다: `High`, `Source`(`node.yaml memory.daemons` 또는 `default 10% of RAM`), `Applied`(slice가 있고 값이 써졌는지), `Current`, `Anon`, `File`(페이지 캐시).
- `sfcd`는 `High`의 절반과 256 MiB 중 큰 값을 자기 힙의 soft limit(Go 런타임의 memory limit)로 쓴다. `status.json`의 `DaemonMemory.GoLimit`에 있다. `High`가 써지지 않았으면 limit이 없고, `memory.daemons`가 바뀌면 다음 동기화에서 다시 정한다. 힙이 limit을 넘어도 할당은 계속되고 GC가 CPU를 더 쓸 뿐이다. 환경 변수 `GOMEMLIMIT`을 설정한 노드는 그 값을 그대로 둔다.
- `memory.low`: sfcd는 같은 값의 75%를 `sfc-daemons.slice`의 `memory.low`로 쓴다. 노드가 바쁠 때(예: 큰 저널을 읽는 셸이 페이지 캐시를 채울 때) 커널의 전역 회수가 데몬의 작업 집합을 먼저 내보내지 않게 하는 보호다. `sfc.slice`(부모)의 `memory.low`는 이 값과 워크로드 slice의 `memory.low`의 합으로 쓴다: 부모의 값이 자식의 보호를 넘지 못하게 막기 때문이다. `memory.high`가 써지지 않으면 `memory.low`도 쓰지 않는다. cgroup2가 `memory_recursiveprot`로 마운트돼 있지 않으면(systemd는 기본으로 그렇게 마운트한다) slice 안의 서비스까지 보호가 닿지 않으므로 쓰지 않고 이유를 한 줄 로그로 남긴다. `DaemonMemory.Low`(적용된 값, 0이면 적용 안 됨)와 `LowReason`에 있다.
- 새 유닛 파일은 패키지를 올린 뒤 sfcd와 sfed를 다시 시작해야 slice로 들어간다. 그 전에는 `Applied`가 false다.
- 노드의 anon 메모리가 이 값보다 크면(예: 7.2GB 노드의 10%는 약 720MB) 커널이 계속 회수·스왑하므로 느려질 수 있다. 그때는 값을 올린다.

## 워크로드 예산 덮어쓰기: `reserve`, `workloadSwap`

노드가 워크로드에 내줄 수 있는 메모리는 기본으로 노드 값에서 비율로 정해진다(고정 값 없음). 이 두 값은 이 노드에서만 그 기본을 바꾼다. 값은 노드가 서명해 자기 하드웨어 행(`control/node-hardware`)에 싣고(바뀔 때만 한 번), 플래너와 노드가 그 행으로 같은 예산을 낸다. 클러스터의 모든 노드가 `node-memory-overrides` 기능(`workload-memory-budget`도 함께)을 가질 때부터 적용되고, 그 전에는 node.yaml에 써도 쓰이지 않는다. 행에 값이 없으면 예전과 같이 기본으로 계산한다.

```yaml
memory:
  reserve: 12%          # 기본: RAM의 12%(최소 min(RAM/4, 384MiB), 최대 RAM/4). 또는 "1GiB"
  workloadSwap: 50%     # 기본: 노드 swap의 50%. 또는 "4GiB"
```

- `reserve`는 sfcd·sfed·OS 몫으로 워크로드가 예약하지 못하는 RAM이다. 백분율은 50% 이하, 크기는 128MiB 이상이고 어느 쪽이든 노드 메모리의 절반을 넘지 않는다.
- `workloadSwap`은 이 노드의 워크로드가 합쳐서 쓸 수 있는 swap이다. 백분율은 1~100%, 크기는 64MiB 이상이고 노드 swap을 넘지 않는다. 노드 쿼터의 `--swap`이 있으면 둘 중 작은 값이다.
- 잘못된 값은 node.yaml을 읽을 때 거부한다.
- 실제 값은 `sfcli node diagnostics`의 `status.json` 안 `WorkloadMemory`에 있다: `Enabled`(기능이 켜졌는지), `RAM`·`Swap`(노드), `Reserve`와 `ReserveSource`, `BudgetRAM`, `BudgetSwap`과 `BudgetSwapSource`(`node.yaml memory.workloadSwap`, `node quota swap`, `default 50% of swap`), `Pending`(node.yaml의 값이 아직 클러스터에 기록되지 않았거나 기능이 없어 쓰이지 않는 중). 노드가 쓰는 값은 기록된 행의 값이다.
