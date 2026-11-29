# sfcli dns: 바깥 이름 확인 서버 상태와 실패 기록

앱 컨테이너가 묻는 바깥 이름 확인 서버(upstream DNS)가 노드마다 어떻게 답하는지 본다. 상태는 각 노드의 메모리에, 실패 기록은 각 노드의 저장소에 있다. 이 명령은 읽기만 한다. 목록을 바꾸는 방법은 단계 설정 설계를 따른다.

`--tenant T`를 주면 그 테넌트의 앱만 본다(그 테넌트의 Read). 주지 않으면 클러스터 전체(모든 테넌트와 클러스터 앱)를 보며, 클러스터를 읽을 수 있는 사용자만 쓸 수 있다. context의 기본 테넌트는 범위를 정하지 않는다.

| 명령 | 하는 일 |
|---|---|
| `sfcli dns status [--node NODE]` | 노드 × upstream마다 상태를 보인다. 상태는 `ok`, `failing N`(마지막 답 뒤 실패한 질의 수), `not used yet` 셋이다. 마지막 답과 실패 시각, 실패 종류, 최근 응답 시간도 보인다 |
| `sfcli dns failures [--node NODE] [--app APP] [--upstream ADDR:PORT] [--kind KIND] [--since T] [--until T] [--limit N] [--after CURSOR]` | 실패 기록을 최신 순으로 보인다. 같은 실패가 이어지면 한 줄로 묶고 횟수를 적는다. 질의한 이름은 남기지 않는다 |

- `--kind`는 `timeout`, `refused`, `servfail`, `network` 가운데 하나다.
- `--since`·`--until`은 RFC3339 시각이나 지금부터 거슬러 간 기간(`24h`)이다.
- `--app`은 `--tenant`가 있어야 한다.
- 한 쪽은 `--limit`줄(기본 50, 최대 100)이다. 다음 쪽은 끝에 찍힌 `--after CURSOR`로 읽는다(`-o json`에서는 `Next`).
- 표 끝의 "Failed queries by kind"는 거르기에 맞는 기록 전체의 종류별 실패 수다. 그 쪽에 보인 줄만 센 값이 아니다.
- 답하지 않은 노드는 stderr에 `note: no answer from ...`으로 알린다. 그 노드의 줄은 빠진다.
