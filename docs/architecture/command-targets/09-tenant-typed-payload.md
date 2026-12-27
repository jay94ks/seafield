## 계정·tenant typed 변경 payload

모두 `manage apply`의 기존 서명 UserOperation(Principal=현재 user, module epoch·root CAS·원 request ID)을 사용한다. Payload에는 아래 JSON 객체만 들어간다. 읽기 목록은 새 권한이나 변경 동작을 부여하지 않는다. `Expected`는 대상 객체 revision(신규 생성=0)이며 catalog root CAS와 별개다.

| Action | Payload | 현재 필요 권한·CAS |
|---|---|---|
| `put-user` | 새 계정(Expected 0): `access.User{ID,Username,Revision:0,Enabled,SystemAdmin,AutomationOnly?,Operations?,Credentials}`. 있는 계정: `{ID,Username,Enabled,SystemAdmin}`만 | system-admin/ManageCluster, 대상 User.Revision. 있는 계정은 그 세 칸만 바꿈(로그인 수단·상한 칸이 있으면 Invalid); 변경 시 해당 계정 전체 session 회수 |
| `set-account-scope` | `access.AccountScope{User,Add?,Remove?,Unlimited?,KeyOnly?}` | system-admin, 대상 계정 revision. 계정 action 상한(credential 상한과 교집합)을 변경분으로, KeyOnly(=AutomationOnly)를 값으로 바꿈. 있는 이름 Add·없는 이름 Remove는 ConditionFailed; 변경 시 해당 계정 전체 session 회수. 시스템 관리자에게는 범위를 둘 수 없음 |
| `add-credential` (관리자) | `access.CredentialAddition{User,Credential,Label?,Operations?,VolumeFiles?}` (Challenge·Proof 없음) | system-admin/ManageCluster, 대상 계정 revision. 어느 계정에나 키 하나를 더함. 상한은 이때 정해짐 |
| `create-tenant` | `{ID}` | system-admin/ManageCluster, 신규0. tenant 생성은 로컬 CLI profile 등록과 다름 |
| `set-membership` | `{Tenant,User,Role:manager 또는 viewer,Revision:0,Enabled}` | 대상 tenant ManageMembers, 해당 membership.Revision. 종료 중에는 기존 원 membership의 비활성화만 허용 |
| `set-nodes` | `{Tenant,Add?:[node ID...],Remove?:[node ID...]}`: 바뀐 노드만. 둘 다 비면 Invalid, 이미 있는 노드 Add·없는 노드 Remove는 ConditionFailed | system-admin/ManageCluster, 대상 tenant.Revision. managed root는 Add에 실제 사용 가능한 노드만 허용(클러스터를 떠난 노드도 Remove는 된다) |
| `set-trust` | `{Tenant,Add?:[{Registry,Repository}...],Remove?:[...]}`: 바뀐 규칙만. 둘 다 비면 Invalid, 이미 있는 규칙 Add·없는 규칙 Remove는 ConditionFailed | 대상 tenant ManageTrust, 대상 tenant.Revision |
| `begin-tenant-retirement` | `{Tenant,Operation}` | system-admin/ManageCluster, 대상 tenant.Revision. 원 inventory 수집과 신규 수락 중단 |
| `finish-tenant-retirement` | `{Tenant,Operation}` | system-admin/ManageCluster, 대상 tenant.Revision. 동일 원 Operation과 owner 전체의 양성 종료/잔여0 필요 |
| `revoke-session` | `{User,Session}` | system-admin/ManageCluster, 대상 User.Revision(계정 revision CAS). 자기 logout은 기존 SelfLogout의 제한된 별도 예외이며 타 사용자 회수 권한을 주지 않음 |

정확한 CAS·정산은 [catalog reducer](../../../internal/cluster/control/catalog.go)와 [사용자 operation 권한](../../../internal/cluster/control/operation.go)이 결정한다. password/token verifier 값·Secret 원문은 typed payload에 넣지 않는다.

| 본인 credential 명령/Action | 적용 대상 | 현재 권한·원 결과 |
|---|---|---|
| `manage self-credentials` / `my-credentials` | 현재 Session.User의 공개 계정·credential·revision | 현재 session만, 임의 TargetUser/Tenant/Node/After 금지. verifier 참조 없음 |
| `manage apply`의 `add-credential` | `{User,Credential:{ID,Method:private-key,PublicKey},Label?,Challenge,Proof}` | 자기 User만 + Tenant=* credentials scope, 원 User revision Expected와 catalog root CAS·서명 operation·새 key 소유 증명. 계정의 다른 필드 변경 불가 |
| `manage apply`의 `disable-credential` | `{User,Credential:ID}` | 자기 private-key만 + 같은 credentials scope/CAS, 또는 system-admin이면 어느 계정의 어느 수단이든. 마지막 인증수단/독립 admin key 보호, 계정 전체 session 회수. 새 로그인으로 원 result 조회 |

node CLI 제한이 켜져 있으면 본인 변경에도 기존 독립 승인·관리자 조건을 그대로 추가한다. 관리자용 계정·credential 편의 명령의 권한은 유지한다. [정확한 proof와 승인 bytes](../../reference/client-authentication.md)를 따른다.

전역 --reason/--incident-id/--approved-by는 user-auth 관리 명령의 첫 UserOperation에만 고정되는 표시 metadata다. result/resume의 원 사유·서명·ID를 교체하지 않고, claimed approved-by는 독립 승인으로 취급하지 않는다. Credential.Operations는 현재 역할/Session scope에 더하는 typed action ceiling이며 권한을 부여하지 않는다.

`app check/diff/deploy`의 Secret 전달 선언은 [파일/환경 변수 공급](../../reference/secret-delivery.md)을 따른다. `x-sfc.secrets.env`는 앱 소유 참조이고 Vault 값을 생성/변경하는 명령이 아니다. 계획/diff의 `SecretEnvRequiresNewGeneration`은 해당 서비스 이름 목록이며 새 Task 세대의 필요성을 표시한다. 현재 권한·Group 승인·원 Binding·정산 정책은 유지한다.

`app logs --cursor`는 같은 사용자·tenant/app/service/instance·원 Task/native와 로그 옵션의 가림 완료 구간만 이어 읽는다. 현재 Read/owner permit을 매번 요구하며 follow/다른 종류의 조회와 혼합하지 않는다. cursor가 배포·로그 삭제·권한 확대를 실행하지 않는다.

`app inspect APP SERVICE [--instance TASK --history N]`는 현재 tenant Read로 원 소유 Docker의 공개 설정·drift·최근 서비스 검사 결과를 조회한다. 이미지/일반 환경 값과 Secret 참조·native-only 값을 구분하고, 쓰기·재시작·배포 권한을 부여하지 않는다. [상세 필드](../../reference/container-detail.md)를 따른다.

`app inspect --max-bytes`는 frame 크기 한도다. CLI는 큰 가림 완료 snapshot을 같은 원 cursor로 수집하고 전체 검증 뒤 JSON을 출력한다. 사용자/원 Task/native·query가 바뀌면 다른 snapshot으로 자동 대체하지 않는다. 이 cursor도 권한이나 실행 승인 증거가 아니다.

### 명시 Task 재시작

[Task 재시작 계약](../../reference/task-actions.md)을 따른다.

| 명령/동작 | 적용대상·인증 | 원 결과/재개 |
|---|---|---|
| `app restart APP SERVICE [--instance TASK] (확인 질문)` / `task-restart-plan` | tenant Read+노드 Deploy, credential의 restart-task 제한 교집합. 원 등록·Task/native/실행 시각 고정 | 읽기만 수행 |
| `app restart APP SERVICE -y [--id ID] [--instance TASK]` / `restart-task` | 같은 사용자 서명 operation·현재 quorum·현재 accepted grant/원 Binding. 앱 버전/배치 유지 | journal을 먼저 읽어 원 대상/ID 유지. 불명 Stop/Start 자동 재전송 금지 |
| `op show ID (app restart)` / `task-restart-status` | 현재 tenant Read | 원 수락/진행 행, 서비스/instance 재선택 없음 |

owner `task-restart-permit`은 다음 미전송 SDK 호출의 현재 허가를 확인하는 quorum read이며 사용자 관리 권한을 발급하지 않는다. `task-restart-report`는 원 owner 서명·원 수락 행·행 CAS/Apps root/epoch를 검사하는 진행 보고다. 상세 payload는 Task 재시작 계약에 둔다.

| 노드 scheduling 명령 | 적용대상·권한 | 보존·결과 |
|---|---|---|
| `node cordon/uncordon NODE --preview` | 시스템 관리자, 현재 members quorum read | scheduling revision/원 상태·후보만 표시 |
| `node cordon/uncordon NODE --expected-revision N --request-id ID` / `cordon-node,uncordon-node` | 시스템 관리자 사용자 서명과 credential 동작 제한의 교집합 | Members root·별도 scheduling CAS, 원 journal/result/resume. 기존 Task·Raft 구성 유지 |

`members`의 public `NodeLifecycle[].Scheduling`과 기존 `AdmitsWork`는 새 배치 제외와 기존 업무 권한을 각각 표시한다. [운영 조치](../../reference/task-actions.md#노드의-새-배치-제외복원)를 따른다.

### CD 후보 결정

| 명령/동작 | 적용대상·인증 | 원 결과/경계 |
|---|---|---|
| `cd approve-candidate APP --candidate SHA --request-id ID` / `cd-approve` | tenant ManageCD 또는 이 앱의 승인자(tenant Read)·credential 동작 제한 | 원 후보/실행 의도 CAS, --expected-revision은 strict CAS. 수동 모드 worker 실행을 허용하지만 원 Deploy/Group 승인 유지 |
| `cd reject-candidate APP --candidate SHA --request-id ID` / `cd-reject` | 같은 권한 | 같은 commit/digest fetch·복귀에도 반려 보존. 명시 replan만 현재 source 반려 해제 |
| `cd approver-add APP USER` / `grant-cd-approver`, `cd approver-remove APP USER` / `revoke-cd-approver` | `control.AppCDApproverChange{Tenant,App,User}`(User = user ID), tenant ManageCD, Expected = CD(delivery) revision | 승인자는 정렬된 user ID 목록(최대 64)으로 CD 기록에 남는다. 더할 때 계정이 있고 켜져 있어야 하며, 바뀌지 않는 요청(이미 있는 승인자 더하기, 없는 승인자 빼기)은 ConditionFailed. 승인자는 그 앱 후보의 cd-approve/cd-reject만 할 수 있다 |
| `cd status APP`, `manage result --request-id ID` | 기존 현재 조회 권한 | 공개 CD.Decision/Status와 원 operation 결과. 재실행/--resume-original은 원 서명·선택 유지 |

기존 `cd approve`는 Secret Group 승인이고 위 후보 결정과 혼합하지 않는다. 전역 reason은 새 원 operation의 공개 metadata다. tenant ManageCD를 app별 승인 권한으로 축소했다고 주장하지 않는다. [후보 결정 명세](../../reference/cd-candidate-decisions.md)를 따른다.

### Raft 수동 유지보수

| 명령/메시지 | 적용대상·권한 | 원 결과·경계 |
|---|---|---|
| `raft compact --preview` / `raft-compact-plan` | 시스템 관리자, credential의 raft-compact 허용, 현재 quorum | voter 기본/설치 노드 명시 선택·roster 지문, 최대64개 계획 페이지 |
| `raft compact --operation ID --request-id ID` / 서명 action `raft-compact` | 같은 권한과 현재 maintenance root/epoch | 원 journal·대상 키/CAS, 겹친 pending 거부, keep/minimal·순차/parallel, 현재 leader-last |
| `raft compact-status OP [--after CURSOR]` / `raft-compact-status` | 현재 시스템 관리자 quorum read | 원 job Summary·이유·노드별 결과4개/root 고정 페이지, 수락과 SDK 완료 구분 |
| `cluster backup create` / 서명 action `cluster-backup` + purpose20 | 시스템 관리자, credential의 cluster-backup 허용, 현재 quorum | 기록 뒤 15분 안의 같은 사용자. voter가 직접, non-voter는 리더로 relay. 비밀 항목은 기록한 1회용 X25519 키로만 봉인([클러스터 백업](../../reference/cluster-backup.md)) |
| `cluster import-recipients show` / 서명 action `open-import-key`(닫혀 있을 때만) + 읽기 `import-recipients` | 시스템 관리자(`ManageCluster`), credential의 operation 허용 | Expected = `control/import-key` revision. epoch를 올리고 Open. 수신 키는 없다: 내보내기가 투표자마다 그 투표자의 봉인 키로 봉인한 상자를 싣는다. 거절 코드 `IMPORT_KEY_CHANGED`(revision이 바뀜). 누가 언제는 이벤트 `import-key-opened`에만 남는다 |
| `cluster import-recipients revoke` / 서명 action `revoke-import-key` | 같은 권한 | Expected = `control/import-key` revision. Open을 끈다. 거절 코드 `IMPORT_KEY_CHANGED`, `IMPORT_KEY_NOT_OPEN`(열려 있지 않음). 이벤트 `import-key-revoked` |
| 서명 action `adopt-tenant` (`cluster import`가 보낸다; 이 빌드에는 명령 없음) | 시스템 관리자, `ManageCluster` | payload는 `exportbundle.Adoption`(Kind `tenants`, OldID, OldRevision, Digest, BundleID, Data). reducer가 `AdoptionDigest`를 다시 계산하고 Data를 엄격히 읽는다. 테넌트를 Active로 만들고 `Adopted{ExportDigest, OldID, OldRevision}`를 레코드에 남긴다. 같은 Digest로 다시 오면 쓰지 않고 `ADOPT_ALREADY`(가져오기는 성공으로 본다). 거절 코드: `ADOPT_UNKNOWN_KIND`(종류 불일치), `ADOPT_DIGEST_MISMATCH`(Digest나 Data가 맞지 않음), `ADOPT_EXISTS`(같은 이름이 채택 기록 없이 있거나 다른 내용으로 채택됨), `ADOPT_CHECK_REFUSED`(검사 실패, 사유는 리더 로그). 코드에는 값이 없다 |
| 서명 action `adopt-group`, `adopt-secret` (`cluster import`가 보낸다; 이 빌드에는 명령 없음) | 시스템 관리자(cluster realm) 또는 그 테넌트의 `ManageSecrets` | payload는 `exportbundle.Adoption`(Kind `group`/`secrets`). Data `{Realm,ID,Parent,Kind,ACL,Order?,Keys?,Reference?}`, OldID `realm/id`. 부모 없는 group은 realm의 루트이며 트리를 만든다. 객체를 옛 ID 그대로 만들고(secret은 값 없는 `ReferencePending`; 값은 일반 쓰기로 따라온다) 부모의 옛 `Order`에 맞춰 자리를 잡는다. 거절 코드: `ADOPT_UNKNOWN_KIND`, `ADOPT_DIGEST_MISMATCH`, `ADOPT_EXISTS`(같은 ID가 다른 것으로 있음), `ADOPT_ALREADY`(같은 항목), `ADOPT_CHECK_REFUSED`(트리 없음, 부모가 아직 채택 안 됨, 부모의 옛 Order에 없음, ACL의 테넌트 없음) |
| 서명 action `adopt-user` (`cluster import`가 보낸다; 이 빌드에는 명령 없음) | 시스템 관리자 | payload는 `exportbundle.Adoption`(Kind `users`, OldID = 옛 계정 id). Data `{ID,Username,Enabled,SystemAdmin,AutomationOnly?,Operations,Credentials,Memberships?}`; Credentials는 공개 기록 그대로(`VerifierRef` 포함), Memberships는 `{Tenant,Role,Enabled}`. 계정·자격 증명·멤버십을 한 번에 만들고 `Adopted` 출처를 남긴다. revision은 새 클러스터가 센다. 검증자 기록은 이 action이 만들지 않는다: `adopt-credential` 사용자 method가 따로 채운다(그 전의 비밀번호·토큰 로그인은 기록이 없어 거절된다). 거절 코드: `ADOPT_UNKNOWN_KIND`, `ADOPT_DIGEST_MISMATCH`, `ADOPT_EXISTS`(같은 ID가 다른 것으로 있음), `ADOPT_ALREADY`(같은 항목), `ADOPT_CHECK_REFUSED`(사용자 이름이 다른 계정 것, 멤버십·credential이 가리키는 테넌트가 아직 채택 안 됨, 지워진 ID, 계정 규칙에 안 맞음; 사유는 이름과 함께 남는다) |
| 서명 action `adopt-node` (`cluster import`가 보낸다; 이 빌드에는 명령 없음) | 시스템 관리자(`ManageCluster`) | payload는 `exportbundle.Adoption`(Kind `nodes`, OldID = 옛 노드 이름). Data `{Name, Cordoned?, CordonReason?}`(사유는 cordon일 때만, 한 줄 256자). 노드는 만들지 않는다: 운영자가 새 클러스터에 같은 이름으로 먼저 join시켜 둔 노드(완전한 구성원)에 옛 이름을 묶고, 디렉터리에 `NodeAdoption{ExportDigest, OldID, OldRevision, Origin}` 출처를 남기며, `Cordoned`이면 같은 서명 연산을 원본으로 cordon을 건다(그 노드에 이 클러스터에서 cordon한 적이 없어야 한다). 옛 키·endpoint·join ID는 싣지 않는다. 거절 코드: `ADOPT_CHECK_REFUSED`(그 이름의 노드가 아직 join 안 함·join 덜 끝남·이미 cordon한 적 있음), `ADOPT_ALREADY`(같은 export), `ADOPT_EXISTS`(다른 export에 이미 묶임) |
| 서명 action `adopt-storage` (`cluster import`가 보낸다; 이 빌드에는 명령 없음) | 시스템 관리자(`ManageCluster`) | payload는 `exportbundle.Adoption`(Kind `storage`, OldID `node/rootID`). Data `{Node,ID,Path,Tenants,AllTenants?,CapacityBytes?,ArchiveDefault?}`. 일반 `add-node-storage`와 같은 검사로 루트를 만들고 `Adopted` 출처를 남기며, 증명(Attestation)은 만들지 않는다: 노드가 일반 루트처럼 경로를 확인해 스스로 올린다. 거절 코드: `ADOPT_UNKNOWN_KIND`, `ADOPT_DIGEST_MISMATCH`, `ADOPT_EXISTS`(같은 ID의 루트가 다른 것으로 있음), `ADOPT_ALREADY`(같은 항목), `ADOPT_CHECK_REFUSED`(노드가 클러스터에 없음, 정책의 테넌트가 아직 채택 안 됨, 경로·겹침·개수 규칙에 안 맞음; 사유는 이름과 함께 남는다) |
| 서명 action `adopt-network` (`cluster import`가 보낸다) | 시스템 관리자(`ManageCluster`) | payload는 `exportbundle.Adoption`(Kind `networks`, OldID `테넌트/이름`). Data `{Tenant,Name,Members:[{Node,Pools}],GatewayMode?,Toggles?,PacketQueue?}`. 일반 `create-tun-network`와 같은 규칙(풀 겹침, 노드 쿼터, 망 한도, 터널 주소와 소유 키는 새 클러스터가 채움)으로 `resources` 책에 만들고 모든 멤버에 `Adopted` 출처를 남긴다. 거절 코드: `ADOPT_UNKNOWN_KIND`, `ADOPT_DIGEST_MISMATCH`, `ADOPT_EXISTS`(같은 이름의 망이 다른 것으로 있음), `ADOPT_ALREADY`(같은 항목), `ADOPT_CHECK_REFUSED`(테넌트가 아직 채택 안 됨, 멤버 노드가 가입 안 함, 노드 쿼터 없음, 망 한도, 풀·겹침 규칙; 사유에 항목과 이름) |
| 서명 action `adopt-network-dns` (`cluster import`가 보낸다) | 시스템 관리자(`ManageCluster`) | payload는 `exportbundle.Adoption`(Kind `network-dns`, OldID `테넌트/네트워크`). Data `{Tenant,Network,Policy}`. 테넌트가 채택돼 있어야 하고, 일반 `configure-network-dns`와 같은 검증으로 `resources` 책에 정책을 쓰며 레코드 안에 `Adopted` 출처를 남긴다. 두 번째 가져오기: `Replaces`가 기록된 digest이고 `OldRevision`이 낮지 않으며 새 클러스터에서 바뀌지 않았을 때만 교체하고, Data가 비면 정책을 끈다(예약 주소 유지). 거절 코드: `ADOPT_ALREADY`, `ADOPT_EXISTS`(채택 아닌 정책이 이미 있음), `ADOPT_CHECK_REFUSED`(테넌트 미채택, 이전 채택 없음, 오래됨, 바뀜) |
| 서명 action `adopt-dns-records` (`cluster import`가 보낸다) | 클러스터 관리자, 또는 그 도메인 테넌트의 라우트 권한(일반 `dns-record-add`와 같다. 노드를 고르는 슬롯은 클러스터 관리자만) | payload는 `exportbundle.Adoption`(Kind `dns-records`, OldID는 도메인). Data `{Domain, Records}`는 그 도메인의 레코드 전체이고 노드에서 가져오는 슬롯은 노드 이름을 담는다. 도메인이 ingress 트리에 이미 채택돼 있어야 한다. 레코드를 빈 목록에 하나씩 `dnsrecords.Apply`로 더해 일반 규칙(레코드 한도, 이름 충돌, 종류)을 그대로 따르고, 노드 이름은 이 클러스터의 노드 id로 바꾸며(없으면 이름을 밝혀 거절) 그 노드에 해당 주소 종류의 외부 주소가 있어야 한다. 출처(`PolicyAdopted`)는 책의 체크포인트에 도메인별로 남기며 문서가 지워져도 남는다. 두 번째 가져오기는 egress와 같다: `Replaces`가 기록된 digest이고 레코드가 채택이 쓴 그대로일 때만 교체하고, Data가 비면 문서를 지운다. 내용이 같으면 쓰지 않는다. 묶음에 도메인이 없는 레코드는 `--check`(계획)에서 `dns-records/<도메인>`을 밝혀 거절하고 건너뛰지 않는다 |
| 서명 action `adopt-dns-upstreams` (`cluster import`가 보낸다) | 클러스터 레코드는 클러스터 관리자, 테넌트 레코드는 그 테넌트의 네트워크 권한(일반 `configure-dns-upstreams`와 같다) | payload는 `exportbundle.Adoption`(Kind `dns-upstreams`, OldID `cluster` 또는 `tenant/<t>`). Data `{Scope, Allow, Deny, FailureKeep}`는 그 레코드 전체이고 FailureKeep은 클러스터 레코드에만 있다(없으면 기본 7d). 일반 변경과 같은 `DNSUpstreams.Apply`로 목록(순서 포함)을 바꾸고, 출처(`PolicyAdopted`)는 체크포인트에 레코드 이름별로 남긴다. 테넌트 레코드는 테넌트가 이미 채택돼 있어야 하고 사설 주소와 위 단계가 막은 항목은 거절한다. 두 번째 가져오기는 egress와 같다: `Replaces`가 기록된 digest이고 목록이 채택이 쓴 그대로일 때만 교체하고, Data가 비면 레코드를 기본으로 되돌린다(클러스터 레코드는 서버 자신의 resolver와 기본 failure keep). 내용이 같으면 쓰지 않는다. 거절 코드는 egress와 같다 |
| 서명 action `adopt-egress` (`cluster import`가 보낸다) | 클러스터 레코드는 클러스터 관리자, 테넌트 레코드는 그 테넌트의 네트워크 권한(일반 `configure-egress`와 같다) | payload는 `exportbundle.Adoption`(Kind `egress`, OldID는 레코드 이름 `cluster`·`tenant/<t>`·`clusterapp/<이름>`). Data `{Scope, Allow, Deny}`는 그 레코드의 목록 전체다. 일반 변경과 같은 `CheckEgressChange`(문법, 주소 종류, 위 단계의 deny)로 목록을 바꾸고, 출처(`PolicyAdopted`)는 체크포인트에 레코드 이름별로 남기며 레코드가 비어도 남는다. 테넌트 레코드는 테넌트가 이미 채택돼 있어야 한다. 첫 채택은 여기서 아무도 정하지 않은 레코드에만 한다. 두 번째 가져오기: `Replaces`가 기록된 digest이고 `OldRevision`이 낮지 않으며 목록이 채택이 쓴 그대로일 때만 교체하고, Data가 비면 레코드를 비운다(채택을 되돌림). 내용이 같으면 쓰지 않는다. 거절 코드: `ADOPT_ALREADY`(같은 digest이거나 같은 내용), `ADOPT_EXISTS`(채택 아닌 레코드가 이미 있음), `ADOPT_CHECK_REFUSED`(테넌트 미채택, 이전 채택 없음, 오래됨, 여기서 바뀜, 항목이 이 클러스터에 맞지 않음) |
| 서명 action `adopt-cluster-firewall` (`cluster import`가 보낸다) | 클러스터 관리자이면서 시스템 관리자(일반 `set-cluster-firewall`과 같다) | payload는 `exportbundle.Adoption`(Kind `cluster-firewall`, OldID `cluster`). Data `{Policy, Rules}`. 일반 변경과 같은 `State.Change`로 규칙 전체를 바꾸므로 규칙 검증과 규칙 수 한도(결과 기준)가 같다. 체크포인트 안에 `Adopted` 출처를 남긴다. 첫 채택은 아무도 바꾸지 않은 방화벽(개정 0)이거나 채택 기록이 있는 방화벽에만 한다. 두 번째 가져오기: `Replaces`가 기록된 digest이고 `OldRevision`이 낮지 않을 때만 교체하고, Data가 비면 기본 방화벽(정책 return, 규칙 없음)으로 되돌린다. 내용이 같으면 쓰지 않는다. sfcd의 SFCP 포트는 잠금 규칙이라 정책이 drop이어도 열려 있다. 거절 코드: `ADOPT_ALREADY`(같은 digest이거나 같은 내용), `ADOPT_CHECK_REFUSED`(이전 채택 없음, 오래됨, 여기서 바뀜, 규칙이 맞지 않음) |
| 서명 action `adopt-checker-policies` (`cluster import`가 보낸다) | 시스템 관리자(`ManageCluster`) | payload는 `exportbundle.Adoption`(Kind `checker-policies`, OldID = 테넌트). Data `{Tenant,Enabled,SourceBytes,Execution}`. `set-lifecycle-policy`와 같은 검사로 `checker-lifecycle` 책에 쓰고 출처를 남긴다. 두 번째 가져오기의 교체·회수 규칙은 `adopt-network-dns`와 같고, 스크립트나 고정(pin)이 있는 테넌트의 정책은 회수하지 않는다. 거절 코드: `ADOPT_ALREADY`, `ADOPT_EXISTS`, `ADOPT_CHECK_REFUSED`(테넌트 미채택 등) |
| 서명 action `adopt-image-build-policies`·`adopt-image-build-contexts` (`cluster import`가 보낸다) | 시스템 관리자(`ManageCluster`) | payload는 `{Item: exportbundle.Adoption, Spec?}`. Item의 Data는 서버와 저장 루트를 이름으로 적고, `Spec`은 같은 정의에 새 클러스터의 서버 ID와 루트 참조를 넣은 것이다(회수할 때는 없다). reducer는 `Spec`이 Item과 같은 말인지 확인하고 `set-image-build-policy`·`put-build-context`와 같은 검사로 쓴다. context가 이름으로 적은 시크릿은 채택돼 있어야 한다. git credential profile은 서버 설정 파일의 항목이라 검사하지 않는다. context가 남은 테넌트의 build 정책과 build version이 남은 context는 회수하지 않는다. 거절 코드: `ADOPT_ALREADY`, `ADOPT_EXISTS`, `ADOPT_CHECK_REFUSED`(테넌트·노드·루트·시크릿 미채택 등), `ADOPT_DIGEST_MISMATCH` |
| 서명 action `adopt-access-settings` (`cluster import`가 보낸다) | 시스템 관리자(`ManageCluster`) | payload는 `exportbundle.Adoption`(Kind `access-settings`, OldID `node-cli`·`clock`·`tokens`·`volume-file-grant/테넌트/앱/볼륨/계정/경로`). Data의 `User`는 옛 계정 ID이며 채택된 계정으로 바꾼다. `set-node-cli-policy`·`set-clock-skew`·`set-access-policy`·`volume-file-grant`와 같은 검사로 계정 카탈로그에 쓰고 설정별 출처를 남긴다. 회수하면 설정은 바꾼 적 없는 상태로 돌아간다. 새 클러스터에서 누가 이미 바꾼 설정은 `ADOPT_EXISTS`, 거절 코드: `ADOPT_ALREADY`, `ADOPT_CHECK_REFUSED`(계정·볼륨 미채택, 채택 뒤 바뀜 등) |
| 서명 action `adopt-quota` (`cluster import`가 보낸다) | 시스템 관리자(`ManageCluster`) | payload는 `exportbundle.Adoption`(Kind `quotas`, OldID `테넌트/노드`, 노드 전체 한도는 `/노드`). Data `{Tenant,Node,CPU,Memory,Swap?,Networks,...}`. 일반 `set-node-quota`와 같은 `Quotas.Set`(소유 노드, 노드 전체 한도 상한, 예약·보유량 검사)으로 `resources` 책에 쓰고 한도 안에 `Adopted` 출처를 남긴다. 다른 방법으로 바뀐 한도는 출처가 없으므로 "바뀜"으로 읽힌다. 두 번째 가져오기: `Replaces`가 기록된 digest이고 `OldRevision`이 낮지 않고 바뀌지 않았을 때만 교체한다. 번들에서 빠진 항목(두 내보내기 사이에 테넌트나 서버가 지워진 경우)은 바뀌지 않은 채택 한도를 지워 되돌린다(서버는 기본 한도로, 테넌트는 노드 전체 한도로). 그 아래 예약이 있거나 네트워크가 잡혀 있으면 거절하고 한도는 그대로 둔다. 거절 코드: `ADOPT_ALREADY`, `ADOPT_EXISTS`(여기서 정한 한도가 이미 있음), `ADOPT_CHECK_REFUSED`(테넌트·노드 미가입, 노드 전체 한도 초과, 오래됨, 바뀜, 사용 중이라 되돌릴 수 없음) |
| 서명 action `adopt-domain` (`cluster import`가 보낸다) | 시스템 관리자(`ManageCluster`) | payload는 `exportbundle.Adoption`(Kind `domains`, OldID = 호스트). Data는 트리 op `{Op:"domain-add",Address,Value:{Owner}}`. `ingress-tree` 책의 클러스터 범위에 도메인을 더하고 `Adopted` 출처를 남긴다. 이후는 보통 도메인과 같다. 거절 코드는 위와 같고 `ADOPT_EXISTS`는 그 호스트가 이미 트리의 점인 경우, `ADOPT_CHECK_REFUSED`는 소유 테넌트가 채택 안 됨·등록된 도메인 아래의 호스트 등 |
| 서명 action `adopt-volume` (`cluster import`가 보낸다; 이 빌드에는 명령 없음) | 시스템 관리자 또는 그 테넌트의 `ManageVolumes` | payload `VolumeAdopt{Adoption, Check, Stopped?}`: `Adoption`은 `exportbundle.Adoption`(Kind `volumes`, OldID = 옛 scope 키), `Check`는 소유 노드가 서명한 `adopt.Check`(Kind `volume-managed`; Subject = 옛 엔진 볼륨 이름, Expect = `adopt.VolumeValue(Native, Owner)`, Cluster = 이 클러스터, ExportDigest = 항목 digest, At는 연산 시각 ±10분). Data `{Tenant,App,ID,Registry?,Images?,Node,Native,Owner,UID,GID,Mode,Fixed?,FixedRoot?,FixedPath?,Retain?,CapacityBytes?}`. `Stopped`는 항상 있어야 한다(없으면 거절하며 건너뛰지 않는다: 내보낸 항목은 옛 클러스터가 어디에 사는지 모르므로 항목에 기대지 않는다). 옛 상태 루트는 가져오는 쪽이 노드마다 정해(기본 `/var/lib/sfc`) 정지 질문에 넣는다. `Stopped`는 같은 소유 노드가 서명한 `adopt.Check`(Kind `old-cluster-stopped`, Subject = 그 절대·정리된 상태 루트, Expect = `adopt.StoppedValue(Subject)`, Cluster·ExportDigest·At는 위 Check와 같은 규칙, Verdict `ok`)이고, 옛 클러스터가 아직 돌고 있으면(`running`)·루트가 없거나 읽을 수 없거나 지원되지 않으면 `ADOPT_CHECK_REFUSED`(사유 낱말만)다. 두 클러스터가 한 디스크를 쓰지 않게 하는 증명이며 생성 작업과 등록된 볼륨이 `Adopted.Stopped`로 함께 간직한다. 일반 `begin-volume-create`와 같은 생성 파이프라인(Reserved → Creating → Ready)으로 들어가며, 서명된 adopt 연산이 그 원본이다. 노드는 만들지도 라벨을 바꾸지도 않고 옛 이름의 엔진 볼륨을 찾아 Ready에 서명한다. 생성 작업과 등록된 볼륨이 `Adopted{Native,Owner,Check}`를 갖고, 노드는 `Policy.AdoptedNatives`로 native 키 → 엔진 이름·옛 소유 라벨을 조회한다. 고정 디렉터리(`Fixed`)와 이미지 저장소(`Images`)는 이 액션이 아니라 `ADOPT_CHECK_REFUSED`. 거절 코드는 위와 같고, 사유 문구는 고정이며 노드가 보낸 글은 싣지 않는다(`absent`/`mismatch`/`running`/`unreadable`/`unsupported` 낱말만). 테넌트가 없거나 노드가 테넌트 배치에 없으면 연산의 권한 검사에서 먼저 거절된다 |
| 서명 action `adopt-registry` (`cluster import`가 보낸다; 이 빌드에는 명령 없음) | 시스템 관리자 또는 그 테넌트의 `ManageRegistry`·`ManageVolumes` | payload는 `exportbundle.Adoption`(Kind `registries`, OldID `hosted/<테넌트>/<ID>`). Data `{Type:"hosted", Spec}`: `Spec`은 옛 `registry.Specification` 그대로이며, adopt가 `Volume.Cluster`는 이 클러스터로, `Volume.Generation`은 1로 쓰고 `Enabled`는 항상 꺼 둔다. 데이터는 먼저 채택된(`adopt-volume`) 그 볼륨이다. 같은 노드의 등록된 채택 볼륨이 있어야 하고, 만들고 있는 중이면 거절된다. 서명된 adopt 연산이 항목의 원본(Initial·Definition·Origin)이며, 이후 `start-registry`·편집은 `put-registry`로 만든 것과 똑같이 그것을 대체한다. 가져오기는 볼륨 채택이 확인되면 보통의 `start-registry`로 직접 켠다. 거절 코드는 위와 같다(`ADOPT_ALREADY`는 같은 export가 다시 온 경우, `ADOPT_EXISTS`는 같은 ID의 다른 레지스트리) |
| 서명 action `adopt-app` (`cluster import`가 보낸다; 이 빌드에는 명령 없음) | 시스템 관리자(`ManageCluster`) | payload `AppAdopt{Tenant, App, Operation, Upload, Adoption}`: `Adoption`은 Data를 뺀 `exportbundle.Adoption`(Kind `apps`, OldID `<테넌트>/<앱>`)이고, Data는 같은 사용자가 앱·배포 이름을 앱 이름으로 올린 업로드 `Upload`의 바이트다. Data `{Tenant,App,Down,Document,Overlays?,LocalDocument?,DefaultNode?}`. 리듀서가 업로드 바이트로 digest를 다시 계산한다. 앱은 선언만 등록된다: claim·실행이 없고 history에 `Retired` 하나, 문서 버전 하나, 원본은 이 서명 연산이며 `Adopted{ExportDigest, OldID, OldRevision, DefaultNode?}`를 갖는다. 문서가 이름으로 가리키는 노드, 선언·외부 볼륨(선언한 노드·소유자·모드·크기), 외부 망, 비밀이 모두 있어야 하며 빠진 것을 모두 적어 거절한다(도메인은 보지 않는다). 거절 코드: `ADOPT_CHECK_REFUSED`, `ADOPT_DIGEST_MISMATCH`, `ADOPT_ALREADY`(같은 export), `ADOPT_EXISTS`(같은 이름의 다른 앱이나 가상 앱) |
| 서명 action `adopt-external-registry` (`cluster import`가 보낸다; 이 빌드에는 명령 없음) | 시스템 관리자 또는 그 테넌트의 `ManageRegistry`(클러스터 소유 소스는 `ManageCluster`) | payload는 `exportbundle.Adoption`(Kind `registries`, OldID `external/<테넌트>/<ID>`; 클러스터 소유는 테넌트가 빈 칸). Data `{Type:"external", Spec}`: `Spec`은 옛 `images.Source` 그대로(Authority, Repository, Enabled, Auth, 자격·CA 참조). 정의일 뿐이라 리더(reader)는 묶지 않으며, 참조하는 자격·CA 비밀은 `adopt-secret` 항목이 따로 옮긴다. 서명된 adopt 연산이 항목의 Definition·Origin이고, 뒤의 `put-external-registry`가 보통 때처럼 대체한다(`Adopted` 기록은 남아 같은 export 재전송은 계속 `ADOPT_ALREADY`). 거절: 테넌트가 채택 안 됨, 개수 상한, 권한·겹침 규칙 |
| `raft-status`의 LastManualCompact | 기존 시스템 관리자 로컬 진단 | 마지막 공유 job/노드별 요약, stale/마지막 적용 권한 표시 유지 |
| 노드 Management `compact-work` / `compact-report` | 설치된 원 owner, queued skip은 현재 leader | 원 grant 확인·원 SDK 효과/진행 보고. 사용자 관리 권한 발급 경로 아님 |

`--nodes`, `--mode`, `--retain`, `--parallel`은 새 원 계획에만 적용하고 `--resume-original`은 같은 서명만 재개한다. 상세 필드·페이지·로그 파일 의미는 [유지보수 명세](../../reference/raft-maintenance.md)를 따른다.

### Registry 시작·정지 미리보기

| 명령/메시지 | 적용대상·권한 | 원 결과·경계 |
|---|---|---|
| `registry start/stop ID --preview` / `registry-action-plan` | 선택 tenant, 해당 start-registry/stop-registry credential 제한과 기존 관리/cleanup 권한 | 현재 registry record/root·원 Volume의 읽기 계획, 효과·서명 operation 생성 없음 |
| `registry start/stop ID --request-id ID [--expected-revision N] [--resume-original]` | 기존 typed 사용자 action·tenant/node 관리 권한 | 원 journal/record CAS와 결과, 같은 요청의 현재 revision 재계획 금지 |
| `registry show/wait ID` / 기존 registries 조회 | 현재 tenant Read | 원 writer 정지/공유 closure 또는 serving 관측. 수락과 실제 완료 구분 |

재시작은 명시 stop→stopped 확인→start 순서다. 데이터/Volume은 보존하며 별도 restart-registry 권한을 만들지 않는다. [Registry 조치](../../reference/registry-actions.md)를 따른다.

### Tunnel reconnect

| 명령/메시지 | 적용대상·권한 | 원 결과·보존 |
|---|---|---|
| `mesh reconnect --node NODE --peer PEER --preview` / tunnel-reconnect-plan | 시스템 관리자·reconnect-tunnel credential, 현재 quorum | owner 서명 down·현재 설치 키/주소·PairID 계획, 효과/승인 생성 없음 |
| `mesh reconnect --operation ID --request-id ID` / 서명 reconnect-tunnel | 같은 권한·현재 root/epoch, 새 요청은 명시 node/peer | 원 서명/job/키·journal/CAS 고정, 같은 쌍 pending 중복 거부. --resume-original은 같은 원 요청만 명시 재개 |
| `mesh reconnect-status OP` / tunnel-reconnect-status | 현재 시스템 관리자 quorum read | 원 Plan·주체/사유·공유 진행·실제 인증 결과, Session/grant 비노출 |
| 노드 tunnel-reconnect-work/report | 설치된 원 owner의 quorum 허가·서명 진행 | private sent/result와 기존 Dial, 새 사용자/tenant 권한 생성 없음 |

살아 있는 경로는 강제로 닫지 않고 TUN·Raft·업무 격리를 재설정하지 않는다. 공개 형식/불명 복구는 [Mesh 복구 계약](../../reference/tunnel-reconnect.md)을 따른다.

### 노드 이미지 캐시

| 명령/메시지 | 적용대상·권한 | 원 결과·보존 |
|---|---|---|
| node cache plan NODE / image-cache-plan | 시스템 관리자·prune-node-images credential, 설치 owner의 현재 quorum | 원 owner 서명 ID/별칭·실제 모든 컨테이너·수락된 참조, 최대8개/24KiB 계획 |
| node cache delete NODE --images ID,... --operation ID --request-id ID / prune-node-images | 같은 권한·현재 root/epoch·명시 full image ID | 원 journal/서명·job/원 선택, 현재 참조 재검사와 비강제 SDK 삭제, pending 별칭의 새 app/CD/build 수락 검사 |
| node cache status OP / image-cache-status | 현재 시스템 관리자 quorum read | 이미지별 removed/already-absent/skipped/failed와 미정산 범위, 실제 회수 bytes와 구분 |
| 노드 image-cache-native-plan/plan-permit/work/report | 설치된 원 owner·현재 사용자/원 grant | native 소유 관측·quorum 허가·private sent/result·원 이미지 순서의 서명 진행 |

이 작업은 app/cluster.yaml 선언·registry GC·Volume 삭제로 대체하지 않는다. --resume-original은 같은 원 요청만 명시 재개한다. [노드 캐시 API](../../reference/node-image-cache.md)를 따른다.

| 명령·method | 인증·범위 | 적용 대상·보존 |
|---|---|---|
| `cd pause/resume APP --preview` / `app-cd-toggle-plan` | 현재 tenant ManageCD + 해당 credential action | Apps/CD 현재 revision과 같은 reducer 전이, 읽기만 수행·원 ActiveOperation 보존 |
| `cd pause/resume APP --request-id ID` | 기존 사용자 서명·동일 권한 | 원 journal/result/resume·사유 보존, pause를 원 효과 취소로 취급하지 않음 |

| 명령·method | 인증·범위 | 적용 대상·원 결과 |
|---|---|---|
| `user issue-password/issue-token USER` / `initial-credential-stage` | 현재 system-admin/ManageCluster + issue-initial-credential 동작 제한, owner pin·User kind1 | 시스템 credential provider의 원 immutable write, target user revision 고정. 보호 입력은 relay/Raft에 넣지 않음 |
| `op resume`의 provider 관측 / `initial-credential-observe` | 같은 현재 권한·원 owner/intent | 원 receipt/version만 조회, token 원문 재반환·재발급 없음 |
| `issue-initial-credential` / `op show`·`op resume` | 관리자 UserOperation·Catalog root/사용자 CAS | owner fact를 같은 access FSM으로 적용. 원 공개 operation·사유·결과 보존, 기존 수단 교체 없음 |

| 명령·method | 현재 인증·권한 | 대상·원 결과 |
|---|---|---|
| `events --since CURSOR --limit N [--app/--node/--kind]` / User `events` | 현재 사용자 Session·tenant Read·허용 노드, 일반 quorum read | 선택 tenant의 observer journal. filter/응답 owner 고정 cursor, 원 ID 보존. 만료/누락은 명시 오류/Incomplete |
| `events --cluster-scope` | 현재 system-admin/ManageCluster | cluster/node와 모든 tenant 알림. 명시 tenant/app과 혼합 금지. 읽기가 실행 승인을 만들지 않음 |
| member `event-receipt`, Observation `node-events` | 현재 설치 member key/node·원 source 서명, ACK query는 자기 key | 기존 observer DB의 source prefix/이벤트 전달. 일반 사용자 명령·관리 consensus 대체 경로가 아님 |

각 메시지·필터·종류·retention/원 신원은 [관측 이벤트](../../reference/events.md)를 따른다.

CD field의 원 Git 값/현재 값·ValuesPart와 history/diff의 메시지 및 제약은 [CD 조회 명세](../../reference/cd-inspection.md)를 따른다. UI의 독자 DTO나 mock 응답을 SFCP 원 메시지로 취급하지 않는다.

`app diff`의 AppDiff와 `cd diff`의 AppCDDiff는 앱 범위 `Replacement` 영향 계획을 함께 반환할 수 있다. 같은 원 Inventory claim의 노드별 종료 closure를 읽으며 현재 권한과 exact 원 Key/Generation/Revision에 고정한다. 이 결과는 새로운 operation·종료 증명·다음 파동 실행 권한이 아니다. 기존 source 입력이나 관리 범위는 바꾸지 않는다.

내부 SFCP app-progress의 `advance-wave`는 활성 WorkKey의 원 app/operation/Inventory 보고다. 현재 원 사용자 권한과 원 파동의 실제 종료·새 세대 health를 재확인하며 사용자 승인·새 배포·Unknown 자동 재제출 권한을 추가하지 않는다. CLI/Unix 사용자는 기존 앱 배포/CD 명령과 원 결과 조회를 사용하며 AppView.Replacement로 노드별 진행을 본다.

기존 plain 앱의 `app deploy`/`begin-app` 갱신은 `AppView.BeginTarget`을 원 `AppBegin.Target`에 서명·보존하여 관측 revision과 배포 의도 변경을 구분한다. 현재 권한·같은 Blueprint/원 claim/종료 CAS는 유지하고 과거 Target 없는 intent는 엄격 CAS로 재생한다. 신규 생성은 expected=0과 해당 cluster/tenant/app/deployment의 부재 지문을 고정하고 노드가 entry 부재를 확인한다. 기존 앱 갱신·CD sync·Volume move와 혼합하거나 거부 뒤 새 ID로 자동 재제출하지 않는다. 상세는 [Unix API](../../reference/unix-sockets/22-credential.md#begin-app-대상-cas)를 따른다.

`registry external bind NAME --node NODE`는 User `external-registry-bind-plan`(ManageRegistry+해당 노드 Deploy의 공개 승인 계획)을 읽고, 원 `bind-external-registry`를 기존 Group 승인과 함께 보낸다(`--group-password-fd`는 그 Group 승인). CLI는 계획 전에 출처 상태(꺼짐·이미 reader 있음·정지 중)와 노드의 AdmitsWork를 읽어 이유를 먼저 말한다. `registry external check ID [--image REF]`/User `registry-login-test`는 ManageRegistry의 source owner 읽기이며 현재 source 세대·원 Secret 승인으로 제한된다. Vault 값·앱 제어·이미지 trust를 부여하지 않는다. `unbind-external-registry`는 관리 명령의 tenant cleanup action이며 실제 owner I/O 종료 전 usage를 반환하지 않는다. [입력·응답·종료 코드](../../reference/external-registries.md#앱-없는-관리-source-승인과-로그인-시험)를 따른다.

`image show/resolve IMAGE`/User `image-resolve`는 선택 tenant의 Read 또는 ManageRegistry 조회다. 현재 tenant의 같은 배포 신뢰 규칙으로 주소를 검사하고, 내장 run의 metadata 또는 승인된 외부 source reader가 읽은 공개 digest/index만 반환한다. 원 실행·image trust·Vault 권한·registry credential을 생성하지 않는다. 결과/오류는 [이미지 확인](../../reference/image-resolution.md)에 규정하며 원 operation 재개 대상이 아니다.

`image usages IMAGE`/`image usages --source NAME`은 User `image-usages`의 현재 tenant Read 또는 ManageRegistry 조회다. 전자는 ref/digest, 후자는 tenant 외부 source를 선택하며 원 Task·수락 실행·CD·직전 버전의 선언 참조를 공개한다. 기존 native 생존 관측·원 operation·삭제 허가를 만들지 않는다. [메시지와 결과 범위](../../reference/image-usages.md)를 따른다.

`registry external pulls`/User `external-registry-pulls`는 현재 선택 tenant의 Read 또는 ManageRegistry로 기존 관측 DB의 실제 외부 이미지 받기 결과를 조회한다. 원격 로그인 시험·Vault 원문 조회·이미지 받기를 실행하지 않으며 관측으로 앱/이미지 허가를 대체하지 않는다. Source 이름·authority·노드·제한 코드·실제 완료/보고 시각만 반환한다. [메시지](../../reference/external-registries.md#실제-이미지-받기-결과-조회)를 따른다.

`image list NAME [REPOSITORY]`와 User `registry-catalog`는 현재 tenant Read 또는 ManageRegistry의 목록 조회다. 기본 대상은 내장 registry이며 `--external`이면 승인된 같은 tenant의 source다. 원 credential·grant를 반환하거나 사용자 session에 Vault 원문 권한을 부여하지 않는다. `--repository`는 정확한 repository이며 registry authority·이미지 tag·패턴과 구분한다. [입력·응답·페이지](../../reference/registry-images.md)를 따른다.

`registry delete-image NAME --repository REPO --reference REF --expected-digest DIGEST`/`registry gc NAME`은 선택 tenant의 내장 registry를 대상으로 하는 ManageRegistry signed action `delete-registry-image/gc-registry`다. `--preview`는 User registry-maintenance-plan만 읽고 실행은 안정적인 request-id·원 run/record/root CAS를 고정한다. User registry-maintenance-status와 CLI maintenance-status는 현재 tenant Read 또는 ManageRegistry의 원 결과 조회다. worker의 registry-maintenance-work/report는 원 installed owner의 현재 허가·참조 재검사/원 receipt 정산이며 node 키가 새 사용자 관리 동작을 발급하는 경로가 아니다. [수락·효과·복구의 메시지](../../reference/registry-maintenance.md)를 따른다.

`registry delete-image NAME --external`/registry-maintenance-plan의 External=true는 같은 tenant의 외부 source·원 approved reader/read-set을 선택한다. Action은 같은 delete-registry-image이며 managed/source 선택도 원 서명에 고정한다. 외부 digest의 실제 HTTP 전송 직전에 현재 사용자·source·공통 참조를 재검사한다. DENIED/UNSUPPORTED와 unknown을 구분하고 후자는 원 결과 없는 pending 상태로 유지한다. source reader의 실제 I/O join/closure는 이미지 원 작업의 성공을 뜻하지 않는다. [외부 이미지 삭제](../../reference/registry-maintenance.md#외부-registry-삭제)를 따른다.

`registry prune NAME`/User registry-prune-preview는 tenant ManageRegistry의 일괄 선택이고 signed prune-registry-images가 그 고정 선택을 실행한다. 선택 GC에는 gc-registry 동작 허가도 필요하다. registry-prune-results/CLI prune-items는 현재 Read 또는 ManageRegistry의 같은 원 부모 결과 조회다. 기본 대상은 내장 registry이고 --external은 승인 source다. 원 tenant/조건/owner/run·Public 지문과 request-id를 보존하며 node owner 전달이 새 사용자 권한을 발급하지 않는다. [명세](../../reference/registry-maintenance.md#일괄-정리)를 따른다.

