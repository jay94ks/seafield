// SPDX-License-Identifier: Apache-2.0

import type { CdGate } from './webhooks';
// sfc-web /api/v1 응답 DTO. 계약: docs/reference/web-api.md
// sfcd 타입의 필드는 첫 대문자 덩어리만 소문자로 바뀐다(ID→id, CPUPercent→cpuPercent).
// [32]byte는 hex, []byte는 base64, sfcd 시각은 Unix 초, 웹이 만든 시각은 RFC 3339.

export interface ListPage<T> {
  items: T[];
  next?: string;
  revision: number;
  asOf: string;
}

export interface DUserView {
  id: string;
  username: string;
  revision: number;
  systemAdmin: boolean;
}
export interface DTenantView {
  id: string;
  revision: number;
  role: 'manager' | 'viewer';
}
export interface DSession {
  user: DUserView;
  tenants: DTenantView[];
  expiresAt: string;
  method: 'password' | 'token' | 'key' | 'private-key' | 'recovery';
  rootRevision?: number;
  /** 클러스터 ID(64자 hex)와 웹이 가진 표시 이름(#1133). 바꾸기는 PUT /system/cluster-name */
  cluster?: { id: string; displayName?: string; revision: number };
}

/** sfcd userauth.Ticket(camel). [32]byte는 hex, 시각은 Unix 초. */
export interface DTicket {
  schema?: number;
  user?: string;
  username: string;
  credential?: string;
  accountRevision?: number;
  userKey?: string;
  nonce?: string;
  issuer?: string;
  issuedAt?: number;
  deadline: number;
  authMethod?: string;
}
/** key/login 응답(R02, 데몬 #353). 아직 쿠키 없음. approval 바이트를 같은 개인키로 서명해 key/approve로 보낸다 */
export interface DKeyLoginReply {
  approve: true;
  ticketId: string;
  sessionDigest: string;
  approval: string;
  deadline: string;
}
export interface DKeyChallenge {
  ticketId: string;
  ticket: DTicket;
  ticketBytes: string;
  proof: string;
  deadline: string;
}
/** GET /me/credentials */
export interface DOwnCredentials extends DUserRecord {
  accountRevision: number;
  /** 클러스터 ID(64자 hex). 본인 add-credential 증명 바이트에 들어간다(#642) */
  clusterId?: string;
  /** 키·비밀번호·카드를 가진 적이 있는지. false거나 없으면 첫 수단과 함께 복구 카드를 받는다 (web-api 65) */
  primarySeen?: boolean;
}

export interface DMember {
  /** 노드 내부 id(16자리 16진수). 화면에는 name을 보인다 */
  id: string;
  /** 사람이 부르는 노드 이름 */
  name?: string;
  key: string;
  endpoint: string;
  /** 노드 고정 주소(10.254.240.0/20, sfcd가 정함, TUN 망 터널 주소로 씀). 없으면 빠진다(#584) */
  systemAddress?: string;
  joinID?: string;
  joinId?: string;
  /** 수명 주기 행 revision: 격리·복구·제거·신원 교체의 expected (행이 없으면 가입 항목 것) */
  revision: number;
  /** 가입 항목 revision: promote의 expected (데몬 #380) */
  joinRevision?: number;
  /** 수명 주기 단계(sfcd lifecycle). 격리·복귀 중에는 isolating·restoring */
  phase: 'active' | 'isolating' | 'isolated' | 'restoring' | 'pending' | 'removing' | 'removed' | 'retiring' | 'retired';
  voter: boolean;
  /** 가입 중이면 없다 */
  admitsWork?: boolean;
  /** 새 배치 제외 */
  cordoned?: boolean;
  /** 막은 사유. 데몬이 sfcd에 싣는 중이라 아직 없을 수 있다 */
  cordonReason?: string;
  /** 막은 사람·시각 */
  cordonedBy?: string;
  cordonedAt?: string;
  /** 새 배치 막기 행. revision이 막기·풀기의 expected. 가입 중이면 없다 */
  scheduling?: { cordonedBy?: string; cordonedAt?: string; enabled: boolean; revision: number };
  /** 비우기 진행 */
  drain?: DNodeDrainProgress;
  /** 마지막 신원 교체 시각. 데몬이 sfcd에 싣는 중이라 아직 없을 수 있다 */
  identityRotatedAt?: string;
  /** 마지막 신원 교체. phase: Preparing → Prepared → Activated → Installed */
  identity?: { operation: string; phase: string; failure?: string };
  pendingOperation?: string;
  /** 가입 단계(UI-13): invited → learner → ready → promoting → active */
  join?: 'invited' | 'learner' | 'ready' | 'promoting' | 'active' | string;
}
/** GET /nodes/{node}/invitation/summary */
export interface DInvitationSummary {
  node: string;
  cluster: string;
  joinId: string;
  approvalRevision: number;
  source: { id: string; key: string; endpoint: string };
  target: { id: string; key: string; endpoint: string };
}
/** GET /nodes/{node}/image-prune-plan (데몬 #384). images는 한 번에 지울 미사용 이미지 최대 8개 */
export interface DNodeImagePrunePlan {
  node: string;
  /** ref는 첫 별칭(없으면 빈 값), digest는 전체 이미지 ID */
  images: { ref: string; aliases?: string[] | null; digest: string; bytes: number }[] | null;
  /** Docker가 알린 크기의 합. 실제 회수량이 아니다 */
  bytes: number;
  plan: string;
  /** 이번에 못 넣어 다음 정리로 넘어가는 미사용 이미지 수 */
  remaining?: number;
  /** 쓰는 중이라 남기는 이미지 수 */
  inUse?: number;
  total?: number;
}
/** GET /image-prunes/op-<opId>: 정리 진행. op applied는 접수일 뿐이다 */
export interface DImagePrune {
  operation: string;
  user?: string;
  state: 'queued' | 'running' | 'done' | 'failed' | string;
  node: string;
  at?: number;
  revision?: number;
  images: string[] | null;
  parts: { digest: string; state: 'removed' | 'already-absent' | 'failed' | 'skipped' | string; code?: string; error?: string; at?: number }[] | null;
}
/** GET /t/{t}/networks/{name}/tunnels (RQ4, 데몬 #307). 다시 연결 횟수는 없다 */
export interface DTunnelLink {
  tenant: string;
  network: string;
  /** 정렬한 a/b */
  pairId: string;
  from: string;
  to: string;
  state: 'up' | 'degraded' | 'down' | 'pending' | string;
  /** Unix 초 */
  since: number;
}
/** GET /tunnel-reconnects/{operation}. op applied는 접수일 뿐이고 결과는 여기서 본다 */
export interface DTunnelReconnect {
  operation: string;
  user?: string;
  state: 'queued' | 'running' | 'done' | 'failed';
  node: string;
  peer: string;
  pairId: string;
  at: number;
  revision: number;
  result?: 'reconnected' | 'already-connected' | 'failed' | string;
  code?: string;
  error?: string;
  /** Unix ms */
  handshakeAt?: number;
  keptExisting?: boolean;
}
export interface DMembersPage extends ListPage<DMember> {
  voters: number;
  quorum: number;
  runtimeRevision: number;
  operationEpoch: number;
  configurationIndex: number;
  /** 원장 세대(sfcd ModuleEpoch, 없으면 1)와 그 기록 revision. 데몬 계약 요청 중 */
  ledgerEpoch?: number;
  ledgerRevision?: number;
}

/** GET /nodes/summary 행 (데몬 #373). status는 화면 말(unready→degraded, 나머지는 state 그대로라 pending·draining·removed 같은 노드 단계도 온다).
 *  role·cpuPercent·총량은 클러스터 전체 보기에서만, 테넌트 보기는 containers(와 sfcd가 주면 memUsed)만 */
/** 다른 방화벽 표가 전달 경로를 막을 수 있음(경고만, sfcd가 바꾸지 않음) */
export interface DForwardBlock {
  code: 'FORWARD_POLICY_DROP' | 'FORWARD_RULE_DROP' | 'DOCKER_LEFTOVER' | string;
  family: 'ip' | 'ip6' | 'inet' | string;
  table: string;
  chain: string;
}
export interface DNodeSummary {
  /** 노드 내부 id */
  node: string;
  /** 노드 이름(화면 표시) */
  name?: string;
  /** 클러스터 전체 보기에서만: 다른 방화벽이 컨테이너·TUN 연결을 막을 수 있는 곳 */
  forwardBlocks?: DForwardBlock[];
  /** 이 노드가 지금 빌드할 수 있는지(#693). reason은 enabled=false일 때만: ENGINE_BUILD_OFF · WORKLOAD_OFF · UNKNOWN */
  build?: { enabled: boolean; reason?: string };
  /** 테넌트 보기: 이 테넌트가 이 노드에서 root 컨테이너를 쓸 수 있는지. node.yaml 허용(allowed)과 관리자 허가(granted)가 둘 다 있어야 한다 */
  root?: { allowed: boolean; granted: boolean };
  /** 클러스터 전체 보기에서만: 노드 node.yaml의 containers.root(["*"]는 전부) */
  rootTenants?: string[];
  status: 'ready' | 'degraded' | 'unreachable' | 'isolated' | 'pending' | 'draining' | 'removed' | string;
  /** sfcd 값(ready/unready/unreachable/pending/노드 단계) */
  state?: string;
  ready?: boolean;
  stale?: boolean;
  /** 이번 조회에서 2초 안에 답하지 않음(R18). 나머지 값은 그 전에 저장된 것이다 */
  waiting?: boolean;
  /** status degraded(sfcd unready)일 때만: MODULE_PASS_FAILED · HOST_READ_FAILED · UNKNOWN(이유를 보내지 않는 이전 노드) */
  reason?: 'MODULE_PASS_FAILED' | 'HOST_READ_FAILED' | 'UNKNOWN' | string;
  /** 관리자만: 실패한 맞추기 단계 이름(reconcileModules 단계, ingress 사건 기록 실패는 event-log) */
  failedSteps?: string[];
  /** 관리자만: 실패가 이어진 시작 시각(Unix 초) */
  failingSince?: number;
  /** 관리자만(#1038): 실패한 단계마다 무엇에서 실패했는지. 최대 16개. code는 저장소 오류 코드·netpolicy 코드·PEER_UNREACHABLE이거나 비어 있음 */
  failureCauses?: DFailureCause[];
  /** 작업을 받는 노드인지. 작업 안 받는 노드도 맞추기가 성공하면 status ready(ready 칸만 false) */
  admitsWork?: boolean;
  /** sfcd 값(leader/candidate/voter/non-voter/pending). 클러스터 전체 보기에서만 */
  role?: 'leader' | 'candidate' | 'voter' | 'non-voter' | 'pending' | string;
  /** 새 배치 제외(cordon) 상태 */
  scheduling?: { cordonedBy?: string; cordonedAt?: string; enabled: boolean; revision: number };
  cordonedBy?: string;
  cordonedAt?: string;
  /** unreachable 기준 */
  observeLimitSeconds?: number;
  cpuPercent?: number;
  /** 공유 VPS에서 다른 VM이 가져간 CPU 몫(0–100, #907). cpuPercent에는 없다 */
  cpuStealPercent?: number;
  memUsed?: number;
  memTotal?: number;
  diskUsed?: number;
  diskTotal?: number;
  containers: number;
  observedAt: number;
  /** 클러스터 앱(cluster app). 클러스터 전체 보기에서만, 켠 클러스터 앱이 없으면 키가 없다(데몬 #574). 관측 보고에서 오므로 stale이면 오래된 값 */
  clusterApps?: DClusterApp[];
}
export interface DClusterApp {
  name: string;
  /** 클러스터 앱 이미지 이름(예 sfc/web) */
  image: string;
  /** 릴리스 버전(빌드가 정하지 않았으면 없음) */
  version?: string;
  digest?: string;
  /** 컨테이너 안에서 듣는 포트(항상 배열) */
  ports?: { name: string; port: number; protocol: string }[];
  /** refused: 같은 앱이 이미 다른 노드에서 돌아 이 노드는 띄우지 않음(reason already-running, runningOn) */
  state: 'starting' | 'running' | 'restarting' | 'stopping' | 'exited' | 'failed' | 'image-not-found' | 'image-mismatch' | 'refused' | string;
  /** refused일 때 이미 돌리는 노드 ID */
  runningOn?: string;
  /** 시스템 망(sfc-system) 주소. refused면 돌리는 노드의 주소 */
  address?: string;
  /** 고정 코드(예 release-unverified) */
  reason?: string;
  restarts: number;
  /** 제어 정책. node-config: node.yaml로만 켜고 끔 */
  control: 'node-config' | string;
  /** 웹에서 할 수 있는 조작(node-config는 []) */
  actions: string[];
}

export interface DStorageRoot {
  node: string;
  id: string;
  path: string;
  tenants: string[];
  generation: number;
  revision: number;
  draining: boolean;
  /** 모든 테넌트가 쓴다(tenants는 빈 배열) */
  allTenants?: boolean;
  /** 고정 데이터 저장소 예약 합의 상한. 0 = 한도 없음 */
  capacityBytes?: number;
  /** 노드가 스스로 등록한 기본 저장 경로(id "default") */
  default?: boolean;
  /** 그 노드의 기본 보관 위치(내린 앱 저장소 보관) */
  archiveDefault?: boolean;
  closed?: boolean;
  attested?: boolean;
  volumes?: number;
}

/** GET /t/{t}/storage 행 (REQ-30·58, #222) */
export interface DTenantStorageRoot {
  node: string;
  id: string;
  generation: number;
  revision: number;
  draining: boolean;
  allowed: boolean;
  root: { cluster: string; node: string; key: string; id: string; generation: number; path: string };
  volumes?: number;
  /** 그 노드의 기본 보관 위치(#920 뒤). 참일 때만 붙는다 */
  archiveDefault?: boolean;
}

export interface DNodeDisk {
  node: string;
  mount: string;
  device: string;
  fsType: string;
  purpose: 'system' | 'container-runtime' | 'storage-root' | string;
  storageRootID?: string;
  /** 데몬 #365: 행 id, 관측 상태, 용도·저장 경로 전부, 오래된 관측 */
  id?: string;
  state?: 'observed' | 'unknown' | string;
  purposes?: string[] | null;
  storageRoots?: string[] | null;
  /** 관측 전이면 없다 */
  total?: number;
  used?: number;
  free?: number;
  available?: number;
  inodesFree?: number;
  observedAt: number;
  stale?: boolean;
  /** 이 파일 시스템이 있는 디스크 (#689, 시스템 관리자의 노드 하나 조회) */
  blockDevice?: string;
  blockClass?: string;
}

/** 노드 장치 목록 (#689). 시스템 관리자가 노드 하나를 물을 때 디스크 첫 페이지에 붙는다. 관측값일 뿐 포맷·마운트 허가가 아니다 */
export interface DBlockSpace {
  total: number;
  used: number;
  available: number;
}
export interface DBlockHolder {
  name: string;
  kind: 'lvm' | 'crypt' | 'raid' | 'dm' | string;
  mapper?: string;
  fsType?: string;
  mounts?: string[] | null;
  swap?: boolean;
  space?: DBlockSpace;
}
export interface DBlockPart {
  name: string;
  /** 디스크 전체 파일 시스템이면 0 */
  number: number;
  size: number;
  fsType?: string;
  uuid?: string;
  label?: string;
  mounts?: string[] | null;
  swap?: boolean;
  busy?: boolean;
  holders?: DBlockHolder[] | null;
  space?: DBlockSpace;
  purposes?: string[] | null;
  storageRoots?: string[] | null;
}
export interface DBlockDisk {
  name: string;
  /** bundle-member: 묶음 구성원(디스크 작업 없음, 묶음 상자 안에만) */
  class: 'system' | 'additional' | 'unused' | 'bundle-member' | string;
  /** bundle: 묶음 자체 장치(보통 디스크처럼 마운트·prepare-storage) */
  kind?: 'bundle' | string;
  /** 속한 묶음 이름 */
  bundle?: string;
  /** 시스템 디스크: 포맷·마운트 단추 대신 수작업 안내 */
  locked?: boolean;
  size: number;
  model?: string;
  serial?: string;
  wwn?: string;
  rotational?: boolean;
  readOnly?: boolean;
  removable?: boolean;
  table?: 'gpt' | 'dos' | string;
  tableID?: string;
  purposes?: string[] | null;
  parts?: DBlockPart[] | null;
}
export interface DNodeDevices {
  node: string;
  disks: DBlockDisk[] | null;
  truncated?: boolean;
  observedAt: number;
  stale?: boolean;
  /** sfcd가 마운트해 로컬에 기록한 것(#689 3단계). reason이 비면 마운트된 상태, disk-not-found면 디스크를 찾지 못함 */
  recorded?: DDiskRecord[] | null;
  /** 디스크 묶음 (#811) */
  bundles?: DDiskBundle[] | null;
}
/** 디스크 묶음. degraded = 미러가 구성원 없이 도는 중, missing = 쓸 수 없음(이어 붙이기 구성원 없음) */
export interface DDiskBundle {
  name: string;
  backend: 'lvm' | 'fuse' | string;
  mode: 'linear' | 'mirror' | string;
  size: number;
  device?: string;
  state: 'ok' | 'degraded' | 'missing' | 'syncing' | string;
  syncPercent?: number;
  /** nameReused: 빠진 구성원의 기록된 디스크 이름을 지금 다른 디스크가 쓴다 (#1344) */
  members: { disk: string; part?: string; serial?: string; wwn?: string; size?: number; state: 'ok' | 'missing' | 'syncing' | string; nameReused?: boolean }[] | null;
}
export interface DDiskRecord {
  uuid: string;
  path: string;
  disk: string;
  part: string;
  reason?: 'disk-not-found' | string;
}
/** POST /nodes/{node}/disks/{disk}/{action}, GET /nodes/{node}/disk-operations/{opId} (#689 3단계). 실패도 200 + state failed + code */
/** 노드 방화벽 규칙 (node-firewall, #740). id는 노드가 정한다(r1, r2, …) */
export interface DFirewallRule {
  id?: string;
  action: 'allow' | 'deny';
  proto: 'tcp' | 'udp' | 'icmp' | 'any';
  ports?: string;
  /** 출처 prefix. 비면 모든 곳 */
  from: string[];
  comment?: string;
  /** 클러스터 규칙만: 노드가 덮을 수 없음(판정 순서 2번) */
  required?: boolean;
}
/** 클러스터 방화벽 (cluster-firewall, GET/POST /firewall, 시스템 관리자). id는 c1, c2, … */
/** 백업 저장소 (GET /backup-stores, devel/design/backup-stores.md). 0.1.0은 node-path만, s3는 0.1.1 */
export interface DBackupStoreKind {
  kind: 'node-path' | 's3';
  available: boolean;
  since?: string;
}
export interface DBackupStore {
  /** NODE/NAME */
  id: string;
  node: string;
  name: string;
  kind: 'node-path' | 's3';
  /** 시스템 관리자에게만. 비면 노드 기본 백업 디렉터리 */
  path?: string;
  default: boolean;
  /** 기본 저장소가 아직 Book에 기록되지 않았으면 false (모든 테넌트 · 보존 개수 없음) */
  recorded: boolean;
  allTenants: boolean;
  tenants: string[];
  /** 데이터 저장소마다 남길 백업 개수. 0이면 모두 */
  keep: number;
  backups: number;
  bytes: number;
  revision: number;
  /** 이 저장소에 파일이 남은 백업의 데이터 저장소 (시스템 관리자 읽기에만) */
  users: DBackupStoreUser[];
}
export interface DBackupStoreUser {
  tenant: string;
  app: string;
  volume: string;
  backups: number;
  bytes: number;
  /** 가장 최근 백업을 시작한 유닉스 초 */
  last: number;
}
export interface DBackupStores {
  revision: number;
  admin: boolean;
  kinds: DBackupStoreKind[];
  stores: DBackupStore[];
}
export interface DClusterFirewall {
  revision: number;
  policy: 'return' | 'drop';
  rules: DFirewallRule[];
  maxRules?: number;
}
export interface DFirewallLocked {
  name: string;
  proto?: string;
  port?: number;
  reason: string;
}
export interface DFirewall {
  node: string;
  managed: boolean;
  revision: number;
  /** inherit = 클러스터 값 따름 (#762) */
  policy?: 'inherit' | 'return' | 'drop';
  rules: DFirewallRule[];
  maxRules?: number;
  locked: DFirewallLocked[];
  /** 노드의 다른 들어오는 연결 규칙, operatorFormat "nft": 각 줄이 nft 표현식(읽기만) */
  operator: string[];
  operatorFormat?: 'nft';
  operatorTruncated?: boolean;
  /** 다른 방화벽이 전달 경로를 막을 수 있는 곳(제어하지 않는 노드에서도 옴) */
  forwardBlocks?: DForwardBlock[];
  applied: boolean;
  applyError?: string;
  /** 지금 걸린 정책 (policy inherit면 클러스터 값, #762) */
  effective?: 'return' | 'drop';
  /** 이 노드가 적용 중인 클러스터 값 */
  cluster?: { revision: number; policy: 'return' | 'drop'; rules: DFirewallRule[] };
}
export interface DFirewallDelta {
  add?: DFirewallRule[];
  update?: DFirewallRule[];
  delete?: string[];
  /** 노드만 inherit(클러스터 값 따름)을 받는다 */
  policy?: 'inherit' | 'return' | 'drop';
}
export interface DFirewallChange {
  operation: string;
  user: string;
  at: number;
  from: number;
  to: number;
  delta: DFirewallDelta;
  added?: string[];
}
/** 늘 200. code가 비면 성공 */
export interface DFirewallResult {
  code?: string;
  error?: string;
  firewall?: DFirewall;
  change?: DFirewallChange;
  log?: DFirewallChange[];
  more?: boolean;
}
export interface DDiskOp {
  operation: string;
  node: string;
  action: 'format' | 'mount' | 'unmount' | 'forget' | 'prepare-storage' | 'bundle' | 'unbundle' | 'replace-member';
  user: string;
  disk?: string;
  part?: string;
  /** 묶음 작업이면 묶음 이름 */
  bundle?: string;
  state: 'running' | 'done' | 'failed';
  step: string;
  code?: string;
  error?: string;
  uuid?: string;
  device?: string;
  mountPath?: string;
  label?: string;
  /** prepare-storage: 저장 경로로 등록할 디렉터리(마운트 위치 + 하위 경로) */
  rootPath?: string;
  startedAt?: number;
  finishedAt?: number;
}

export interface DMeshLink {
  nodeA: string;
  nodeB: string;
  state: 'up' | 'degraded' | 'down' | 'pending';
  id?: string;
  /** 클러스터 전체 보기에서만 온다 */
  rttMillis?: number;
  lossPercent?: number;
  stale?: boolean;
  lastHandshakeAt?: number;
  lastChangeAt?: number;
  observedBy?: string;
  observedAt: number;
  /** 지금 SFCP 세션을 연 노드(nodeA 또는 nodeB). 요청 중인 필드: 오면 화살표를 그린다 */
  dialer?: string;
}

/** GET /raft (데몬 #367). 노드가 알리지 않은 숫자는 빠진다. 시간은 Unix 초 */
export interface DRaftServer {
  node: string;
  suffrage: 'voter' | 'non-voter';
  role?: 'leader' | 'follower' | 'candidate' | 'non-voter' | 'pending' | string;
  matchIndex?: number;
  appliedIndex?: number;
  lag?: number;
  snapshotIndex?: number;
  logEntries?: number;
  logBytes?: number;
  lastContactAt?: number;
  stale?: boolean;
}
export interface DRaftStatus {
  leader: string;
  observedBy?: string;
  term: number;
  commitIndex: number;
  appliedIndex?: number;
  configurationIndex: number;
  voters?: number;
  quorum?: number;
  respondingVoters?: number;
  /** sfcd의 과반 판단. follower에서 respondingVoters는 자신과 리더만 셈 */
  quorumHeld?: boolean;
  stale: boolean;
  servers: DRaftServer[] | null;
  lastSnapshotIndex?: number;
  lastSnapshotAt?: number;
  elections: { term: number; leader: string; at: number; reason: string }[] | null;
  electionsDropped?: number;
  observedAt?: number;
}

export interface DCredential {
  id: string;
  method: 'password' | 'token' | 'private-key' | string;
  publicKey?: string; // hex
  verifierRef?: string;
  enabled: boolean;
  /** 아래는 내 계정 표(캔버스 v215)용. 데몬이 주면 채운다 */
  label?: string;
  createdAt?: string;
  createdBy?: string;
  lastUsedAt?: string;
  expiresAt?: string | number;
  /** 토큰 끝 4자리 */
  tail?: string;
  approvalKey?: boolean;
  /** method recovery-card 줄만 (web-api 65). 칸 값은 어디에도 없다 */
  /** /users/{u}(시스템 관리자)는 serial 전체와 Unix 초 issuedAt. 화면은 앞 4자만 보인다 */
  recovery?: { serialPrefix?: string; serial?: string; issuedAt: string | number; failures?: number; locked?: boolean } | null;
  /** method compat-password 줄만 (#1356 외부 도구용 비밀번호). expiresAt은 이 줄에서 Unix 초(0·없음 = 만료 없음) */
  purposes?: string[] | null;
  tenants?: string[] | null;
  cluster?: boolean;
  readOnly?: boolean;
  revision?: number;
  /** method compat-token 줄만: bearer | pair, pair의 refresh 만료(Unix 초 또는 ISO), 꺼진 까닭 */
  tokenFormat?: string;
  refreshExpiresAt?: string | number;
  /** 꺼진 까닭: refresh-reused = 이미 쓴 refresh가 다시 쓰여 도난 의심으로 꺼짐 */
  disabledReason?: string;
  disabledAt?: string | number;
  /** method compat-federation 줄만 (외부 JWT 교환 규칙, sfcd #1474). 키는 공개 부분만 */
  federation?: { issuer: string; audience: string; claims?: { name: string; value: string; prefix?: boolean }[] | null; keys?: { kid: string; alg: string; jwk?: unknown }[] | null; maxAccessSeconds?: number } | null;
}
export interface DUserRecord {
  id: string;
  username: string;
  revision: number;
  enabled: boolean;
  systemAdmin: boolean;
  credentials: DCredential[] | null;
  accountRevision?: number;
  /** 켜진 초대 링크(UI-23A). 없으면 초대 없음 */
  invite?: { state: 'active' | 'expired'; expiresAt: string } | null;
}

export interface DTenantMember {
  tenant: string;
  user: string;
  username: string;
  role: 'manager' | 'viewer';
  revision: number;
  enabled: boolean;
}

export interface DTenantRetirement {
  tenant: string;
  retiring: boolean;
  index: number;
  rootRevision: number;
  targetCount: number;
  ownerCount: number;
  closedOwners: number;
  remainingCount: number;
  remaining: string[] | null;
  next?: string;
  /** 진행 중인 종료 작업 식별자(종료 중이 아니면 ""). */
  operation?: string;
  /** 테넌트 revision · 종료 시작·마치기의 expected. */
  revision?: number;
  /** active · retiring · deleted */
  phase?: string;
  /** 모든 소유자 보고가 끝나 마칠 수 있음. */
  ready?: boolean;
}

export interface DResourceEntry {
  key: string;
  tenant: string;
  network?: { name: string; kind: 'bridge' | 'tun'; cidr: string; nodes: string[] | null; revision: number; dns?: { zone: string; enabled: boolean; revision: number; upstreamMode?: 'follow' | 'own' | string; upstreams?: string[] | null; ttl?: number; negativeTtl?: number; reverse?: boolean; resolver?: string }; members?: DNetworkMember[] | null; toggles?: string[] | null; apps?: number; standalones?: number; packetQueue?: { packets: number; bytes: number } };
  route?: { host: string; path: string; app: string; service: string; port: number; revision: number };
  limit?: { node: string; cpus: number; memoryBytes: number; maxContainers: number; revision: number; nodeCpus?: number; nodeMemoryBytes?: number };
  /** 가상 브릿지 (UI-5D, #704). state는 이 테넌트 기준 */
  bridge?: DBridge;
}
/** 가상 브릿지 한 줄(resources 행 bridge/<만든 테넌트>/<이름>). a가 만든 쪽, 상대 망은 이름만 */
export interface DBridge {
  state: 'open' | 'closing' | 'waiting-me' | 'waiting-peer';
  kind: 'bridge';
  owner: string;
  name: string;
  a: { tenant: string; network: string };
  b: { tenant: string; network: string };
  direction: 'both' | 'a-to-b' | 'b-to-a';
  protocol: 'all' | 'tcp' | 'udp';
  ports: { first: number; last: number }[] | null;
  phase: 'pending' | 'open' | 'closing';
  approvals: { tenant: string; user: string }[] | null;
  generation: number;
  revision: number;
}

export interface DOperationSummary {
  failed?: boolean;
  id: string;
  status: string;
  plan?: string;
  completedAt?: number;
  submitter?: string;
  epoch?: number;
}

export interface DHealthReason {
  code: string;
  key?: string;
  kind?: string;
  name?: string;
  node?: string;
  exit?: number;
  failure?: string;
}

export interface DStartTry {
  task: string;
  node: string;
  tries: number;
  next?: number;
  waitingSince?: number;
  waits?: string[];
  why?: string;
  stopped?: boolean;
}
export interface DAppView {
  startTries?: DStartTry[];
  tenant: string;
  app: string;
  deployment: string;
  revision: number;
  operation: DOperationSummary;
  claims: number;
  health?: 'healthy' | 'degraded' | 'unhealthy' | 'unknown' | '';
  /** 건강하지 않을 때만: sfcd deployment.HealthReason이 찾은 첫 원인 */
  healthReason?: DHealthReason;
  observedAt?: number;
  retiring?: boolean;
  cd?: { revision: number; repository: string; branch: string; mode: string; paused: boolean; running?: string; candidate?: string; candidateDigest?: string; sourceError?: string };
}

export interface DDashboard {
  nodes: DNodeSummary[];
  apps: DAppView[];
  appsNext?: string;
  asOf: string;
}

/** 태그 이미지의 digest 상태 (devel/design/image-tags.md ‘웹 응답 필드’, 5단계). 값이 없으면 화면에 보이지 않는다 */
export interface DImageFreshness {
  /** 컨테이너를 만들 때 쓴 digest */
  imageDigest?: string;
  /** 지금 태그가 가리키는 digest(마지막 해석) */
  imageLatest?: string;
  /** imageDigest와 imageLatest가 다름: 같은 app.yaml로 다시 배포하면 재생성 */
  imageUpdate?: boolean;
  /** 저장소에 묻지 못해 노드의 로컬 사본으로 만든 경우 */
  imageSource?: 'registry-unreachable' | 'registry-missing';
}

export interface DTask extends DImageFreshness {
  tenant: string;
  app: string;
  service: string;
  instance: string;
  node: string;
  image: string;
  generation: number;
  desired: 'running' | 'stopped';
  observed: 'running' | 'exited' | 'restarting' | 'created' | 'missing';
  health: 'healthy' | 'unhealthy' | 'starting' | 'none';
  restarts: number;
  exitCode?: number;
  startedAt?: number;
  observedAt: number;
  lastCheck?: string;
}

export interface DAppSource {
  tenant: string;
  app: string;
  version: number;
  yaml: string;
  digest: string;
  submitter: string;
  operation: string;
  acceptedAt?: string;
}

export interface DAppRevision {
  version: number;
  digest: string;
  submitter: string;
  operation: string;
  status: string;
  acceptedAt: number;
}

export interface DAppPlan {
  digest: string;
  length: number;
  data?: string;
  app: string;
  services: { name: string; image: string; node: string; change: 'add' | 'update' | 'remove' | 'keep' }[] | null;
  diff?: string;
  /** diff:true면 바뀐 항목을 sfcd 순서로(Z9, #932). interruption은 교체 동안 서비스가 멈추는 까닭의 sfcd 코드 */
  changes?: DPlanChange[] | null;
  /** diff:true: 클러스터 도메인 아래에서 아직 승인을 기다리는 route host(배포는 되지만 승인 전에는 트래픽이 없다, #1206) */
  waitingHosts?: string[] | null;
  /** diff:true: 배포가 더하거나 바꾸거나 지우는 인그레스 트리 slot(sfcd AppDiff.IngressSlots). 바뀌지 않은 slot은 없다 */
  ingressSlots?: DIngressSlotChange[] | null;
  /** diff:true: 파일의 x-sfc.cd가 sync.prune으로 정한다 */
  followsGit?: boolean;
  /** diff:true: sfcd의 교체 계획. blockedCode가 있으면 이 배포는 거절된다(다른 노드까지 같이 멈춰야 해서 순차 교체가 안 됨) */
  replacement?: { required: boolean; all?: boolean; blockedCode?: string; blocker?: string; waves?: { node: string; tasks?: string[] | null }[] | null } | null;
}
export interface DIngressSlotEntry {
  id: string;
  off?: boolean;
  weight?: number;
  target: { kind: string; tenant?: string; name: string; service?: string; port?: number; network?: string };
}
export interface DIngressSlotChange {
  change: 'add' | 'change' | 'remove';
  address: { host: string; ports?: number[] | null; path: string };
  entries?: DIngressSlotEntry[] | null;
  before?: DIngressSlotEntry[] | null;
  /** 그 주소에 손으로 만든 slot이 있어 배포가 INGRESS_MANUAL_CONFLICT로 멈춘다 */
  manual?: boolean;
}
export interface DPlanChange {
  /** Create · Keep · Replace · RuntimeUpdate · MoveRequired · Remove */
  action: string;
  key: string;
  reason?: string;
  interruption?: string;
}

export interface DArchived {
  key: string;
  tenant: string;
  app: string;
  digest: string;
  version: number;
  volumes: string[] | null;
  downBy: string;
  downAt: string;
  downOp: string;
  yaml?: string;
}

export interface DUpload {
  id: string;
  app: string;
  deployment: string;
  revision: number;
  length: number;
  digest: string;
  missing: number[] | null;
}

export interface DVolume {
  mode?: string;
  shareRevision?: number;
  key: string;
  tenant: string;
  name: string;
  kind: 'shared' | 'fixed';
  node?: string;
  storage?: string;
  app?: string;
  revision: number;
  consumers: number;
  capacityBytes?: number;
  /** 소유 노드의 주기 측정(데몬 #370). 30분 안 측정이 없으면 빠진다 = 모름(0 아님) */
  usedBytes?: number;
  /** usedBytes를 잰 때. Unix 밀리초 */
  usageObservedAt?: number;
  retain: boolean;
  phase?: string;
  moveID?: string;
  targetNode?: string;
  movePhase?: string;
  /** 보관이 잡고 있으면 그 보관 ID와 단계(#920). 그동안 phase는 Archived */
  archiveID?: string;
  archivePhase?: string;
  /** 끝난 옮기기가 원래 노드에 남긴 원본(REQ-43 mock. 실제 sfcd 행에는 아직 없다) */
  retained?: DVolumeRetained[] | null;
  /** 쓰기로 붙인 앱 서비스(app/service) */
  writer?: string;
}

/** 데이터 저장소 백업 행. phase: Reserved → Ready/Failed, Cancelling → Cancelled, Deleting → Deleted */
export interface DVolumeBackup {
  key: string;
  tenant: string;
  volume: string;
  id: string;
  node: string;
  phase: string;
  revision: number;
  bytes: number;
  /** 데몬은 유닉스 초(int64). 화면용으로는 endpoints가 ISO 문자열로 바꾼다 */
  createdAt: number | string;
  failure?: string;
  /** 백업 저장소 이름 (그 노드의). 없으면 default */
  store?: string;
  /** "retention": 저장소 보존 개수로 지워짐 */
  deletedBy?: string;
}
/** 복원 행. phase: Reserved/Cancelling/Restored/Cancelled */
export interface DVolumeRestore {
  key: string;
  tenant: string;
  volume: string;
  backup: string;
  id: string;
  node: string;
  phase: string;
  target: string;
  revision: number;
  maxBytes: number;
  capacityBytes?: number;
}
export interface DVolumeRetained {
  moveID: string;
  node: string;
  state: 'retained' | 'deleting' | 'removed';
}
/** POST /t/{t}/volumes/{name}/move-plan. 바꾸지 않는다 */
export interface DVolumeMovePlan {
  volume: string;
  app: string;
  id: string;
  from: string;
  to: string;
  yaml: string;
  digest: string;
  capacityBytes: number;
  maxBytes: number;
  maxEntries: number;
  transferSeconds: number;
  expiresAt: string;
  cd: boolean;
  services: { name: string; image: string; node: string; change: string }[] | null;
}
/** 내린 앱 저장소의 압축 보관(#920). phase: Packing → Clearing → Archived → Restoring → Restored, Cancelling → Cancelled, Failed, Discarding → Discarded */
export interface DVolumeArchive {
  id: string;
  node: string;
  store: string;
  phase: string;
  compression: 'zstd' | 'none' | string;
  maxBytes: number;
  /** 파일을 묶은 크기(압축 전) */
  tarBytes?: number;
  /** 디스크의 보관본 크기 */
  dataBytes?: number;
  failure?: string;
  revision: number;
}
export interface DVolumeDetail {
  volume: DVolume;
  backups: DVolumeBackup[] | null;
  restores: DVolumeRestore[] | null;
  archives?: DVolumeArchive[] | null;
  /** 클러스터 키와 관리자 키가 둘 다 있어 보관할 수 있다 */
  archiveReady?: boolean;
}

/** 테넌트 간 연결(tenancy.Route). docs/reference/web-api.md "테넌트 간 연결 (UI-53)" */
export interface DRouteEnd {
  tenant: string;
  /** sfcd의 멤버 망 ID */
  network: string;
  node: string;
  cidr?: string;
  /** 망 이름. 이 테넌트 쪽에만 붙는다 */
  name?: string;
}
export interface DRoute {
  key: string;
  id: string;
  sourceTenant: string;
  source: DRouteEnd;
  destination: DRouteEnd;
  protocol: 'tcp' | 'udp';
  ports: { first: number; last: number }[] | null;
  phase: 'pending' | 'active' | 'revoking';
  approvals: { tenant: string; user?: string }[] | null;
  generation?: number;
  revision: number;
  side: 'source' | 'destination';
  /** active / waiting-me(이 테넌트 승인 전) / waiting-peer / revoking */
  state: 'active' | 'waiting-me' | 'waiting-peer' | 'revoking';
}
export interface DRoutesPage {
  items: DRoute[] | null;
  next?: string;
  networksRevision: number;
}

export interface DVault {
  realm: string;
  path: string;
  kind: 'object' | 'group';
  profile: string;
  keys: string[] | null;
  revision: number;
  group?: string;
  /** 비밀번호가 걸린 묶음 */
  protected?: boolean;
  /** sfcd 객체 ID와 부모(최상위 묶음 ID는 테넌트 이름). 이전 데몬은 없음 */
  id?: string;
  parent?: string;
  status?: DVaultStatus;
  acl?: DVaultACL;
  pendingWrite?: string;
  /** 묶음 승인 유효 기간(초, 0이나 없음 = 제한 없음) */
  maxApprovalAge?: number;
}
/** GET …/vault/usages 항목 */
export interface DVaultUsage {
  /** 데몬 #298: sfcd vault-usages 행 */
  id?: string;
  tenant?: string;
  user?: string;
  app?: string;
  deployment?: string;
  service?: string;
  standalone?: string;
  node: string;
  purpose?: string;
  generation?: number;
  secrets: string[] | null;
  /** 살아 있는 사용(폐기를 막음) */
  live: boolean;
}
export type DVaultStatus = 'active' | 'password-pending' | 'revoking' | 'retired' | 'reference-pending';
/** 이름 목록. 허용이 비면 테넌트 안에서 제한 없음, 거부가 앞선다 */
export interface DVaultACL {
  users: string[] | null;
  services: string[] | null;
  denyUsers: string[] | null;
  denyServices: string[] | null;
  tenantGrants?: string[] | null;
}

/** 상태 검사 스크립트 한 버전 */
export interface DLifecycleVersion {
  revision: number;
  active: boolean;
  deleted: boolean;
  /** 원본 sha256 hex */
  digest: string;
  length: number;
}
/** 상태 검사 스크립트(이름 하나, 버전 묶음). GET /t/{t}/lifecycle-scripts 의 L */
export interface DLifecycle {
  name: string;
  recordRevision: number;
  /** 0 = 활성 버전 없음 */
  activeRevision: number;
  latestRevision: number;
  versions: DLifecycleVersion[] | null;
}
export interface DLifecycleScripts {
  items: DLifecycle[] | null;
  policy: { configured: boolean; enabled: boolean; revision: number };
}
export interface DLifecycleUse {
  /** 데몬 #298: sfcd lifecycle-uses 행 ID */
  id?: string;
  revision: number;
  /** app-binding · build-job */
  kind: string;
  app?: string;
  standalone?: string;
  service?: string;
  node?: string;
}
/** GET /t/{t}/lifecycles/{name}?revision= */
export interface DLifecycleDetail {
  script: DLifecycle;
  revision: number;
  /** 그 버전 원본 글. 읽을 수 없으면 null */
  source: string | null;
  sourceAvailable: boolean;
  usedBy: DLifecycleUse[] | null;
  usedByAvailable: boolean;
}
/** 상태 검사 정책(UI-91, set-lifecycle-policy 전체) */
export interface DLifecyclePolicy {
  tenant: string;
  revision: number;
  enabled: boolean;
  /** 원문 최대 크기 1 B~256 KiB */
  sourceBytes: number;
  execution: { maxConcurrent: number; timeoutMS: number; memoryBytes: number; outputBytes: number; probeBytes: number; capabilities: string[] | null };
}

export interface DRegistryLimits {
  metadata: { manifestBytes: number; records: number; totalBytes: number };
  blobs: { blobBytes: number; totalBytes: number; records: number };
  /** cpu: 1e9 = 1코어 */
  budget: { cpu: number; memory: number };
  maxRequests: number;
  maxHeaderBytes: number;
  requestTimeoutMS: number;
  tokenSeconds: number;
}
export type RegistryStatus = 'serving' | 'pending' | 'draining' | 'stopping' | 'stopped' | 'deleted';
export interface DRegistry {
  tenant: string;
  /** 클러스터 화면(GET /cluster/registries) 행만: 모든 테넌트 수와 끄지 않은 테넌트 수(#1231) */
  tenants?: { enabled: number; total: number };
  id: string;
  name: string;
  /** TLS authority (host[:port]) */
  endpoint: string;
  revision: number;
  generation: number;
  active: boolean;
  repositories: number;
  // 내장 저장소 정의(UI-80, web-api.md '내장 저장소'). 옛 데몬에는 없다.
  node?: string;
  address?: string;
  /** 노드가 지금 쓴다고 보고한 보관함 인증서 ID(64자 hex). 보고 전에는 없음 */
  certificateID?: string;
  volume?: string;
  enabled?: boolean;
  deleted?: boolean;
  draining?: boolean;
  /** Unix ms. 0/없음 = 보고 없음 */
  observedAt?: number;
  status?: RegistryStatus;
  limits?: DRegistryLimits;
  /** 정리 작업 요약(#242) */
  maintenance?: DRegistryMaintenance;
  /** 트리 registry/forward:v1 자리 Config의 기본 한도(#1178) */
  ingressDefaults?: { limits: DRouteLimits; blobLimits: DRouteLimits };
  /** 클러스터 내장 저장소(tenant 빈 값, #1146). 테넌트 목록에서는 읽기만 하고 켜고 끄기만 한다 */
  cluster?: boolean;
  /** 이 테넌트가 끈 클러스터 저장소 */
  disabled?: boolean;
}
/** 클러스터 저장소 전용 Volume (GET /cluster/registries/{id}/volume, #1148) */
export interface DClusterRegistryVolume {
  name: string;
  node: string;
  phase: string;
  capacityBytes?: number;
  revision: number;
}
export interface DRouteLimits {
  timeoutMS: number;
  idleMS: number;
  responseMS: number;
  bodyBytes: number;
  requests: number;
}
/** GET /t/{t}/image-trust */
export interface DTrustUse {
  app?: string;
  deployment?: string;
  service?: string;
  standalone?: string;
  image: string;
  rules: number[] | null;
}
export interface DTrustRule {
  index: number;
  registry: string;
  repository: string;
  origin: 'default' | 'builtin' | 'direct' | 'external' | string;
  pull: 'registry-credential' | 'anonymous' | string;
  uses: DTrustUse[] | null;
  only: number;
}
export interface DImageTrust {
  tenant: string;
  revision: number;
  rules: DTrustRule[] | null;
  uses: DTrustUse[] | null;
  untrusted: DTrustUse[] | null;
}

export interface DOp {
  id: string;
  /** 일반 배포 op의 앱 작업 (web-api 06, #1519) */
  rollout?: import('./types').DeployRollout | null;
  requestId?: string;
  /** 한 묶음으로 보낸 변경의 표시용 ID(UUID v4) */
  batch?: string;
  /** 보낼 때 실은 사유 머리글(X-SFC-Reason·X-SFC-Incident) */
  reason?: { reason?: string; incident?: string };
  action: string;
  tenant?: string;
  target?: string;
  state: 'applied' | 'failed' | 'rejected' | 'unknown' | 'pending' | 'running';
  errorCode?: string;
  /** rejected일 때 sfcd가 준 거절 이유 코드(04-operation.md, 예: FEATURE_UNAVAILABLE) */
  refusal?: string;
  resultFound?: boolean;
  resultCode?: number;
  /** resultCode 51(NotMet)일 때 sfcd가 남긴 이유 영어 문장(200바이트 이하). 그대로 보여 준다(04-operation.md) */
  resultReason?: string;
  resultReasonCode?: string;
  index?: number;
  revision?: number;
  submittedAt: string;
  updatedAt: string;
  /** 배포 묶음의 단계 행이면 묶음 opId */
  parent?: string;
  /** 배포 묶음: 다음 단계 / 전체 단계 */
  step?: number;
  steps?: number;
  /** 배포 묶음: 비밀번호로 보호된 묶음 승인(errorCode approval-required일 때 기다림) */
  approvals?: DGroupApproval[] | null;
  /** 변경 되돌리기(UI-A4): here 이 끝점, link 다른 화면, no 못 함 */
  revert?: 'here' | 'link' | 'no';
  /** 이 op가 되돌린 op */
  revertOf?: string;
  /** 같은 app.yaml 재배포에서 태그가 옮겨져 다시 만든 서비스(IMAGE_TAG_MOVED, image-tags 5단계). service는 앱 안 서비스 인스턴스(web · web/2), from·to는 repo@sha256:…, refused면 다시 만들지 못한 까닭 코드 */
  tagMoved?: { service: string; from: string; to: string; refused?: string }[] | null;
  /** 앞 배포가 아직 끝나지 않아 거절됨(errorCode earlier-deployment-unsettled): 그 앞 배포 ID·상태 (web-api 06) */
  blocker?: { operation: string; status: string } | null;
}
export interface DGroupApproval {
  realm: string;
  group: string;
  services: string[] | null;
  state: 'required' | 'approved' | 'unknown';
}
/** GET /t/{t}/vault/approvals: 내 배포가 기다리는 묶음 승인 */
export interface DPendingApproval extends DGroupApproval {
  opId: string;
  /** deploy(앱 배포), build(빌드 비밀값, #226), registry-bind(외부 저장소 서버 연결, #232), standalone(단독 컨테이너 실행, #291). 없으면 deploy */
  kind?: 'deploy' | 'build' | 'registry-bind' | 'standalone' | string;
  app?: string;
  /** standalone 행: 단독 컨테이너 이름(app 대신) */
  standalone?: string;
  /** build 행: 빌드 컨텍스트와 빌드 ID */
  context?: string;
  build?: string;
  /** registry-bind 행: 외부 저장소 정의 ID와 연결할 노드 */
  source?: string;
  node?: string;
  updatedAt: string;
}
/** GET /t/{t}/vault/approvals/granted 항목. 시각은 Unix 초 */
export interface DGrantedApproval {
  id: string;
  realm: string;
  group: string;
  tenant?: string;
  user: string;
  app?: string;
  standalone?: string;
  deployment?: string;
  purpose?: string;
  services: string[] | null;
  nodes: string[] | null;
  approvedAt: number;
  expiresAt?: number;
  issuer: string;
  /** 데몬 #298: 철회가 받아들여져 쓰는 곳을 돌려받는 중. 철회가 끝난 것은 목록에서 빠진다 */
  revoking: boolean;
  consumers?: number;
}

/** POST /ops 본문. payload 키는 sfcd Go 필드 이름(대소문자 무시 매칭). */
export interface OpRequest {
  opId: string;
  action: string;
  principal: string;
  expected: number;
  payload?: unknown;
  rootRevision: number;
  tenant?: string;
  target?: string;
}

/** GET /notifications 행(웹 bbolt, 사용자별 사본) */
export interface DNotification {
  id: string;
  kind: string;
  severity: 'info' | 'warning' | 'error' | string;
  tenant?: string;
  title: string;
  body?: string;
  link?: string;
  action: boolean;
  createdAt: string;
  readAt?: string;
}
export interface DNotifyPrefs {
  mutedKinds: string[] | null;
  mutedTenants: string[] | null;
  browser: boolean;
}

export interface DWebSettings {
  sessionMaxHours: number;
  sessionIdleMinutes: number;
  opRetentionDays: number;
  auditRetentionDays: number;
  notificationRetentionDays: number;
  /** 아래는 웹 데몬 계약 요청 중(없으면 웹 기능 준비 중) */
  allowKeyLogin?: boolean;
  maxSessionsPerUser?: number;
  webhookDeliveryRetentionDays?: number;
  mcpCallRetentionDays?: number;
  /** 지운 것 보관(1–30일, 0이면 7일, UI-A5) */
  trashRetentionDays?: number;
}
export interface DSealStatus {
  state: 'ready' | 'no-key' | 'wrong-key' | 'broken' | string;
  ready: boolean;
  reason?: string;
  kinds?: { kind: string; count: number; modified?: string }[] | null;
  /** 아래는 웹 데몬 계약 요청 중 */
  keySource?: 'env' | 'file' | string;
  fingerprint?: string;
  dir?: string;
  files?: number;
  next?: { fingerprint: string };
}
export interface DSettingsReply {
  settings: DWebSettings;
  defaults: DWebSettings;
  info: { version: string; schema: number; dbBytes: number; restorePending: boolean; dbPath?: string; /** sfcd 소켓 경로(늘 있음) */ socket: string; connected?: boolean; sfcdVersion?: { version: string; commit?: string; /** RFC 3339 */ buildTime?: string; /** SFCP 번호 문자열("1") */ protocol: string }; container?: { tenant: string; app: string; service: string; instance: string; node: string } };
  seal: DSealStatus;
}
export interface DAudit {
  id: string;
  at: string;
  user: string;
  username: string;
  tenant?: string;
  area: string;
  action: string;
  target?: string;
  before?: unknown;
  after?: unknown;
  /** 같은 이름의 이전 테넌트 기록(시스템 관리자에게만 옵니다) */
  earlierTenant?: boolean;
}

// ── 단독 컨테이너 (REQ-29, UI-3E·3F) ──
/** GET /t/{t}/containers?all=1 의 한 줄 (web-api 35, v2 TenantContainersAll) */
export interface DContainerRow {
  kind: 'standalone-fixed' | 'standalone-temp' | 'app';
  /** 단독 이름 또는 앱 작업 instance */
  name: string;
  app?: string;
  service?: string;
  /** 임시만. Unix 초 */
  expiresAt?: number;
  image: string;
  node: string;
  /** 단독 상태 또는 작업 observed */
  state: string;
  health?: string;
  restarts: number;
  /** 인그레스 경로 수(단독은 그 컨테이너, 앱은 그 앱) */
  routes: number;
}

export interface DStandalone {
  name: string;
  lifetime: 'temp' | 'fixed';
  mode: 'shell' | 'entrypoint';
  image: string;
  node: string;
  /** removed: 끝난 임시(지운 뒤 1시간 기록만) */
  state: 'running' | 'exited' | 'restarting' | 'created' | 'missing' | 'pending' | 'removed';
  exitCode?: number;
  restarts: number;
  restartPolicy?: 'no' | 'on-failure' | 'always';
  /** 임시만. Unix 초 */
  expiresAt?: number;
  graceSeconds?: number;
  disconnectedAt?: number;
  endedAt?: number;
  /** 이미지 digest(있으면) */
  digest?: string;
  connections: number;
  owner: string;
  ownerName?: string;
  revision: number;
  generation?: number;
  yaml: string;
  createdAt: number;
  observedAt?: number;
  /** 마지막으로 만들거나 바꾼 작업 ID */
  operation?: string;
  /** 앱 서비스 설정을 가져와 만들었을 때 그 출처(웹 서버가 bbolt에 보관, applied된 up에서만). CLI로 만든 것은 없음 */
  importedFrom?: { app: string; deployment?: string; service: string; items: string[]; by: string; at: number };
  /** 영구 단독 컨테이너의 자동 배포 상태(앱 apps[].cd와 같은 모양, #1160). 없으면 빠진다 */
  cd?: DAppView['cd'];
}
export interface DStandalonePlan {
  name: string;
  digest?: string;
  /** 같은 이름이 이미 있으면 그 revision(바꾸기), 없으면 0 */
  revision: number;
  create: boolean;
  recreate: boolean;
  changes: { field: string; before?: unknown; after?: unknown }[] | null;
  impact: { kind: string; target: string; detail: string; code?: string; blocking: boolean }[] | null;
  /** 한도(#291: 노드당 node/nodeMax 추가). sfcd가 주지 않으면 없다 */
  limits?: { mine: number; mineMax: number; tenant: number; tenantMax: number; node?: number; nodeMax?: number };
  /** sfcd 내부 이름 */
  scope?: string;
  services?: string[];
  /** 웹 목업만: 바꾸기일 때 줄 차이 */
  diff?: string;
}

/** 망 멤버(노드 하나의 tenancy.Network 행)와 그 변경. */
export interface DNetworkChangeRef {
  id: string;
  generation: number;
  revision: number;
  targetRevision: number;
  /** reserved · draining · fenced · committed · cancelled */
  phase: string;
  targetCidr: string;
  metadataOnly?: boolean;
}
export interface DNetworkMember {
  node: string;
  id: string;
  cidr: string;
  tunnel?: string;
  generation: number;
  revision: number;
  draining: boolean;
  change?: DNetworkChangeRef;
  /** 망 안 이름 확인 주소(DNS가 켜져 있을 때만) */
  resolver?: string;
  /** 이 노드의 관리 DNS 반영 상태(#625). ready는 지금 정책 revision을 반영했는지, 모르면 없음 */
  dns?: { state: string; ready?: boolean; resolvers?: string[] | null };
  /** 이 노드가 실제로 쓰는 패킷 큐(노드 한도 · 테넌트 한도 · 망 설정 중 가장 낮은 값, 31-ui-50-51.md) */
  packetQueue?: { queuePackets: number; queueBytes: number };
}
/** GET /t/{t}/networks/{name}/change */
export interface DNetworkChange {
  name: string;
  kind: 'bridge' | 'tun';
  networksRevision: number;
  dnsEnabled: boolean;
  members: { node: string; id: string; cidr: string; tunnel?: string; revision: number; draining: boolean; phase: 'none' | 'reserved' | 'draining' | 'fenced'; target: string; change?: DNetworkChangeRef }[];
  next: '' | 'drain' | 'fence' | 'commit';
  /** 비운(draining) 멤버마다 하나. 노드가 서명한 정리 보고(network-closure) */
  closure: DNetworkClosure[];
}
export interface DNetworkClosure {
  node: string;
  /** 데몬 #298 */
  state?: 'pending' | 'unreachable' | 'closed';
  closed: boolean;
  unreachable: boolean;
  /** sfcd가 재지 않았으면 null */
  nativeGone?: boolean | null;
  pendingEndpoints: number | null;
  pendingFlows: number | null;
  pendingPins: number | null;
}
/** 망·저장소를 쓰는 곳 하나(GET …/networks/{name}/users, …/volumes/{name}/users) */
export interface DResourceUser {
  /** service · standalone · volume-operation(백업·옮기기가 읽는 중) */
  kind: string;
  /** volume-operation이면 그 작업 ID */
  consumer?: string;
  app?: string;
  service?: string;
  /** 단독 컨테이너 이름 */
  standalone?: string;
  node?: string;
  readOnly?: boolean;
  attached?: boolean;
  selection?: { app?: string; service?: string; instance?: string }[];
}
export interface DResourceUsers {
  users: DResourceUser[];
  apps?: number;
  standalones?: number;
  /** 묶은 행 수(#288). 관측 시각은 sfcd가 주지 않아 없다 */
  total?: number;
}
/** GET /t/{t}/backup-limits?node= 의 행 하나 */
export interface DBackupLimit {
  node: string;
  scope: 'tenant' | 'node';
  hidden?: boolean;
  count: number;
  bytes: number;
  stagingCount: number;
  stagingBytes: number;
  revision: number;
  used: { count: number; bytes: number; stagingCount: number; stagingBytes: number };
}

/** 자동 배포 정책(cd.policy). 읽은 그대로 고쳐 PUT /cd/policy로 보낸다 */
export interface DCdPolicy {
  enabled: boolean;
  source: { kind: string; repository: string; ref: string; path: string; credential: string };
  poll: number;
  sync: { mode: string; drift: string; prune: boolean; allowEmpty: boolean };
  runtime: { mode: string; expiry: string };
  limits: { fetch: number; bytes: number; queued: number; active: number };
}
/** GET /t/{t}/apps/{app}/cd 의 cd */
export interface DCdState {
  revision: number;
  repository: string;
  branch: string;
  mode: string;
  paused: boolean;
  running?: string;
  candidate?: string;
  candidateDigest?: string;
  sync?: string;
  effectiveSync?: string;
  operation?: string;
  health?: string;
  source?: string;
  sourceError?: string;
  blocked?: string;
  transition?: string;
  transitionPhase?: string;
  lastSuccessCommit?: string;
  activeOperation?: string;
  changeCount?: number;
  policyRevision: number;
  policy?: DCdPolicy;
  principal?: string;
  overrideRevision: number;
  overrideCount?: number;
  overridePaths?: string[][] | null;
  /** 배포 전 확인 웹훅 상태 (cd-webhooks-contract.md, 웹 데몬) */
  webhook?: CdGate;
  /** 종류마다 가장 최근 확인 */
  checks?: { 'pre-sync'?: CdGate; 'post-sync'?: CdGate };
}
/** GET …/cd/history 행 */
export interface DCdHistory {
  commit: string;
  candidateDigest: string;
  /** Unix 초 */
  plannedAt: number;
  result: 'candidate' | 'running' | 'succeeded' | 'failed' | 'abandoned' | 'blocked' | string;
  reason?: string;
  operation?: string;
  finishedAt?: number;
  /** 이 후보의 웹훅 확인 (데몬 #168). 확인이 없던 후보는 없음 */
  checks?: { 'pre-sync'?: CdGate; 'post-sync'?: CdGate };
}
/** GET …/cd/values */
export interface DCdValues {
  tenant: string;
  app: string;
  path: string[];
  running?: string;
  candidate?: string;
  gitRunning?: unknown;
  gitCandidate?: unknown;
  current?: unknown;
  overridden: boolean;
  secrets?: unknown;
}
/** GET …/cd/local: 웹이 더한 서비스(services:만 있는 app.yaml 조각) */
export interface DCdLocal {
  tenant: string;
  app: string;
  /** CD revision: 바꾸기(PUT)의 expected */
  revision: number;
  /** 로컬 부분의 revision (0 = 아직 없음) */
  localRevision?: number;
  /** 마지막으로 바꾼 사람 */
  actor?: string;
  /** 다음 sync를 기다리는 웹 추가분 */
  document: string;
  services: string[];
  gitServices: string[];
  conflicts?: string[] | null;
}
/** GET …/cd/changes */
export interface DCdChanges {
  tenant: string;
  app: string;
  running: string;
  candidate: string;
  services: { service: string; fields: { path: string[]; before?: unknown; after?: unknown }[] | null }[] | null;
  added: string[] | null;
  removed: string[] | null;
  count: number;
}
export interface DCdField {
  target: string;
  revision: number;
  path: string[];
  override?: { revision: number; actor: string; anchors: unknown };
}

/** 저장소 이미지와 정리 (UI-84·8A, sfcd 실제 계약 #242). docs/reference/web-api.md '저장소 이미지와 정리' */
export interface DCatalogRow {
  repository: string;
  /** 태그 또는 digest 자체 */
  reference: string;
  digest: string;
  mediaType: string;
  manifestBytes: number;
  imageBytes: number;
  /** RFC 3339. sfcd가 알 때만(외부 저장소는 없음) */
  uploadedAt?: string;
}
export interface DCatalogPage {
  kind: 'managed' | 'external';
  id: string;
  authority: string;
  repository?: string;
  /** 있으면 목록을 못 읽은 까닭(unauthorized, denied, not-found, unsupported, unavailable …) */
  code?: string;
  live: boolean;
  untaggedComplete: boolean;
  repositories: string[] | null;
  items: DCatalogRow[] | null;
  next: string;
  asOf: string;
  cachedAt: string;
}
/** 내장 저장소 행의 maintenance (Unix 밀리초) */
export interface DRegistryMaintenance {
  pendingOperation?: string;
  pendingState?: string;
  lastGCOperation?: string;
  lastGCAt?: number;
  reclaimedBytes: number;
}
export interface DArchivedUse {
  key: string;
  app: string;
  image: string;
  downAt?: string;
}
export interface DUsageRow {
  id: string;
  app?: string;
  deployment?: string;
  node?: string;
  service?: string;
  instance?: string;
  image?: string;
  /** app-execution, cd-candidate, app-previous … */
  kind: string;
  task?: string;
  operation?: string;
  version?: number;
  unknown?: boolean;
  /** exact, digest, repository-unknown, unknown, scope */
  match: string;
}
export interface DImageUse {
  ref: string;
  rows: DUsageRow[] | null;
  truncated: boolean;
  archived: DArchivedUse[] | null;
}
export type MaintenanceState = 'queued' | 'running' | 'done' | 'failed' | 'unknown';
export interface DMaintenanceResult {
  code: string;
  at: string;
  reclaimedBytes: number;
  native?: string;
  prune?: { processed: number; deleted: number; skipped: number; failed: number; gcCode?: string; gcAt?: string };
}
export interface DMaintenanceStatus {
  operation: string;
  action: string;
  user: string;
  state: MaintenanceState;
  revision: number;
  at: string;
  registry: string;
  external: boolean;
  repository?: string;
  reference?: string;
  digest?: string;
  result?: DMaintenanceResult;
}
export interface DPruneConditions {
  repositories?: string[] | null;
  keepRecentPerRepository: number;
  /** Unix 초. 이보다 늦게 올린 것은 남김 */
  before?: number;
  excludeTags?: string[] | null;
  includeUntagged?: boolean;
  protectedDigests?: string[] | null;
  gc?: boolean;
}
export interface DPruneRow {
  id: string;
  image: DCatalogRow;
  aliases: number;
  aliasDigest: string;
  code?: string;
  at?: string;
}
export interface DPruneRetained {
  image: DCatalogRow;
  /** image-in-use, protected, excluded-tag, recent, upload-time-unknown, too-recent, untagged-excluded, manifest-dependency, repository-filter */
  code: string;
}
export interface DPrunePage {
  conditions: DPruneConditions;
  preview?: string;
  operation?: string;
  items: number;
  retained: number;
  imageBytes: number;
  estimatedReclaimedBytes: number;
  estimateKnown: boolean;
  live: boolean;
  expiresAt?: string;
  part: 'items' | 'retained';
  total: number;
  processed: number;
  rows: DPruneRow[] | null;
  retainedRows: DPruneRetained[] | null;
  next: string;
}

/** 외부 저장소 로그인. docs/reference/web-api.md '외부 이미지 저장소 로그인' */
export interface DRegistrySecretRef {
  realm: string;
  id: string;
  usernameKey: string;
  passwordKey: string;
}
export interface DRegistryCARef {
  realm: string;
  id: string;
  key: string;
}
/** 외부 저장소 정의(source) 행 (sfcd 실제 계약, #232). 시각은 Unix 초 */
export interface DExternalRegistry {
  id: string;
  /** 클러스터 화면(GET /cluster/external-registries) 행만: 모든 테넌트 수와 쓰는 테넌트 수(#1231) */
  tenants?: { enabled: number; total: number };
  authority: string;
  /** 정확한 경로, prefix/**, ** 중 하나 */
  repository: string;
  enabled: boolean;
  auth: 'none' | 'password' | 'token';
  credential?: DRegistrySecretRef;
  ca?: DRegistryCARef;
  revision: number;
  deleted: boolean;
  /** 이 정의로 실제로 읽는 노드. 없으면 로그인 시험을 못 한다 */
  reader?: { node: string; owner: string; generation: number; draining: boolean };
  pulls: { node: string; stage: string; code: string; completedAt: number; reportedAt: number; stale: boolean }[] | null;
}
export interface DExternalRegistryUse {
  app?: string;
  deployment?: string;
  node?: string;
  service?: string;
  instance?: string;
  image: string;
  /** sfcd 값(app-execution 등) */
  kind: string;
  match: string;
  unknown?: boolean;
}
export type LoginTestCode = 'ok' | 'unauthorized' | 'denied' | 'not-found' | 'unsupported' | 'unavailable' | 'timeout' | 'cancelled' | 'invalid-credential' | string;
export interface DLoginTest {
  id: string;
  generation: number;
  owner: string;
  /** Unix 초 */
  at: number;
  code: LoginTestCode;
  image?: { normalized: string; registry: string; repository: string; pinned: string; digest: string; mediaType: string; manifestBytes: number; platforms?: string[] | null };
  pull?: { manifestDigest: string; platform: string; blobs: number; compressedBytes: number };
}

// ── 이미지 빌드 (sfcd 실제 계약 PR #210, UI-85·86·87). 시각은 RFC 3339, 32바이트 값은 hex. 비밀값은 보관함 마운트뿐 ──
export interface DBuildPolicy {
  exists: boolean;
  revision: number;
  nodes: { node: string; root: { id: string; generation: number; path: string } }[] | null;
  concurrency: number;
  seconds: number;
  cpuMillis: number;
  memoryBytes: number;
  /** 입력 수락 예산(디스크 쓰기 강제 상한 아님) */
  workspaceBytes: number;
  /** 정리 목표(상한 아님) */
  cacheBytes: number;
  registry: string;
  platforms: string[] | null;
  builderImage: string;
  cleanup: { highWaterPercent: number; unusedDays: number };
  limits: { zipBytes: number; expandedBytes: number; fileReadBytes: number; logPageBytes: number };
}
export type BuildKind = 'upload' | 'git' | 'draft';
export interface DBuildSecret {
  id: string;
  realm: string;
  secret: string;
  key: string;
}
export interface DBuildGit {
  repository: string;
  ref: string;
  path?: string;
  credentialProfile?: string;
  automatic?: boolean;
}
export type BuildPhase = 'queued' | 'running' | 'unknown' | 'succeeded' | 'failed' | 'cancelled';
export type BuildCode = 'OK' | 'UNTRUSTED_BASE' | 'TIMEOUT' | 'SOURCE_FETCH' | 'BUILD_FAILED' | 'CANCELLED' | 'PERMISSION_REVOKED' | 'CONFLICT' | 'STORAGE_UNAVAILABLE';
export interface DBuild {
  id: string;
  context: string;
  node: string;
  user: string;
  phase: BuildPhase;
  /** 보존 버전 번호(지운 버전이면 0) */
  version: number;
  versionId: string;
  number: number;
  revision: number;
  createdAt?: string;
  closedAt?: string;
  cancel?: boolean;
  /** image는 성공 때 repo@sha256:… */
  result?: { code: BuildCode | string; image: string; bytes: number };
  automatic?: boolean;
}
export interface DBuildVersion {
  number: number;
  id: string;
  bytes: number;
  expandedBytes: number;
  entries: number;
  at?: string;
  commit?: string;
}
export interface DBuildContext {
  id: string;
  kind: BuildKind;
  revision: number;
  node: string;
  root: string;
  dockerfile: string;
  args?: Record<string, string> | null;
  secrets?: DBuildSecret[] | null;
  repository: string;
  tags: string[] | null;
  platforms?: string[] | null;
  git?: DBuildGit;
  gitCheck?: { code: string; commit?: string; at?: string; entries: number };
  /** 가장 새 보존 버전 번호, 0이면 없음 */
  version: number;
  versions: DBuildVersion[] | null;
  lastBuild?: DBuild;
}
export interface DBuildEntry {
  path: string;
  directory: boolean;
  executable: boolean;
  bytes: number;
  digest: string;
}
/** 초안(version 0, build-draft · PR #212). revision이 초안 편집의 expected */
export interface DBuildDraftTree {
  version: 0;
  revision: number;
  digest?: string;
  initialized: boolean;
  entries: DBuildEntry[] | null;
  /** Dockerfile 경로 */
  dockerfile: string;
}
/** 보존 버전 트리 */
export interface DBuildVersionTree {
  version: number;
  id: string;
  tree: string;
  entries: DBuildEntry[] | null;
  /** Dockerfile 경로(내용은 file 끝점) */
  dockerfile: string;
}
export type DBuildTree = DBuildDraftTree | DBuildVersionTree;
export interface DBuildVerify {
  context: string;
  code: 'OK' | 'SOURCE_FETCH' | 'UNTRUSTED_BASE' | 'INVALID_CONTEXT' | string;
  commit?: string;
  tree?: string;
  entries?: number;
  baseSources?: string[] | null;
  expandedBytes?: number;
}
export interface DBuildLog {
  text: string;
  offset: number;
  next: string;
  total: number;
  available: number;
  truncated: boolean;
  gap: boolean;
  unclosed: boolean;
  phase: BuildPhase;
  done: boolean;
}
/** BuildKit 기록 종류(regular, exec.cachemount, source.local, source.git.checkout, internal, frontend, other) */
export type BuildCacheKind = string;
export interface DBuildCacheCleanup {
  job: string;
  steps: { kind: string; selected: number; maxUsedSpace: number; sentAt?: string; returnedAt?: string; code?: string; removedCount: number; reportedBytes: number }[] | null;
}
export interface DBuildCacheUsage {
  recorded: boolean;
  available: boolean;
  borrowed?: boolean;
  observedAt?: string;
  lastAttemptAt?: string;
  lastAttemptCode?: string;
  /** '' = 빌드 끝 뒤 관측, 'cache-prune' = 정리 뒤 관측 (#218) */
  observedKind?: string;
  reportedBytes: number;
  count: number;
  kinds: { kind: BuildCacheKind; count: number; inUse: number; reportedBytes: number; sharedBytes: number }[] | null;
  /** 마지막 관측이 자동 정리였으면 있음 */
  cleanup?: DBuildCacheCleanup;
}
export interface DBuildCacheScope {
  cache: string;
  node: string;
  context: string;
  root: string;
  builder: string;
  job: string;
  contextDeleted?: boolean;
  code?: string;
  usage?: DBuildCacheUsage;
}
export interface DBuildCacheFilter {
  mode: 'all' | 'unused' | 'entries';
  ids?: string[] | null;
  unusedDays?: number;
}
export interface DBuildCleaning {
  id: string;
  node: string;
  context: string;
  cache: string;
  user: string;
  filter: DBuildCacheFilter;
  state: 'queued' | 'running' | 'unknown' | 'succeeded' | 'failed' | string;
  code?: string;
  acceptedAt?: string;
  closedAt?: string;
  removedCount?: number;
  reportedBytes?: number;
  automatic?: boolean;
}
export interface DBuildCache {
  cacheBytes: number;
  cleanup?: { highWaterPercent: number; unusedDays: number };
  nodes: { node: string; reportedBytes: number; entries: number; scopes: number }[] | null;
  caches: DBuildCacheScope[] | null;
  cleaning: DBuildCleaning[] | null;
}
export interface DBuildCacheEntry {
  id: string;
  kind: BuildCacheKind;
  bytes: number;
  createdAt?: string;
  lastUsedAt?: string;
  uses: number;
  inUse: boolean;
  mutable: boolean;
  shared: boolean;
}
/** 캐시 범위 하나의 항목 한 쪽(PR #212, 시각 RFC 3339) */
export interface DBuildCacheEntries {
  available: boolean;
  borrowed?: boolean;
  observedAt?: string;
  lastAttemptAt?: string;
  lastAttemptCode?: string;
  reportedBytes: number;
  count: number;
  offset: number;
  next?: string;
  entries: DBuildCacheEntry[] | null;
  cleanup?: DBuildCacheCleanup;
}

// ── 컨테이너 상세·이력·로그·표본, 옮기기 전 검사 ──

export interface DTaskSelection {
  app?: string;
  service?: string;
  instance?: string;
  standalone?: string;
}
export interface DTaskEnv {
  key: string;
  value?: string;
  /** secret:<object>/<key> — 값은 오지 않는다 */
  secret?: string;
}
export interface DTaskMount {
  kind: 'volume' | 'secret' | 'tmpfs' | string;
  source?: string;
  target: string;
  readOnly: boolean;
  mode?: string;
}
export interface DTaskNetwork {
  name: string;
  ip: string;
  aliases?: string[];
  dns?: string[];
}
export interface DTaskPort {
  port: number;
  protocol: string;
  ingress?: string;
  /** 노드 포트로 공개한 실제 바인딩(Docker inspect PortBindings, 노드가 고른 포트도 실제 값). 데몬 계약 요청 중 */
  published?: { hostIp?: string; hostPort: string }[];
}
export interface DTaskDetail extends DImageFreshness {
  selection: DTaskSelection;
  node: string;
  name: string;
  /** 데몬은 nativeID로 보낸다(문서는 nativeId) */
  nativeID?: string;
  nativeId?: string;
  image: string;
  digest: string;
  command?: string[];
  entrypoint?: string[];
  workingDir?: string;
  user?: string;
  readOnly: boolean;
  capAdd?: string[];
  privileged: boolean;
  cpus?: number;
  memoryBytes?: number;
  logDriver: string;
  logOptions?: Record<string, string>;
  env: DTaskEnv[];
  mounts: DTaskMount[];
  networks: DTaskNetwork[];
  ports?: DTaskPort[];
  stopSignal: string;
  stopGrace: number;
  generation: number;
  drift?: string[];
  observedAt: number;
}
export type DTaskExitReason = 'exit' | 'oom' | 'health' | 'node-restart' | 'user';
export interface DTaskExit {
  at: number;
  reason: DTaskExitReason | string;
  exitCode: number;
  generation: number;
  nativeID?: string;
  nativeId?: string;
}
export interface DTaskCheckResult {
  at: number;
  ok: boolean;
  durationMs: number;
  message?: string;
}
export interface DTaskHistory {
  selection: DTaskSelection;
  exits: DTaskExit[];
  checks: { checker: string; consecutiveFailures: number; results: DTaskCheckResult[] }[];
}
export interface DTaskLogLine {
  seq: number;
  time: number;
  stream: 'stdout' | 'stderr' | string;
  text: string;
}
export interface DTaskLogPage {
  lines: DTaskLogLine[];
  cursor?: string;
  masked: number;
}
export interface DTaskStats {
  at: number;
  cpuPercent: number;
  memUsed: number;
  memLimit: number;
  netRxBytes: number;
  netTxBytes: number;
  blockRead: number;
  blockWrite: number;
  pids: number;
}
export type DRelocationCheckName = 'node-allowed' | 'node-ready' | 'capacity' | 'networks' | 'storage';
export interface DRelocationCheck {
  tenant?: string;
  app?: string;
  service?: string;
  from: string;
  to: string;
  ok: boolean;
  checks: { name: DRelocationCheckName | string; ok: boolean; detail?: string }[];
  volumes: { name: string; kind: string; node: string; step: 'move' | 'not-movable' | string }[];
  steps: ('app' | 'volume-move' | string)[];
}

/** POST …/observe (container-observe) 로그 결과. 한 번에 24 KiB까지이고 넘으면 truncated */
export interface DObserveLogs {
  node?: string;
  nativeID?: string;
  kind: string;
  logs?: { time: number; stream: string; text: string }[];
  truncated?: boolean;
  logDriver?: string;
  observedAt?: number;
}
/** POST /t/{t}/logs/clear. code: ok · denied · unreachable · unavailable */
export interface DLogsClear {
  nodes: { node: string; code: string; containers: number; removed: number }[];
  cleared: number;
  total: number;
}
/** GET /t/{t}/logs/stored */
export interface DStoredLogs {
  nodes: { node: string; code: string; logs: { container: string; name: string; service?: string; key?: string; lines: number; size: number }[] }[];
}

// ── 이미지 올리기·레이어 보기·태그 추가 (UI-88·89, 웹 데몬이 저장소 API를 직접 씀) ──

export interface DImageManifest {
  repository: string;
  ref: string;
  digest: string;
  mediaType: string;
  manifest: unknown;
  config?: { architecture?: string; os?: string; config?: { User?: string; Env?: string[]; Cmd?: string[]; Entrypoint?: string[]; WorkingDir?: string; ExposedPorts?: Record<string, unknown>; Labels?: Record<string, string> }; created?: string } & Record<string, unknown>;
  platforms?: { platform: string; digest: string }[];
  history: { created?: string; createdBy?: string; comment?: string; emptyLayer?: boolean }[];
  layers: { digest: string; mediaType: string; bytes: number; createdBy?: string }[];
}
export interface DLayerFile {
  path: string;
  bytes: number;
  mode: string;
  type: 'file' | 'dir' | 'symlink' | 'hardlink' | 'other' | string;
  link?: string;
  whiteout?: boolean;
}
export interface DLayerFiles {
  digest: string;
  files: DLayerFile[];
  truncated: boolean;
}
export interface DImageUpload {
  id: string;
  registry: string;
  fileName: string;
  bytes: number;
  chunkBytes: number;
  chunks: number;
  received: number;
  missing: number[];
  createdAt: string;
  expiresAt: string;
  inspect?: { state: 'running' | 'done' | 'failed' | string; error?: string; items?: { index: number; kind: 'image' | 'index' | string; refs: string[] | null; platforms: string[] | null; bytes: number; layers: number; digest?: string }[] };
  push?: { item: number; repository: string; tag: string; state: 'preparing' | 'pushing' | 'done' | 'failed' | 'canceled' | string; digest?: string; error?: string; layers: { digest: string; bytes: number; done: number; state: string }[]; startedAt: string; finishedAt?: string };
}

// ── 웹 데이터 자동 백업 (UI-C1, REQ-28 · 웹 데몬 계약 요청 중) ──
export interface DAutoBackup {
  enabled: boolean;
  /** 백업 파일을 웹 봉인 키로 잠그는지 (#112부터 늘 true) */
  sealed?: boolean;
  /** 봉인 키가 준비됐는지. false면 run·restore-from이 503 seal-unavailable */
  sealReady?: boolean;
  /** 노드 시각 HH:MM */
  at: string;
  keep: number;
  tenant?: string;
  volume?: string;
  /** 지금 백업이 도는 중 */
  running?: boolean;
  updatedBy?: string;
  updatedAt?: string;
  /** 고정 'sfc-web-backups/' */
  prefix: string;
  /** 웹의 자동 작업 계정. 없으면 아직 없음 */
  /** 자동 작업 계정 이름 (데몬 #119). 옛 목업은 {id, username} */
  account?: string | { id: string; username: string };
  /** 자동 작업 계정 id. 처음 로그인에 성공한 뒤부터 (#122) */
  accountId?: string;
  /** 자동 작업 계정에 그 폴더 위임이 있는지(데몬이 확인할 수 있을 때만) */
  granted?: boolean;
  last?: { at: string; ok: boolean; bytes?: number; path?: string; error?: string; by?: string };
  next?: string;
}
/** 데이터 저장소 파일 목록 한 줄(#270: digest는 오지 않음) */
export interface DVolumeFile {
  path: string;
  bytes: number;
  modifiedAt: string;
}

// ── 노드 고급 동작 ──
/** 노드 행의 가장 최근 비우기(데몬 #341). state는 sfcd 값(Running·Succeeded·Partial 등). 진행 수는 drain-status로 읽는다 */
export interface DNodeDrainProgress { operation: string; state: string }
/** 노드 고급 관리 계획에 나오는 Task 한 줄 (데몬 #335) */
export interface DNodePlanTask { tenant: string; app: string; service: string; task: string; node: string; standalone?: string; target?: string; generation?: number; revision?: number; movable: boolean; reason?: 'FIXED_VOLUME' | 'NO_TARGET' | 'PINNED_TO_NODE' | string }
export interface DNodeDrainJob { tenant: string; app: string; operation: string; target: string; services: string[] | null; tasks: number; moveVolume: boolean }
export interface DNodeDrainPlan { node: string; operation: string; expected: number; plan: string; code?: string; blockers: { code: string; detail?: string }[] | null; tasks: DNodePlanTask[] | null; jobs: DNodeDrainJob[] | null }
export interface DNodeDrainStatus { node: string; operation: string; state: string; total: number; moved: number; blocked: number; jobs: { tenant: string; app: string; operation: string; state: string; total: number; moved: number }[] | null }
export interface DNodeVoterPlan { node: string; epoch: number; expected: number; demotable: boolean; code?: string; blockers: { code: string; detail?: string }[] | null; votersBefore: number; votersAfter: number; quorumAfter: number; faultToleranceAfter: number; quorum: number; tolerates: number; pendingOperation?: string }

/** GET /diag/provider-log/state: 공급자 진단 로그 스위치 (UI-C1, sfc-web 몫). 시각은 RFC 3339 UTC */
export interface DProviderLogState {
  enabled: boolean;
  /** 켜져 있을 때만 */
  enabledAt?: string;
  /** username */
  enabledBy?: string;
  /** 켜져 있을 때만: 진단 도구가 읽었거나 새 항목이 생긴 마지막 때 */
  lastActivity?: string;
  /** 켜져 있을 때만: 저절로 꺼질 때(1시간 무활동과 켠 뒤 24시간 중 먼저 오는 것) */
  expiresAt?: string;
  /** user: 사람이 끔, idle: 1시간 쓰이지 않아 꺼짐, limit: 켠 지 24시간이 지남(활동이 있어도), restart: 웹 앱이 새로 시작함(늘 꺼진 채로 시작) */
  disabledReason?: 'user' | 'idle' | 'limit' | 'restart' | string;
  disabledAt?: string;
  /** 메모리에 모은 항목 수 */
  entries: number;
  /** 가장 새 항목의 seq */
  last: number;
}
/** POST /diag/provider-log/enable: 진단 도구용 임시 토큰. 이 응답에만 있고 웹은 어디에도 저장하지 않는다. 켜져 있을 때 다시 켜면 토큰이 바뀐다 */
export interface DProviderLogEnable {
  token: string;
  state: DProviderLogState;
}
export interface DProviderLogEntry {
  seq: number;
  at: string;
  /** dns:hostinger · acme:letsencrypt · acme:letsencrypt-staging · sfc-web */
  provider: string;
  conn?: string;
  /** GetZone, Apply, NewOrder … */
  op?: string;
  level: 'info' | 'warn' | 'error' | string;
  msg?: string;
  kind?: string;
  error?: string;
  attrs?: Record<string, unknown>;
  /** 요청·응답 본문은 비밀을 가리고 잘라 낸 문자열 */
  http?: { method: string; url: string; status?: number; durationMs: number; request?: string; response?: string; reqBytes?: number; respBytes?: number; headers?: Record<string, unknown> };
}
/** GET /diag/provider-log: entries는 늘 오래된 것부터 */
export interface DProviderLogPage {
  page: { entries: DProviderLogEntry[] | null; next: number; last: number; oldest: number; more: boolean };
  state: DProviderLogState;
}

/** 관리 변경 (UI-A1) 동작 목록: GET /ops/actions (계약 초안 contracts/ops-actions.md) */
export interface DOpField {
  name: string;
  /** items의 칸에는 이름이 없다 */
  type: 'string' | 'integer' | 'number' | 'boolean' | 'bytes' | 'json' | 'list' | 'map' | 'object';
  format?: string;
  /** 길이가 정해진 목록 */
  length?: number;
  replace?: boolean;
  items?: DOpField;
  fields?: DOpField[] | null;
}
export interface DOpAction {
  action: string;
  key: string;
  category: string;
  offer: 'here' | 'no';
  base: 'zero' | 'current' | 'input';
  fields: DOpField[] | null;
}
/** POST /ops/actions/{action}/base */
export interface DOpBase {
  expected: number;
  found: boolean;
  current?: unknown;
}

/** GET /cluster/features (UI-17 '기능 집합'). group › set › version, 이름은 network-transit-v1[-preview].
 *  cluster는 모든 노드가 알린 기능의 교집합(이름), set.cluster는 모두가 가진 가장 높은 mainline 버전(0 = 없음) */
export interface DFeatureVersion {
  name: string;
  version: number;
  /** 접미사. 호환 약속 안의 버전은 'mainline' */
  postfix: string;
  desc: string;
}
export interface DFeatureSet {
  /** network-transit 처럼 group-set */
  name: string;
  versions: DFeatureVersion[];
  cluster: number;
  /** 이 집합의 가장 높은 mainline 버전이 표의 최신보다 낮은 노드 */
  behind: string[];
}
export interface DClusterFeatures {
  major: number;
  groups: { name: string; sets: DFeatureSet[] }[];
  cluster: string[];
  /** reportedAt: 마지막 보고 관측 시각(Unix 초), 보고가 없던 노드는 없음 */
  nodes: { node: string; major?: number; build?: string; features: string[]; seen: boolean; reportedAt?: number }[];
}

export interface DFailureCause {
  step: string;
  code?: string;
  tenant?: string;
  app?: string;
  /** 작업 ID만(접두어 없음) */
  task?: string;
  /** 기다리는 다른 노드 */
  node?: string;
}

/** 앱·단독 컨테이너 기록 줄(web-api 04 #1137). source web = 웹으로 보낸 작업(모든 사용자), sfcd = 웹 작업이 없는 sfcd 앱 revision(CLI·자동 배포) */
export interface DHistoryOp {
  id: string;
  source: 'web' | 'sfcd';
  action: string;
  state: string;
  submitter?: string;
  /** RFC 3339 */
  submittedAt: string;
  target?: string;
  /** 그 작업이 만든 앱 revision */
  version?: number;
  result?: { code?: string };
  /** 같은 이름의 이전 테넌트 기록(시스템 관리자에게만 옵니다) */
  earlierTenant?: boolean;
}
