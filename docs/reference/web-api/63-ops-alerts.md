## 운영 경보 (X14)

설계: 장애 알림 최소선. 웹이 sfcd 이벤트를 읽어 장애 대응 설정과 상관없이 알린다. 이벤트는 장애 대응 감시와 같은 30초 주기에 [자동 작업 계정](19-ui-c1.md)으로 읽는다. 자동 작업 계정이 없거나 로그인하지 못하면 경보가 오지 않는다. 그 상태가 5분 넘게 이어지면 `alerts-blind` 경보가 열린다. 한 라운드는 2분을 넘기지 않는다. 그래도 끝나지 않은 라운드가 5분을 넘으면 `alerts-blind`(detail `stuck`)가 열린다. 감시가 이벤트를 읽지 못하거나 상태가 바뀌면 웹 로그에 WARN `incident watcher`를 남긴다. 읽기가 끊겼다가(커서 만료, 로그인 실패, 자동 작업 계정 없음) 다시 읽으면, 경보는 마지막으로 읽은 때 뒤의 이벤트를 모두 받는다. 장애 대응 규칙과 CD 확인은 지금처럼 끊김 없이 읽은 것만 쓴다. 자동 작업 계정이 시스템 관리자가 아니어도 열린다. 클러스터 이벤트를 볼 수 없어서다.

| 경보 | 이벤트 | 범위 | 풀림 |
|---|---|---|---|
| `node-down` | `node-unreachable` | 클러스터. 그 노드에 앱이 있던 테넌트에는 앱 범위로도 감 | 같은 쌍의 `tunnel-up`, 또는 `node-summary`에서 그 노드가 새 관측으로 unreachable·isolated가 아님 |
| `quorum-degraded` | `quorum-degraded`. 이벤트는 한 노드 자신의 관측이다(막 켜진 노드는 리더를 아직 모른다). 웹이 읽은 sfcd의 `raft-status`에 리더가 있고 응답하는 voter가 정족수 이상이면 열지 않는다. 팔로워가 답하면 자신과 리더만 응답으로 세므로, 리더와의 연락이 새것이면 정상으로 본다 | 클러스터 | 같은 이벤트 없이 5분이 지나고 `raft-status`가 정상, 또는 30분 동안 같은 이벤트가 없음 |
| `disk-low` | `node-resource-low`(disk) | 클러스터 | `node-disks`에서 그 파일시스템의 남은 공간이 10% 이상. 24시간 뒤 아직 낮거나 모르면 다시 알림 |
| `memory-low` | `node-resource-low`(memory) | 클러스터 | `node-summary`의 메모리 사용이 90% 미만. 24시간마다 다시 알림 |
| `start-gave-up` | `task-start-gave-up` | 앱 | 그 Task가 다시 돌고 상태 검사 실패가 아님. Task가 없어지면 알림 없이 닫음 |
| `start-waiting` | 없음. 앱의 `StartTries`에서 기다린 시간으로 연다 | 앱 | 그 기다림이 끝남 |
| `certificate-expiring` | ingress `cert-expiring` | 테넌트 route는 테넌트, 앱 route는 앱, 클러스터 route(클러스터 앱의 것, 테넌트 없음)는 클러스터 | sfcd는 풀림을 보내지 않아 웹이 인증서 보관함을 본다(1분마다). 그 호스트에 연결된 인증서가 만료까지 7일 넘게 남았으면 "인증서 교체됨"으로 풂. 만료 임박 경보는 그 호스트에 연결된 인증서가 없으면 알림 없이 닫음(route가 남아 있으면 sfcd가 `ingress-certificate-missing`으로 따로 알린다). 그 밖에는 7일 뒤 알림 없이 닫는다. 그동안 같은 route·호스트는 다시 알리지 않음 |
| `certificate-expired` | ingress `cert-expired`, `ingress-certificate-missing` | 위와 같음 | 위와 같음 |
| `alerts-blind` | 웹 자신: 감시가 5분 넘게 이벤트를 읽지 못함(`detail`: `no-automation`, `login-failed`, `cursor-expired`, `not-admin`, `stuck`) | 클러스터 | 감시가 다시 돎 |
| `automation-denied` | 웹 자신: 자동 작업 계정으로 하려는 동작이 등록된 키의 허용 동작 목록에 없음(`task`·`detail` = 동작 이름). 동작마다 하나, 열려 있는 동안 한 번 | 클러스터 | 그 동작이 든 목록의 키로 로그인 |

`start-gave-up`은 이벤트 말고 앱의 지금 상태(`apps`의 `StartTries`에서 `HandedOver`)에서도 연다. 웹이 켜진 뒤, 이벤트 읽기가 끊겼다 이어진 뒤, 장애 대응을 켠 뒤에 한 번 읽는다. 이렇게 연 경보에는 종료 코드가 없다. 장애 대응이 켜져 있으면 새로 연 경보마다, 그리고 막 켠 때에는 아직 멈춰 있는 컨테이너마다 사건도 연다.

`start-waiting`은 sfcd가 시작을 미루는 컨테이너(`x-sfc.wait_for`, 종료 검사의 wait)를 웹이 시간으로 센다. 기다리는 테넌트가 있는 동안 1분마다 `apps`를 읽는다.
- 10분: `wait_for`면 기다리는 서비스의 앱에 열린 사건이 없을 때 그 서비스를 넘긴다(경보 "다른 컨테이너가 … 기다림"). 종료 검사면 답하지 않은 서비스의 앱에 열린 사건이 없을 때 기다리는 앱을 넘긴다. 장애 대응이 켜져 있으면 새로 연 경보에 사건 `start-wait-overdue`도 연다.
- 30분: 기다리는 컨테이너를 사람에게 한 번 알린다(사건은 열지 않는다).
- 열린 경보는 그 기다림이 끝날 때 푼다. 열린 사건은 새 경보를 막을 뿐이고 이미 열린 경보를 풀지 않는다.
- 장애 대응을 켜면 곧바로 다시 확인해, 넘길 때가 지난 기다림은 경보가 이미 열려 있어도 사건을 연다(알림은 다시 보내지 않는다).

### 받는 사람

- 클러스터 범위: 켜진 시스템 관리자(자동 작업 계정 자신은 빼고). sfcd를 물을 수 없을 때(`alerts-blind`)는 마지막에 읽어 둔 목록이다. 아직 읽은 목록이 없으면(재초기화 직후 등) 지금 웹에 로그인해 있는 시스템 관리자다.
- 테넌트·앱 범위: 시스템 관리자 + 그 테넌트의 켜진 manager. viewer는 받지 않는다.
- `node-down`의 앱 범위 알림에는 그 테넌트의 앱만 적는다(`tasks` 노드 기준 조회, 자동 작업 계정이 볼 수 있는 것만).
- 알림 종류는 `ops-alert`, 인증서 경보만 `certificate`다. 웹 ACME 인증서의 소유자는 그 인증서 자신의 만료 알림을 이미 받으므로 같은 호스트의 인증서 경보를 받지 않는다.

### 끝점

| 끝점 | 뜻 |
|---|---|
| `GET /ops-alerts` | 시스템 관리자. 열린 경보, 새 것부터 `{items:[{key, kind, scope, title, openedAt, node?, fs?, mount?, tenant?, app?, host?, apps?:{tenant:[app]}, incident?, detail?}]}`. `fs`는 파일시스템 ID, `mount`는 그 마운트 위치와 저장 경로 이름(예: `/srv/data (data)`)으로, 제목에는 `mount`를 쓴다. `title`은 읽는 사람의 언어. `incident`는 장애 대응이 같은 노드·같은 신호로 연 사건 ID. 대시보드 맨 위 띠가 쓴다. 경보가 열리거나 풀리면 [`/live`](56-live.md)에 `ops-alert`(name = key)가 온다. 다른 사용자는 403 |
| `GET /t/{t}/apps/{app}/alerts` | 그 앱의 Task를 볼 수 있는 사람. 열린 `start-gave-up`·`start-waiting` 경보 `{items:[…]}`. 항목에 `task`(`서비스/인스턴스`)와 `exitCode`가 더 실린다. 앱 화면이 종료 코드와 마지막 로그 줄을 보여 준다 |

경보 기록(웹 bbolt `ops-alerts`)은 풀린 뒤 `notificationRetentionDays`가 지나면 지운다. 알림을 지워도 경보는 풀릴 때까지 `GET /ops-alerts`에 남는다.

### 웹훅 연결점 `alerts`

[웹훅 연결](43-ui-bb-ui-44-w2-3b.md)의 `point: "alerts"`. notify 웹훅만 걸 수 있고, `events`는 위 경보 이름에서 고른다. 범위 없는 연결(시스템 관리자)은 모든 경보를, 테넌트 연결은 그 테넌트의 인증서 경보와 그 테넌트 앱에 닿은 `node-down`을, 앱 연결은 그 앱의 것만 받는다. 본문은 ingress 연결과 같은 모양이다: `{point:"alerts", event:"alerts.{kind}"(풀림은 ".recovered"), state: firing|recovered, alert:{kind, scope, node?, tenant?, app?, apps?, host?, fs?, task?, exitCode?, days?, detail?}, observedAt, link, dedupKey}`. 같은 웹훅이 ingress 연결로 `certificate-expiring`을 받고 있으면 그 route의 인증서 경보는 보내지 않는다.
