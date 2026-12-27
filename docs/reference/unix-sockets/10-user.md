## User 메시지 목록

아래 표는 현재 Unix User handler가 처리하는 **전체 Method 목록**이다. 별도 URL/path는 없으며 모두 User kind1의 `Envelope.Body.Method`로 구별한다. `S`는 현재 Session과 연결 서명이 필요하다는 뜻이다. S 외에도 현재 계정·tenant 권한·정책·quorum 검사가 적용된다. 응답 열은 `Data`에 담기는 응답 타입이다.

### typed method

typed method는 요청과 응답이 그 method만의 타입 하나로 정해진 method다. 지금은 `certificates`, `tenant-domains`, `ingress-host-requests`, `tenant-certificates`, `vps`, `owned-vps`, `node-disk`, `node-summary`, `node-disks`, `node-dirs`, `node-engine`, `node-engine-change`, `seal-export`, `node-tenant-usage`, `mesh-links`, `node-drain-plan`, `node-drain-status`, `node-diagnostics`, `node-logs`, `node-sfcd-logs`, `node-inspect`, `node-force-remove-plan`, `node-cleanup-plan`, `node-remove-plan`, `node-demote-plan`, `tasks`, `raft-compact-plan`, `raft-compact-status`, `whoami`, `tenants`, `tenant-summaries`, `select-tenant`, `volumes`, `volume-backups`, `volume-restores`, `volume-archives`, `volume-usage`, `volume-mounts`, `volume-backup-source`, `volume-file-plan`, `volume-file-status`, `vault`, `vault-approval-plan`, `vault-write-plan`, `node-storage`, `node-storage-space`, `tenant-storage`, `lifecycles`, `lifecycle-source`, `lifecycle-source-stage`, `lifecycle-module-stage`, `lifecycle-source-recover`, `lifecycle-module-recover`, `checker-source-stage`, `checker-source-recover`, `checker-module-stage`, `checker-module-recover`, `ingresses`, `ingress-list`, `ingress-health-list`, `node-drains`, `tunnel-reconnect-plan`, `tunnel-reconnect-status`, `resources`, `network-dns-names`, `dns-upstreams`, `dns-deny-impact`, `dns-upstream-status`, `dns-upstream-failures`와 공개 조회 12개(`volume-file-grants`, `volume-backup-limits`, `network-closure`, `network-users`, `volume-users`, `route-endpoints`, `bridge-endpoints`, `lifecycle-uses`, `vault-approvals`, `vault-usages`, `volume-retained-sources`, `image-trust`, [형식](28-section.md#관리-자원사용처-공개-조회)), 세션 없는 `server-version`, `challenge`, `login`, `credential-challenge`, `credential-login`, `recovery-challenge`, `recovery-answer`, `recovery-approve`, `enroll-admin`, owner 연결의 `initial-credential-profile`, `initial-credential-stage`, `initial-credential-observe`, `recovery-card-new`, `registries`, `external-registries`, `external-registry-pulls`, `external-registry-bind-plan`, `registry-catalog`, `registry-maintenance-plan`, `registry-maintenance-status`, `registry-prune-preview`, `registry-prune-results`, `registry-action-plan`, `registry-login-test`, `registry-credential`, `image-usages`, `image-resolve`, `image-cache-plan`, `image-cache-status`, `image-build-job-plan`, `image-builds`, `image-build-cache`, `image-build-logs`, `build-context-content`, `check-build-context`, `save-build-git`, `build-draft`, `build-zip-transfer`, 계정 조회 `users`, `tenant-members`, `my-credentials`, `user-credentials`, `node-cli-policy`, `tenant-retirement`, `members`, `node-invitation`, `node-shell-policy`, `node-shell-sessions`, 활동 조회 `login-records`, `own-sessions`, `user-sessions`, `events`, 앱 조회 `apps`, `app-operation`, `app-uploads`, `app-delete`, `app-plan`, `app-plan-stream`, `app-cd-field`, `app-cd-history`, `app-cd-diff`, `app-cd-registration`, `app-source`, `app-revisions`, `app-cd-toggle-plan`, `standalone-list`, `standalone-get`, `standalone-plan`, 작업·컨테이너 조회 `task-restart-plan`, `task-restart-status`, `container-observe`, 승인 조회 `approvals`, 관리 변경 `submit`, `result`, `resume`, 합의 상태 `raft-status`로 모든 User method다(R09). `node-pause-status`, `raft-status`는 받은 노드가 자기 뷰로 답하고 leader로 보내지 않는다.

- Request는 `Schema`, `Method`, `Nonce`, `Params`만 가진다. 다른 필드가 있거나 `Params`가 없으면 `denied`다.
- `Params`는 그 method의 요청 타입으로 엄격하게 푼다. 모르는 필드가 있거나, 풀어서 다시 인코딩한 바이트가 원래 바이트와 다르면 `denied`다(빈 요청은 정확히 `{}`).
- 성공 Reply는 `Schema`, `Code:"ok"`, `Data`(와 경로 필드 `Node`·`RelayedBy`)만 가진다. `Data`는 그 method의 응답 타입이다. 실패 Reply는 `Code`와, 있으면 기호 코드 `InputCode`(대문자·숫자·`_`, 64바이트 이하), 그리고 있으면 거절 이유 `Refusal`(`api.Refusal`: 기호 `Code`, 한 줄 `Reason`, 선택 `Target`·`Wait`·`Skew`)만 가진다. `Refusal`에는 비밀 값이 없고, 다른 작업 공간 자원의 존재를 드러내지 않는다. 옛 클라이언트는 이 칸을 건너뛴다.
- 같은 major 안에서 sfcd는 응답(Reply와 `Data`)에 필드를 더할 수 있다. 클라이언트는 응답의 모르는 필드를 건너뛴다. 요청은 위처럼 언제나 엄격하다.
- Session과 연결 서명(S)이 필요하다.

### 최초 등록·로그인·계정

| Method | 인증·입력 | 응답·의미 |
|---|---|---|
| `enroll-admin` | bootstrap anchor 서명; `Params{UserKey, Enrollment}` | `Data{Result, RootRevision?}`: 빈 catalog에 최초 system admin을 명시 등록 |
| `challenge` | 세션 없음; typed `Params:{Username,UserKey}` | `Data`=Ticket: 등록 개인키 로그인 도전 |
| `login` | 세션 없음; typed `Params:{Ticket,Proof,LoginClient?}` | `Data`=Session: 같은 연결에 묶인 개인키 proof 검증. 이 노드가 세션을 발급하지 않으면 봉투째 leader로 넘긴다 |
| `credential-challenge` | 세션 없음; typed `Params:{Username,AuthMethod=password 또는 token,Credential?}` | `Data`=Ticket: 보호 backend 자격 선택 |
| `credential-login` | TLS client key 서명; typed `Params:{Ticket,Secret,LoginClient?}` | `Data`=Session: 비밀번호/토큰 검증. AuthMethod/Username/Credential은 Ticket 안에만 있다. Params는 처리 뒤 지운다 |
| `recovery-answer` | 같은 연결의 세션 키 서명; typed `Params:{Ticket,Serial,Answers}` | `Data:{Matched,Left,Session?,Card?}`. 결과를 Raft(`recovery-report`)에 쓴 뒤 답한다. 맞으면 복구 세션(`recover`, 600초)과 새 카드 칸 값을 한 번만 준다. 일련번호가 틀리면 세지 않고 `denied` |
| `recovery-approve` | 세션 없음, 이 노드 관리 소켓의 root(`unix-uid:0`)만; typed `Params:{Username,Request,DryRun}` | `Data:{Username,Request,CardState,CardSerial,RequestAt,Approvals,Needed,Issued,Card?}`. 첫 승인은 `Username`으로 DryRun 확인을 받고, 그 답의 `Request`를 함께 보내 같은 ID로 요청을 연다. 다른 voter는 `Request`만 보내 합류한다. 과반에 닿는 승인이 새 카드를 만들어 칸 값을 그 root에만 준다. Code `already-approved`·`conflict`(그사이 다른 요청이 열림)·`denied`(local root에는 `Refusal` `RECOVERY_APPROVAL`로 이유를 준다) |
| `recovery-card-new` | owner 연결의 S(넘기지 않음), 투표 노드만; typed `Params:{User}` | `Data:{Credential,Card}`: 키·비밀번호를 가진 적 없는 계정의 첫 카드를 봉인해 한 번만 준다. 본인 또는 system admin. 카드는 `add-credential`·`issue-initial-credential`의 `RecoveryCard`로 넣는다 |
| `users` | S; typed `Params:{After?}` | `Data:{Users,Next?,Revision}`. 현재 system-admin + 서명 ManageCluster. 공개 credential만 반환하고 VerifierRef 필드 없음 |
| `tenant-members` | S; typed `Params:{Tenant,After?}` | `Data:{Tenant,Members,AllowedNodes,Next?,TenantRevision,Revision}`. 대상 tenant의 현재 ManageMembers + 서명 scope 필수 |
| `my-credentials` | S; typed `Params:{}` | `Data`=현재 로그인 계정의 공개 credential과 Revision(`access.PublicUser`). verifier 참조 없음 |
| `lifecycles` | S; typed `Params:{Tenant,After?}` | `Data:{Items,Next,Revision,RootRevision}`. tenant ManageServices의 lifecycle 정책·script 버전 페이지 |
| `lifecycle-source` | S; typed `Params:{Tenant,Source:{Name,Revision,Offset}}` | `Data:` 24KiB source page. [형식](../lifecycle-sources.md) |
| `tasks` | S; typed `Params:{Node,Tenant,App,Standalone?,After?}` | `Data:{Tasks,Next,RootRevision}`. 현재 Read·tenant/허용 node로 먼저 거른 Task·관측 페이지. [행 형식·한도](../task-observability.md) |
| `node-summary` | S; typed `Params:{Tenant?,Node?,After?}` | `Data:{Nodes,Next,RootRevision,CanAcceptChanges}`. tenant Read의 허용 node·자기 사용량 또는 명시 system-admin 전체 현황 |
| `node-disks` | S; typed `Params:{Tenant?,Node?,After?}` | `Data:{Disks,Next,RootRevision}`. 전체 system-admin, tenant ManageVolumes의 허용 root만 먼저 골라 파일시스템별 합산 |
| `node-dirs` | S; typed `Params:{Node,Path,After?}` | `Data:{Schema,Page{Dirs[{Name,Mounted}],Next?,Truncated?},Code?}`. system-admin(ManageCluster)만. 한 노드의 폴더 하나의 하위 폴더 이름만 한 단계, 64개 페이지(웹 폴더 선택기), 요청 때만 읽고 아무것도 저장하지 않는다. `Code`는 `invalid`(받을 수 없는 경로: 상대·`..`·/proc /sys /dev /run·상태 디렉터리)·`not-found`·`failed`이고 그때 `Page`는 비어 있다. `exportable` 설정이 꺼져 있으면(기본값) 어느 voter든 열지 않고 `export-disabled`로 거절한다(`snapshot-export`도 같다; 설정은 `sfcli cluster exportable on|off`). 사용자 method 코드는 `invalid`·`denied`·`unavailable`(노드에 닿지 못하거나 기능 `node-dirs`를 모르는 빌드). 대상이 다른 노드면 SFCP purpose 42로 묻는다 |
| `node-engine` | S; typed `Params:{Node,Disk?}` | `Data:{Schema,Report{Name,Version,API,Boot?,Event,Behind,Gaps,Settings{Build,Quiet,Wait,LogSize},FileDigest?,Applied{…},RestartNeeded?,FileUnread?,RestartUnknown?,Containers[{ID,Name,OOMKills,LastOOM?,CPU,Memory,IO,Log?{Busy?,Bytes,Limit,First,Last,Acked,Dropped}}],LogSince?,LogsUnknown?,LogsFailed?,Truncated?,Images,Volumes,Networks,Disk?{Images,Containers,Volumes,BuildCache},DiskFailed?},Code?}`. system-admin(ManageCluster)만. 그 노드의 컨테이너 엔진을 요청 때 읽고 아무것도 저장하지 않는다. `FileDigest`는 기능 `node-engine-change`가 있을 때 지금 node.yaml의 SHA-256(hex). `Settings`는 지금의 node.yaml, `Applied`는 엔진이 시작할 때 읽은 daemon.json이다. 압박 `-1`은 커널이 알려 주지 않음. `Log`는 그 컨테이너의 로그 대기열(SFCP purpose 33 op `stats`): 담긴 크기와 상한, 남은 첫·마지막 번호, 읽힌 번호, 읽히기 전에 버린 줄 수(엔진이 시작한 `LogSince`부터). `Busy`는 쓰는 중이라 상한만 앎. 이 op를 모르는 엔진은 `LogsUnknown`, 답을 못 받으면 `LogsFailed`. 컨테이너는 200개까지. `Disk` 요청은 엔진에게 이미지·컨테이너·볼륨·빌드 캐시가 쓰는 크기를 묻는다(20초 안에 답이 없으면 `DiskFailed`). node.yaml을 읽지 못하거나 daemon.json이 없으면 `RestartUnknown`에 까닭. `Code`는 `failed`(엔진이 답하지 않음). 사용자 method 코드는 `invalid`·`denied`·`unavailable`(노드에 닿지 못하거나 기능 `node-engine`을 모르는 빌드). 대상이 다른 노드면 SFCP purpose 50으로 묻는다 |
| `node-engine-change` | S; typed `Params:{Node,Action,Digest?,Build?,Quiet?,Wait?,Size?,Time?}` | `Data:{Node,Action,Code?,Reason?,Builds,Sessions,Restarting?}`. system-admin(ManageCluster)만. 대상 노드가 서명한 요청을 직접 확인한다(다른 노드는 그대로 전달). `Action`은 `save`(`Digest`와 값 하나 이상. 준 값만 node.yaml에 쓴다), `plan`(진행 중인 빌드·exec 수), `restart`(`Time`=요청한 시각(Unix ms)이 필요. 대상 노드 시계에서 60초 안이고 마지막으로 받은 것보다 새것만 받는다. `sfed.service` 다시 시작, 3분 제한, 한 번에 하나), `status`(`Restarting`과 마지막 실패). `Code`: `file-changed`, `file-link`, `file-unwritable`, `file-layout`, `file-invalid`, `value`, `busy`, `restart-failed`, `failed`, `clock`, `used`. 사용자 method 코드는 `invalid`·`denied`·`unavailable` |
| `seal-export` | S; typed `Params:{Recipient[32],Items[{Kind,OldID,AAD}]}` | `Data:{Boxes[{Kind,OldID,OldRevision,Box}]}`. system-admin(ManageCluster)만, 기능 `member-seal-export-v1`(0.1.2.44). 비밀 값(`Kind:"secrets"`, OldID `realm/objectID`)과 인증서 키(`Kind:"certs"`, OldID는 리프 SHA-256 hex), 내장 자격 증명 검증자(`Kind:"user-credentials"`, OldID는 credential의 `VerifierRef`; 외부 provider 것과 이미 쓴 단회용은 거절)를 옛 master로 열어 `Recipient`(X25519)에 봉인해 돌려준다. 읽기 전용이고 클러스터에 아무것도 쓰지 않는다. leader가 답한다. 한 번에 최대 256항목, `AAD`는 호출자가 만든 `exportbundle.AAD`(여섯 필드, 마지막이 `Recipient`)여야 하고 서버는 구조와 kind·OldID·수신자 일치만 확인한다. 요청한 항목마다 정확히 한 상자, 순서는 의미 없음. `OldRevision`은 상자를 봉인할 때의 항목 revision(비밀은 값 참조 revision, 인증서는 1). 하나라도 잘못되었거나 못 열면 **전체**가 거절되고 부분 응답은 없다. 사용자 method 코드는 `invalid`(요청 모양·AAD·중복·종류·256 초과)·`denied`(ManageCluster 아님)·`unavailable`(값을 열 수 없는 노드)·`refused`(항목을 열 수 없음; 어느 항목인지는 leader 로그에만 있다). 로그에는 누가·몇 개·종류·수신 키 지문(공개키 SHA-256 앞 16바이트 hex)만 남고 값과 AAD는 없다 |
| `node-tenant-usage` | S; typed `Params:{Node,After?}` | `Data:{Usage,Next,RootRevision}`. system-admin의 노드별 tenant 사용량8행 |
| `mesh-links` | S; typed `Params:{Tenant?,Node?,After?}` | `Data:{Links,Next,RootRevision}`. 전체 관리자 양쪽 지표, tenant Read는 허용 node 쌍 상태 요약 |
| `raft-status` | S; typed `Params:{After?}` (512바이트 이하) | `Data`=RaftStatus: system-admin의 로컬 SDK/내구 FSM·복제 ACK·snapshot/선거/ledger 진단. 리더 전달·quorum 대기 없이 마지막 적용 정책으로 인증 |
| `app-source` | S; typed `Params:{Tenant,Selection}` | `Data`=AppSourcePart{Section,Version,RootRevision,Part,Data,Pending?}. 24KiB source/local-services/overlays/pending-local part(pending-local은 Pending이 문서를 고정), 고정 버전·Section별 digest와 현재 tenant Read |
| `app-revisions` | S; typed `Params:{Tenant,Selection{App,Deployment?},After?}` | `Data:{Versions,Next,RootRevision}`. 원문 버전16행/64KiB, 현재 권한과 root 고정 cursor |
| `user-credentials` | S; typed `Params:{Username}` | `Data`=system-admin/ManageCluster 전용 전체 공개 User record·계정 Revision. private-key 원문·password/token 값은 없음 |
| `node-cli-policy` | S; typed `Params:{}` | `Data`=system-admin/ManageCluster 전용 `{Revision:uint64,disable_node_cli_operation:bool}`. 미변경은 revision0/false |
| `whoami` | S; Params `{}` | Data `{User,ModuleEpoch,Roots}`. Roots는 CommandKey(`control/catalog` 등)별 현재 root revision이다 |
| `tenants` | S; Params `{}` | Data `{User,Tenants}`: 현재 접근 가능한 tenant |
| `select-tenant` | S; Params `{Tenant}` | Data `{User,Tenant,Revision,AllowedNodes}`: 현재 접근 검사. 노드에 연결별 기본 tenant를 생성하지 않음 |
| `tenant-summaries` | S; typed `Params:{After}` | Data `{Items:[{ID,Phase,Enabled,Members,Nodes,Apps,Networks,Volumes}],Next}`: `tenants`로 볼 수 있는 테넌트만, ID 순으로 한 쪽 64개. 삭제된 Volume은 세지 않음 |

관측 행/단위·quota와 실제 사용량·stale/unknown·반환 한도·단절 시 인증은 [노드 관측 API](../node-observations.md)를 따른다. 일반 관측 페이지는8행, Raft node 페이지는32행이다.

### 원 관리 변경·조회·재개

| Method | 입력 | 응답·의미 |
|---|---|---|
| `submit` | S; typed `Params:{Operation}` | `Data:{Found,Result,RootRevision,OperationReason?,StandaloneExtension?,StandaloneExtensionCode?}`: 현재 인증/서명/CAS로 원 관리 변경 제출. 거부(`conflict`)도 `StandaloneExtensionCode`를 Data에 담을 수 있다 |
| `result` | S; typed `Params:{Operation}`, **원 Operation 그대로** | `Data:{Found,Result}`: 원 결과 조회. 없다는 응답이 미실행 증명은 아님 |
| `resume` | S; typed `Params:{Operation}`, **원 Operation 그대로** | `Data:{Found,Result}`: 현재 권한으로 동일 원 명령의 명시 재개. 새 ID/CAS로 대체하지 않음 |

node 추가/삭제, tenant·망·Volume·Vault 정책 변경 같은 쓰기는 각기 다른 wire Method를 만들지 않고 `submit`의 `Params.Operation.Change.Action/Payload`로 전달한다. CLI 대응은 [명령 대상표](../../architecture/command-targets.md), typed 변경은 [control](../../../internal/cluster/control/catalog.go)을 따른다.

### 승인 대기

| Method | 입력 | 응답·의미 |
|---|---|---|
| `approvals` | S; `{Tenant?, Kinds?, States?, Mine?, After?}` | `Data:{Items?, Next?, Revision}`: 승인 항목. `Tenant`가 없으면 클러스터 범위(모든 테넌트의 host 요청)이고 시스템 관리자만 항목을 받는다. `Tenant`가 있으면 그 테넌트에 권한이 하나라도 있어야 하고 host·route·브릿지·CD 후보·비밀값 묶음 항목을 받는다. `States`는 기본 `pending`, `Mine`은 `CanDecide` 항목만. Key(`kind/id`) 순 64개씩, `After`는 앞 쪽의 마지막 Key. 결정은 항목의 `Approve`/`Deny`를 `submit`으로 보낸다(`Expected` = 항목 `Revision`) |

### 클러스터·노드·관리 자원

| Method | S 이외의 입력 | 응답 |
|---|---|---|
| `web-handover-taken` | typed `Params:{Kind,Tenant,App,Target,Node,At?}`. `Kind`는 `task-start-gave-up`, `App`은 앱 이름(단독 컨테이너면 그 이름), `At`은 이벤트의 `At`(ms)이고 0이면 지금 서 있는 넘김 | `Data:{Node}`. 웹이 자동 대응 넘김을 가져갔다는 표지를 `Node`의 sfcd 메모리에 둔다(다시 켜지면 사라진다). 웹의 호출이다: sfcd가 웹에 연 소켓(`sfcdp.sock`, 컨테이너와 sfwd 모두)에서 온 것과 멤버가 그것을 넘겨준 것만 받고, tenant Read가 있어도 다른 접속은 `denied`. 다른 노드 이름이면 받은 노드가 그 노드로 넘긴다. 모든 노드가 `member-web-daemon-v1`을 갖기 전에는 `unavailable`. 끝난 넘김이나 옛 `At`은 아무것도 표시하지 않고 같은 답을 한다 |
| `members` | typed `Params:{After?}` (node ID) | `Data:{RootRevision,RuntimeRevision,OperationEpoch,ConfigurationIndex,Voters,Quorum,Members,Nodes,Next}`. 현재 ManageCluster. 한 페이지 최대 8항목, 같은 RootRevision으로 이어 읽는다 |
| `node-invitation` | typed `Params:{Node}` | `Data`: 승인된 ID/key/endpoint/Join ID에 묶인 서명 초대(`membership.Invitation`). 현재 ManageCluster |
| `node-pause-status` | typed `Params:{Node}` | `Data:{Schema,Node,Revision,Done,Total,Stopped,Left?,Mark,Paused}`. ManageCluster. 받은 노드가 자기가 커밋한 상태로 답하고 비운 노드에 묻는다(정족수 없이 동작). `Mark`는 pause 표시의 revision, `Paused`는 표시가 켜져 있는지, `Revision`은 그 노드가 실행 중인 pause(0이면 시작 전이거나 끝남), `Left`는 아직 멈추지 않은 것 `{Name,Why}` 최대 32개 |
| `node-storage` | typed `Params:{Node?,After?}` | `Data:{Items,Next?,Revision,RootRevision}`. ManageCluster |
| `node-storage-space` | typed `Params:{Node,ID}` | `Data:{Space,Revision,RootRevision,ModuleEpoch,Index}`. ManageCluster, 소유 노드의 측정값. 노드가 그 경로를 쓰지 못하면(아직 등록 전도 포함) 측정값 대신 `Space.Problem:{Code,At}`: `path-missing`, `not-directory`, `symlink`, `permission-denied`, `unsupported-filesystem`, `identity-changed`, `check-failed`. Problem은 노드 메모리에만 있고 Raft에 쓰지 않는다 |
| `tenant-retirement` | S; typed `Params:{Tenant,After?}` | `Data`=tenant 종료·owner 정산 상태(`control.TenantRetirementStatus`). system-admin/ManageCluster 전용 |
| `resources` | typed `Params:{Tenant?,After?}` | `Data:{RootRevision,Index,Revision,NetworkRevision,QuotaRevision,Items,Next?}`. 빈 Tenant는 ManageCluster, 아니면 tenant Read. 8행 페이지 |
| `network-dns-names` | typed `Params:{Tenant,Network}` | `Data:{Managed,Revision,Zone,Names,Records}`. 그 tenant 망의 DNS 이름. tenant Read |
| `dns-upstreams` | typed `Params:{Tenant?,App?}` | `Data:{Schema,Revision,BookRoot,Own,Inherited,Effective,Removed?,FailureKeep?,Editable}`. upstream DNS 한 단계(빈 Tenant는 클러스터, App은 그 앱). 클러스터는 Read나 ManageCluster, 테넌트·앱은 tenant Read. 변경은 `submit`의 `configure-dns-upstreams` |
| `dns-deny-impact` | typed `Params:{Tenant?,Entry}` | `Data:{Tenants,Apps}`. 그 단계에 Entry 금지를 더하면 실제 목록에서 줄을 잃는 테넌트·앱 수. 클러스터 ManageCluster, 테넌트 ManageNetwork |
| `dns-upstream-status` | typed `Params:{Node?,Tenant?}` | `Data:{Nodes:[{Node,Items:[{Tenant?,App?,Upstream,LastOK?,LastFailure?,LastKind?,RTTms?,Failing?,Answered?,Failed?}]}],Missing?}`. 노드마다 sfcd가 메모리에 둔 upstream 상태(시각은 Unix ms). 빈 Node는 모든 정식 멤버, 빈 Tenant는 클러스터 보기(모든 테넌트와 클러스터 앱, 클러스터 Read나 ManageCluster), Tenant는 그 테넌트 앱만(tenant Read) |
| `dns-upstream-failures` | typed `Params:{Node?,Tenant?,App?,Upstream?,Kind?,Since?,Until?,After?,Limit}` | `Data:{Items:[{Schema,ID,Node,At,LastAt,Count,Upstream,Tenant?,App?,Kind,Name?,Reason?}],Next?,Counts?,Missing?}`. 노드 로컬 실패 기록, 최신 먼저(Limit 1–100). Kind는 `timeout`, `refused`, `servfail`, `network`, `egress-cache`(앱 바깥 연결 도메인을 sfcd가 풀지 못함; 그 기록만 Name·Reason이 있고 Upstream은 묻는 곳이 없었으면 `none`). Counts는 맞는 기록 전체의 종류별 실패 수. 권한은 `dns-upstream-status`와 같고, App은 Tenant가 있어야 한다. 노드 사이는 `dns-upstream-observe`(멤버만) |
| `legacy-resource-closure` | LegacySource | LegacyTarget, LegacyRetirement: 정확한 기존 참조의 종료 근거 |

### 앱·CD

| Method | S 이외의 입력 | 응답 |
|---|---|---|
| `apps` | S; typed `Params:{Tenant,After?}` | `Data:{Items,Next?,Revision,RootRevision,CatalogRevision}`. tenant Read. Revision은 apps 책, RootRevision은 apps 객체, CatalogRevision은 catalog의 revision이고, 페이지를 잇는 쪽은 셋이 같아야 한다 |
| `service-call` | typed `Params:{Tenant,Call,Input:{Length,Digest}}`; continue 뒤 kind4 본문·EOF | `Data:` 현재 CallService·원 Task/owner 검사 후 한 번 POST. HTTP Status/Content-Type/본문 또는 제한 코드. 자동 재전송 없음 |
| `lifecycle-trial` | typed `Params:{Tenant,App,Service,Instance?,Phase,Parameters?,Input:{Length,Digest}}`; continue 뒤 kind4 스크립트 원문·EOF | `Data:{Status,Reason,Node,Instance,DurationMS,Console,ConsoleTruncated}`. ManageServices. 리더가 실행 중 Task를 고르고(Instance 없으면 첫 Task), 그 노드가 리더에 다시 물은 뒤 작업 공간의 지금 정책으로 한 번 돌림. Raft·검사 기록에 아무것도 쓰지 않고 결과에 따른 동작도 없음. 정책이 꺼졌으면 `unknown`/`lifecycle-disabled`, Task가 없으면 `no-running-task`, JS 자리가 없으면 `check-busy` |
| `cd-probe` | typed `Params:{Tenant,Probe}` | `Data:` 고른 provider에서만 답함(leader로 넘기거나 따라가지 않음). 현재 Deploy·기존 앱/설치 credential로 고정 Commit·Size·Node 또는 제한 코드. CD/app 변경 없음 |
| `app-operation` | S; typed `Params:{Tenant,App,ID,Standalone?}` | `Data:{Operation,RootRevision}`: 특정 앱/원 operation 상태(tenant Read). 지금 배포라면 Waiting에 아직 시작되지 않은 단계와 그 노드·기다리는 의존 단계, 그리고 그 tenant의 TUN 망을 열지 못한 노드의 이유(Host.TunnelWaits)를 최대 8개씩 문장으로 담는다. 지금 operation이면 Failures에 노드가 그 앱의 단계에서 실패 중이라고 보고한 것(`server <node> fails on step <step>: <code>`, 최대 8개, 오류 문장은 싣지 않는다)도 담는다. 상태 표시용이고 허가 판단에 쓰지 않는다 |
| `app-cd-field` | S; typed `Params:{Tenant,Field{App,Path,Part?,Digest?}}` | `Data`=AppCDField: 명시 앱 field/override/참조와 Values 또는 ValuesPart. Git/현재 값 분리 |
| `app-cd-history` | S; typed `Params:{Tenant,App,After?}` | `Data`=AppCDHistoryPage: 후보/원 실행 이력16행, 현재 history/권한 고정 cursor |
| `app-cd-diff` | S; typed `Params:{Tenant,Read{App,Part,Digest}}` | `Data`=AppCDSnapshotPart: 원 후보와 수락 실행의 서비스 field diff JSON 조각, 같은 ChangeCount |
| `app-cd-registration` | S; typed `Params:{Tenant,Approval{App,Selection}}` | `Data`=AppCDApprovalRegistration: 원 등록 operation·선택·승인이 필요한 realm |
| `app-uploads` | S; typed `Params:{Tenant,After?}` | `Data:{Items,Next?,Revision,RootRevision,CatalogRevision}`. tenant Read |
| `app-delete` | S; typed `Params:{Tenant,App}` | `Data:{Tenant,App,Revision,Blockers?,Volumes?,Removes?,Keeps?}`. tenant Deploy. `delete-app`의 dry run: 커밋된 상태만 읽고 아무것도 쓰지 않는다. `Blockers`는 막는 것과 풀 명령을 함께 적고, `Revision`은 `delete-app`의 `expected`로 보낸다. 앱이 없으면 거부 |
| `app-plan` | S; typed `Params:{Tenant,Plan}` | `Data`=digest/길이에 고정된 계획의 한 part(`AppPlanPart`). tenant Deploy. 입력 오류는 `Code: invalid`와 `InputCode` |
| `app-plan-stream` | S; typed `Params:{Tenant,Plan(Document 없이),Input:{Length,Digest}}`; 후속 kind4 입력 | Data 없는 continue 뒤 여러 kind2의 `Data`=AppPlanPart. tenant Deploy. 아래 전송 순서 참조 |

### Volume·Vault

| Method | S 이외의 입력 | 응답 |
|---|---|---|
| `volumes` | typed `Params:{Tenant?,After?}` | `Data:{Items,Next?,Revision,RootRevision,ModuleEpoch}`. Tenant Read, Tenant 생략 시 ManageCluster. RootRevision은 Volumes root, Revision은 volumes book. 각 행의 `Mode`(설정이 없으면 생략)와 `ShareRevision`(없으면 0, `set-volume-remote`의 Expected)은 원격 접근 설정. `ShareRevision`이 없는 답은 설정을 싣지 않은 것 |
| `volume-restores` | typed `Params:{Tenant?,After?}` | `Data:{Items,Next?,Revision,RootRevision,ModuleEpoch}`. 권한은 `volumes`와 같다 |
| `volume-backups` | typed `Params:{Tenant?,After?}` | `Data:{Items,Next?,Revision,RootRevision,ModuleEpoch}`. 권한은 `volumes`와 같다 |
| `volume-archives` | typed `Params:{Tenant?,After?}` | `Data:{Items,Next?,Revision,RootRevision,ModuleEpoch,Keys:{Cluster,Admin,Revision}}`. 권한은 `volumes`와 같다. Keys는 새 묶음을 봉인할 공개 키이고, `set-volume-archive-admin-key`가 Keys.Revision을 기대한다 |
| `volume-usage` | typed `Params:{Tenant,Volume:{App,ID}}` | `Data:{Usage,Index,RootRevision}`. 소유 노드의 측정값, Index는 다시 확인한 commit index |
| `volume-mounts` | typed `Params:{Tenant,Volume:{App,ID}}` | `Data:{Scope,Nodes,Index}`. 원격으로 쓰는 노드마다 `{Node,Consumers,Writable,State,Error?}`. State는 `attached`(모두 붙음) `detached`(붙지 않은 것이 있음) `no-answer`(노드에 닿지 않음) `unknown`(노드가 알려 주지 않음), Error는 그 노드의 마지막 연결 실패가 난 단계(주소·경로 없음, 원문은 그 노드 로그) |
| `volume-backup-source` | typed `Params:{Tenant,Volume:{App,ID}}` | `Data:{Source,VolumeRevision,ModuleEpoch,RootRevision,Index}`. begin-volume-backup이 VolumeRevision·ModuleEpoch를 쓴다 |
| `volume-file-plan` | typed `Params:{Tenant,File:VolumeFileQuery}` | `Data:VolumeFilePlan`. [파일 작업](../volume-files.md) |
| `volume-file-status` | typed `Params:{Tenant,ID}` | `Data:VolumeFileView` |
| `vault` | typed `Params:{Tenant?,After?}` | `Data:{Items,Next?,RootRevision,Revision,ApprovalRevision,TreeRevision?,WriteEpoch?}`: 공개 metadata. tenant는 ManageSecrets(정리 권한 포함), 비우면 ManageCluster |
| `vault-approval-plan` | typed `Params:{Tenant,Plan:VaultPlan}` | `Data:VaultPlan 응답 part`: Secret Group 승인 대상 계획 part. tenant Deploy |
| `vault-write-plan` | typed `Params:VaultWritePlan 입력` | `Data:VaultWritePlan`: 보호 원문 없이 provider/원 write 계획. Realm의 ManageSecrets, 비우면 ManageCluster |

### Lifecycle script·registry

| Method | S 이외의 입력 | 응답 |
|---|---|---|
| `checker-source-stage` | typed `Params:{Tenant,Source,Upload}`; 후속 kind4 | continue 뒤 `Data:` SourceFact 서명 사실 |
| `checker-source-recover` | 같은 Params | `Data:` 원 저장 SourceFact 조회, source 원문 재전송 없음 |
| `registries` | S; typed `Params:{Tenant,After?}` | `Data:{RootRevision,Revision,MaintenanceRootRevision,Items,Next}`. 현재 Read 또는 ManageRegistry |
| `external-registries` | S; typed `Params:{Tenant,After?}` | `Data:{RootRevision,Items,Next}`: 공개 source 참조·선택 reader metadata. 현재 Read 또는 ManageRegistry |
| `external-registry-bind-plan` | S; typed `Params:{Tenant,Query:{ID,Node}}` | `Data`: ExternalRegistryBindPlan(source 지문·record/root CAS·epoch·realm별 공개 Uses) |
| `image-usages` | S; typed `Params:{Tenant,Query:{Refs?,ExternalSource?},After?}` | `Data:{Schema,Tenant,Root,Index,Rows,Next}`. Read 또는 ManageRegistry, 16행/페이지 |
| `image-resolve` | S; typed `Params:{Tenant,Query:{Ref}}` | `Data`: 정규화·managed/external/unknown source·현재 Trust·제한 Code·Image digest/index/platform. Read 또는 ManageRegistry 필요 |
| `external-registry-pulls` | S; typed `Params:{Tenant,After?}` | `Data:{Schema,Tenant,Root,Index,Rows,Next}`. 실제 pull 결과 8행/페이지, 현재 Read 또는 ManageRegistry |
| `registry-catalog` | S; typed `Params:{Tenant,Query:{Kind,ID,Repository?},After?}` | `Data:{Kind,ID,Page}`. 내장/외부 목록·metadata 8행/페이지, 현재 Read 또는 ManageRegistry |
| `registry-maintenance-plan` | S; typed `Params:{Tenant,Query:{Action,ID,Repository,Reference,Digest,External?}}`; Operation은 빈 문자열 | `Data:{Schema,Cluster,Tenant,Action,Expected,RootRevision,Epoch,Change,InUse}`. 현재 ManageRegistry·동작 제한 필요 |
| `registry-prune-preview` | S; typed `Params:{Tenant,Query:{ID,External?,Part,Conditions,Fact?},After?}` | `Data:{Schema,Tenant,Plan,Page}`. ManageRegistry의 서명된 일괄 선택, 8행/페이지 |
| `registry-prune-results` | S; typed `Params:{Tenant,Query:{Operation,Part:"items"},After?}` | `Data`: 같은 원 부모의 항목별 사유/Native 결과. 현재 Read 또는 ManageRegistry |
| `registry-maintenance-status` | S; typed `Params:{Tenant,Operation}` | `Data:{Schema,Tenant,Operation,Action,User,State,Revision,RootRevision,At,Change,Result?}`. 현재 Read 또는 ManageRegistry |
| `registry-login-test` | S; typed `Params:{Tenant,Query:{ID,Image?}}` | `Data`: 선택 source 세대·owner·At·제한 Code, 성공 시 선택 Image/Pull metadata. ManageRegistry 필요 |
| `registry-credential` | S; typed `Params:{Tenant,ID,Repository,Actions}` | `Data:{Credential(base64),Authority,ExpiresAt}`: 제한된 단기 자격. login 권한 요청은 거부, workload를 돌리는 노드만 응답. 받은 노드가 자기 뷰로 답하고 자기 키로 서명한다(leader로 보내지 않음). 클라이언트는 고정(pin)한 노드가 서명한 자격만 받기 때문이다 |
| `image-build-job-plan` | S; typed `Params:{Tenant,Query:{ID,Context,Version}}` | `Data`: ImageBuildJobPlan. ManageRegistry·begin-image-build operation, 새 보고가 빌드를 끈 노드면 `build-disabled` ([형식](../image-build-jobs/01-section.md)) |
| `image-builds` | S; typed `Params:{Tenant,Query:{Part,ID?,Upload?,Job?,Node?},After?}` | `Data`: ImageBuildPage. 현재 Read 또는 ManageRegistry ([형식](../image-build-contexts/03-user.md)) |
| `image-build-cache` | S; typed `Params:{Tenant,Query:{Job} 또는 {Job:"",Cache,Node},After?}` | `Data`: ImageBuildCachePage. 현재 Read 또는 ManageRegistry ([형식](../image-build-jobs/10-section.md)) |
| `image-build-logs` | S; typed `Params:{Tenant,Query:{Job,MaxBytes,Tail?},After?}` | `Data`: ImageBuildLogPage. 현재 Read 또는 ManageRegistry, Tail과 After 혼합 거부 ([형식](../image-build-jobs/08-section.md)) |
| `build-context-content` | S; typed `Params:{Tenant,Query:{Version,Part,Path?,Offset?},After?}` | `Data`: ImageBuildContentPage. 현재 Read 또는 ManageRegistry ([형식](../image-build-contexts/04-dockerfile.md)) |
| `check-build-context` | S; typed `Params:{Tenant,Query:{ID}}` | `Data`: ImageBuildSourceResult. ManageRegistry ([형식](../image-build-contexts/03-user.md)) |
| `save-build-git` | S; typed `Params:{Tenant,Request:{Plan,Proof,Result?}}` | `Data`: GitSaveResponse. ManageRegistry와 사용자 proof ([형식](../image-build-contexts/14-git-archive.md)) |
| `build-draft` | S; typed `Params:{Tenant,Request:DraftRequest}` | `Data`: DraftResponse. ManageRegistry, 편집은 사용자 proof ([형식](../image-build-contexts/06-draft.md)) |
| `build-zip-transfer` | S; typed `Params:{Tenant,Request:{Upload,Kind,Expected,Index?,Data?,Proof?,Record?}}` | `Data`: ImageBuildIOResult. ManageRegistry, 조각은 사용자 proof ([형식](../image-build-contexts/05-zip.md)) |

`users`·`tenant-members`의 정확한 행 형식·페이지 한도·revision 충돌은 [사용자·구성원 조회](../user-catalog.md)를 따른다. 기존 user-credentials의 공개 필드 이름/타입을 재사용하지만 목록에는 보호 backend의 VerifierRef를 포함하지 않는다. 구성원 조회는 tenant의 명시 membership과 암묵적 활성 system-admin을 보여 주며 credential 목록은 노출하지 않는다.

페이지의 다음 cursor는 응답의 `Data.Next`(`raft-status`는 `Data.NodesNext`)를 그대로 다음 `Params.After`로 보낸다. After는 최대512바이트이며 위에서 표시한 페이지 method만 허용한다. `tenant-retirement`의 cursor는 TenantRetirementStatus 안에 있다. 페이지 크기를 클라이언트가 임의로 지정하는 필드는 없다. revision이 바뀐 페이지를 하나의 snapshot으로 합치지 않는다.
