# 실시간 반영 (WebSocket)

`GET /api/v1/live?from=N` — 로그인 세션 쿠키로 여는 WebSocket. 같은 출처만 받는다. 설계: 웹 UI 실시간 반영, sfcd 쪽: [변경 감시](../change-watch.md).

웹 데몬은 로그인마다 sfcd 변경 감시 하나를 열고 그 로그인의 모든 탭에 나눠 준다. 웹 데몬 자체 기록(작업 기록·알림·장애 대응 사건)의 변경도 같은 소켓으로 보낸다. 소켓은 **바뀐 기록의 참조**만 보낸다. 화면은 참조가 가리키는 항목만 평소 API로 다시 읽어 바꾼다. 웹 데몬도 화면도 시계로 다시 읽지 않는다.

- `from`: 이 탭이 마지막으로 반영한 `index`. 처음이면 뺀다. `index`는 웹 데몬이 매기는 번호(sfcd Raft 인덱스가 아니다)로, 데몬이 다시 시작해도 이전 번호를 다시 쓰지 않는다.
- 브라우저는 아무것도 보내지 않는다.

## 받는 메시지

| 모양 | 뜻 |
|---|---|
| `{"type":"state","state":"live"}` | 뒤의 sfcd 감시가 이어져 있다 |
| `{"type":"state","state":"reconnecting"}` | sfcd 감시가 끊겨 다시 잇는 중(1초부터 두 배씩, 최대 30초). 이어지면 끊긴 동안의 변경이 온다 |
| `{"type":"changes","index":N}` | 시작점. 소켓을 연 뒤 처음이면 화면은 조회 번호(아래)가 N보다 작거나 없는 것을 한 번 다시 읽는다(먼저 읽은 값과 감시 시작 사이를 메운다) |
| `{"type":"changes","index":N,"refs":[…]}` | `index` N까지의 변경. `refs`의 항목만 다시 읽는다 |
| `{"type":"changes","index":N,"resync":true}` | 이 탭의 `from` 이후를 이어 줄 수 없다. 보고 있는 것을 한 번 다시 읽고 N부터 잇는다 |
| `{"type":"error","code":"session-expired"}` | 로그인이 끝났다. 소켓이 닫힌다 |

`refs` 항목: `{"kind","tenant","name","deleted"}`. `kind`는

- `app`(`name` = 앱 이름)
- `standalone`(`name` 없음: 그 테넌트의 단독 컨테이너 하나가 바뀌었다. sfcd에서는 단독 컨테이너가 내부 범위 이름의 프로그레시브 앱이라, 웹이 그 이름을 숨기고 테넌트만 알린다. 단독 목록·상세·CD를 다시 읽는다. 그 컨테이너의 엔진 사건에는 `app`이 없다)
- `volume`(볼륨 키)
- `network`(네트워크 ID, 시스템 네트워크는 `tenant` 없음)
- `tenant`(테넌트 ID)
- `node`(노드 ID)
- `registry`·`registry-maintenance`(Registry ID)
- `ingress`(바뀐 부분 `block/<ID>`·`balance/<앱>/<경로>`·`drain/<앱>/<노드>`·`gateway/<노드>`·`history`, 클러스터 부분은 `tenant` 없음)
- `dns`(관리 DNS의 네트워크 ID)
- `certificate`(인증서 ID)
- `domain`(클러스터 도메인)
- `host-grant`(`tenant` = 그 테넌트, `name` = `<테넌트>/<host>`: route host 승인·거절 결정, 시스템 관리자와 그 테넌트 읽기 권한)
- `acme-responder`
- `tenant-members`(`tenant` = 테넌트, `name` = 테넌트 ID: 멤버십이나 계정 상태가 바뀌었다. 그 테넌트 ManageMembers)
- `user`(`name` = 계정 ID: 계정 목록, ManageCluster)
- `tenant-limit`(`tenant`, `name` = `<테넌트>/<노드>`: 노드별 한도가 바뀌었다. 그 테넌트 Read, 전체 한도는 ManageCluster)
- `book`(`name` = 정책 책 키: `control/egress`·`dns-upstreams`·`firewall`·`root-grants`·`checker-lifecycle`·`external-registries`·`tenant-registry-sources`·`image-merge`·`backup-stores`. 그 책의 리비전이 움직였다는 사실만 오고 내용·테넌트는 없다. ManageCluster 또는 어느 테넌트든 Read)
- `own-account`(`name` = 계정 ID: 내 자격 증명과 세션 철회가 바뀌었다. 그 계정으로 로그인한 세션에게만 온다: 내 계정 화면의 키·세션 목록을 다시 읽는다. 내용은 오지 않는다)
- `login-record`(`name` = 기록을 남긴 서버: 내 계정의 로그인 기록이 하나 늘었다. 내 로그인에게만 온다: 계정 화면의 로그인 목록을 다시 읽는다. 내용은 오지 않는다)
- `route`(`tenant` = 연결의 양쪽 테넌트 각각, `name` = `<출발 테넌트>/<연결 ID>`: 상대 테넌트가 제안·승인·닫아도 온다. 그 테넌트 Read)
- `raft-compact`(Raft 로그 압축 작업의 operation: 진행 상태를 다시 읽는다, ManageCluster)
- `build`·`build-context`·`build-policy`·`build-upload`(`tenant`, `name` = 이미지 빌드 작업·컨텍스트·정책·올림 ID: 빌드 화면을 다시 읽는다. 그 테넌트 Read 또는 ManageRegistry)
- `build-cache`(`tenant`, `name` = 빌드 캐시 정리 작업 operation 또는 자동 정리의 캐시 ID: 정리 진행을 다시 읽는다. 그 테넌트 Read 또는 ManageRegistry)
- `ingress-point`·`ingress-slot`(인그레스 트리 기록 ID, `tenant` = 주인 테넌트, 클러스터 기록은 없음: [인그레스 트리](61-ingress-tree.md)를 다시 읽는다)
- `vps`(`account/<이름>`·`server/<이름>`)
- `node-shell`(`policy`·`node/<노드>`)
- `node-shell-session`(세션 ID, 내 것이나 관리자만). 웹 데몬 자체 기록은 `op`(작업 ID, 내 것만)
- `notification`(알림 ID, 내 것만. `name`이 비면 여러 건이 한꺼번에 바뀌었다: 모두 읽음)
- `incident`(사건 ID, `tenant` = 사건의 테넌트, 클러스터 사건은 없음)
- `approval`(`kind/id`, [승인 대기](62-approvals.md) 항목: `ai-change`는 내 것만, `incident-action`은 사건과 같은 범위)
- `webhook`(웹훅 이름)
- `webhook-link`(연결 ID)
- `webhook-delivery`(`name` = 웹훅 이름, 배달 기록이 늘었다)
- `guide`(안내 범위 `cluster`·`tenant/T`·`app/T/A`)
- `ai-conversation`(대화 ID, 내 것만. `name`이 비면 모두 지움)
- `mcp-server`(노드 이름)
- `web-record`(웹 데몬 자체 저장 기록, Raft와 무관. `name` = `notify-prefs`(내 알림 설정, 내 것만), `ai-settings`·`ai-usage`·`ai-audit`(AI 설정·사용량·감사, 시스템 관리자에게만), `incident-policy`(클러스터 사건 정책·감시 상태, 시스템 관리자에게만), `app-incident/<앱>`(`tenant` = 그 앱의 테넌트: 앱 사건 정책·버전 표시, 그 테넌트 권한이 있는 로그인). 쓰기마다 한 번 온다)
- `auto-backup`(웹 데몬 자동 백업 화면: 실행 시작·끝, 설정 저장. 시스템 관리자에게만, Raft와 무관한 웹 데몬 로컬 알림)
- `mcp-oauth`(MCP 서버 이름: OAuth 로그인이 끝났거나 실패했다. 시스템 관리자에게만, Raft와 무관한 웹 데몬 로컬 알림. 만료는 알림이 없다)
- `settings`(`web`)
- `cluster-name`(클러스터 표시 이름이 바뀜, 모든 로그인에게 간다: `/auth/session`을 다시 읽는다)
- `acme-cert`(발급 정의 이름, 주문 단계가 늘어도 온다)
- `acme-account`(계정 ID)
- `acme-auto`(`auto`)
- `dns-provider`(업체 연결 ID)
- `dns-domain`(도메인 이름: 연결 행·관리 표시·변경 이력·노드 연결·도달 확인 결과가 바뀜. 시스템 관리자와, 그 도메인이 배정됐거나 배정됐던 테넌트에 권한이 있는 로그인에게 간다)
- `vps-dns-hold`(노드 이름)
- `trash`(휴지통 항목 ID, `tenant` = 그 테넌트. 기한이 지나 빠져도 온다)
- `archived-app`(`tenant`, `name` = 앱 이름: 내린 앱 보관이 늘거나 줄었다)
- `cd-check`(`tenant`, `name` = 앱 이름: 배포 전후 점검 결과)
- `audit`(감사 기록 ID, 테넌트 기록이면 `tenant`)
- `ops-alert`(운영 경보 key: 경보가 열리거나 풀리면 온다, 시스템 관리자에게만. [운영 경보](63-ops-alerts.md) 띠는 이것으로 `GET /ops-alerts`를 다시 읽는다).

노드 보고(sfcd가 받아 저장한 값이 실제로 바뀜)는 `node-observation`(구조가 바뀔 때만 온다: 상태·health·용량·버전 같은 것. 노드가 라운드마다 재는 수치는 구조가 아니다. 같은 구조는 60초마다 다시 오며, `digest`(구조 요약 16자 hex)를 실어 보낸다. 브라우저는 그 노드·`source`에서 이미 본 `digest`면 건너뛴다. `name` = 노드 ID, `source` = 관측 종류, 앱 작업이면 `tenant`·`app`. `source`가 `dns-upstream/<테넌트>`(클러스터 앱은 `dns-upstream`)이면 그 노드의 upstream DNS 상태나 실패 기록이 바뀌었다: [상태·실패 기록](57-dns-upstreams.md)을 그 노드로 다시 읽는다), `node-report`, `diagnostic`(`name` = 노드 ID). 노드가 재는 수치(CPU·메모리 사용량, 디스크 사용량, 링크 RTT·손실, 합의 위치·크기, 볼륨 스캔 결과)가 바뀌면 `node-measured`(`name` = 노드 ID, `source`·`tenant`·`app`은 `node-observation`과 같다)가 따로 온다. 그 수치를 보이는 조회만 따르고, 숨은 탭은 `node-measured`를 받지 않고(버리고) 다시 보일 때 한 번 다시 읽는다.
웹 데몬이 떠 있는 노드의 엔진 사건은 `engine.container`(`name` = 노드 ID, `container`, 작업이면 `tenant`·`app`), `engine.node`(`name` = 노드 ID)이고, `reasons`에 다시 읽을 까닭을 쉼표로 잇는다(예: `die,start`).
보고는 이어 받기가 없어, 놓쳤거나 sfcd 감시가 끊겼다 이어지면 `resync`가 온다.
`deleted`면 그 항목을 목록에서 뺀다.
모르는 `kind`는 무시한다.
권한은 sfcd가 걸러서, 그 사용자가 읽을 수 없는 기록은 오지 않는다.
웹 데몬 자체 기록 가운데 내 것(`op`·`notification`·`ai-conversation`)이 아닌 것은 시스템 관리자에게 가고, 테넌트에 속하면(`tenant`가 있으면) 그 테넌트에 권한이 있는 로그인에게도 간다.

## 조회 번호

`GET` 조회의 응답 머리 `X-SFC-Live-At`는 웹 데몬이 그 조회를 시작할 때 로그인의 감시가 있던 `index`다. 첫 sfcd 조회 전에 읽는 값이다.

- 진행 중인 같은 조회에 합류한 요청은 그 조회의 번호를 받는다.
- 감시가 없거나(로그인의 첫 탭이 소켓을 열기 전) sfcd 감시가 끊긴 동안에는 머리가 없다.
- 화면은 조회 하나가 여러 요청이면 가장 작은 번호를 쓰고, 번호가 없는 요청이 있으면 모름으로 본다.
- `resync`를 받으면 번호와 관계없이 다시 읽는다.

## 끊김

- 탭이 소켓을 다시 열 때 `from`에 마지막 `index`를 준다. 웹 데몬이 그 뒤 1024개 묶음 안에서 기억하면 놓친 참조를 한 번에 보내고, 아니면 `resync`를 보낸다.
- 탭이 메시지를 제때 받지 못하면(64개 쌓임) 웹 데몬은 그 뒤 메시지를 하나로 합친다: 같은 기록은 한 번만 이름을 대고, 512개를 넘으면 `resync` 하나가 된다. 소켓은 닫지 않는다.
- 화면은 참조를 300ms 동안 모아 한 번에 읽고, 여러 화면이 한꺼번에 다시 읽어야 하면 4개씩 150ms 간격으로 나눠 읽는다.
