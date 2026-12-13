# 워크로드 메모리 예산

기능 `workload-memory-budget`(app-workload-memory-budget-v1)이 클러스터 전체에서 켜지면 노드는 자기 RAM·swap에서 워크로드가 쓸 수 있는 메모리 예산을 계산하고, 계획(plan)도 같은 계산을 쓴다. 기능이 꺼져 있으면 아무것도 바뀌지 않는다. 고정 GB 값은 없고 모두 노드의 RAM `R`과 swap `S`의 비율이다.

## 예산 계산

한 함수(`membudget.Derive`)를 노드와 FSM 계획이 함께 부른다.

| 항목 | 값 |
|---|---|
| 시스템 예약 | `R`의 12%, 하한 `min(R/4, 384MiB)`, 상한 `R/4`. sfcd·sfed·OS 몫 |
| RAM 예산 | `R` − 예약. 관리자 노드 quota의 메모리(swap 뺀 값)가 더 작으면 그 값 |
| swap 예산 | `S`의 50%. 관리자 노드 quota의 `--swap`이 있으면 그 값(≤ `S`). `S = 0`이면 0 |
| 워크로드 swap 허용 `W` | 메모리 한도의 25%, 남은 swap 예산 안. 한도가 없으면 swap 허용 없음 |

`sfcli node quota --swap`은 이제 계획에서 실제로 적용된다(전에는 저장·표시만 했다).

## 컨테이너

기능이 켜진 뒤 새로 만드는 모든 컨테이너는 `sfc-workloads.slice`에서 돌고, 이 slice의 `memory.high`·`memory.swap.high`는 노드의 예산이다(노드가 보고 주기마다 쓴다). 한도가 있는 컨테이너는 추가로 `memory.high`가 한도보다 1/8 낮고(한도에 닿기 전에 커널이 회수·지연), swap 상한이 `W`다. `memory.max`(하드 한도)는 지금처럼 사용자의 한도다. `memory.high`에서 죽이지 않는다. 기능 이전에 만든 컨테이너는 다시 만들 때까지 slice 밖에 남는다.

## 계획 판정

노드가 자기 RAM·swap을 Raft 책 `control/node-hardware`에 서명해 커밋한 뒤에만(바뀔 때만) 계획이 예산을 쓴다. 커밋한 기록이 없는 노드는 전과 같다. 계획은 (1) 같은 노드의 모든 tenant 메모리 한도 합이 RAM 예산 안, (2) 각 한도의 swap 허용 합이 swap 예산 안인지 본다. 이미 예약한 것보다 낮아지지는 않아 예산을 넘겨 돌고 있는 노드는 새 작업만 받지 않는다(`NODE_CAPACITY`).

## 보고

`node-hardware-report`(바뀐 사실 관찰, 한 번 커밋 후 같은 값은 거절): `Schema:1, Cluster, Reporter, Node, Epoch, RootRevision, At, RAM, Swap, Signature`. 서명은 `sfc-node-hardware-report-1\0` 뒤 Signature=nil인 JSON의 Ed25519다. 명령에 기능이 실려 있어야 하고, 없으면 `Invalid`다.

## 이미 도는 컨테이너

기능이 켜지면 노드는 보고 주기마다 자기 컨테이너를 훑어 한도가 있는 것의 `memory.high`와 `memory.swap.high`를 재시작 없이 바꾼다(sfed purpose 41). 둘은 조이기만 한다. `memory.swap.max`(swap 상한)는 도는 컨테이너에서 **낮추지 않는다**: 이미 허용보다 많이 swap을 쓰는 컨테이너가 더는 내보내지 못하고 `memory.max`에서 죽을 수 있기 때문이다. 새 허용은 컨테이너를 다시 만들 때 적용되고, 그때까지 상한이 허용보다 큰 컨테이너는 진단의 `SwapAboveAllowance`에 나온다. 값이 이미 맞으면 건드리지 않는다. 바꾸지 못한 컨테이너는 그대로 돌고 같은 이유로 한 번만 로그에 남으며 10분 뒤 다시 시도한다. slice 안으로 옮기는 것은 컨테이너를 다시 만들어야 해서 하지 않는다. 노드 진단 번들의 `status.json`은 `OutsideWorkloadSlice`에 아직 slice 밖에서 도는 워크로드 이름을 담는다(없으면 생략). 다시 배포하면 slice로 들어간다.
