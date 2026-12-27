## User 메시지 목록

아래 표는 현재 Unix User handler가 처리하는 **전체 Method 목록**이다. 별도 URL/path는 없으며 모두 User kind1의 `Envelope.Body.Method`로 구별한다. `S`는 현재 Session과 연결 서명이 필요하다는 뜻이다. S 외에도 현재 계정·tenant 권한·정책·quorum 검사가 적용된다. 응답 열은 `Data`에 담기는 응답 타입이다.

### typed method

typed method는 요청과 응답이 그 method만의 타입 하나로 정해진 method다. 지금은 `certificates`, `tenant-domains`, `ingress-host-requests`, `tenant-certificates`, `vps`, `owned-vps`, `node-disk`, `node-summary`, `node-disks`, `node-dirs`, `node-tenant-usage`, `mesh-links`, `node-drain-plan`, `node-drain-status`, `node-diagnostics`, `node-logs`, `node-sfcd-logs`, `node-inspect`, `node-force-remove-plan`, `node-cleanup-plan`, `node-remove-plan`, `node-demote-plan`, `tasks`, `raft-compact-plan`, `raft-compact-status`, `whoami`, `adopted`, `import-recipients`, `adopt-credential`, `adopt-certificate`, `adopt-check`, `tenants`, `tenant-summaries`, `select-tenant`, `volumes`, `volume-backups`, `volume-restores`, `volume-archives`, `volume-usage`, `volume-backup-source`, `volume-file-plan`, `volume-file-status`, `vault`, `vault-approval-plan`, `vault-write-plan`, `node-storage`, `node-storage-space`, `tenant-storage`, `lifecycles`, `lifecycle-source`, `lifecycle-source-stage`, `lifecycle-module-stage`, `lifecycle-source-recover`, `lifecycle-module-recover`, `checker-source-stage`, `checker-source-recover`, `checker-module-stage`, `checker-module-recover`, `ingresses`, `ingress-list`, `ingress-health-list`, `node-drains`, `vpn`, `tunnel-reconnect-plan`, `tunnel-reconnect-status`, `resources`, `network-dns-names`, `dns-upstreams`, `dns-deny-impact`, `dns-upstream-status`, `dns-upstream-failures`와 공개 조회 12개(`volume-file-grants`, `volume-backup-limits`, `network-closure`, `network-users`, `volume-users`, `route-endpoints`, `bridge-endpoints`, `lifecycle-uses`, `vault-approvals`, `vault-usages`, `volume-retained-sources`, `image-trust`, [형식](28-section.md#관리-자원사용처-공개-조회)), 세션 없는 `server-version`, `challenge`, `login`, `credential-challenge`, `credential-login`, `recovery-challenge`, `recovery-answer`, `recovery-approve`, `enroll-admin`, owner 연결의 `initial-credential-profile`, `initial-credential-stage`, `initial-credential-observe`, `recovery-card-new`, `registries`, `external-registries`, `external-registry-pulls`, `external-registry-bind-plan`, `registry-catalog`, `registry-maintenance-plan`, `registry-maintenance-status`, `registry-prune-preview`, `registry-prune-results`, `registry-action-plan`, `registry-login-test`, `registry-credential`, `image-usages`, `image-resolve`, `image-cache-plan`, `image-cache-status`, `image-build-job-plan`, `image-builds`, `image-build-cache`, `image-build-logs`, `build-context-content`, `check-build-context`, `save-build-git`, `build-draft`, `build-zip-transfer`, 계정 조회 `users`, `tenant-members`, `my-credentials`, `user-credentials`, `node-cli-policy`, `tenant-retirement`, `members`, `node-invitation`, `node-shell-policy`, `node-shell-sessions`, 활동 조회 `login-records`, `own-sessions`, `user-sessions`, `events`, 앱 조회 `apps`, `app-operation`, `app-uploads`, `app-delete`, `app-plan`, `app-plan-stream`, `app-cd-field`, `app-cd-history`, `app-cd-diff`, `app-cd-registration`, `app-source`, `app-revisions`, `app-cd-toggle-plan`, `standalone-list`, `standalone-get`, `standalone-plan`, 작업·컨테이너 조회 `task-restart-plan`, `task-restart-status`, `container-observe`, 승인 조회 `approvals`, 관리 변경 `submit`, `result`, `resume`, 합의 상태 `raft-status`로 모든 User method다. `raft-status`는 받은 노드가 자기 뷰로 답하고 leader로 보내지 않는다.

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
| `node-dirs` | S; typed `Params:{Node,Path,After?}` | `Data:{Schema,Page{Dirs[{Name,Mounted}],Next?,Truncated?},Code?}`. system-admin(ManageCluster)만. 한 노드의 폴더 하나의 하위 폴더 이름만 한 단계, 64개 페이지(웹 폴더 선택기), 요청 때만 읽고 아무것도 저장하지 않는다. `Code`는 `invalid`(받을 수 없는 경로: 상대·`..`·/proc /sys /dev /run·상태 디렉터리)·`not-found`·`failed`이고 그때 `Page`는 비어 있다. 사용자 method 코드는 `invalid`·`denied`·`unavailable`(노드에 닿지 못하거나 기능 `node-dirs`를 모르는 빌드). 대상이 다른 노드면 SFCP purpose 42로 묻는다 |
| `node-tenant-usage` | S; typed `Params:{Node,After?}` | `Data:{Usage,Next,RootRevision}`. system-admin의 노드별 tenant 사용량8행 |
| `mesh-links` | S; typed `Params:{Tenant?,Node?,After?}` | `Data:{Links,Next,RootRevision}`. 전체 관리자 양쪽 지표, tenant Read는 허용 node 쌍 상태 요약 |
| `raft-status` | S; typed `Params:{After?}` (512바이트 이하) | `Data`=RaftStatus: system-admin의 로컬 SDK/내구 FSM·복제 ACK·snapshot/선거/ledger 진단. 리더 전달·quorum 대기 없이 마지막 적용 정책으로 인증 |
| `app-source` | S; typed `Params:{Tenant,Selection}` | `Data`=AppSourcePart{Section,Version,RootRevision,Part,Data,Pending?}. 24KiB source/local-services/overlays/pending-local part(pending-local은 Pending이 문서를 고정), 고정 버전·Section별 digest와 현재 tenant Read |
| `app-revisions` | S; typed `Params:{Tenant,Selection{App,Deployment?},After?}` | `Data:{Versions,Next,RootRevision}`. 원문 버전16행/64KiB, 현재 권한과 root 고정 cursor |
| `user-credentials` | S; typed `Params:{Username}` | `Data`=system-admin/ManageCluster 전용 전체 공개 User record·계정 Revision. private-key 원문·password/token 값은 없음 |
| `node-cli-policy` | S; typed `Params:{}` | `Data`=system-admin/ManageCluster 전용 `{Revision:uint64,disable_node_cli_operation:bool}`. 미변경은 revision0/false |
| `whoami` | S; Params `{}` | Data `{User,ModuleEpoch,Roots}`. Roots는 CommandKey(`control/catalog` 등)별 현재 root revision이다 |
| `adopted` | S; Params `{Kind,After?}`; 시스템 관리자(`ManageCluster`) | Data `{Kind,Rows:[{OldID,Digest,NewID}],Next?}`. 가져오기(export bundle)로 이미 채택한 항목을 옛 ID 순으로 256개씩 돌려준다. `Kind`가 가져오기 종류가 아니면 `invalid`. 다시 가져올 때 이미 한 것을 건너뛰는 데 쓴다 |
| `import-recipients` | S; Params `{}`; 시스템 관리자(`ManageCluster`) | Data `{Open,Revision,Recipients,Fingerprint?,Voters,Needed,Missing?}`. 가져오기가 열려 있으면(`Open`) 이 epoch의 투표자 목록을 돌려준다: 투표자마다 신원 키, 봉인 키, 그 투표자가 봉인 키를 낼 때 서명한 보고. `Fingerprint`는 클러스터·epoch·모든 항목의 지문이다. 봉인 키를 아직 못 낸 투표자는 `Missing`에 있고, 과반보다 적게 올라 있으면 목록 없이 `Voters`·`Needed`만 온다. 쓰기는 없다. `Revision`은 열기·닫기 변경이 서명하는 `control/import-key` 책의 revision이다 |
| `adopt-credential` | S; Params `{OldID,BundleID,ImportCluster,ImportEpoch,Data,Boxes}`; 시스템 관리자(`ManageCluster`) | Data `{Already?}`. 내보내기의 `user-credentials` 항목 하나(계정 자격 증명의 검증자)를 저장한다. `Boxes`는 투표자마다 하나(자기 봉인 키로 봉인한 상자)이고 `ImportCluster`·`ImportEpoch`는 열린 가져오기 창과 같아야 한다. 리더가 자기 상자를 자기 노드 키로 `exportbundle.AAD`와 함께 열고(다른 항목·다른 bundle·다른 창·다른 투표자면 열리지 않음; 이 투표자의 상자가 없으면 항상 같은 하나의 거절), 이미 채택한 계정이 그 credential에 이 `VerifierRef`를 갖고 있을 때만 새 master로 봉인한 builtin 기록으로 저장한다(compat 비밀번호도 password 기록). 같은 기록이 이미 있으면 쓰지 않고 `Already`. 거절: `denied`(권한), `invalid`(계정 미채택, 참조·credential 불일치, 상자가 열리지 않음), `unavailable`(투표자 아님, 가져오기 닫힘, 저장소 읽기·쓰기 실패; 항목을 다시 보낸다). 사유는 리더 로그에만 남고 값은 어디에도 없다. 클라이언트는 평문을 갖지 않는다 |
| `adopt-certificate` | S; Params `{Adoption,Request}`; 시스템 관리자(`ManageCluster`) | Data `{Record}`. 내보내기의 `certs` 항목 하나를 리더가 열린 가져오기 키로 열어(사슬 지문이 옛 ID와 같고 키가 사슬의 것일 때만) 새 64비트 id를 주고 첫 body를 만든 뒤, 커밋할 인증서 기록(`Creator`=호출 계정, `Request`=질의의 `Request`, `Adopted`={OldID,Digest,OldRevision})을 돌려준다. 가져오기 도구가 그 기록을 `create-cert-record`(같은 `Request`)로 제출한다. 사유 코드는 `denied`·`invalid`·`unavailable`(리더 아님)·`refused`(항목을 열 수 없음; 이유는 리더 로그에만). 로그에 키·평문은 없다 |
| `adopt-check` | S; Params `{Node,Native,Owner,ExportDigest}` 또는 정지 질문 `{Node,ExportDigest,OldRoot,OldSockets}`(Native·Owner는 비움, 절대 경로, 소켓 8개까지), 고정 디렉터리 질문 `{Node,ExportDigest,FixedRoot,FixedPath}`(Native·Owner는 비움, 절대 경로); 시스템 관리자(`ManageCluster`) | Data `{Check}`. 옛 클러스터가 남긴 엔진 볼륨 `Native`(소유자 라벨 `Owner`)를 노드 `Node`가 읽기 전용으로 보고 노드 키로 서명한 `adopt.Check`(Kind `volume-managed`)를 그대로 돌려준다. 가져오기 도구가 이 결과를 서명한 `adopt-volume`에 실어 보낸다(리듀서는 노드에 물을 수 없고 클라이언트는 노드를 대신해 서명할 수 없다). 리더가 새 클러스터와 `ExportDigest`를 질문에 넣고 SFCP `adopt-check`(목적 44)로 그 노드에 묻는다(자기 자신이면 직접). 노드는 만들거나 바꾸거나 지우지 않는다. 거절: `invalid`(질문 형식), `denied`(권한), `unavailable`(노드에 닿지 않음, 응답 검증 실패). 볼륨이 없거나 다르면 오류가 아니라 `Verdict: refused`인 서명된 Check가 온다. 정지 질문(`OldRoot`)은 그 상태 루트의 옛 클러스터가 이 노드에서 멈췄는지를 같은 방식으로 서명해(Kind `old-cluster-stopped`, 물은 소켓 목록을 정렬·중복 제거해 `Sockets`에 담아 서명하고 기대값에 묶는다: 소켓을 다르게 묻거나 서명 뒤 바꾸면 증명이 서지 않는다) 돌려준다: `node.lock`과 bbolt DB를 잡은 프로세스가 없고 `OldSockets`가 모두 답하지 않으면 `ok`, 아니면 `running`·`absent`·`unreadable`·`unsupported`(옛 루트가 새 데몬의 루트이거나 그 링크). 새 데몬 자신의 락·소켓은 세지 않는다. 두 클러스터가 한 디스크를 쓰지 않도록 가져오기 도구가 볼륨 채택 전에 이 증명을 받는다. 고정 디렉터리 질문은 노드가 저장소 루트 `FixedRoot`의 증명된 경로를 자기 상태에서 찾아, 그 루트 아래 `FixedPath`가 링크·마운트를 거치지 않는 디렉터리인지 서명한다(Kind `volume-fixed`; 없으면 `absent`, 루트를 벗어나면 `mismatch`, 그 노드에 쓸 수 있는 루트가 없으면 `unsupported`) |
| `vpn-key` | S; Params `{Node,Op,Command?,Request?}`: `Op`는 `start`(`Command`는 `create`·`recreate`·`destroy`, `Request` 비움) · `status` · `cancel`(`Request`는 start가 준 id, 8~64자) · `show`(둘 다 비움); 시스템 관리자(`ManageCluster`) | Data `{Request,State,Command,Before,KeyID,Current,PublicKey,SFVD,Protocols,Online,Reason}`. VPN 입구 노드 `Node`의 sfvd 서버 키 명령을 그 노드(SFCP 45 `vpn-key`)에서 시작·조회·취소하고, sfvd가 보고한 것을 보여 준다. `State`는 `open`(요청됨, sfvd가 아직 보고하지 않음) · `done`(sfvd가 결과를 보고함: `KeyID`는 쓰고 있는 키, destroy 뒤에는 없음) · `failed`(sfvd가 못 함, `Reason`) · `cancelled` · `refused`(start만: 이미 열린 명령이 있거나 그 노드의 sfvd가 최근에 묻지 않음) · `unknown`(그 노드가 모르는 요청: 재시작했거나 처음부터 없음). `Current`·`PublicKey`·`SFVD`·`Protocols`는 sfvd가 마지막으로 보고한 것이고 `Online`이 거짓이면 오래된 값이다. 명령과 보고는 노드 메모리에만 있고 Raft에 쓰지 않는다. sfvd가 가져간 명령은 취소할 수 없다 |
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
| `members` | typed `Params:{After?}` (node ID) | `Data:{RootRevision,RuntimeRevision,OperationEpoch,ConfigurationIndex,Voters,Quorum,Members,Nodes,Next}`. 현재 ManageCluster. 한 페이지 최대 8항목, 같은 RootRevision으로 이어 읽는다 |
| `node-invitation` | typed `Params:{Node}` | `Data`: 승인된 ID/key/endpoint/Join ID에 묶인 서명 초대(`membership.Invitation`). 현재 ManageCluster |
| `node-storage` | typed `Params:{Node?,After?}` | `Data:{Items,Next?,Revision,RootRevision}`. ManageCluster |
| `node-storage-space` | typed `Params:{Node,ID}` | `Data:{Space,Revision,RootRevision,ModuleEpoch,Index}`. ManageCluster, 소유 노드의 측정값. 노드가 그 경로를 쓰지 못하면(아직 등록 전도 포함) 측정값 대신 `Space.Problem:{Code,At}`: `path-missing`, `not-directory`, `symlink`, `permission-denied`, `unsupported-filesystem`, `identity-changed`, `check-failed`. Problem은 노드 메모리에만 있고 Raft에 쓰지 않는다 |
| `tenant-retirement` | S; typed `Params:{Tenant,After?}` | `Data`=tenant 종료·owner 정산 상태(`control.TenantRetirementStatus`). system-admin/ManageCluster 전용 |
| `resources` | typed `Params:{Tenant?,After?}` | `Data:{RootRevision,Index,Revision,NetworkRevision,QuotaRevision,Items,Next?}`. 빈 Tenant는 ManageCluster, 아니면 tenant Read. 8행 페이지. 빈 Tenant 쪽의 노드 전체 한도 항목은 `Memory`를 달고 온다(`{Reported,RAM,Swap,Reserve,RAMBudget,SwapBudget,Reserved,SwapReserved,ReserveSet,RAMSet,SwapSet}`): 노드가 알린 RAM·swap에서 플래너와 같은 `membudget.Derive`·`Merge`로 계산한 워크로드 메모리 예산이며 저장하지 않는다. `Reported`가 거짓이면 그 노드는 아직 하드웨어를 알리지 않았다 |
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

`users`·`tenant-members`의 정확한 행 형식·페이지 한도·revision 충돌은 [사용자·구성원 조회](../user-catalog.md)를 따른다. 기존 user-credentials의 공개 필드 이름/타입을 재사용하지만 목록에는 보호 backend의 VerifierRef를 포함하지 않는다. 구성원 조회는 tenant의 명시 membership과 암묵적 활성 system-admin을 보여 주며 credential 목록은 노출하지 않는다.

페이지의 다음 cursor는 응답의 `Data.Next`(`raft-status`는 `Data.NodesNext`)를 그대로 다음 `Params.After`로 보낸다. After는 최대512바이트이며 위에서 표시한 페이지 method만 허용한다. `tenant-retirement`의 cursor는 TenantRetirementStatus 안에 있다. 페이지 크기를 클라이언트가 임의로 지정하는 필드는 없다. revision이 바뀐 페이지를 하나의 snapshot으로 합치지 않는다.
