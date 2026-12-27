# 홈 대시보드 요약

v2 캔버스(Jay 승인 2026-11-29 12:07 KST) 보드 HomeDashboard가 한 번에 읽는 요약이다. 예전 `GET /dashboard`(노드 카드와 한 테넌트의 앱 첫 쪽)는 그대로 두고, 새 끝점을 쓴다. 코드는 [home.go](../../../internal/web/server/home.go)에 있다.

모든 숫자는 로그인한 사용자 권한 안에서 센다. 웹은 권한을 판정하지 않는다. sfcd가 그 사용자에게 허락하지 않은 읽기(`denied`)는 그 칸이 `null`이고 `errors[]`에 남지 않는다. 그 밖의 이유로 한 칸을 읽다 실패해도 응답 전체는 실패하지 않고, 그 칸만 `null`과 `errors[]`의 한 줄(`{section, code, message}`, 예: `cluster.ingress`, `tenants.shop`)이 된다. sfcd 세션이 끝났을 때만 응답 전체가 `401`이다.

## `GET /home` → `{cluster, tenants, alarms, previousLogin, errors, asOf}`

```json
{"cluster":{
   "admin":true,
   "nodes":{"state":"problem","ready":3,"total":4,"warnings":1,"firstReason":{"node":"vps1","reason":"MODULE_PASS_FAILED"}},
   "consensus":{"state":"ok","responding":3,"voters":3,"leader":"jay2","appliedAt":1795857000},
   "resources":{"cpuPercent":23.5,"memUsed":12884901888,"memTotal":34359738368,"nodes":4},
   "ingress":{"state":"ok","gatewaysReady":2,"gateways":2,"rps":12.4,"errorRate":0.01,"blocks":0},
   "certificates":{"nearest":{"name":"shop.example.com","daysLeft":12},"expiringSoon":1},
   "vps":{"state":"ok","top":{"name":"vps1","percent":41.2}}},
 "tenants":[{"id":"shop","role":"manager","state":"problem","problems":1,"apps":3,"containers":7,
   "usage":{"cpu":{"used":1.5,"limit":4},"memory":{"used":1073741824,"limit":null},"data":{"used":0,"limit":null}},
   "lastChange":{"what":"api","version":12,"kind":"deploy","status":"succeeded","at":1795856000,"by":"alice"}}],
 "alarms":{"items":[{"id":"…","level":"warning","scope":{"kind":"tenant","tenant":"shop"},"mine":true,"state":"new","title":"…","link":"/t/shop/apps/api","at":1795856500}],
   "more":4,"mine":2,"counts":{"all":14,"mine":2,"danger":1,"warning":5,"info":8}},
 "previousLogin":{"at":1795770840,"address":"203.0.113.7","client":"Mozilla/5.0 …","method":"password","node":"jay2"},
 "errors":[],
 "asOf":"2026-11-29T03:40:00Z"}
```

### `cluster`

`admin`은 그 사용자가 클러스터 관리자(ManageCluster)인지다. 관리자가 아니면 `nodes`, `consensus`, `vps`에는 `state`(`ok`/`problem`)만 있고 나머지 칸은 없다. 이때 노드 상태는 사용자가 속한 테넌트들이 쓸 수 있는 노드만으로 판정한다.

| 칸 | 뜻 |
|---|---|
| `nodes` | `ready`/`total`: sfcd 상태가 `ready`인 노드와 전체. `warnings`: 그 밖의 상태(`unready`, `degraded`, `unknown`)인 노드 수. `firstReason`: 그중 이름순 첫 노드와 sfcd 이유 코드(없으면 상태) |
| `consensus` | `responding`/`voters`: 응답한 voter와 전체. `leader`, `appliedAt`(마지막 관찰 시각, Unix 초). 응답한 voter가 정족수보다 적거나 관찰이 60초보다 오래됐으면 `problem`. sfcd가 합의 상태 읽기를 허락하지 않으면 칸이 `null`이다 |
| `resources` | 보이는 노드들의 CPU 평균 사용률(%), 메모리 사용·전체 합(바이트), 센 노드 수. 관리자가 아니면 쓸 수 있는 노드만 센다 |
| `ingress` | `gatewaysReady`/`gateways`(노드별 외부·내부 게이트웨이, 모든 리스너가 준비되고 오류가 없으면 준비), 최근 창의 요청/s 합, 오류율(5xx ÷ 전체, 0~1), 지금 걸린 차단 수. 볼 수 있는 인그레스만 센다. 준비되지 않은 게이트웨이가 있으면 `problem` |
| `certificates` | 볼 수 있고 꺼지지 않은 인증서 중 아직 끝나지 않은 것의 가장 가까운 만료(첫 호스트 이름, 남은 날)와 30일 안에 끝나는 수. 없으면 `nearest`가 없다 |
| `vps` | 관리자만 `top`(이번 달 무료 트래픽 대비 사용 비율이 가장 높은 VPS의 이름과 %)을 받는다. 어느 VPS든 100%를 넘었거나 월 상한 금액에 닿았으면 `problem` |

### `tenants[]`

내가 구성원인 테넌트만 나온다. 시스템 관리자도 구성원인 곳만 나온다. 이름순이다.

| 칸 | 뜻 |
|---|---|
| `role` | 그 테넌트에서의 내 역할(sfcd 값) |
| `state`, `problems` | 문제(앱 health가 healthy가 아님, 실행되어야 할 앱 작업이 running이 아님) 수와, 하나라도 있으면 `problem`. 카드를 읽다 실패하면 `id`, `role`, `state:"problem"`만 있고 `usage`는 `null`이다 |
| `apps`, `containers` | 앱 수, 컨테이너 수(앱 작업과 단독 컨테이너) |
| `usage` | `cpu`(코어), `memory`(바이트), `data`(바이트) 각각 `{used, limit}`. `used`는 예약된 자원의 합, `limit`는 노드별 한도를 더한 값이다. 노드별 한도가 하나도 없으면 `limit:null`(무제한). `data.used`는 Volume 용량의 합이고 `data.limit`는 아직 늘 `null`이다 |
| `lastChange` | 가장 최근에 끝난 앱 배포 하나: `what`(앱), `version`(앱 revision), `kind`(`deploy`), `status`(sfcd 작업 상태), `failed`, `at`, `by`(제출한 사용자 이름, 모르면 ID). sfcd 앱 목록의 마지막 작업 요약에서 고른다. 없으면 생략 |

### `alarms`

🔔 알림 목록(`GET /notifications`)과 같은 기록이다. 읽지 않은 것과 최근 24시간 것만, 최신순으로 최대 10개를 준다. `more`는 그 조건에 맞지만 잘린 수다.

| 칸 | 뜻 |
|---|---|
| `level` | `danger`(위험), `warning`(주의), `info`(알림). 알림의 severity를 옮긴 것이다 |
| `scope` | `{kind:"cluster"}` 또는 `{kind:"tenant", tenant}` |
| `mine` | 내 승인이나 응답이 필요한 알림(알림의 `action`) |
| `state` | `new`(읽지 않음) 또는 `read` |
| `title`, `link`, `at` | 사용자 언어로 만든 제목, 화면 경로, 만든 시각(Unix 초) |
| `counts` | 같은 조건(읽지 않음 + 24시간)에서 `all`, `mine`, 수준별 수 |

알림은 사용자마다 따로 저장된다. 화면은 "확인함·누가"(다른 사람이 확인한 것)를 보여 주지 않고 내 `read`만 보여 준다(웹 화면 설계 2026-11-30). 공유 확인 기록은 만들지 않는다.

### `previousLogin`

이번 세션 바로 앞의 성공한 로그인이다. 보안 확인용으로 "마지막 로그인 어제 22:14 (IP)"에 쓴다. sfcd 로그인 기록(`GET /me/logins`와 같은 기록)의 첫 쪽(최신 50건)에서, 세션이 있고 이번 세션이 아닌 가장 최근의 성공 기록을 고른다. 실패한 시도는 고르지 않는다(실패는 `/me/logins`에서 본다). 첫 로그인이거나 첫 쪽에 없으면 `null`이다. 읽다 실패하면 `null`과 `errors[]`의 `previousLogin` 줄이 된다.

| 칸 | 뜻 |
|---|---|
| `at` | 로그인 시각(Unix 초) |
| `address` | 브라우저 주소(신뢰 인그레스를 거치면 그 인그레스가 붙인 주소). 브라우저 보고가 없으면(CLI 로그인) sfcd가 본 연결 주소 |
| `client` | 브라우저 user agent. 없으면 생략 |
| `method`, `node` | 로그인 방식(`password`, `private-key` 등), 받은 노드 |

## 칸만 읽기 `GET /home?sections=a,b[&tenant=t]`

`sections`에 이름을 댄 칸만 sfcd에서 읽는다. 응답 모양은 같고, 읽은 칸을 `sections[]`에 적는다. 읽지 않은 칸은 `null`이거나 빈 목록이라, 화면은 `sections[]`의 칸만 지금 값에 끼워 넣는다. 매개변수가 없으면 전체를 읽고 `sections[]`는 없다.

| 이름 | 칸 |
|---|---|
| `nodes` | `cluster.nodes`, `cluster.resources` |
| `consensus`, `ingress`, `certificates`, `vps` | `cluster`의 같은 이름 |
| `tenants` | `tenants[]`. `tenant=`(여러 번)를 주면 내 테넌트 가운데 그것의 카드만 |
| `previousLogin`, `alarms` | 같은 이름 |

`cluster.admin`과 `asOf`는 늘 온다. 모르는 이름은 무시한다.

칸은 한 번에 4개까지 함께 읽는다. 읽기 전체(전체 요약도 같다)는 시작부터 8초 안에 답하고, 그때까지 못 읽은 칸은 `null`과 `errors[]` 한 줄이 된다(테넌트 카드는 `state:"problem"`). 관리자가 아닌 사용자의 `nodes`는 테넌트 목록이 필요해서, 목록을 못 읽으면 `cluster.nodes` 실패다.

## 실시간 반영

새 live 종류는 없다. 화면은 [`GET /live`](56-live.md)에서 온 ref가 움직일 수 있는 칸만 `?sections=`로 다시 읽는다. ref는 모아서 1.5초에 한 번만 읽는다. 권한은 live가 이미 거른다.

| ref | 다시 읽는 칸 |
|---|---|
| `node` | `nodes`, `consensus`, `ingress`, `tenants` |
| `node-observation`(앱 작업) | `nodes`, 그 테넌트의 카드 |
| `node-observation`(그 밖), `node-measured` | `nodes`, `consensus`, `ingress` |
| `engine.container` | `nodes`, `tenants`(ref에 테넌트가 있으면 그 카드) |
| `app` | `ingress`, 그 테넌트의 카드 |
| `tenant` | `nodes`, `tenants`(목록 전부) |
| `ingress`, `certificate`, `vps` | 같은 이름의 칸(`certificate` → `certificates`) |
| `notification` | `alarms` |

- `node-measured`는 보이는 탭만 따른다(숨은 탭은 받지 않고 다시 보일 때 한 번 읽는다).
- `previousLogin`은 로그인할 때만 바뀌므로 live로 다시 읽지 않는다.
- `resync`는 전체를 읽는다.
