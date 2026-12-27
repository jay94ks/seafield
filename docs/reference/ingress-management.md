# Ingress 조회·관측·차단

Ingress의 앱 목표는 `app.yaml`과 기존 앱 작업이 소유한다. 조회·최근 요청 지표와 일시 차단은 그 목표나 컨테이너 Task를 변경하지 않는다. 실제 관측은 해당 노드의 `sfcd`가 수집하며 Unix TLS와 네트워크 SFCP의 동일 사용자 API에서 읽는다.

## 조회

명령과 옵션은 [sfcli ingress](../cli/ingress.md)에 있다.

User Request는 typed method `Method:"ingresses", Params:{Node,Tenant,App,Key,Part,After,Offset}`이고, 응답은 `Data`에 IngressPage 하나다([typed method](unix-sockets/10-user.md#typed-method)). `Part`는 `mappings`(기본), `metrics`, `errors`, `blocks`다. 시스템 관리자도 현재 credential의 범위를 넘지 않으며, 그 외 사용자는 현재 Read 권한이 있는 tenant/node의 행과 집계만 받는다.

Reply.Ingress는 `Schema:1,Index,Epoch,RootRevision,BlockRevision,Mappings,Nodes,Blocks,Next`다. 매핑 목록은 정렬된 key 순서의 한 행씩 반환하고, 목록 `Next`를 `--after`로 전달한다. 한 매핑 안의 `Next`는 숫자 `--offset`이며 listener/route/backend/block 상세를 각각 최대4개씩 이어 읽는다. blocks는8행씩 숫자 offset으로 이어진다. 일반 User frame의 예산 안에서 처리하며 전체 응답의 JSON은112KiB 이하이다.

`Nodes[].Listeners`는 현재 읽기 권한으로 선택한 행들의 수신 주소 수다. 같은 노드의 같은 shared listener를 여러 앱이 참조해도 한 번만 센다. 서로 다른 노드와 직접 주소는 별개이며, 미선택 tenant의 주소를 합치지 않는다. Shared listener는 앱의 MaxIngressListeners 예산에서 제외하고, 직접 listener의 TCP/UDP 포트 예약과 현재 주소 수를 구분한다.

각 매핑은 tenant/app/node/owner·현재 generation/revision·readiness/drain·관측 시각/오류·목표 Spec과 실제 Runtime을 구분한다. 실제 listener 주소·인증서·HTTP/3 상태, backend Task/node/network/address/port/weight/health와 해당 관측 시각, 적용 block ID를 포함한다. `NOT_OBSERVED`, `GENERATION_PENDING`, `MODULE_DISABLED`, `NODE_UNREACHABLE`, `OBSERVATION_UNAVAILABLE`을 Ready로 바꾸지 않는다.

`Runtime.BlockRevision`은 owner가 실제 설치한 차단 정책의 revision이다. 페이지의 `BlockRevision`(현재 정책 book 목표)과 비교하며, 제거된 목표 ID가 `Runtime.Blocks`에서 보이지 않는 것만으로 해제 적용을 판정하지 않는다. 해당 해제의 관리 revision 이상이 설치되었는지 함께 확인한다. 아직 설치하지 않았거나 관측할 수 없으면 해제 완료로 표시하지 않는다. 이 값은 현재 node-local 적용 관측이며 실행 승인이나 새 Raft 상태가 아니다.

`Runtime.Certificates`는 호스트별 `{Host,Fingerprint(인증서 ID),NotAfter,LoadedAt,Error}`의 현재 공개 적재 관측이다. 실패 때 유지 중인 이전 인증서와 오류를 함께 표시하며 개인키·복호화 키·TLS 내부 객체는 포함하지 않는다. `CertificatesTotal`과 매핑의 `Offset/Next`로 다른 상세와 같이 최대4개씩 읽는다.

Nodes는 현재 선택 범위에 보이는 모든 매핑의 instance/listener/buffer 사용량과 quota를 담는다. tenant를 지정하면 해당 tenant×node 한도이며, tenant를 생략한 일반 계정은 읽을 수 있는 tenant 한도의 합이다. 시스템 관리자의 cluster 조회는 node 전역 한도를 사용한다. 연결·동시 요청은 담당 노드에서 같은 권한 범위의 실제 전체 snapshot을 합산한다. 원 노드 응답/현재 세대 확인이 불가능하면 값은 `-1`, Enabled는 미확인으로 남는다. node 전체 사용량처럼 다른 tenant를 포함한 집계로 대체하지 않는다. 시스템 관리자의 Nodes.Gateways에는 external/local별 source 거부와 매핑되지 않은 host의404 누계도 포함한다. 이 전역 계수는 tenant 계정에게 공개하지 않는다.

`Nodes[].Gateways[].Listeners`는 실제 공유 수신 주소의 ID·Address·Gateway·HTTP3·Ready·Error와 현재 읽을 수 있는 `Hosts[{Host,Prefix,Tenant,App}]`를 제공한다. listener/host binding을 gateway별 한 순서로 최대4개씩 반환하므로 같은 listener ID가 호스트별로 반복될 수 있다. `BindingsTotal,Offset,Next`를 제공하며 같은 조회의 `Ingress.Offset`에 Next를 넣어 이어 읽는다. 시스템 관리자는 호스트가 없는 설정 listener도 한 binding으로 보며 일반 사용자는 읽을 수 있는 host가 붙은 수신 주소만 본다. source 거부·unmatched 전역 계수는 tenant 조회에 공개하지 않는다.

### 목록 한 번에 읽기 (`ingress-list`)

typed method `Method:"ingress-list", Params:{Node,Tenant,App,Metrics,After}`는 매핑을 한 응답에 최대32개 담는다. 응답은 IngressPage의 필드와 `Silent[]{Node,Reason}`이다. 모든 member에 기능 `member-ingress-list-v1`이 있을 때만 받으며, `sfcli ingress list`와 웹은 `server-version`의 `ClusterFeatures`로 확인하고 없으면 `ingresses`로 한 개씩 읽는다. 이 method를 모르는 server는 `invalid`로 거절한다.

- 선택과 권한은 `ingresses`와 같다. 요청을 받은 server가 호출자가 볼 수 있는 행을 먼저 고르고, 담당 노드(owner)마다 member Management `ingress-observe-list`를 한 번씩, 동시에 최대16개 호출한다. owner도 원 사용자 Session으로 행을 다시 검사한다.
- 한 응답의 목표 값(Spec·Generation·Revision·Blocks·노드 quota와 수)은 한 Raft index의 것이고 owner는 관측 값만 더한다. owner 응답 뒤 최신 읽기 한 번으로 선택이 같은지 확인한다. 다음 페이지는 index가 다를 수 있으며 `Next`로 이어 읽는다.
- session이 없는 owner는 기다리지 않고(`disconnected`), 연결된 owner가 1초 안에 답하지 않으면 `no-answer`다. 그 노드는 `Silent`에, 행은 `Error:"NODE_UNREACHABLE"`과 `Unreachable`(같은 두 값)로 남고 노드의 Connections·Requests는 `-1`이다.
- QUIC 호출자가 요청을 취소하면 owner 호출도 취소하고 owner는 관측을 멈춘다.
- 응답 JSON은112KiB 이하다. 넘으면 행 수를 줄이고 `Next`는 응답에 든 마지막 key다. 매핑 하나가 넘으면 안쪽 목록을4개보다 적게 담고 그 매핑의 `Next`를 `ingresses`의 `Key`·`Offset`으로 이어 읽는다.
- 담당 노드의 응답은96KiB 이하다. 요청받은 key 순서대로 들어가는 앞부분만 담고(최소 한 행, 넘으면 위와 같이 줄인다) 멈춘 곳을 `Next`로 알린다. 읽는 노드는 빠진 첫 행 앞에서 페이지를 끝낸다. 크기 때문에 행이 연결 안 됨이나 관측 안 됨으로 보이지 않는다.
- `Metrics:true`는 `Runtime.Metrics`의 차원별 첫4개를 담는다(오류 목록 제외). 더 있으면 매핑의 `MetricsNext`가 0이 아니며 `ingresses` Part `metrics`로 전체를 읽는다.
- Raft에 아무것도 쓰지 않는다. 거절과 관측하지 못한 노드는 사유를 로그에 남긴다.

## 최근 요청 지표

Runtime.Metrics는 메모리에 최근60초를 유지한다. instance/route/backend/gateway/분배 조건별 요청 수·초당 rate·2xx/3xx/4xx/5xx·차단 수·수신/전송 bytes·proxy 실패 코드 수와 p50/p95/p99 지연을 제공한다. 지연 백분위는2의 거듭제곱 millisecond histogram의 상한 추정이다. `Metric.OpenConnections`는 실제 upstream Dial 성공부터 Close까지의 현재 연결 수이며 `ConnectionKind:upstream-live`로 표시한다. route/backend의 client 측 HTTP/2 공유 연결 수를 요청 수로 위장하지 않는다. client 총 활성 연결·동시 요청은 매핑 Runtime에 있다. restart 이전의 메모리 지표를 Raft에서 재구성하지 않는다.

4xx/5xx·차단·proxy 실패의 최근 오류 최대200건을 보관한다. errors는 한 페이지16건, 지표 차원은4건씩 offset으로 이어 읽는다. 오류에는 method/host/query를 제거한 path·선택 backend·실패 코드·상태·지연과 가린 source만 있다. IPv4는 /24, IPv6는 /48이고 header/body/전체 client IP를 보관하지 않는다.

## 내려간 백엔드 확인

ingress는 요청이나 점검에서 내려갔다고 본 백엔드를 다음 재확인까지 503으로 답한다(재확인 시간은 슬롯의 `--recheck`, 기본 3분). 이 상태는 노드의 메모리에만 있고 Raft에 쓰지 않는다.

- `sfcli ingress health list [--node NODE]`는 각 노드가 내려간 것으로 들고 있는 백엔드와 다음 재확인 시각을 보인다. 시스템 관리자는 모든 tenant의 것을, tenant 사용자는 자기 tenant의 것을 본다.
- `sfcli ingress health check [--node NODE]`는 그 백엔드들의 재확인 대기를 취소하고 다음 점검 주기에 바로 확인하게 한다. 원인이 사라진 뒤(서버가 다시 떴거나 경로가 돌아온 뒤) 쓴다. tenant 사용자는 그 tenant의 route를 관리할 권한이 필요하다.

웹 상단 막대의 같은 버튼과 같은 요청과 같은 권한 검사다.

## Raft 차단

CLI는 `sfcli ingress block ID --scope ...`, `extend ID --for`, `unblock ID`다([사용법](../cli/ingress.md#차단)). 노드 메시지의 Block 예시:

```json
{"ID":"maintenance","Scope":"route","Tenant":"team","App":"shop","Node":"node-a","Key":"ingress/app/team/shop/http","Route":"admin","Host":"shop.example","Prefix":"/admin","Response":"503","CutExisting":false,"ExpiresAt":1800000000,"Reason":"maintenance"}
```

Scope는 route/host/backend/instance/source/tenant/node/gateway다. route는 생성 시 존재하는 rule ID와 정확한 Host+Prefix를 확인한 뒤, 해당 Host+Prefix가 재등장해도 원 차단을 적용한다. 먼저 선택된 route에 차단을 적용하며 더 짧은 prefix로 fallback하지 않는다. host는 같은 host의 모든 규칙, backend는 후보 제외, source는 tenant의 canonical CIDR와 선택 Apps에 적용한다. source의 IPv4/IPv6 `/0`은 거부한다. Gateway는 선택 사항인 external/local/both 필터이고, gateway scope 자체는 external 또는 local을 지정한다.

tenant/node/gateway 범위와 여러 tenant의 host 차단은 시스템 관리자만 수행한다. 그 외 범위는 자신의 tenant/node ManageNetwork 권한과 현재 operation 허용 목록을 검사한다. 응답은503 또는403이며 reset은 연결 종료다. CutExisting은 실제 실행 중인 요청의 취소를 동반한다. backend 차단이 모든 후보를 제거하면 다른 route로 보내지 않는다.

관리 action은 `ingress-block`, `ingress-unblock`, `ingress-block-extend`이며 `control/ingress-management`의 별도 Raft 기록이다. 생성 Expected=0, 해제/연장은 해당 block Revision CAS다. Actor/CreatedAt은 서명된 원 사용자 operation에서 고정하고, 연장은 유한 만료만 더 늦출 수 있다. 만료는 관측 시각으로 평가하며 원 레코드를 삭제하거나 같은 revision에서 다른 정책을 만들지 않는다. 같은 ID는 재사용하지 않는다.

blocks 조회는 원 Revision/Removed/Active/TargetMissing을 보여 준다. `--node`를 지정하거나 해당 매핑을 조회하면 실제 노드의 Applied/AppliedAt/Error/BlockedRequests를 읽는다. Applied 판정은 `gateway: both` 선언 자체가 아니라 실제 listener의 external/local 종류를 같은 요청 매칭 함수에 전달한다. 실제 노출되지 않은 게이트웨이를 적용 대상으로 합성하지 않는다. 원 노드 응답이 없으면 적용 성공을 합성하지 않는다. TargetMissing은 목표가 제거되었다는 뜻이며 해당 원 차단을 해제하지 않는다. 같은 정책은 재시작 후 Raft에서 다시 적용한다.

원 작업 ID의 입력과 결과는 CLI journal에 보존한다. 결과를 모르면 `sfcli op show ID`로 묻고 `sfcli op resume ID`로 같은 작업만 이어 보낸다. 새 ID·새 CAS·현재 계획으로 원 요청을 대체하지 않는다. 확정 차단/해제는 공개 ingress 이벤트와 기존 관리 감사를 사용한다.

## 해제 적용 상태의 비교

원 `ingress-unblock` 작업이 확정된 뒤 `ingresses` 한 페이지(또는 `ingress list/inspect`)의 **`BlockRevision`**을 목표로 읽는다. 이는 현재 차단 정책 book의 단조 revision이며 owner의 `Runtime.BlockRevision`과 같은 단위다. `RootRevision`은 저장된 관리 root의 CAS revision, `Blocks[].Revision`은 블록 하나의 CAS이므로 이 비교에 사용하지 않는다. 앱 관측·Task 변경·tenant 생성처럼 이 정책 book을 변경하지 않는 명령은 `BlockRevision`을 바꾸지 않는다.

| 노드별 관측 | 판정 |
|---|---|
| 현재 owner의 유효한 Runtime이 있고 `Runtime.BlockRevision >= BlockRevision` | 해당 페이지 목표까지 적용됨. 확정된 해제도 포함 |
| 유효한 Runtime이 있고 `Runtime.BlockRevision < BlockRevision` | 적용 대기 |
| Runtime 부재·노드 미응답·관측 오류/세대 불일치 | 관측 불가. 적용 여부를 단정하지 않음 |

목표 ID 부재만으로 적용됨을 판정하지 않는다. 여러 노드는 각 매핑 owner의 현재 관측으로 따로 비교한다. 후속 차단 정책이 추가되면 새 페이지는 그 정책까지 포함한 새 목표를 반환한다. 관측의 선후와 원 해제 작업의 확정은 별개이며 이 조회는 재제출하지 않는다.

## Tenant host 권한

테넌트가 쓸 수 있는 route host는 도메인 주인과 시스템 관리자의 승인으로 정해진다([sfcli domain](../cli/domain.md)). ingress 런타임은 테넌트마다 그 테넌트 도메인(이름과 그 아래 모든 이름)과 승인된 host 목록을 받고, 목록 밖 host의 route(승인 대기, 도메인을 잃은 route)는 열지 않는다. 같은 앱의 다른 route는 그대로 열린다. external·local 게이트웨이를 따로 허가하지 않는다. `*` route는 시스템 관리자만 쓴다. 예전 `sfcli ingress hosts`와 `set-ingress-host-policy`는 없어졌다.

배포 때 판정과 이미 수락된 앱의 관계: 도메인을 빼거나 승인을 거두어도 이미 수락된 앱·원 native 참조는 지우지 않는다. 다음 배포가 다시 판정하고, 실제 gateway는 현재 목록으로 그 route를 닫는다. 인증서의 보호 입력과 연결 규칙은 [인증서 보관함](certificate-store.md)을 따른다.

## 이벤트

기존 [이벤트 API](events.md)의 현재 사용자 권한·cursor·서명된 source journal을 사용한다. Runtime 관측은 `Node,Gateway,Tenant?,App?,RouteID?,Host?,Prefix?`와 source 관측 시각, 필요한 `Detail.Value`를 보존한다.

| 종류 | 범위·발생 조건 |
|---|---|
| `ingress-blocked`, `ingress-unblocked` | 확정 block/extend 또는 unblock의 원 operation과 대상. 앱/tenant 대상은 해당 scope, 전역 대상은 시스템 관리자만 조회 |
| `ingress-backends-empty`, `ingress-backends-restored` | 실제 health 관측에서 route의 사용 가능한 backend가 없어지거나 돌아온 전이. 같은 상태를 매 polling마다 새 사건으로 만들지 않음 |
| `ingress-listener-up`, `ingress-listener-down` | 공유 listener의 실제 시작·종료/열기 실패. node·gateway 범위, 시스템 관리자만 조회 |
| `ingress-certificate-missing` | 해당 host/route의 인증서 공급 실패로 TLS를 거부하는 전이. [인증서 이벤트](certificate-store.md)와 같은 journal |
| `ingress-source-rejected-spike` | 로컬 gateway의 사전 source gate 거부가 source의 한 Unix 초에100회에 도달. `Detail.Value=100`, node·gateway 범위이며 tenant 정보 없음 |

5xx 비율·p95의 사용자별 기준/지속 시간과 회복 판단은 현재 웹 소비자가 위 최근 지표로 계산한다. 별도 `ingress-alert-thresholds` 관리 명령이나 `ingress-error-rate` 사건을 제공하지 않는다. 이는 요청 G에서 허용한 지표 기반 방식이며 일반 Runtime 계수를 Raft의 관리 목표로 저장하지 않는다. 웹훅 전송도 웹 소비자의 책임이다.

분배 정책 갱신이 수락되어 새 실행이 Planned여도, 다음 stage 명령이 아직 없는 동안 현재 확정 source의 정확한 key/generation/revision/value와 원 claim에 고정된 listener 신원은 유지된다. owner의 로컬 journal pin도 같은 신원이어야 한다. 새 계획의 미전송 값을 현재 source로 취급하거나 결과/새 신원을 만들지 않으며, 실제 정책 변경·재기동은 기존 현재 권한/quorum/native permit 검사를 거친다.

## Gateway·분배·drain 변경과 공개 이력

이 설정은 `control/ingress-management`의 관리 overlay다. 앱/Task/container generation과 원 Ingress native source를 바꾸지 않는다. Unix 관리 TLS와 네트워크 SFCP의 User 요청은 같은 현재 계정·서명·권한·Raft/record CAS·원 operation journal을 사용한다.

| CLI | 관리 action / 조회 Part | 입력·범위 |
|---|---|---|
| `ingress gateways show NODE` | `ingresses` / `gateways` | 현재 시스템 관리자. 파일/클러스터 목표와 실제 적용 revision·오류 |
| `ingress gateways set NODE -f gateways.yaml` | `set-node-gateways` | `{Node,External?,Local?}`. 하나 이상 지정, `Evidence`는 사용자가 입력하지 않음 |
| `ingress drain\|undrain APP [--node NODE] [--grace 30s]` | `drain-ingress` / `undrain-ingress` | `{Tenant,App,Node?,DrainSeconds?}`. node 생략은 앱 전체 |
| `ingress history [--app APP] [--node NODE] [--all]` | `ingresses` / `history` | 현재 Read 범위의 공개 변경 이력 |
| `ingress port-permit ls [--tenant T] [--node NODE]` | `ingresses` / `port-permits` | 시스템 관리자는 전체, 테넌트는 `--tenant`로 자기 허가만. 관리자가 허가한 tcp·udp 포트 범위와 revision |
| `ingress port-permit grant\|revoke TENANT NODE RANGE` | `grant-port-permit` / `revoke-port-permit` | 시스템 관리자(ManageCluster). `{Tenant,Node,Lo,Hi}`, CAS는 `PortPermitRevision`. 같은 노드의 겹침·없는 테넌트·없는 노드는 `PORT_PERMIT_REFUSED` |

입력 파일은32KiB 이내다. 첫 record의 expected는0이며 이후 해당 gateway/balance/drain record의 `Revision`이다. CLI는 이 값을 읽어 넣고, `--if-revision`으로 직접 정할 수 있다. Raft root revision과 record revision은 별개다. 같은 `--id`로 다시 실행하면 원 입력/expected/작업 ID·서명과 gateway evidence를 그대로 보낸다. 재실행으로 새 evidence나 CAS를 붙여 같은 ID의 뜻을 바꾸지 않는다.

```json
{"Node":"node-a","External":{"Enabled":true,"Addresses":["203.0.113.10"],"Ports":[443],"Listeners":[{"ID":"public-https","Address":"203.0.113.10:443","TLS":true,"HTTP3":true}]}}
```

주소는 대상 노드의 실제 주소여야 하고 wildcard는 거부한다. 현재 work-eligible owner가 같은 node/request/user/session key/epoch/expected·이전/다음 설정에 결합된30초 이내 preflight evidence를 서명하며 reducer가 독립 검증한다. 비활성 gateway의 허용 주소/포트 목록만으로 소켓을 예약하지 않는다. 활성 listener의 TCP와 HTTP/3 UDP는 앱·단독 컨테이너 Compose `ports:`와 같은 host namespace에서 충돌을 검사한다. 현재 키 교체 뒤에도 기존 gateway claim의 원 owner를 유지하고 정확한 원 claim의 명시 CAS 교체만 허용한다.

`NodeGateways[]`는 `{Node,Source,Revision,AppliedRevision,Configuration,Error?}`다. Source는 `file` 또는 `cluster`이며 클러스터 설정이 존재하면 파일보다 우선한다. 수락과 실제 bind는 별개다. bind 실패는 Error에 남고 AppliedRevision을 목표 revision으로 위장하지 않는다. `Nodes[].Configuration`도 같은 공개 값이다.

```json
{"Tenant":"tenant","App":"shop","Route":"web","Balance":{"Method":"hash","Key":"cookie:session"}}
```

Balance는 기존 분배 규격(round-robin/least-request/hash/random, key·weights·groups·match·fallback·locality·slow-start·retry)을 사용한다. route별 관리 overlay와 `BalanceRevision`을 보여 주며 원 선언과 관리 적용 값을 구분한다. 기존 listener/컨테이너를 재생성하지 않는다.

```json
{"Tenant":"tenant","App":"shop","Node":"node-a","DrainSeconds":30}
```

drain은 신규 연결/요청과 대상 backend의 신규 선택을 막는다. 진행 요청은 deadline까지 유지하고 기한이 되면 실제 flow를 취소한다. 기본30초, 최대3600초이며 undrain은 DrainSeconds를0 또는 생략한다. 앱 전체와 node별 선언이 겹치면 마지막 관리 의도가 우선한다. 마지막 mapping을 drain해도 앱이나 native를 삭제하지 않으며 `LastMapping`, `DrainRevision`, `DrainStartedAt`, `DrainDeadline`으로 구분한다. undrain은 같은 native를 다시 사용한다. Runtime의 `ControlRevision`은 실제 설치한 관리 overlay revision이다.

History 행은 `{At,Actor,Action,Request,Tenant,App,Node,Route,Gateway,Detail,Previous}`다. 시각은 원 사용자 서명의 Unix초이며 변경 전후의 공개 설정만 제공한다. Session·승인/노드 서명 원문·비밀값은 반환하지 않는다. gateway·balance·drain/undrain·block/unblock/extend의 수락 이력을 최신순8개, 페이지 본문 약80KiB로 제한한다. checkpoint의 이력 한도는4096건이며 포화 시 새 변경을 거부한다. query의 tenant/app/node와 현재 권한으로 걸러내고 `Next`를 `After`로 이어 읽는다. cursor는 같은 사용자/권한 기준과 필터에서만 유효하다. 이력 수락은 원 요청 성공이며 실제 노드 적용 성공을 의미하지 않는다.

## L4 tcp·udp 자리의 서비스

트리의 tcp·udp 자리(`tcp://NODE:PORT`의 점과 균형 slot)는 그 NODE가 `internal/ingress/l4` 엔진의 한 서비스로 서비스한다. 노드는 트리가 바뀌거나 포트 허가 장부가 바뀔 때마다(ingress 맞춤 한 번에) 서비스 집합을 다시 맞춘다.

- **서비스 조건:** 자리가 이 노드에 있고, 점과 slot이 모두 있으며, slot이 꺼져 있지 않고(`Off`, `Disabled`), 관리자의 포트 허가가 (테넌트, 노드, 포트)를 덮고, 트리 문이 열려 있다. 하나라도 빠지면 그 서비스만 멈춘다(수신 닫음, 열린 연결 끊음). 자리·앱 기록은 그대로 두고, 조건이 돌아오면 자동 재개한다. 멈춘 이유는 `ingress tcp seat <주소> is not served: <이유>`로 이유가 바뀔 때만 한 줄 남긴다.
- **bind:** `node.yaml`의 bind(없으면 listen) 주소, 그것도 없으면 와일드카드. 포트는 자리의 포트.
- **sources·한도:** 점의 Routable config(`Sources`, `Limits.Connections`, `Limits.PerClient`)에서 읽는다. 바뀌면 새 연결부터 적용되고 열린 연결과 수신은 그대로다. 읽을 수 없는 config는 그 자리를 멈춘다.
- **백엔드:** slot 항목의 대상 앱 인스턴스가 지금 건강하다고 가진 백엔드(draining·suspended 제외)다. 연결마다 읽으므로 교체·내림이 바로 따라간다. grant 백엔드는 HTTP와 같은 grant stream으로, 그 밖에는 앱 망의 주소로 dial한다. 한도 초과·sources 불허·백엔드 없음은 큐 없이 연결을 닫고 통계(메모리)만 올린다. Raft에는 아무것도 쓰지 않는다.

**udp:** 같은 자리·허가·문 규칙이 udp에도 적용된다(`udp://NODE:PORT`, Routable `ingress/udp`의 `Sources`, `Limits.Flows`, `Limits.PPS`). 클라이언트(출발 주소·포트)마다 흐름 하나가 있고, 흐름은 시작할 때 백엔드를 하나 골라(최대 3개를 돌려 가며 dial) 끝까지 쓴다. 백엔드 쪽은 데이터그램 경계를 지키는 연결이다. 조용한 흐름은 30초(기본)에 닫힌다. 큐가 없어, 출처 불허·흐름 한도·클라이언트별 초당 한도(`PPS`, 기본 2000, 1초 버스트)·백엔드 없음·흐름이 아직 dial 중일 때의 데이터그램은 버려지고 통계(메모리)만 오른다. **grant 백엔드(앱 망에 가입하지 않은 gateway):** tcp와 같은 제한 권한 규칙(그 노드에 놓인 슬롯의 살아 있는 백엔드만)으로, 같은 grant 스트림(`IngressConnect`)에 요청의 `Datagram`을 켜서 쓴다. 백엔드의 owner 노드가 자기 백엔드로 udp를 dial하고, 스트림에는 데이터그램이 `2바이트 길이 + 내용`으로 실린다(순서·신뢰 스트림이라 손실된 조각이 뒤를 지연시킬 수 있고, 조용한 흐름은 유휴 한도에 닫힌다). 65535바이트를 넘는 데이터그램은 버려진다. owner가 거절하면 tcp grant와 같은 이유로 흐름이 닫힌다.

**VPN 입구:** `udp://NODE:PORT`에 Routable `ingress/vpn:v1`(Config `App`=그 테넌트의 가상 앱, `Sources`)을 놓으면 그 NODE가 가상 앱의 입구다. 슬롯은 없고 게이트웨이는 포트를 열지 않는다(VPN 데몬이 가진다). 만들 때 포트 허가에 더해 가상 앱(`control/virtual-apps`)이 그 테넌트 것이고, NODE가 그 앱의 `Gateways`에 있고, 앱당 노드당 자리가 하나여야 하며, 어긋나면 조건마다 고정 문구의 `INGRESS_VPN_NOT_PERMITTED`다. 노드는 이 자리 목록(허가가 회수되었거나 트리 문이 닫히면 빠짐)을 VPN 데몬이 묻는 대로 답한다(`Manager.VPNSeats`, 변경 대기 `WaitVPNSeats`). 목록이 실제로 바뀔 때만 버전이 오른다. 로그: 서비스하지 못하는 자리는 이유가 바뀔 때 한 줄(`ingress vpn seat … is not served`). 노드는 좌석을 내줄 때마다 확정된 가상 앱 장부(`control/virtual-apps`)를 다시 읽어 이 노드가 지금도 그 앱의 입구인지 확인한다. 입구에서 빠졌거나 앱이 없어졌으면 그 좌석은 내려가고(트리의 기록은 그대로, 이유는 바뀔 때만 한 줄 로그) 입구로 돌아오면 다시 올라온다. 장부를 아직 읽지 못했으면 어떤 VPN 좌석도 내주지 않는다.

**노드 예산 공유:** 한 노드가 ingress gateway와 relay·VPN 입구를 함께 맡으면(소규모 구성) 노드의 연결 한도(`MaxIngressConnections`)와 ingress 버퍼 예산(`IngressBufferBytes`)을 역할이 나눠 쓴다(`internal/rolebudget`: 두 단위 모두 켜진 역할끼리 같은 비율로 균등, 켜고 끄면 live 재계산, 넘쳐도 남의 몫을 빼앗지 않음). 열린 항목마다 비용은 연결 1과 버퍼 바이트이며 둘 중 하나라도 몫을 넘으면 비용 전체가 거절된다. ingress 쪽은 `Manager.SetRoleBudget`로 열린 HTTP gateway 연결(연결이 닿은 ingress마다 연결 1, 버퍼는 ingress 인스턴스의 예약 `BufferBytes`가 이미 세므로 0)과 L4 tcp 연결(연결 1 + 64KiB)·udp 흐름(연결 1 + 8KiB)을 ingress 역할 몫에 청구한다. 몫이 차면 새 연결은 한도 거절(L4는 `l4/<키>/budget` 로그, 이유가 바뀔 때만 한 줄)이고 열린 연결은 닫지 않는다. 예산이 없으면(기본) 아무것도 청구하지 않는다. **시동 연결:** 앱 시동의 `role-budget` 단계가 노드 예산을 한 번 만들어 `Manager.SetRoleBudget`와 `Transport.SetFlowCharger`(경유 흐름 하나는 연결 1 + 4KiB)에 건넨다. 총량은 노드의 유효 quota(`MaxIngressConnections`, `IngressBufferBytes`, 없으면 새 노드 기본값)를 따라가고 quota가 바뀌면 같이 바뀐다(예산은 그대로, 쓰는 양도 그대로). ingress 역할은 노드가 인스턴스를 갖거나 L4 좌석을 서비스하는 동안 켜지고(첫 인스턴스·좌석 직전에 Manager가 스스로 켜서 첫 연결이 거절되지 않는다), relay 역할은 허가 장부의 어떤 항목이 이 노드를 경유 노드로 적었을 때 켜진다. 역할이 하나면 몫이 전체라 동작이 그대로이고, 둘째 역할이 켜지면 열린 연결은 닫지 않고 새 연결만 몫이 줄어든 만큼 막는다. VPN 역할은 sfvd가 이 노드에 붙을 때 이어진다. Raft 쓰기는 없다.

### TLS passthrough 자리

`ingress/tls-passthrough:v1` 자리(`HOST:PORT`의 port 점과 같은 주소의 균형 slot, 기능 `ingress-tls-passthrough`)는 포트 허가가 아니라 도메인 소유로 허가되고, 그 포트의 TLS 게이트웨이가 받는다. 게이트웨이는 자리가 있는 포트의 연결을 HTTP 서버에 주기 전에 ClientHello(16KiB, 5초 안, 동시 512개)만 읽어 서버 이름으로 정한다.

- 이름이 자리의 호스트이고 slot이 이 노드·게이트웨이에 놓였으면 TLS를 풀지 않고 slot의 살아 있는 백엔드로 바이트를 중계한다(한도·`Sources`는 tcp 자리와 같다).
- 이름이 없거나 다른 호스트이거나 TLS가 아니면 읽은 바이트를 그대로 되돌려 HTTP 서버가 기존대로 받는다.
- 자리의 호스트인데 놓이지 않았거나 자리가 꺼졌으면(slot off, 설정 오류, 아직 맞춤 전) 여기서 종료하지 않고 연결을 닫는다. 사유는 포트당 한 줄(`passthrough/<포트>`)이고 사유가 바뀔 때만 다시 남는다. 자리 자체가 서비스되지 않는 사유는 `pass-seat/<주소>`로 남는다.
- 자리가 없는 포트는 엿보기도 없다.
