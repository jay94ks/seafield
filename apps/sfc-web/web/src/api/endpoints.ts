// SPDX-License-Identifier: Apache-2.0

// 화면이 쓰는 조회 함수. 계약 DTO(dto.ts)를 받아 화면 보기 모델(types.ts)로 바꾼다.
import { nodeLabel, nodeName, rememberNodeNames } from '../lib/nodeNames';
import { api, apiUrl, enc, q } from './client';
import type * as D from './dto';
import type * as V from './types';
import type { DnsRecord } from '../lib/dnsRecords';
import { decidePath, type Approval, type decideBody, type denyBody } from '../lib/approvals';
import { tr } from '../i18n';
import { paths } from '../lib/paths';

/** sfcd Unix 초 → ISO. 0·없음은 undefined */
export const unix = (s?: number): string | undefined => (s ? new Date(s * 1000).toISOString() : undefined);
const arr = <T>(x: T[] | null | undefined): T[] => x ?? [];
const page = <A, B>(p: D.ListPage<A>, f: (a: A) => B): V.Page<B> => ({ items: arr(p.items).map(f), next: p.next ?? '', revision: p.revision, asOf: p.asOf });
const STALE_SEC = 120;

// ── 인증 ──
export function toSession(s: D.DSession): V.SessionView {
  const c = s.cluster ?? { id: '', revision: 0 };
  return { user: s.user, tenants: arr(s.tenants), expiresAt: s.expiresAt, method: s.method === 'private-key' ? 'key' : s.method, rootRevision: s.rootRevision ?? 0, cluster: { ...c, displayName: c.displayName || undefined, name: c.displayName || c.id.slice(0, 8) } };
}
/** 클러스터 표시 이름(웹 bbolt만, 시스템 관리자). ""는 지우기. 다르면 409 conflict */
export const putClusterName = (displayName: string, expected: number) => api.put<{ displayName?: string; revision: number; updatedBy: string; updatedAt: string }>('/system/cluster-name', { displayName, expected });

// ── 노드 ──
const PHASE_FROM_STATUS: Record<string, V.NodePhase> = { ready: 'ready', degraded: 'problem', unready: 'problem', unreachable: 'unknown', isolating: 'isolating', isolated: 'isolated', restoring: 'restoring', pending: 'joining', joining: 'joining', removed: 'removing', removing: 'removing' };
/** 표에 없는 노드 단계(draining 등)는 ready 칸이 있으면 그걸로, 없으면 모름 */
const summaryPhase = (s: D.DNodeSummary): V.NodePhase => PHASE_FROM_STATUS[s.status?.toLowerCase()] ?? (s.ready === undefined ? 'unknown' : s.ready ? 'ready' : 'problem');
const PHASE_FROM_MEMBER: Record<D.DMember['phase'], V.NodePhase> = { active: 'ready', isolating: 'isolating', isolated: 'isolated', restoring: 'restoring', pending: 'joining', removing: 'removing', removed: 'removing', retiring: 'removing', retired: 'removing' };
/** 가입 정보의 이 단계들은 관측(오류·작업 안 받음 등)보다 먼저 보인다 */
const MEMBER_FIRST = new Set<V.NodePhase>(['joining', 'removing', 'isolating', 'isolated', 'restoring']);

/** 가입 대기·제거 중·격리는 그 단계가 더 알려 주므로 그대로, 나머지만 늦으면 대기 중 */
const waitingPhase = (s: D.DNodeSummary): V.NodePhase => {
  const p = summaryPhase(s);
  return s.waiting && p !== 'joining' && p !== 'removing' && p !== 'isolated' && p !== 'isolating' && p !== 'restoring' ? 'waiting' : p;
};

export function fromSummary(s: D.DNodeSummary): V.NodeView {
  return {
    id: s.node,
    name: s.name || s.node,
    // 늦은 노드는 사실 그대로 '대기 중'(Jay 2026-11-28, R18). 다른 값은 그 전에 저장된 것
    phase: waitingPhase(s),
    retired: /^(retired|removed)$/i.test(s.state ?? s.status ?? '') || undefined,
    voter: !!s.role && s.role !== 'non-voter' && s.role !== 'pending',
    leader: s.role === 'leader',
    roleUnknown: s.role ? undefined : true,
    cpuPercent: s.cpuPercent,
    cpuStealPercent: s.cpuStealPercent,
    memory: s.memTotal ? { used: s.memUsed ?? 0, total: s.memTotal } : undefined,
    memUsed: s.memTotal ? undefined : s.memUsed,
    disk: s.diskTotal ? { used: s.diskUsed ?? 0, total: s.diskTotal } : undefined,
    stale: s.stale || undefined,
    cordoned: s.scheduling?.enabled || undefined,
    cordonedBy: s.scheduling?.cordonedBy || s.cordonedBy || undefined,
    cordonedAt: s.scheduling?.cordonedAt || s.cordonedAt || undefined,
    containers: s.containers,
    clusterApps: s.clusterApps,
    observedAt: unix(s.observedAt),
    observeLimitSeconds: s.observeLimitSeconds,
    build: s.build,
    root: s.root,
    rootTenants: s.rootTenants,
    admitsWork: s.admitsWork,
    forwardBlocks: s.forwardBlocks,
    failureCauses: causesOf(s.failureCauses),
    appStepFailed: s.reason === 'APP_STEP_FAILED' || undefined,
  };
}

const BUILD_OFF: Record<string, string> = {
  ENGINE_BUILD_OFF: tr('이 노드의 엔진이 빌드를 끔(node.yaml)'),
  WORKLOAD_OFF: tr('이 노드는 작업 모듈이 꺼져 있음'),
  UNKNOWN: tr('노드의 최근 보고가 없어 빌드할 수 있는지 모름'),
};
/** 빌드 노드로 고를 수 없는 이유. UNKNOWN은 노드가 정하므로 막지 않고 알리기만 한다(undefined = 막지 않음) */
export function buildBlocked(n?: { build?: { enabled: boolean; reason?: string } }): string | undefined {
  if (!n?.build || n.build.enabled || n.build.reason === 'UNKNOWN') return undefined;
  return BUILD_OFF[n.build.reason ?? ''] ?? tr('빌드할 수 없음({p0})', { p0: n.build.reason ?? tr('이유 모름') });
}
/** 빌드 시작이 build-disabled(409)로 거절됐을 때 (#693) */
export const BUILD_OFF_TEXT = tr('이 노드는 지금 빌드를 하지 않아요 (노드 상세의 빌드 항목 이유 참고).');

/** 노드 상세에 보일 빌드 상태 글 */
export function buildText(n?: { build?: { enabled: boolean; reason?: string } }): string | undefined {
  if (!n?.build) return undefined;
  return n.build.enabled ? tr('빌드함') : BUILD_OFF[n.build.reason ?? ''] ?? tr('빌드하지 않음({p0})', { p0: n.build.reason ?? tr('이유 모름') });
}

/** 오류 사유. sfcd는 아직 사유 코드를 주지 않아(unready) 가입 정보로 알 수 있는 것만 가른다 */
const STEP_KO: Record<string, string> = {
  certificates: tr('인증서'),
  'ingress-blocks': tr('인그레스 차단'),
  'route-gates': tr('인그레스 경로'),
  'node-storage': tr('저장 경로'),
  managed: tr('공유 자원'),
  'system-network': tr('시스템 망'),
  'cluster-apps': tr('클러스터 앱'),
  registries: tr('이미지 저장소'),
  'node-lifecycle': tr('상태 검사'),
  'tenant-retirements': tr('테넌트 폐기'),
  'event-log': tr('사건 기록'),
};
export const stepText = (s: string) => (STEP_KO[s] ? `${STEP_KO[s]}(${s})` : s);
const LOG_HINT = tr('자세한 오류는 그 노드 sfcd 로그의 "reconciliation failed" 줄에 있습니다');
/** 맞추기 실패 원인의 하위 코드(#1038): 저장소 오류 코드 · netpolicy 코드 · PEER_UNREACHABLE. 모르는 코드는 그대로 */
const CAUSE_CODE: Record<string, string> = {
  INVALID_IMAGE: tr('이미지 잘못됨'),
  NOT_FOUND: tr('이미지 없음'),
  UNAUTHORIZED: tr('저장소 로그인 실패'),
  DENIED: tr('저장소 접근 거부'),
  INVALID_CREDENTIAL: tr('저장소 자격 증명 잘못됨'),
  AUTH_SCOPE: tr('저장소 권한 범위 부족'),
  RATE_LIMITED: tr('저장소 요청 한도 초과'),
  TIMEOUT: tr('시간 초과'),
  UNAVAILABLE: tr('저장소 응답 없음'),
  PLATFORM_MISMATCH: tr('노드 아키텍처용 이미지 없음'),
  PLAIN_HTTP: tr('암호화하지 않은 저장소'),
  INVALID_CA: tr('저장소 인증서 잘못됨'),
  IMAGE_BUDGET: tr('이미지 크기 한도 초과'),
  METADATA_BUDGET: tr('이미지 정보 한도 초과'),
  UNSUPPORTED: tr('지원하지 않는 이미지 형식'),
  INVALID_ENTRY: tr('항목 형식 잘못됨'),
  ENTRY_DENIED: tr('금지된 항목'),
  PRIVATE_ENTRY: tr('사설 주소는 쓸 수 없음'),
  RESERVED_ENTRY: tr('예약 주소는 쓸 수 없음'),
  ENTRY_LIMIT: tr('항목 수 한도 초과'),
  PEER_UNREACHABLE: tr('연결 대기'),
};
/** 대상·하위 코드가 없는 원인({step}만)은 실패 단계 글과 같아 뺀다 */
const causesOf = (cs?: D.DFailureCause[]) => {
  const out = (cs ?? []).filter((c) => c.code || c.app || c.tenant || c.node || c.task);
  return out.length ? out : undefined;
};
/** "vt/vt-bk-pull · 이미지 잘못됨", "jay3 연결 대기" */
export function causeText(c: D.DFailureCause): string {
  const code = c.code ? (CAUSE_CODE[c.code] ?? c.code) : '';
  if (c.node && (!c.code || c.code === 'PEER_UNREACHABLE') && !c.app) return `${nodeName(c.node)} ${CAUSE_CODE.PEER_UNREACHABLE}`;
  const target = c.tenant && c.app ? `${c.tenant}/${c.app}` : (c.app ?? c.tenant ?? c.node ?? stepText(c.step));
  const task = c.task ? ` (${c.task})` : '';
  return code ? `${target}${task} · ${code}` : `${target}${task}`;
}
/** 원인이 가리키는 화면: 앱 상세, 아니면 기다리는 노드 */
export const causeLink = (c: D.DFailureCause) => (c.tenant && c.app ? appPath(c.tenant, c.app) : c.node ? `/c/nodes/${encodeURIComponent(c.node)}` : undefined);

/** 오류 사유(#845 뒤 sfcd reason 코드). 코드가 없는 이전 웹 서버면 가입 정보로 알 수 있는 것만 */
export function problemReason(n: { admitsWork?: boolean; reason?: string; failedSteps?: string[] }): string {
  switch (n.reason) {
    case 'MODULE_PASS_FAILED': {
      const steps = (n.failedSteps ?? []).map(stepText);
      return `${steps.length ? tr('{p0} 맞추기가 실패하고 있습니다', { p0: steps.join(' · ') }) : tr('이 노드의 sfcd가 맡은 일을 맞추지 못하고 있습니다')}. ${LOG_HINT}`;
    }
    case 'HOST_READ_FAILED':
      return tr('노드의 CPU·메모리를 읽지 못하고 있습니다');
    case 'UNKNOWN':
      return tr('사유를 보내지 않는 이전 버전 노드입니다. 노드를 업그레이드하면 사유가 보입니다');
  }
  if (n.admitsWork === false) return tr('작업을 받지 않는 노드라 준비됨으로 세지 않습니다');
  return tr('이 노드의 sfcd가 맡은 일(네트워크·인그레스·저장소 등)을 맞추지 못하고 있습니다. {LOG_HINT}', { LOG_HINT });
}

/** members(가입 정보) + node-summary(관측)를 합친다. 관측이 없으면 가입 정보만. */
export function mergeNodes(members: D.DMember[], summaries: D.DNodeSummary[]): V.NodeView[] {
  const sum = new Map(summaries.map((s) => [s.node, s]));
  const out: V.NodeView[] = members.map((m) => {
    const s = sum.get(m.id);
    const base = s ? fromSummary(s) : undefined;
    const memberPhase = PHASE_FROM_MEMBER[m.phase] ?? 'unknown';
    return {
      ...(base ?? { id: m.id, name: m.name || m.id, phase: memberPhase, voter: m.voter, leader: false }),
      id: m.id,
      name: m.name || base?.name || m.id,
      endpoint: m.endpoint,
      systemAddress: m.systemAddress || undefined,
      key: m.key,
      voter: m.voter,
      admitsWork: m.admitsWork,
      cordoned: m.cordoned ?? m.scheduling?.enabled,
      cordonReason: m.cordonReason || undefined,
      cordonedBy: m.cordonedBy || m.scheduling?.cordonedBy || undefined,
      cordonedAt: m.cordonedAt || m.scheduling?.cordonedAt || undefined,
      schedulingRevision: m.scheduling?.revision,
      joinRevision: m.joinRevision,
      drain: m.drain,
      identity: m.identity,
      identityRotatedAt: m.identityRotatedAt || undefined,
      revision: m.revision,
      pendingOperation: m.pendingOperation,
      join: m.join,
      // 가입 대기·격리·복귀·제거 중은 가입 정보가 우선(격리 중에는 작업을 받지 않아 관측은 오류로 온다)
      phase: MEMBER_FIRST.has(memberPhase) ? memberPhase : (base?.phase ?? memberPhase),
      retired: base?.retired || m.phase === 'retired' || m.phase === 'removed' || undefined,
    };
  });
  for (const s of summaries) if (!members.some((m) => m.id === s.node)) out.push(fromSummary(s));
  for (const n of out) {
    if (n.phase !== 'problem') continue;
    const s = sum.get(n.id);
    n.phaseReason = problemReason({ admitsWork: n.admitsWork ?? s?.admitsWork, reason: s?.reason, failedSteps: s?.failedSteps });
    n.failingSince = unix(s?.failingSince);
  }
  return out;
}

/** 노드 이름만 채운다(앱 셸). 요약 한 번이면 되어 구성원 목록은 읽지 않는다 */
export async function loadNodeNames(signal?: AbortSignal, tenant?: string): Promise<void> {
  const sums = await pagedRows<D.DNodeSummary>(`/nodes/summary${tenant ? tenantQ(tenant) : ''}`, signal);
  rememberNodeNames(sums.map(fromSummary));
}

/** tenant를 주면 그 테넌트 보기(관리자가 아닐 때). 가입 정보(/nodes)는 시스템 관리자만이라 그때는 요약 행만 쓴다 */
export async function nodesOverview(signal?: AbortSignal, tenant?: string): Promise<V.NodesOverview> {
  if (tenant) {
    const sums = await pagedRows<D.DNodeSummary>(`/nodes/summary${tenantQ(tenant)}`, signal);
    const nodes = sums.map(fromSummary);
    rememberNodeNames(nodes);
    return { nodes, revision: 0, asOf: new Date().toISOString() };
  }
  const [m, s] = await Promise.all([api.get<D.DMembersPage>('/nodes', signal), pagedRows<D.DNodeSummary>('/nodes/summary', signal).catch(() => [] as D.DNodeSummary[])]);
  const nodes = mergeNodes(arr(m.items), s);
  rememberNodeNames(nodes);
  return { nodes, voters: m.voters, quorum: m.quorum, revision: m.revision, asOf: m.asOf };
}

/** 새 배치 제외·되돌리기, 노드 이미지 캐시 정리 */
/** 노드 제거 (remove-node, #128). operation·epoch는 데몬 기본값을 쓴다 */
export const nodeRemovePath = (node: string) => `/nodes/${enc(node)}/remove`;
/** 격리·복귀 (#133). 본문은 {opId}면 되고 이미 그 상태면 409 unchanged */
export const nodeIsolatePath = (node: string, act: 'isolate' | 'restore') => `/nodes/${enc(node)}/${act}`;
/** 노드 제거 미리 보기 (REQ-52, 데몬 #335) */
export type NodeRemovePlan = {
  node: string;
  epoch: number;
  expected: number;
  removable: boolean;
  blockers: { code: string; detail?: string }[];
  votersBefore: number;
  votersAfter: number;
  quorumAfter: number;
  faultToleranceAfter: number;
  tasks: D.DNodePlanTask[];
  storage: { id: string; path: string; generation?: number; revision?: number; volumes: string[] | null; retained?: boolean; draining: boolean; closed: boolean }[];
  volumes: { tenant: string; app?: string; id: string; fixed: boolean; retained?: boolean; generation?: number; move?: unknown }[];
  activity?: { resources: number; flows: number; writers: number; leases: number; cdJobs: number };
  nativeClosed?: boolean;
  pendingOperation?: string;
};
const normRemovePlan = <T extends Partial<NodeRemovePlan>>(r: T) => ({ ...r, blockers: arr(r.blockers), tasks: arr(r.tasks), storage: arr(r.storage), volumes: arr(r.volumes) });
export const nodeRemovePlan = async (node: string, signal?: AbortSignal): Promise<NodeRemovePlan> => normRemovePlan(await api.get<NodeRemovePlan>(`/nodes/${enc(node)}/remove-plan`, signal)) as NodeRemovePlan;
/** 강제 제거 계획: remove-plan 모양 + operation·forceable·code·plan·probe */
export type NodeForceRemovePlan = NodeRemovePlan & { operation: string; forceable: boolean; code?: string; plan: string; probe?: { responding: boolean; startedAt?: string; finishedAt?: string } };
export const nodeCordonPath = (node: string, on: boolean) => `/nodes/${enc(node)}/${on ? 'cordon' : 'uncordon'}`;
export const nodeImagePrunePlan = async (node: string, signal?: AbortSignal) => {
  const r = await api.get<D.DNodeImagePrunePlan>(`/nodes/${enc(node)}/image-prune-plan`, signal);
  return { ...r, images: arr(r.images) };
};
export const nodeImagePrunePath = (node: string) => `/nodes/${enc(node)}/image-prune`;
/** 정리 진행 (데몬 #384). 웹에서 보낸 작업은 op-<opId> */
export const imagePrune = async (opId: string, signal?: AbortSignal) => {
  const r = await api.get<D.DImagePrune>(`/image-prunes/${enc(`op-${opId}`)}`, signal);
  return { ...r, images: arr(r.images), parts: arr(r.parts) };
};
export const invitationSummary = (node: string, signal?: AbortSignal) => api.get<D.DInvitationSummary>(`/nodes/${enc(node)}/invitation/summary`, signal);
export const invitationPath = (node: string) => `/nodes/${enc(node)}/invitation`;
export async function node(id: string, signal?: AbortSignal): Promise<V.NodeView> {
  const o = await nodesOverview(signal);
  const n = o.nodes.find((x) => x.id === id);
  if (!n) throw Object.assign(new Error(tr('노드를 찾지 못했습니다.')), { name: 'NotFound' });
  return n;
}

export function toTask(t: D.DTask): V.TaskView {
  const observed: V.TaskView['observed'] = t.observed === 'created' ? 'starting' : t.observed === 'missing' ? 'unknown' : t.observed;
  const health: V.TaskView['health'] = t.health === 'healthy' ? 'pass' : t.health === 'unhealthy' ? 'fail' : t.health === 'starting' ? 'starting' : 'none';
  return {
    id: `${t.tenant}/${t.app}/${t.service}/${t.instance}`,
    tenant: t.tenant,
    app: t.app,
    service: t.service,
    instance: t.instance,
    node: t.node,
    image: t.image,
    desired: t.desired,
    observed,
    health,
    generation: t.generation,
    restarts: t.restarts,
    exitCode: t.exitCode,
    startedAt: unix(t.startedAt),
    observedAt: unix(t.observedAt) ?? new Date(0).toISOString(),
    stale: !t.observedAt || Date.now() / 1000 - t.observedAt > STALE_SEC,
    lastCheck: t.lastCheck,
    ...(t.imageDigest ? { imageDigest: t.imageDigest } : {}),
    ...(t.imageLatest ? { imageLatest: t.imageLatest } : {}),
    ...(t.imageUpdate ? { imageUpdate: true } : {}),
    ...(t.imageSource ? { imageSource: t.imageSource } : {}),
  };
}

export const nodeTasks = async (id: string, tenant: string | undefined, signal?: AbortSignal) => page(await api.get<D.ListPage<D.DTask>>(`/nodes/${enc(id)}/tasks${q({ tenant })}`, signal), toTask);
const toRoot = (r: D.DStorageRoot): V.StorageRoot => ({ node: r.node, name: r.id, path: r.path, tenants: arr(r.tenants), draining: r.draining, revision: r.revision, generation: r.generation, allTenants: r.allTenants || undefined, capacityBytes: r.capacityBytes, isDefault: r.default || undefined, closed: r.closed, attested: r.attested, volumes: r.volumes });
export const nodeStorage = async (id: string, signal?: AbortSignal) =>
  page(await api.get<D.ListPage<D.DStorageRoot>>(`/nodes/${enc(id)}/storage`, signal), toRoot);

/** 저장 경로 공간과 노드가 마지막 검사에서 그 경로를 쓰지 못한 이유(05-section node-storage-space). problem이 있으면 크기는 0 */
export type StorageProblemCode = 'path-missing' | 'not-directory' | 'symlink' | 'permission-denied' | 'unsupported-filesystem' | 'identity-changed' | 'check-failed';
export interface StorageSpace {
  node: string;
  id: string;
  generation: number;
  total: number;
  free: number;
  available: number;
  observedIndex: number;
  problem?: { code: StorageProblemCode | string; at: number };
}
export const nodeStorageSpace = (node: string, id: string, signal?: AbortSignal) => api.get<StorageSpace>(`/nodes/${enc(node)}/storage/${enc(id)}/space`, signal);

/** 클러스터 전체 저장 경로(node-storage, 시스템 관리자만. 테넌트 관리자는 REQ-30 전까지 못 읽음) */
export const storageRoots = async (signal?: AbortSignal) =>
  page(await api.get<D.ListPage<D.DStorageRoot>>(`/storage`, signal), toRoot);
/** REQ-30·58: 이 테넌트가 쓸 수 있는 저장 경로(관리 권한, 보기만이면 403). 한 쪽 8개라 끝까지 읽는다 */
export const tenantStorage = async (t: string, signal?: AbortSignal) => {
  const p = await allPages<D.DTenantStorageRoot>(`/t/${enc(t)}/storage`, signal);
  return {
    ...p,
    items: p.items.map((r): V.StorageRoot => ({ node: r.node, name: r.id, path: r.root?.path ?? '', tenants: [t], draining: r.draining, revision: r.revision, generation: r.generation, volumes: r.volumes, allowed: r.allowed, isDefault: r.id === 'default' || undefined, archiveDefault: r.archiveDefault || undefined })),
  };
};
/** 새로 고를 수 있는 경로: 허용됐고 꺼내는 중이 아님 */
export const usableRoot = (r: V.StorageRoot) => !r.draining && r.allowed !== false;
const DISK_PURPOSE: Record<string, string> = { system: tr('시스템'), 'container-runtime': tr('컨테이너 이미지·실행'), 'storage-root': tr('Seafield Cluster 저장 경로') };
/** next를 따라 끝까지 읽는다(최대 20쪽). 예전 데몬처럼 배열이면 그대로 */
async function pagedRows<T>(path: string, signal?: AbortSignal): Promise<T[]> {
  const out: T[] = [];
  let after: string | undefined;
  for (let i = 0; i < 20; i++) {
    const sep = path.includes('?') ? '&' : '?';
    const r = await api.get<D.ListPage<T> | T[]>(after ? `${path}${sep}${new URLSearchParams({ after })}` : path, signal);
    if (Array.isArray(r)) return r;
    out.push(...arr(r.items));
    const next = (r as { next?: string }).next;
    if (!next || next === after) break;
    after = next;
  }
  return out;
}
/** 폴더 선택기: 노드 폴더 하나의 하위 폴더 이름만 한 단계(시스템 관리자). 503 unavailable = 그 노드가 못 답함(옛 빌드 포함) */
export interface DNodeDirs {
  dirs: { name: string; mounted?: boolean }[];
  next?: string;
  /** 폴더가 너무 커서 앞부분만 읽었다 */
  truncated?: boolean;
}
export async function nodeDirs(node: string, path: string, after?: string, signal?: AbortSignal): Promise<DNodeDirs> {
  const q = new URLSearchParams({ path, ...(after ? { after } : {}) });
  const r = await api.get<DNodeDirs>(`/nodes/${enc(node)}/dirs?${q}`, signal);
  return { ...r, dirs: r.dirs ?? [] };
}
export interface DEngineSettings {
  build: boolean;
  quiet: string;
  wait: string;
  logSize: number;
}
/** 노드 엔진 하나를 지금 읽은 값 (시스템 관리자). 압박 -1은 커널이 알려 주지 않음 */
/** 엔진이 컨테이너 하나의 로그 줄을 잠시 담아 두는 대기열 */
export interface DEngineLog {
  busy?: boolean;
  bytes: number;
  limit: number;
  first: number;
  last: number;
  acked: number;
  dropped: number;
}

export interface DNodeEngine {
  name: string;
  version: string;
  api: string;
  boot?: string;
  event: number;
  behind: number;
  gaps: number;
  settings: DEngineSettings;
  applied: DEngineSettings;
  restartNeeded?: boolean;
  fileUnread?: boolean;
  restartUnknown?: string;
  containers: { id: string; name: string; oomKills: number; lastOom?: number; cpu: number; memory: number; io: number; log?: DEngineLog }[];
  logSince?: number;
  logsUnknown?: boolean;
  logsFailed?: boolean;
  truncated?: boolean;
  images: number;
  volumes: number;
  networks: number;
  disk?: { images: number; containers: number; volumes: number; buildCache: number };
  diskFailed?: boolean;
  /** node.yaml의 SHA-256. 저장할 때 그대로 보낸다. 모든 노드가 바꾸기를 알 때만 온다 */
  fileDigest?: string;
}
export interface DEngineChange {
  action: 'save' | 'plan' | 'restart' | 'status';
  digest?: string;
  build?: boolean;
  quiet?: string;
  wait?: string;
  size?: string;
}
export interface DEngineChangeResult {
  code?: string;
  reason?: string;
  builds: number;
  sessions: number;
  restarting?: boolean;
}
export const changeNodeEngine = (node: string, body: DEngineChange) => api.post<DEngineChangeResult>(`/nodes/${enc(node)}/engine`, body);
export async function nodeEngine(node: string, disk: boolean, signal?: AbortSignal): Promise<DNodeEngine> {
  const r = await api.get<DNodeEngine>(`/nodes/${enc(node)}/engine${disk ? '?disk=1' : ''}`, signal);
  return { ...r, containers: r.containers ?? [] };
}
const tenantQ = (tenant?: string) => (tenant ? `?${new URLSearchParams({ tenant })}` : '');
/** 노드 장치 목록 (#689): 시스템 관리자가 tenant 없이 노드 하나를 물을 때 첫 페이지의 devices. 옛 데몬은 없음(undefined) */
export async function nodeDevices(id: string, signal?: AbortSignal): Promise<D.DNodeDevices | undefined> {
  const r = await api.get<(D.ListPage<D.DNodeDisk> & { devices?: D.DNodeDevices }) | D.DNodeDisk[]>(`/nodes/${enc(id)}/disks`, signal);
  if (Array.isArray(r) || !r.devices) return undefined;
  const fix = <T,>(x: T[] | null | undefined): T[] => x ?? [];
  return {
    ...r.devices,
    recorded: fix(r.devices.recorded),
    bundles: fix(r.devices.bundles).map((b) => ({ ...b, members: fix(b.members) })),
    disks: fix(r.devices.disks).map((d) => ({
      ...d,
      purposes: fix(d.purposes),
      parts: fix(d.parts).map((p) => ({ ...p, mounts: fix(p.mounts), purposes: fix(p.purposes), storageRoots: fix(p.storageRoots), holders: fix(p.holders).map((h) => ({ ...h, mounts: fix(h.mounts) })) })),
    })),
  };
}
export type DiskAction = Exclude<D.DDiskOp['action'], 'bundle' | 'unbundle' | 'replace-member'>;
/** 디스크 묶음 멤버: lvm은 미사용 디스크 {disk, serial|wwn, size} */
export interface BundleMember {
  disk: string;
  serial?: string;
  wwn?: string;
  size?: number;
}
/** fuse 구성원 (#819): 마운트된 파티션, 파일 시스템 UUID, 내줄 크기(64MiB 이상), mirror 사본 번호(1…, linear는 없음) */
export interface FuseMember {
  disk: string;
  part: string;
  uuid: string;
  bytes: number;
  /** mirror만 1…, linear는 보내지 않는다(sfcd는 linear에 copy가 있으면 invalid) */
  copy?: number;
}
/** 디스크 묶기 (#811, #819): lvm은 미사용 디스크를 지우고 묶어 ext4로 포맷·마운트. fuse는 마운트된 파티션에 조각 파일을 두고 묶는다(포맷 안 함) */
export const diskBundle = (
  node: string,
  body: { opId: string; name: string; mode: 'linear' | 'mirror'; mountPath?: string; label?: string } & ({ backend: 'lvm'; members: BundleMember[] } | { backend: 'fuse'; members: FuseMember[]; allocation: 'reserve' | 'grow' }),
) =>
  api.post<D.DDiskOp>(`/nodes/${enc(node)}/disk-bundles`, body);
/** 묶음 풀기(unbundle) · 미러 구성원 교체(replace-member) */
export const diskBundleAction = (node: string, name: string, action: 'unbundle' | 'replace-member', body: { opId: string; old?: BundleMember; new?: BundleMember }) =>
  api.post<D.DDiskOp>(`/nodes/${enc(node)}/disk-bundles/${enc(name)}/${action}`, body);
/** 디스크 작업 (#689 3단계): 시스템 관리자만. 같은 opId를 다시 보내면 처음 결과를 돌려준다 */
export const diskAction = (node: string, disk: string, action: DiskAction, body: { opId: string; part: string; serial?: string; wwn?: string; size?: number; tableId?: string; uuid?: string; mountPath?: string; label?: string; format?: boolean; subPath?: string }) =>
  api.post<D.DDiskOp>(`/nodes/${enc(node)}/disks/${enc(disk)}/${action}`, body);
/** 노드 방화벽 (node-firewall, 시스템 관리자). 응답은 늘 200이고 실패는 code로 온다 */
export const nodeFirewall = (node: string, signal?: AbortSignal) => api.get<D.DFirewallResult>(`/nodes/${enc(node)}/firewall`, signal);
/** 읽은 revision과 바꿀 것만(delta) 보낸다. 같은 opId를 다시 보내면 처음 결과 */
export const nodeFirewallChange = (node: string, body: { opId: string; revision: number } & D.DFirewallDelta) => api.post<D.DFirewallResult>(`/nodes/${enc(node)}/firewall`, body);
/** 변경 기록 최신부터 50건. before: 이 revision보다 앞 */
/** 백업 저장소 (backup-stores). tenant 없이: 시스템 관리자가 모두(경로·사용량 포함). tenant: 그 테넌트가 고를 수 있는 것만.
 *  변경은 POST /backup-stores {opId, revision, add? | set? | remove?} → 서명된 관리 변경(op) */
export const backupStores = (tenant?: string, signal?: AbortSignal) => api.get<D.DBackupStores>(`/backup-stores${q({ tenant })}`, signal);
export const BACKUP_STORES_PATH = '/backup-stores';
/** 클러스터 방화벽 (cluster-firewall, 시스템 관리자). 변경은 POST /firewall {opId, revision, add?, update?, delete?, policy?} → 서명된 관리 변경(op) */
export const clusterFirewall = (signal?: AbortSignal) => api.get<D.DClusterFirewall>('/firewall', signal);
export const CLUSTER_FIREWALL_PATH = '/firewall';
export const nodeFirewallLog = (node: string, before?: number, signal?: AbortSignal) => api.get<D.DFirewallResult>(`/nodes/${enc(node)}/firewall/log${q({ before })}`, signal);
/** 오래 걸리는 포맷(running)의 상태. 없으면 404 */
export const diskOperation = (node: string, opId: string, signal?: AbortSignal) => api.get<D.DDiskOp>(`/nodes/${enc(node)}/disk-operations/${enc(opId)}`, signal);
/** tenant를 빼면 클러스터 전체(시스템 관리자만, 아니면 403). 관리자가 아니면 그 테넌트의 볼륨 관리 권한으로 허용 저장 경로 디스크만 */
export async function nodeDisks(id: string, signal?: AbortSignal, tenant?: string): Promise<V.DiskView[]> {
  const rows = await pagedRows<D.DNodeDisk>(`/nodes/${enc(id)}/disks${tenantQ(tenant)}`, signal);
  return rows.map((d) => {
    const purposes = d.purposes?.length ? d.purposes : [d.purpose];
    const roots = d.storageRoots?.length ? d.storageRoots : d.storageRootID ? [d.storageRootID] : [];
    return {
      root: d.storageRootID ?? roots[0],
      roots,
      mount: d.mount,
      device: d.device || undefined,
      fs: d.fsType,
      purpose: purposes.map((p) => DISK_PURPOSE[p] ?? p).join(' · ') + (roots.length ? ` ${roots.join(', ')}` : ''),
      total: d.total,
      used: d.used,
      free: d.free,
      stale: d.stale || undefined,
    };
  });
}

/** 원장 세대. 데몬이 아직 주지 않으면 undefined */
export async function ledger(signal?: AbortSignal): Promise<{ epoch?: number; revision?: number }> {
  const r = await api.get<D.DMembersPage>('/nodes', signal);
  return { epoch: r.ledgerEpoch, revision: r.ledgerRevision };
}

export async function raft(signal?: AbortSignal): Promise<V.RaftView> {
  const r = await api.get<D.DRaftStatus>('/raft', signal);
  const servers = arr(r.servers);
  const voters = r.voters ?? servers.filter((s) => s.suffrage === 'voter').length;
  const quorumSize = r.quorum || Math.floor(voters / 2) + 1;
  return {
    quorum: !r.stale && !!r.leader && (r.quorumHeld ?? (r.respondingVoters === undefined || r.respondingVoters >= quorumSize)),
    responding: r.respondingVoters,
    observedBy: r.observedBy || undefined,
    leader: r.leader,
    term: r.term,
    commitIndex: r.commitIndex,
    configIndex: r.configurationIndex,
    voters,
    quorumSize,
    tolerate: Math.max(0, voters - quorumSize),
    snapshotIndex: r.lastSnapshotIndex,
    snapshotAt: unix(r.lastSnapshotAt),
    members: servers.map((s) => ({ node: s.node, voter: s.suffrage === 'voter', role: s.role, match: s.matchIndex, applied: s.appliedIndex, lag: s.lag, logBytes: s.logBytes, logEntries: s.logEntries, lastContactAt: unix(s.lastContactAt), stale: s.stale || undefined })),
    events: arr(r.elections).map((e) => ({ at: unix(e.at) ?? '', text: e.leader ? tr('임기 {term} 리더 {leader}{p2}', { term: e.term, leader: nodeLabel(e.leader), p2: e.reason ? ` · ${e.reason}` : '' }) : tr('임기 {term} 리더 없음 · 역할 바뀜 또는 리더 잃음{p2}', { term: e.term, p2: e.reason ? ` · ${e.reason}` : '' }) })),
  };
}

/** tenant를 빼면 클러스터 전체(시스템 관리자만). rtt·손실은 클러스터 전체 보기에서만 온다 */
export async function mesh(signal?: AbortSignal, tenant?: string): Promise<V.MeshLink[]> {
  return (await pagedRows<D.DMeshLink>(`/mesh${tenantQ(tenant)}`, signal)).map((l) => ({
    a: l.nodeA,
    b: l.nodeB,
    state: l.state === 'degraded' ? 'slow' : l.state,
    rttMs: l.state === 'pending' ? undefined : l.rttMillis,
    lossPct: l.state === 'pending' ? undefined : l.lossPercent,
    observedAt: unix(l.observedAt) ?? '',
    stale: l.stale || undefined,
    dialer: l.dialer === l.nodeA || l.dialer === l.nodeB ? l.dialer : undefined,
  }));
}

// ── 앱 ──
const IMAGE_FAILURE: Record<string, string> = {
  IMAGE_UNREACHABLE: tr('이미지 저장소에 닿지 못함'),
  IMAGE_NOT_FOUND: tr('이미지 없음'),
  IMAGE_UNTRUSTED: tr('신뢰 출처가 아닌 이미지'),
  IMAGE_DENIED: tr('이미지 받기 권한 없음'),
  IMAGE_SOURCE_REVOKED: tr('이미지 출처 신뢰가 풀림'),
  IMAGE_INVALID: tr('이미지 참조가 맞지 않음'),
};
/** 앱 상태 사유 한 줄(화면 설계 표시 기준): '대상 사유 · 노드'. 모르는 코드는 원인 대상만 보인다 */
export function healthReasonText(r?: D.DHealthReason): string | undefined {
  if (!r?.code) return undefined;
  const who = r.name ?? '';
  const p = who ? `${who} ` : '';
  const text: Record<string, string> = {
    REPLICAS_PARTIAL: tr('{p}일부 복제본만 동작', { p }),
    INGRESS_NOT_READY: tr('인그레스 {p0}받을 컨테이너 일부 준비 안 됨', { p0: who ? `${who} ` : '' }),
    TASK_FAILED: tr('{p}시작 실패{p1}', { p, p1: r.failure ? ` · ${IMAGE_FAILURE[r.failure] ?? tr('시작할 수 없음')}` : '' }),
    TASK_EXITED: tr('{p}종료 코드 {p1}', { p, p1: r.exit ?? '?' }),
    NOT_RUNNING: tr('{p}실행 안 됨', { p }),
    TASK_UNHEALTHY: tr('{p}상태 검사 실패', { p }),
    TASK_NOT_COMPLETED: tr('{p}아직 끝나지 않음', { p }),
    STEP_PENDING: tr('{p}적용 대기', { p }),
    STEP_REJECTED: tr('{p}적용 거절됨', { p }),
    NOT_OBSERVED: tr('{p}노드 보고 없음', { p }),
    APP_CHECK_FAILED: tr('앱 상태 검사 실패'),
    APP_CHECK_PENDING: tr('앱 상태 검사 대기'),
  };
  const base = text[r.code] ?? (who || undefined);
  if (!base) return undefined;
  return r.node ? `${base} · ${nodeName(r.node)}` : base;
}

/** 작업 조회의 실패 줄. 노드가 실패한 단계 줄은 화면 말로, 나머지는 sfcd 문장 그대로 */
export function failureLine(line: string): string {
  const m = /^server (\S+) fails on step (.+?): (.+)$/.exec(line);
  if (!m) return line;
  const why = m[3].startsWith('no code') ? tr('사유는 그 노드 로그에 있습니다') : m[3];
  return tr('{node}에서 {step} 단계 실패 · {why}', { node: nodeName(m[1]), step: m[2], why });
}
export type AppOpLines = { failures: string[]; waiting: string[] };
/** 진행 중인 작업의 Steps는 sfcd가 지금 기다리는 것을 적은 줄입니다 */
export const opLines = (d: { Status?: string; status?: string; Steps?: string[] | null; Failures?: string[] | null }): AppOpLines => {
  const st = d.Status ?? d.status;
  return { failures: d.Failures ?? [], waiting: st === 'pending' || st === 'running' ? (d.Steps ?? []) : [] };
};
export const appOpLines = async (tenant: string, app: string, operation: string, signal?: AbortSignal): Promise<AppOpLines> =>
  opLines(await api.get<Parameters<typeof opLines>[0]>(`/t/${enc(tenant)}/apps/${enc(app)}/operations/${enc(operation)}`, signal));

export function toApp(a: D.DAppView): V.AppView {
  const st = a.operation?.status ?? '';
  const running = st === 'pending' || st === 'running';
  const health: V.Health = running ? 'progressing' : a.health === 'healthy' ? 'healthy' : a.health === 'degraded' ? 'degraded' : a.health === 'unhealthy' ? 'unhealthy' : 'unknown';
  return {
    tenant: a.tenant,
    app: a.app,
    deployment: a.deployment,
    revision: a.revision,
    health,
    reason: health === 'degraded' || health === 'unhealthy' || health === 'unknown' ? healthReasonText(a.healthReason) : undefined,
    retiring: !!a.retiring,
    claims: a.claims,
    startTries: a.startTries,
    lastOp: a.operation?.id ? { id: a.operation.id, status: st, failed: !!a.operation.failed, at: unix(a.operation.completedAt), submitter: a.operation.submitter } : undefined,
    cd: a.cd ? { repository: a.cd.repository, branch: a.cd.branch, mode: a.cd.mode, paused: a.cd.paused, running: a.cd.running, sourceError: a.cd.sourceError, candidate: a.cd.candidate || undefined, candidateDigest: a.cd.candidateDigest || undefined } : undefined,
    observedAt: unix(a.observedAt),
  };
}

export async function dashboard(tenant: string | undefined, signal?: AbortSignal): Promise<V.DashboardView> {
  const [d, unknownOps] = await Promise.all([api.get<D.DDashboard>(`/dashboard${q({ tenant })}`, signal), opsList('unknown', signal).catch(() => [] as V.OpView[])]);
  const nodes = arr(d.nodes).map(fromSummary);
  rememberNodeNames(nodes);
  const apps = arr(d.apps).map(toApp).filter((a) => !a.retiring);
  const attention: V.AttentionItem[] = [
    ...apps.filter((a) => a.health === 'degraded' || a.health === 'unhealthy').map((a) => ({ kind: 'problem' as const, text: `${a.tenant}/${a.app} · ${a.health === 'unhealthy' ? tr('오류') : tr('일부 오류')}${a.reason ? ` · ${a.reason}` : ''}`, at: a.observedAt ?? d.asOf, link: appPath(a.tenant, a.app) })),
    ...nodes.filter((n) => n.disk && n.disk.used / n.disk.total >= 0.8).map((n) => ({ kind: 'disk' as const, text: tr('{id} 디스크 {p1}% 사용', { id: n.name ?? n.id, p1: Math.round((n.disk!.used / n.disk!.total) * 100) }), at: n.observedAt ?? d.asOf, link: `/c/nodes/${n.id}` })),
    ...nodes
      .filter((n) => n.phase === 'unknown' || n.phase === 'problem')
      .map((n) => {
        const c = n.phase === 'problem' ? n.failureCauses?.[0] : undefined;
        const more = (n.failureCauses?.length ?? 0) > 1 ? tr(' 외 {p0}건', { p0: n.failureCauses!.length - 1 }) : '';
        return { kind: 'problem' as const, text: `${n.name ?? n.id} ${n.phase === 'unknown' ? tr('연락 안 됨') : tr('오류')}${c ? ` · ${causeText(c)}${more}` : ''}`, at: n.observedAt ?? d.asOf, link: (c && causeLink(c)) || `/c/nodes/${n.id}` };
      }),
    ...unknownOps.map((o) => ({ kind: 'unknown-op' as const, text: tr('작업 {p0} · {action}{p2}', { p0: o.id.slice(0, 8), action: o.action, p2: o.target ? ` · ${nodeName(o.target)}` : '' }), at: o.submittedAt, link: `/system/ops?focus=${o.id}` })),
    ...apps.filter((a) => a.health === 'progressing').map((a) => ({ kind: 'progress' as const, text: `${a.app} · ${a.lastOp?.status ?? tr('진행 중')}`, at: a.observedAt ?? d.asOf, link: appPath(a.tenant, a.app) })),
  ];
  return { scope: tenant ? 'tenant' : 'cluster', nodes, apps, attention, asOf: d.asOf };
}

export const appPath = (tenant: string, app: string) => paths.app(tenant, app);
export const apps = async (tenant: string, signal?: AbortSignal) => {
  const p = page(await api.get<D.ListPage<D.DAppView>>(`/t/${enc(tenant)}/apps`, signal), toApp);
  return { ...p, items: p.items.filter((a) => !a.retiring) };
};
export async function app(tenant: string, name: string, signal?: AbortSignal): Promise<V.AppView> {
  const p = await apps(tenant, signal);
  const a = p.items.find((x) => x.app === name);
  if (!a) throw Object.assign(new Error(tr('이 앱이 없거나 볼 권한이 없습니다.')), { name: 'NotFound' });
  return a;
}
export const appTasks = async (tenant: string, name: string, signal?: AbortSignal) => page(await api.get<D.ListPage<D.DTask>>(`/t/${enc(tenant)}/apps/${enc(name)}/tasks`, signal), toTask);
export async function appSource(tenant: string, name: string, version = 0, signal?: AbortSignal): Promise<V.AppSource> {
  const s = await api.get<D.DAppSource>(`/t/${enc(tenant)}/apps/${enc(name)}/source${q({ version: version || undefined })}`, signal);
  return { version: s.version, yaml: s.yaml, digest: s.digest, submitter: s.submitter, operation: s.operation, acceptedAt: s.acceptedAt };
}
export const appRevisions = async (tenant: string, name: string, signal?: AbortSignal) =>
  page(await api.get<D.ListPage<D.DAppRevision>>(`/t/${enc(tenant)}/apps/${enc(name)}/revisions`, signal), (r): V.AppRevision => ({ version: r.version, digest: r.digest, submitter: r.submitter, operation: r.operation, status: r.status, at: unix(r.acceptedAt) ?? '' }));

/** 계획 diff 문자열(unified)을 줄로. 머리줄(---/+++/@@)은 뺀다. */
export function parseDiff(text: string): V.DiffLine[] {
  return text
    .replace(/\n$/, '')
    .split('\n')
    .filter((l) => !/^(---|\+\+\+|@@)/.test(l))
    .map((l) => (l.startsWith('+') ? { op: '+', text: l.slice(1) } : l.startsWith('-') ? { op: '-', text: l.slice(1) } : { op: ' ', text: l.startsWith(' ') ? l.slice(1) : l }));
}

export async function plan(tenant: string, yaml: string, deployment?: string, replaceAll?: boolean, prune?: boolean): Promise<V.PlanReply> {
  const p = await api.post<D.DAppPlan>(`/t/${enc(tenant)}/apps/plan`, { yaml, diff: true, ...(deployment ? { deployment } : {}), ...(replaceAll ? { replaceAll: true } : {}), ...(prune ? { prune: true } : {}) });
  const services = arr(p.services);
  return {
    app: p.app,
    digest: p.digest,
    length: p.length,
    services,
    counts: {
      add: services.filter((s) => s.change === 'add').length,
      change: services.filter((s) => s.change === 'update').length,
      keep: services.filter((s) => s.change === 'keep').length,
      remove: services.filter((s) => s.change === 'remove').length,
    },
    diff: p.diff ? parseDiff(p.diff) : [],
    changes: arr(p.changes).map((c) => ({ action: c.action, key: c.key, reason: c.reason || undefined, interruption: c.interruption || undefined })),
    waitingHosts: arr(p.waitingHosts),
    followsGit: p.followsGit || undefined,
    replacement: p.replacement?.required ? { all: p.replacement.all || undefined, blockedCode: p.replacement.blockedCode || undefined, blocker: p.replacement.blocker || undefined, waves: arr(p.replacement.waves).map((w) => ({ node: w.node, tasks: arr(w.tasks) })) } : undefined,
    ingressSlots: arr(p.ingressSlots).map((s) => ({ change: s.change, host: s.address.host, ports: arr(s.address.ports), path: s.address.path || '/', entries: arr(s.entries).map(toSlotEntry), before: arr(s.before).map(toSlotEntry), manual: !!s.manual })),
  };
}
const toSlotEntry = (e: D.DIngressSlotEntry): V.PlanIngressTarget => ({ id: e.id, off: !!e.off, weight: e.weight || undefined, kind: e.target.kind, tenant: e.target.tenant || undefined, name: e.target.name, service: e.target.service || undefined, port: e.target.port || undefined });

export const archived = async (tenant: string, signal?: AbortSignal) =>
  page(await api.get<D.ListPage<D.DArchived>>(`/t/${enc(tenant)}/archived`, signal), (a): V.ArchivedApp => ({ key: a.key, tenant: a.tenant, app: a.app, version: a.version, digest: a.digest, downBy: a.downBy, downAt: a.downAt, downOp: a.downOp, volumes: arr(a.volumes) }));
export const archivedSource = async (tenant: string, key: string, signal?: AbortSignal) => (await api.get<D.DArchived>(`/t/${enc(tenant)}/archived/${enc(key)}`, signal)).yaml ?? '';
export const purgeArchived = (tenant: string, key: string, confirm: string) => api.post<unknown>(`/t/${enc(tenant)}/archived/${enc(key)}/purge`, { confirm });

export const uploads = async (tenant: string, signal?: AbortSignal) =>
  page(await api.get<D.ListPage<D.DUpload>>(`/t/${enc(tenant)}/uploads`, signal), (u): V.UploadView => {
    const parts = Math.max(1, Math.ceil(u.length / (1 << 20)));
    return { id: u.id, app: u.app, deployment: u.deployment, parts, missing: arr(u.missing) };
  });

// ── 저장 경로(UI-14) · 테넌트 노드 한도(UI-16) ──
// 데몬이 sfcd payload(add/set-node-storage-policy/drain/remove-node-storage, set-node-quota)를 만든다.
export const storagePath = (node: string, id?: string) => `/nodes/${enc(node)}/storage${id ? `/${enc(id)}` : ''}`;
export const limitPath = (t: string, node: string) => `/t/${enc(t)}/limits/${enc(node)}`;

// ── 테넌트 · 사용자 ──
export async function tenantList(signal?: AbortSignal): Promise<V.TenantAccess[]> {
  const r = await api.get<D.ListPage<D.DTenantView> | D.DTenantView[]>('/tenants', signal);
  return Array.isArray(r) ? r : arr(r.items);
}
export interface TenantSummary {
  id: string;
  phase: string;
  enabled: boolean;
  members: number;
  nodes: number;
  apps: number;
  networks: number;
  volumes: number;
}
/** 테넌트별 개수. unsupported면 이 서버의 sfcd가 세지 않는다 */
export async function tenantSummaries(signal?: AbortSignal): Promise<{ items: TenantSummary[]; unsupported?: boolean }> {
  const r = await api.get<{ items: TenantSummary[] | null; unsupported?: boolean }>('/tenant-summaries', signal);
  return { unsupported: r.unsupported, items: arr(r.items) };
}
export const tenantMembers = async (t: string, signal?: AbortSignal) =>
  page(await api.get<D.ListPage<D.DTenantMember>>(`/tenants/${enc(t)}/members`, signal), (m): V.TenantMember => ({ user: m.user, username: m.username, role: m.role, enabled: m.enabled, revision: m.revision }));
export async function tenantRetirement(t: string, signal?: AbortSignal): Promise<V.TenantRetirement> {
  const r = await api.get<D.DTenantRetirement>(`/tenants/${enc(t)}/retirement`, signal);
  const ready = r.ready ?? (r.retiring && r.ownerCount > 0 && r.closedOwners >= r.ownerCount && r.remainingCount === 0);
  return { retiring: r.retiring, targetCount: r.targetCount, ownerCount: r.ownerCount, closedOwners: r.closedOwners, remainingCount: r.remainingCount, remaining: arr(r.remaining), operation: r.operation || undefined, revision: r.revision, phase: r.phase, ready };
}
/** 공유 자원 전체 (UI-A2): resources 한 쪽. 다음 쪽은 ?after= */
export const resourcesPage = async (t: string, after?: string, signal?: AbortSignal) => {
  const r = await api.get<D.ListPage<D.DResourceEntry>>(`/t/${enc(t)}/resources${q({ after })}`, signal);
  return { items: arr(r.items), next: r.next ?? '', revision: r.revision };
};
/** 가상 브릿지 (UI-5D): resources를 끝까지 읽어 bridge 행만. revision은 망 목록과 같은 resources revision */
export async function bridges(t: string, signal?: AbortSignal): Promise<{ items: V.BridgeView[]; revision: number }> {
  const out: V.BridgeView[] = [];
  let after: string | undefined;
  let revision = 0;
  for (let i = 0; i < 20; i++) {
    const r = await api.get<D.ListPage<D.DResourceEntry>>(`/t/${enc(t)}/resources${q({ after })}`, signal);
    revision = r.revision ?? revision;
    for (const e of arr(r.items)) if (e.bridge) out.push({ ...e.bridge, key: e.key, ports: arr(e.bridge.ports), approvals: arr(e.bridge.approvals) });
    if (!r.next || r.next === after) break;
    after = r.next;
  }
  return { items: out, revision };
}
/** 다른 테넌트가 브릿지를 받도록 연 망(bridge-inbound, 바뀌는 중 아님). 만들기 창의 잇는 망 고르기 (#728) */
export const bridgeEndpoints = async (t: string, peer: string, signal?: AbortSignal) =>
  arr((await api.get<{ tenant: string; items: { tenant: string; network: string }[] | null }>(`/t/${enc(t)}/bridge-endpoints?tenant=${enc(peer)}`, signal)).items);
export const bridgePath = (t: string, b?: { owner: string; name: string }) => `/t/${enc(t)}/bridges${b ? `/${enc(b.owner)}/${enc(b.name)}` : ''}`;
/** 노드 전체 한도를 정하지 않은 노드는 sfcd가 "모든 자원"(#607)을 아주 큰 값으로 보낸다. 그 값은 한도가 없다는 뜻이라 뺀다 */
const UNLIMITED_CPUS = 1e6;
const UNLIMITED_BYTES = 2 ** 50;
export const tenantLimits = async (t: string, signal?: AbortSignal) =>
  arr((await api.get<D.ListPage<D.DResourceEntry>>(`/t/${enc(t)}/resources`, signal)).items)
    .filter((e) => e.limit)
    .map((e) => {
      const l = { ...e.limit! };
      if (l.nodeCpus !== undefined && l.nodeCpus >= UNLIMITED_CPUS) delete l.nodeCpus;
      if (l.nodeMemoryBytes !== undefined && l.nodeMemoryBytes >= UNLIMITED_BYTES) delete l.nodeMemoryBytes;
      return l;
    }) as V.NodeLimit[];

/** 카드 줄 상태. GET /users/{u}(시스템 관리자)는 sfcd 기록 그대로 serial 전체·issuedAt Unix 초라 앞 4자·ISO로 맞춘다 (web-api 65) */
const recoveryOf = (r: D.DCredential['recovery']): V.UserCredential['recovery'] =>
  r ? { serialPrefix: (r.serialPrefix ?? r.serial ?? '').slice(0, 4), issuedAt: typeof r.issuedAt === 'number' ? new Date(r.issuedAt * 1000).toISOString() : r.issuedAt, failures: r.failures ?? 0, locked: !!r.locked } : undefined;
/** 시각: ISO 그대로, 숫자면 Unix 초(0 = 없음) */
const isoTime = (v?: string | number): string | undefined => (typeof v === 'number' ? (v > 0 ? new Date(v * 1000).toISOString() : undefined) : v || undefined);
/** 외부 도구용 비밀번호 줄 (#1356). 칸 이름이 Go 필드 모양(Purposes…)으로 와도 받는다 */
const compatOf = (c: D.DCredential): NonNullable<V.UserCredential['compat']> => {
  const g = c as unknown as Record<string, unknown>;
  const list = (v: unknown) => (Array.isArray(v) ? v.map(String) : []);
  const base = { purposes: list(c.purposes ?? g.Purposes), tenants: list(c.tenants ?? g.Tenants), cluster: !!(c.cluster ?? g.Cluster), readOnly: !!(c.readOnly ?? g.ReadOnly), revision: (c.revision ?? (g.Revision as number | undefined)) || undefined };
  if (c.method === 'compat-federation') {
    const f = (c.federation ?? g.Federation ?? {}) as NonNullable<D.DCredential['federation']>;
    return { ...base, federation: { issuer: f.issuer ?? '', audience: f.audience ?? '', claims: arr(f.claims).map((x) => ({ name: x.name, value: x.value, ...(x.prefix ? { prefix: true } : {}) })), keys: arr(f.keys).map((k) => ({ kid: k.kid, alg: k.alg })), maxAccessSeconds: f.maxAccessSeconds ?? 0 } };
  }
  if (c.method !== 'compat-token') return base;
  const format = (c.tokenFormat ?? g.TokenFormat) === 'pair' ? 'pair' : 'bearer';
  const reason = (c.disabledReason ?? g.DisabledReason) as string | undefined;
  return { ...base, token: { format, refreshExpiresAt: isoTime((c.refreshExpiresAt ?? g.RefreshExpiresAt) as string | number | undefined), ...(reason ? { disabledReason: reason } : {}), ...(c.disabledAt ?? g.DisabledAt ? { disabledAt: isoTime((c.disabledAt ?? g.DisabledAt) as string | number) } : {}) } };
};
const credKind = (m: string): V.UserCredential['kind'] => (m === 'private-key' ? 'key' : m === 'token' ? 'token' : m === 'recovery-card' ? 'card' : m === 'compat-password' || m === 'compat-token' || m === 'compat-federation' ? 'compat' : 'password');
export const toUser = (u: D.DUserRecord): V.UserRecord => ({
  id: u.id,
  username: u.username,
  enabled: u.enabled,
  systemAdmin: u.systemAdmin,
  revision: u.revision,
  accountRevision: u.accountRevision,
  invite: u.invite ?? undefined,
  credentials: arr(u.credentials).map((c) => ({ id: c.id, kind: credKind(c.method), publicKey: c.publicKey && /[1-9a-f]/i.test(c.publicKey) ? c.publicKey : undefined, enabled: c.enabled, label: c.label || undefined, createdAt: c.createdAt, createdBy: c.createdBy, lastUsedAt: c.lastUsedAt, expiresAt: isoTime(c.expiresAt), tail: c.tail, approvalKey: c.approvalKey, recovery: recoveryOf(c.recovery), ...(c.method === 'compat-password' || c.method === 'compat-token' || c.method === 'compat-federation' ? { compat: compatOf(c) } : {}) })),
});
/** 계정 지우기 계획 (web 데몬, #1389 확인 창). tombstones는 sfcd가 줄 때만 */
export interface DeletePlan {
  user: string;
  username: string;
  revision: number;
  code?: string;
  leftovers: { standalone: number; buildUploads: number; buildJobs: number; total: number };
  maxTombstones: number;
  tombstones?: number;
}
export const deletePlan = (u: string, signal?: AbortSignal) => api.get<DeletePlan>(`/users/${enc(u)}/delete-plan`, signal);
export const users = async (signal?: AbortSignal) => page(await api.get<D.ListPage<D.DUserRecord>>('/users', signal), toUser);
export const user = async (u: string, signal?: AbortSignal) => toUser(await api.get<D.DUserRecord>(`/users/${enc(u)}`, signal));
export async function myCredentials(signal?: AbortSignal): Promise<V.OwnCredentials> {
  const r = await api.get<D.DOwnCredentials>('/me/credentials', signal);
  return { userId: r.id, username: r.username, accountRevision: r.accountRevision ?? r.revision, clusterId: r.clusterId, primarySeen: r.primarySeen === true, credentials: toUser(r).credentials };
}

// ── 공유 자원 ──
/** TUN 망의 노드 쌍 연결 */
export const networkTunnels = async (t: string, name: string, signal?: AbortSignal) => arr((await api.get<{ items: D.DTunnelLink[] | null }>(`/t/${enc(t)}/networks/${enc(name)}/tunnels`, signal)).items);
export const tunnelReconnectPath = (t: string, name: string) => `/t/${enc(t)}/networks/${enc(name)}/tunnels/reconnect`;
/** 노드 화면용: 같은 동작(POST {opId}) */
export const nodeTunnelReconnectPath = (node: string, peer: string) => `/nodes/${enc(node)}/tunnels/${enc(peer)}/reconnect`;
/** 다시 연결 진행. operation = 'op-' + opId */
export const tunnelReconnect = (opId: string, signal?: AbortSignal) => api.get<D.DTunnelReconnect>(`/tunnel-reconnects/${enc(`op-${opId}`)}`, signal);
export const networks = async (t: string, signal?: AbortSignal) =>
  page(await api.get<D.ListPage<D.DResourceEntry>>(`/t/${enc(t)}/networks`, signal), (e): V.NetworkView => ({ key: e.key, name: e.network!.name, kind: e.network!.kind, cidr: e.network!.cidr, nodes: arr(e.network!.nodes), revision: e.network!.revision, dns: e.network!.dns && { ...e.network!.dns, zone: e.network!.dns.zone.replace(/\.$/, ''), upstreams: e.network!.dns.upstreams ?? undefined }, members: arr(e.network!.members).map((mb) => ({ node: mb.node, cidr: mb.cidr, draining: mb.draining, resolver: mb.resolver, dns: mb.dns && { state: mb.dns.state, ready: mb.dns.ready, resolvers: arr(mb.dns.resolvers) }, ...(mb.packetQueue ? { packetQueue: mb.packetQueue } : {}), phase: mb.change && mb.change.phase !== 'committed' && mb.change.phase !== 'cancelled' ? mb.change.phase : undefined })), toggles: arr(e.network!.toggles), apps: e.network!.apps, standalones: e.network!.standalones, ...(e.network!.packetQueue ? { packetQueue: e.network!.packetQueue } : {}) }));
export const networkPath = (t: string, name: string) => `/t/${enc(t)}/networks/${enc(name)}`;
export const networkChange = async (t: string, name: string, signal?: AbortSignal) => {
  const d = await api.get<D.DNetworkChange>(`${networkPath(t, name)}/change`, signal);
  return { ...d, members: arr(d.members), closure: arr(d.closure) };
};
const usersOf = async (path: string, signal?: AbortSignal) => {
  const d = await api.get<D.DResourceUsers>(path, signal);
  return { ...d, users: arr(d.users).map((u) => ({ ...u, selection: arr(u.selection) })) };
};
/** 망을 쓰는 앱 서비스·단독 컨테이너 */
export const networkUsers = (t: string, name: string, signal?: AbortSignal) => usersOf(`${networkPath(t, name)}/users`, signal);
/** 저장소를 붙인 앱 서비스·단독 컨테이너 */
export const volumeUsers = (t: string, name: string, app: string | undefined, signal?: AbortSignal) => usersOf(`${volumePath(t, name)}/users${app ? `?app=${enc(app)}` : ''}`, signal);
export interface VolumeMountRow {
  node: string;
  consumers: number;
  writable: boolean;
  state: 'attached' | 'detached' | 'no-answer' | 'unknown';
  error?: string;
}
/** 다른 노드에서 저장소를 쓰는 노드. 읽을 때마다 노드에 묻는다 */
export const volumeMounts = async (t: string, name: string, app: string | undefined, signal?: AbortSignal) => {
  const d = await api.get<{ nodes?: VolumeMountRow[]; unsupported?: boolean }>(`${volumePath(t, name)}/mounts${app ? `?app=${enc(app)}` : ''}`, signal);
  return { nodes: arr(d.nodes), unsupported: !!d.unsupported };
};
export const backupLimits = async (t: string, node: string, signal?: AbortSignal) => arr((await api.get<{ items: D.DBackupLimit[] }>(`/t/${enc(t)}/backup-limits?node=${enc(node)}`, signal)).items);
export const backupLimitPath = (t: string, node: string) => `/t/${enc(t)}/backup-limits/${enc(node)}`;
const toVolume = (v: D.DVolume): V.VolumeView => ({ key: v.key, name: v.name, kind: v.kind, node: v.node, storage: v.storage, app: v.app, consumers: v.consumers, capacityBytes: v.capacityBytes, usedBytes: v.usedBytes ?? undefined, usageObservedAt: v.usageObservedAt ? new Date(v.usageObservedAt).toISOString() : undefined, retain: v.retain, revision: v.revision, phase: v.phase, movePhase: v.movePhase, targetNode: v.targetNode, moveId: v.moveID, retained: arr(v.retained), writer: v.writer, archiveId: v.archiveID, archivePhase: v.archivePhase, mode: v.mode, shareRevision: v.shareRevision });
/** writer: 그 저장소 하나의 쓰는 주체만 묻는다(저장소 화면). 다른 줄의 writer는 비어 온다 */
export const volumes = async (t: string, signal?: AbortSignal, writer?: string) => page(await api.get<D.ListPage<D.DVolume>>(`/t/${enc(t)}/volumes${writer ? `?writer=${enc(writer)}` : ''}`, signal), toVolume);
export const routes = async (t: string, signal?: AbortSignal) => {
  const r = await api.get<D.DRoutesPage>(`/t/${enc(t)}/routes`, signal);
  return { items: arr(r.items).map((x) => ({ ...x, ports: arr(x.ports), approvals: arr(x.approvals) })), networksRevision: r.networksRevision };
};
export const routePath = (t: string, r?: { sourceTenant: string; id: string }) => `/t/${enc(t)}/routes${r ? `/${enc(r.sourceTenant)}/${enc(r.id)}` : ''}`;
/** 다른 테넌트가 연결 받는 쪽으로 연 망. 받는 쪽 망 고르기에 쓴다 */
export const routeEndpoints = async (t: string, dest: string, signal?: AbortSignal) =>
  arr((await api.get<{ items: { tenant: string; network: string; node: string; pool: string }[] | null }>(`/t/${enc(t)}/route-endpoints?tenant=${enc(dest)}`, signal)).items);
/** 데이터 저장소 하나의 끝점. 같은 이름이 여러 앱에 있으면 app을 함께 준다(409 ambiguous) */
export const volumePath = (t: string, name: string) => `/t/${enc(t)}/volumes/${enc(name)}`;
export const volumeDetail = async (t: string, name: string, app: string | undefined, signal?: AbortSignal) => {
  const d = await api.get<D.DVolumeDetail>(`${volumePath(t, name)}${app ? `?app=${enc(app)}` : ''}`, signal);
  const iso = (t: number | string) => (typeof t === 'number' ? new Date(t * 1000).toISOString() : t);
  return { volume: toVolume(d.volume), backups: arr(d.backups).map((b) => ({ ...b, createdAt: iso(b.createdAt) })), restores: arr(d.restores), archives: arr(d.archives), archiveReady: d.archiveReady !== false };
};
/** 내린 앱 저장소 보관(#920). 보관 하나의 끝점 */
export const volumeArchivePath = (t: string, name: string, id: string) => `${volumePath(t, name)}/archives/${enc(id)}`;
/** 옮기기 계획(UI-64). node를 주면 데몬이 지금 앱 정의에 새 노드를 적는다 */
export const volumeMovePlan = async (t: string, name: string, body: { app?: string; node: string }) => {
  const p = await api.post<D.DVolumeMovePlan>(`${volumePath(t, name)}/move-plan`, body);
  return { ...p, services: arr(p.services) };
};
/** 보관함 하나: 테넌트 보관함(/t/{t}/vault) 또는 클러스터 보관함(/vault, 시스템 관리자, 웹 계약 대기). root는 최상위 묶음 ID */
export interface VaultScope {
  base: string;
  root: string;
  cluster: boolean;
}
export const tenantVault = (t: string): VaultScope => ({ base: `/t/${enc(t)}/vault`, root: t, cluster: false });
export const CLUSTER_VAULT: VaultScope = { base: '/vault', root: 'cluster', cluster: true };
export const vault = (t: string, signal?: AbortSignal, after = '') => vaultList(tenantVault(t), signal, after);
/** 보관함 목록 행 하나 */
export const toSecretView = (v: D.DVault): V.SecretView => ({
  realm: v.realm,
  path: v.path,
  kind: v.kind,
  profile: v.profile,
  keys: arr(v.keys),
  group: v.group,
  revision: v.revision,
  id: v.id ?? '',
  parent: v.parent ?? '',
  status: v.status ?? 'active',
  acl: { users: arr(v.acl?.users), services: arr(v.acl?.services), denyUsers: arr(v.acl?.denyUsers), denyServices: arr(v.acl?.denyServices) },
  protected: !!v.protected,
  pendingWrite: v.pendingWrite || undefined,
  maxApprovalAge: v.maxApprovalAge || undefined,
});
/** 보관함 목록. 클러스터 보관함은 initialized(false면 아직 없음)와 root(최상위 묶음 ID)가 붙는다. 최상위 묶음 행은 parent가 "" */
export const vaultList = async (scope: VaultScope, signal?: AbortSignal, after = '') => {
  const r = await api.get<D.ListPage<D.DVault> & { initialized?: boolean; root?: string }>(`${scope.base}${after ? `?after=${enc(after)}` : ''}`, signal);
  return {
    ...page(r, toSecretView),
    initialized: r.initialized,
    root: r.root || undefined,
  };
};
/** 그 객체(묶음이면 아래 비밀값 포함)에서 비밀값을 받는 앱 서비스 */
export const vaultUsages = async (scope: VaultScope, id: string, signal?: AbortSignal): Promise<V.VaultUsage[]> =>
  arr((await api.get<{ items: D.DVaultUsage[] | null }>(`${scope.base}/usages${q({ id })}`, signal)).items).map((u) => ({ ...u, secrets: arr(u.secrets), standalone: u.standalone || undefined }));
export const lifecyclePath = (t: string, name?: string) => `/t/${enc(t)}/lifecycles${name ? `/${enc(name)}` : ''}`;
/** 36-ui-90-91 저장 때와 같은 검사(문법 · import 없음 · default export). 웹이 직접 돌린다 */
export const lifecycleCheck = (t: string, source: string) =>
  api.post<{ ok: boolean; diagnostics: { line: number; column: number; message: string }[] | null }>(`/t/${enc(t)}/lifecycles/check`, { source });
export type LifecyclePhase = 'startup' | 'readiness' | 'liveness' | 'shutdown';
export interface LifecycleTrialResult {
  status: 'pass' | 'fail' | 'unknown';
  reason?: string;
  node?: string;
  instance?: string;
  durationMS: number;
  console: string;
  consoleTruncated?: boolean;
}
/** 저장 전 시험 실행(lifecycle-trial): 실행 중 Task 하나에 한 번 돌리고 결과만 받는다. 기록하지 않고 결과에 따른 동작도 없다 */
export const lifecycleTrial = (t: string, body: { source: string; app: string; service: string; instance?: string; phase: LifecyclePhase; parameters?: Record<string, string> }) =>
  api.post<LifecycleTrialResult>(`/t/${enc(t)}/lifecycles/trial`, body);
const toLifecycle = (l: D.DLifecycle): V.LifecycleView => ({ ...l, versions: arr(l.versions) });
/** 상태 검사 스크립트(이름별로 묶인 버전)와 정책 요약 */
export const lifecycleScripts = async (t: string, signal?: AbortSignal) => {
  const r = await api.get<D.DLifecycleScripts>(`/t/${enc(t)}/lifecycle-scripts`, signal);
  return { items: arr(r.items).map(toLifecycle).sort((a, b) => a.name.localeCompare(b.name)), policy: r.policy };
};
export const lifecycleDetail = async (t: string, name: string, revision: number | undefined, signal?: AbortSignal) => {
  const d = await api.get<D.DLifecycleDetail>(`${lifecyclePath(t, name)}${revision ? `?revision=${revision}` : ''}`, signal);
  return { ...d, script: toLifecycle(d.script), usedBy: d.usedBy ?? undefined };
};
export type LifecyclePolicyView = Omit<D.DLifecyclePolicy, 'execution'> & { execution: Omit<D.DLifecyclePolicy['execution'], 'capabilities'> & { capabilities: string[] } };
export const lifecyclePolicy = async (t: string, signal?: AbortSignal): Promise<{ configured: boolean; policy: LifecyclePolicyView }> => {
  const r = await api.get<{ configured: boolean; policy: D.DLifecyclePolicy }>(`/t/${enc(t)}/lifecycle-policy`, signal);
  const p = r.policy;
  return { configured: r.configured, policy: { ...p, execution: { ...p.execution, capabilities: arr(p.execution.capabilities) } } };
};
const toRegistry = (r: D.DRegistry): V.RegistryView => ({
    id: r.id,
    tenants: r.tenants,
    name: r.name,
    endpoint: r.endpoint,
    repositories: r.repositories,
    active: r.active,
    revision: r.revision,
    node: r.node,
    address: r.address,
    certificateID: r.certificateID,
    volume: r.volume,
    // 데몬은 false를 빼고 보낸다(omitempty). 정의가 있는 행(status)이면 없음 = false
    enabled: r.status ? !!r.enabled : r.enabled,
    deleted: r.status ? !!r.deleted : r.deleted,
    status: r.status,
    observedAt: r.observedAt,
    limits: r.limits,
    maintenance: r.maintenance,
    ingressDefaults: r.ingressDefaults,
    cluster: r.cluster || undefined,
    disabled: r.disabled || undefined,
  });
/** 테넌트 저장소 목록. 클러스터 저장소(cluster) 행이 먼저 온다. sourcesRevision = PATCH registry-sources의 expected */
export const registries = async (t: string, signal?: AbortSignal) => {
  const r = await api.get<D.ListPage<D.DRegistry> & { sourcesRevision?: number }>(`/t/${enc(t)}/registries`, signal);
  return { ...page(r, toRegistry), sourcesRevision: r.sourcesRevision ?? 0 };
};
/** 클러스터 내장 저장소 (시스템 관리자, #1146/#1148) */
export const clusterRegistries = async (signal?: AbortSignal) => page(await api.get<D.ListPage<D.DRegistry>>('/cluster/registries', signal), toRegistry);
export const clusterRegistryPath = (id: string) => `/cluster/registries/${enc(id)}`;
/** 노드별 이미지 합치기(05-section image-merge, #1198). on은 켠 노드 이름(정렬), revision은 set-image-merge의 Expected */
export const imageMerge = async (signal?: AbortSignal) => {
  const r = await api.get<{ revision: number; on: string[] | null }>('/image-merge', signal);
  return { revision: r.revision, on: arr(r.on) };
};
/** 클러스터 이미지 저장소 blob(05-section cluster-images, #1231). digest 순 500개씩, next를 after로 */
export interface ClusterImageBlob {
  digest: string;
  size: number;
  refs: number;
  /** 참조가 0이 된 때(Unix ms) */
  unreferenced?: number;
  /** 폐기 예정(Unix ms) */
  discardAt?: number;
}
export const clusterImages = async (node: string, after?: string, signal?: AbortSignal) => {
  const r = await api.get<{ node: string; code: string; merging: boolean; items: ClusterImageBlob[] | null; next?: string; count: number; unreferenced: number; storedBytes: number; savedBytes: number; reservedBytes: number }>(`/cluster/images${q({ node, after: after || undefined })}`, signal);
  return { ...r, items: arr(r.items), next: r.next || undefined };
};
/** 즉시 폐기(op 아님): 참조 0인 blob을 유예 없이 지운다. digests를 비우면 폐기 대기 전부 */
export const discardClusterImages = (node: string, digests?: string[]) => api.post<{ node: string; blobs: number; bytes: number }>('/cluster/images/discard', { node, ...(digests?.length ? { digests } : {}) });
export const imageMergePath = (node: string) => `/nodes/${enc(node)}/image-merge`;
export const clusterRegistryVolume = (id: string, signal?: AbortSignal) => api.get<D.DClusterRegistryVolume>(`${clusterRegistryPath(id)}/volume`, signal);
/** 테넌트가 클러스터 저장소를 끄고 켠다. ref = builtin/<id> 또는 external/<id> */
export const registrySourcesPath = (t: string) => `/t/${enc(t)}/registry-sources`;
export const registryPath = (t: string, id: string) => `/t/${enc(t)}/registries/${enc(id)}`;
export const imageTrustPath = (t: string) => `/t/${enc(t)}/image-trust`;
export const imageTrust = async (t: string, signal?: AbortSignal) => {
  const r = await api.get<D.DImageTrust>(imageTrustPath(t), signal);
  const uses = (u: D.DTrustUse[] | null) => arr(u).map((x) => ({ ...x, rules: arr(x.rules) }));
  return { ...r, rules: arr(r.rules).map((x) => ({ ...x, uses: uses(x.uses) })), uses: uses(r.uses), untrusted: uses(r.untrusted) };
};
export type ImageTrust = Awaited<ReturnType<typeof imageTrust>>;
export type TrustRule = ImageTrust['rules'][number];
export type TrustUse = ImageTrust['uses'][number];
type PlainRule = { registry: string; repository: string };
const ruleKey = (r: PlainRule) => `${r.registry}/${r.repository}`;
/** 신뢰 출처 바꾸기는 바뀐 규칙만 보낸다(PATCH {add, remove, expected}). before → next 차이 */
export const trustDelta = (before: PlainRule[], next: PlainRule[]) => {
  const had = new Set(before.map(ruleKey));
  const has = new Set(next.map(ruleKey));
  const pick = (r: PlainRule) => ({ registry: r.registry, repository: r.repository });
  return { add: next.filter((r) => !had.has(ruleKey(r))).map(pick), remove: before.filter((r) => !has.has(ruleKey(r))).map(pick) };
};
/** 이 규칙들을 빼면 신뢰를 잃는 곳 */
export const imageTrustPreview = async (t: string, remove: PlainRule[]) =>
  arr((await api.post<{ affected: D.DTrustUse[] | null }>(`${imageTrustPath(t)}/preview`, { remove })).affected);
export const images = async (t: string, signal?: AbortSignal) => page(await api.get<D.ListPage<V.ImageView>>(`/t/${enc(t)}/images`, signal), (x) => x);

// ── 작업 기록 ──
const toApproval = (a: D.DGroupApproval): V.GroupApproval => ({ realm: a.realm, group: a.group, services: arr(a.services), state: a.state });
export const toOp = (o: D.DOp): V.OpView => ({ ...o, errorCode: o.refusal || o.errorCode, target: o.target ?? '', approvals: o.approvals ? o.approvals.map(toApproval) : undefined });

// ── 묶음 승인 (UI-72) ──
const unixIso = (t?: number) => (t ? new Date(t * 1000).toISOString() : undefined);
/** 내 배포가 기다리는 묶음 승인 */
export const pendingApprovals = async (t: string, signal?: AbortSignal): Promise<V.PendingApproval[]> =>
  arr((await api.get<{ items: D.DPendingApproval[] | null }>(`/t/${enc(t)}/vault/approvals`, signal)).items).map((a) => ({
    ...toApproval(a),
    opId: a.opId,
    kind: a.kind === 'build' ? 'build' : a.kind === 'registry-bind' ? 'registry-bind' : a.kind === 'standalone' ? 'standalone' : 'deploy',
    app: a.app ?? '',
    standalone: a.standalone,
    context: a.context,
    build: a.build,
    source: a.source,
    node: a.node,
    updatedAt: a.updatedAt,
  }));
/** 이미 승인된 묶음 사용(철회가 끝난 것은 빠진다, 데몬 #298). collection은 철회의 expected */
export const grantedApprovals = async (t: string, signal?: AbortSignal, app = '', after = '') => {
  const r = await api.get<{ items: D.DGrantedApproval[] | null; next?: string; total?: number; collection: number }>(`/t/${enc(t)}/vault/approvals/granted${q({ app: app || undefined, after: after || undefined })}`, signal);
  return {
    items: arr(r.items).map((g): V.GrantedApproval => ({ ...g, services: arr(g.services), nodes: arr(g.nodes), approvedAt: unixIso(g.approvedAt) ?? '', expiresAt: unixIso(g.expiresAt), revoking: !!g.revoking })),
    next: r.next ?? '',
    total: r.total,
    collection: r.collection,
  };
};
export const deployApprovePath = (t: string, opId: string) => `/t/${enc(t)}/apps/deploy/${enc(opId)}/approve`;
/** 빌드 비밀값 묶음 승인(#226) */
export const buildApprovePath = (t: string, opId: string) => `/t/${enc(t)}/build-approvals/${enc(opId)}/approve`;
export const cdApprovalsPath = (t: string, app: string) => `/t/${enc(t)}/apps/${enc(app)}/cd/approvals`;
/** 자동 배포 상태(UI-40~43, 데몬 #83). CD 앱이 아니면 404 not-cd */
export const cdPath = (t: string, app: string) => `/t/${enc(t)}/apps/${enc(app)}/cd`;
/** 영구 단독 컨테이너의 자동 배포(web-api 35, #1160). 앱 CD와 같은 동작이고 정책·override·local은 없다 */
export const standaloneCdPath = (t: string, name: string) => `/t/${enc(t)}/standalone/${enc(name)}/cd`;
/** base = cdPath 또는 standaloneCdPath */
export const cdStateAt = async (base: string, signal?: AbortSignal) => {
  const r = await api.get<{ cd: D.DCdState }>(base, signal);
  return { ...r.cd, overridePaths: arr(r.cd.overridePaths).map((p) => arr(p)) };
};
export const appCd = (t: string, app: string, signal?: AbortSignal) => cdStateAt(cdPath(t, app), signal);
const pathQ = (path: string[]) => path.map((x) => `path=${encodeURIComponent(x)}`).join('&');
/** 연결하기 전 Git 읽기 확인. 노드가 한 번 읽고 아무것도 바꾸지 않는다. */
export interface CdProbe {
  commit: string;
  size: number;
  node?: string;
}
export const cdProbe = (t: string, app: string, b: { repository: string; branch: string; path: string; credential?: string }) => api.post<CdProbe>(`${cdPath(t, app)}/probe`, b);
/** 후보·실행 이력(최신 순) */
export const cdHistoryAt = async (base: string, signal?: AbortSignal) => page(await api.get<D.ListPage<D.DCdHistory>>(`${base}/history`, signal), (x) => x);
export const cdHistory = (t: string, app: string, signal?: AbortSignal) => cdHistoryAt(cdPath(t, app), signal);
/** 필드의 Git 값·지금 값. 비밀값은 secrets에 selector만 */
export const cdValues = (t: string, app: string, path: string[], signal?: AbortSignal) => api.get<D.DCdValues>(`${cdPath(t, app)}/values?${pathQ(path)}`, signal);
/** 실행 중 → 후보 변경점 */
export const cdChanges = (t: string, app: string, signal?: AbortSignal) => cdChangesAt(cdPath(t, app), signal);
export const cdChangesAt = async (base: string, signal?: AbortSignal) => {
  const r = await api.get<D.DCdChanges>(`${base}/changes`, signal);
  return { ...r, services: arr(r.services).map((x) => ({ ...x, fields: arr(x.fields) })), added: arr(r.added), removed: arr(r.removed) };
};
export const cdField = (t: string, app: string, path: string[], signal?: AbortSignal) =>
  api.get<D.DCdField>(`${cdPath(t, app)}/field?${path.map((x) => `path=${encodeURIComponent(x)}`).join('&')}`, signal);
/** 자동 배포 후보가 기다리는 묶음 승인(CD를 등록한 사람만 읽음, 아니면 403) */
/** 웹이 더한 서비스 · 후보 승인·반려 · 승인 담당 */
export const cdLocal = async (t: string, app: string, signal?: AbortSignal) => {
  const r = await api.get<D.DCdLocal>(`${cdPath(t, app)}/local`, signal);
  return { ...r, services: arr(r.services), gitServices: arr(r.gitServices), conflicts: arr(r.conflicts) };
};
export const cdApproversAt = async (base: string, signal?: AbortSignal) => arr((await api.get<{ approvers: string[] | null }>(`${base}/approvers`, signal)).approvers);
export const cdApprovers = (t: string, app: string, signal?: AbortSignal) => cdApproversAt(cdPath(t, app), signal);
export const cdApprovals = async (t: string, app: string, candidate: string, signal?: AbortSignal) =>
  arr((await api.get<{ app: string; approvals: D.DGroupApproval[] | null }>(`${cdApprovalsPath(t, app)}${q({ candidate })}`, signal)).approvals).map(toApproval);
/** 앱·단독 컨테이너 '기록' 탭(web-api 04 #1137): 누가 하든 그 대상에 한 일, 최신순. base = /t/{t}/apps/{app} 또는 /t/{t}/standalone/{name} */
export const historyOps = async (base: string, cursor?: string, signal?: AbortSignal) => {
  const r = await api.get<{ items: D.DHistoryOp[] | null; next?: string }>(`${base}/ops${q({ limit: 50, cursor })}`, signal);
  return { items: arr(r.items), next: r.next || undefined };
};
export const appBasePath = (t: string, app: string) => `/t/${enc(t)}/apps/${enc(app)}`;
export const standaloneBasePath = (t: string, name: string) => `/t/${enc(t)}/standalone/${enc(name)}`;
export async function opsList(state?: string, signal?: AbortSignal, children = false): Promise<V.OpView[]> {
  const r = await api.get<D.ListPage<D.DOp> | { items: D.DOp[] }>(`/ops${q({ state, children: children ? 1 : undefined })}`, signal);
  return arr(r.items).map(toOp);
}

// ── 알림 ──
export const toNotification = (n: D.DNotification): V.NotificationView => ({
  id: n.id,
  kind: n.kind,
  severity: n.severity === 'error' || n.severity === 'warning' ? n.severity : 'info',
  tenant: n.tenant || undefined,
  title: n.title,
  text: n.body ?? '',
  at: n.createdAt,
  read: !!n.readAt && !n.readAt.startsWith('0001-'),
  link: n.link || undefined,
  todo: n.action,
});
export async function notifications(signal?: AbortSignal, unreadOnly = false, limit = 100) {
  const r = await api.get<{ items: D.DNotification[] | null; unread: number }>(`/notifications${q({ unread: unreadOnly ? 1 : undefined, limit })}`, signal);
  return { items: arr(r.items).map(toNotification), unread: r.unread };
}
export const markNotificationRead = (id: string) => api.post<null>(`/notifications/${enc(id)}/read`);
export const markAllNotificationsRead = () => api.post<null>('/notifications/read-all');
/** 알림을 바로 지운다(확인 여부 무관). 원본은 바뀌지 않는다 */
export const deleteNotification = (id: string) => api.del<null>(`/notifications/${enc(id)}`);
/** 확인한 알림을 모두 지운다 */
export const deleteReadNotifications = () => api.post<{ deleted: number }>('/notifications/delete-read');
export const notifyPrefs = (signal?: AbortSignal) => api.get<{ prefs: D.DNotifyPrefs; kinds?: string[] }>('/notify-prefs', signal);
export const putNotifyPrefs = (prefs: D.DNotifyPrefs) => api.put<{ prefs: D.DNotifyPrefs }>('/notify-prefs', { prefs });

// ── 웹 앱 설정 · 설정 변경 기록 ──
export const webSettings = (signal?: AbortSignal) => api.get<D.DSettingsReply>('/system/settings', signal);
/** 웹 데이터 되살리기가 대기 중인지만 (앱 셸의 띠) */
export const restorePending = (signal?: AbortSignal) => api.get<Pick<D.DSettingsReply, 'info'>>('/system/settings?only=restore', signal).then((r) => !!r.info.restorePending);
/** 공급자 진단 로그 (UI-C1). 시스템 관리자만(아니면 403), 로그가 없는 빌드는 409 not-supported */
export const providerLogState = (signal?: AbortSignal) => api.get<D.DProviderLogState>('/diag/provider-log/state', signal);
export const providerLogEnable = () => api.post<D.DProviderLogEnable>('/diag/provider-log/enable');
export const providerLogDisable = () => api.post<D.DProviderLogState>('/diag/provider-log/disable');
/** tail: 가장 새 n개, after: 그 seq 다음부터(page.next). 항목은 늘 오래된 것부터 */
export const providerLogEntries = async (p: { tail?: number; after?: number; limit?: number }, signal?: AbortSignal) => {
  const r = await api.get<D.DProviderLogPage>(`/diag/provider-log${q(p)}`, signal);
  return { ...r, page: { ...r.page, entries: arr(r.page?.entries) } };
};
export const providerLogDownloadUrl = apiUrl('/diag/provider-log/download');
export const putWebSettings = (settings: D.DWebSettings) => api.put<D.DSettingsReply>('/system/settings', { settings });
export const sealStatus = (signal?: AbortSignal) => api.get<D.DSealStatus>('/system/seal', signal);
export const resetSeal = () => api.post<D.DSealStatus>('/system/seal/reset', { confirm: 'reset' });
export const cancelRestore = () => api.del<null>('/system/restore');
export async function auditLog(tenant: string | undefined, before: string | undefined, signal?: AbortSignal) {
  const r = await api.get<{ items: D.DAudit[] | null; next?: string }>(`/audit${q({ tenant, before, limit: 100 })}`, signal);
  return { items: arr(r.items), next: r.next ?? '' };
}

/** GET /users/{username} */
export const nodeCliPolicy = (signal?: AbortSignal) =>
  api.get<{ revision: number; disable_node_cli_operation: boolean }>('/node-cli-policy', signal).then((p) => ({ revision: p.revision, disableNodeCliOperation: p.disable_node_cli_operation }));
export const rawUser = (u: string, signal?: AbortSignal) => api.get<D.DUserRecord>(`/users/${enc(u)}`, signal);
const hexBytes = (h?: string) => (h ? (h.match(/../g) ?? []).map((x) => parseInt(x, 16)) : undefined);
/** 있는 계정의 put-user는 계정 자체의 칸(Username·Enabled·SystemAdmin)만 보낸다.
 * 로그인 수단은 add-credential·disable-credential, 동작 범위는 PATCH …/scope로 바꾼다. expected는 계정 revision */
export function putUserPayload(u: { id: string; username: string; enabled: boolean; systemAdmin: boolean }, patch: { Enabled?: boolean; SystemAdmin?: boolean }) {
  return { ID: u.id, Username: u.username, Enabled: patch.Enabled ?? u.enabled, SystemAdmin: patch.SystemAdmin ?? u.systemAdmin };
}

// ── 터미널 결과 ──
/** 끊긴 터미널: exec 상태를 읽는다. 같은 opId로 다시 연결해도 다시 실행하지 않는다. */
export async function execResult(opId: string) {
  const r = await api.post<{ op: D.DOp; exec?: { receipt?: import('./streams').ExecReceiptView; running?: boolean; observedAt?: string } }>(`/ops/${enc(opId)}/result`);
  return { op: toOp(r.op), exec: r.exec };
}

// ── 그래프 편집기 배치 좌표 (웹 bbolt) ──
export type GraphLayout = { v: 1; pos: Record<string, { x: number; y: number }> };
export async function appLayout(tenant: string, app: string, deployment: string, signal?: AbortSignal): Promise<GraphLayout | undefined> {
  const r = await api.get<{ layout: GraphLayout | null }>(`/t/${enc(tenant)}/apps/${enc(app)}/layout${q({ deployment })}`, signal);
  return r.layout && r.layout.v === 1 ? r.layout : undefined;
}
export const putAppLayout = (tenant: string, app: string, deployment: string, layout: GraphLayout) =>
  api.put<null>(`/t/${enc(tenant)}/apps/${enc(app)}/layout${q({ deployment })}`, { layout });

// ── 단독 컨테이너 (REQ-29, UI-3E·3F) ──
export const toStandalone = (t: string, x: D.DStandalone): V.StandaloneView => ({
  ...x,
  tenant: t,
  ownerName: x.ownerName || x.owner,
  state: x.state === 'created' ? 'starting' : x.state === 'missing' ? 'unknown' : x.state,
  expiresAt: unix(x.expiresAt),
  disconnectedAt: unix(x.disconnectedAt),
  endedAt: unix(x.endedAt),
  createdAt: unix(x.createdAt),
  observedAt: unix(x.observedAt),
  importedFrom: x.importedFrom && { ...x.importedFrom, at: unix(x.importedFrom.at) },
});
/** all: 다른 사람의 임시 컨테이너까지(테넌트 관리자·시스템 관리자) */
export const standaloneList = async (t: string, all: boolean, signal?: AbortSignal) =>
  page(await api.get<D.ListPage<D.DStandalone>>(`/t/${enc(t)}/standalone${q({ all: all ? 1 : undefined })}`, signal), (x) => toStandalone(t, x));
/** 테넌트의 모든 컨테이너: 단독 먼저, 그다음 볼 수 있는 앱의 작업 (web-api 35). all은 standaloneList와 같은 뜻 */
export const containersAll = async (t: string, all: boolean, signal?: AbortSignal) => {
  const r = await api.get<{ items?: D.DContainerRow[] | null; truncated?: boolean; asOf?: string }>(`/t/${enc(t)}/containers${q({ all: all ? 1 : undefined })}`, signal);
  return { items: arr(r.items).map((x) => ({ ...x, routes: x.routes ?? 0, restarts: x.restarts ?? 0 })), truncated: !!r.truncated, asOf: r.asOf };
};
export const standaloneGet = async (t: string, name: string, signal?: AbortSignal) => toStandalone(t, (await api.get<{ item: D.DStandalone }>(`/t/${enc(t)}/standalone/${enc(name)}`, signal)).item);
export async function standalonePlan(t: string, yaml: string): Promise<V.StandalonePlanView> {
  // 데몬 계약은 { yaml }만 받는다(모르는 필드는 400 bad-request). 줄 차이는 changes의 before/after로 만든다.
  const p = await api.post<D.DStandalonePlan>(`/t/${enc(t)}/standalone/plan`, { yaml });
  return {
    name: p.name,
    revision: p.revision,
    create: p.create,
    recreate: p.recreate,
    limits: p.limits,
    changes: arr(p.changes).map((c) => ({ field: c.field, change: c.before === undefined || c.before === null ? 'add' : c.after === undefined || c.after === null ? 'remove' : 'update' })),
    impact: arr(p.impact).map((i) => ({ kind: i.kind, name: i.target, level: i.blocking ? 'block' : 'info', text: i.code && !i.detail.includes(i.code) ? `${i.detail} (${i.code})` : i.detail })),
    diff: p.diff ? parseDiff(p.diff) : changeLines(arr(p.changes)),
  };
}
const shown = (v: unknown) => (typeof v === 'string' ? v : JSON.stringify(v));
/** 바뀌는 필드를 줄 차이로: 이전 값은 -, 새 값은 + */
export function changeLines(changes: { field: string; before?: unknown; after?: unknown }[]): V.DiffLine[] {
  const out: V.DiffLine[] = [];
  for (const c of changes) {
    if (c.before !== undefined && c.before !== null) out.push({ op: '-', text: `${c.field}: ${shown(c.before)}` });
    if (c.after !== undefined && c.after !== null) out.push({ op: '+', text: `${c.field}: ${shown(c.after)}` });
  }
  return out;
}
/** 단독 컨테이너를 컨테이너 상세(로그·자원·프로세스·터미널)가 여는 모양으로 */
export const standaloneTask = (s: V.StandaloneView): V.TaskView => ({
  id: `${s.tenant}/standalone/${s.name}`,
  tenant: s.tenant,
  app: '',
  service: s.name,
  instance: '1',
  node: s.node,
  image: s.image,
  desired: s.state === 'exited' ? 'stopped' : 'running',
  observed: s.state === 'pending' ? 'starting' : s.state === 'removed' ? 'exited' : s.state,
  health: 'none',
  generation: s.revision,
  restarts: s.restarts,
  exitCode: s.exitCode,
  observedAt: s.observedAt ?? new Date(0).toISOString(),
  stale: !s.observedAt,
  standalone: s.name,
});

/** 이미지 참조 확인(REQ-31 image-resolve). 서버 기능이 없으면 404/501 */
export const resolveImage = (t: string, ref: string) => api.post<V.ImageResolveView>(`/t/${enc(t)}/images/resolve`, { ref });

// ── 저장소 이미지와 정리 (UI-84·8A, sfcd 실제 계약 #242) ──
const unixMs = (v: string | number) => (typeof v === 'string' ? Date.parse(v) : v < 1e12 ? v * 1000 : v);
const isDigest = (s: string) => /^sha256:[0-9a-f]{64}$/.test(s);
/** 한 쪽(8행). repository 없이 부르면 repositories, 있으면 그 저장소의 items */
export const registryCatalog = async (t: string, id: string, opts: { external?: boolean; repository?: string; after?: string; refresh?: boolean } = {}, signal?: AbortSignal) => {
  const p = await api.get<D.DCatalogPage>(
    `${registryPath(t, id)}/images${q({ external: opts.external ? 1 : undefined, repository: opts.repository, after: opts.after, refresh: opts.refresh ? 1 : undefined })}`,
    signal,
  );
  return { ...p, repositories: arr(p.repositories), items: arr(p.items), next: p.next ?? '' };
};
/** 이 화면의 이미지 한 개: 같은 저장소·같은 digest의 행을 묶는다(태그 여럿) */
export interface RegistryImage {
  registry: string;
  external: boolean;
  repository: string;
  digest: string;
  tags: string[];
  /** imageBytes */
  bytes: number;
  manifestBytes: number;
  mediaType: string;
  /** Unix ms. sfcd가 모르면(외부 저장소 등) 없음 */
  pushedAt?: number;
}
const groupRows = (id: string, external: boolean, rows: D.DCatalogRow[]): RegistryImage[] => {
  const by = new Map<string, RegistryImage>();
  for (const r of rows) {
    const k = `${r.repository}@${r.digest}`;
    const cur = by.get(k) ?? { registry: id, external, repository: r.repository, digest: r.digest, tags: [], bytes: r.imageBytes, manifestBytes: r.manifestBytes, mediaType: r.mediaType, pushedAt: r.uploadedAt ? Date.parse(r.uploadedAt) : undefined };
    if (!isDigest(r.reference) && !cur.tags.includes(r.reference)) cur.tags.push(r.reference);
    if (r.uploadedAt && !cur.pushedAt) cur.pushedAt = Date.parse(r.uploadedAt);
    by.set(k, cur);
  }
  return [...by.values()];
};
/** 동시에 n개까지 */
async function pool<T, R>(xs: T[], n: number, f: (x: T) => Promise<R>): Promise<R[]> {
  const out: R[] = new Array(xs.length);
  let i = 0;
  await Promise.all(
    Array.from({ length: Math.min(n, xs.length) }, async () => {
      while (i < xs.length) {
        const k = i++;
        out[k] = await f(xs[k]);
      }
    }),
  );
  return out;
}
/** 저장소마다 이어 받을 쪽 수 상한(쪽마다 8행). 넘으면 truncated */
const PAGE_CAP = 60;
/**
 * 저장소 이름을 끝까지 받고, 저장소마다 이미지 쪽을 끝까지 이어 받는다. 데몬이 같은 쪽을 10분 동안 기억하므로 다시 읽기는 싸다.
 * code가 있으면 목록을 못 읽은 것이고 행이 없다.
 */
export const registryImagesAll = async (t: string, id: string, opts: { external?: boolean; refresh?: boolean } = {}, signal?: AbortSignal) => {
  const ext = !!opts.external;
  const first = await registryCatalog(t, id, { external: ext, refresh: opts.refresh }, signal);
  const repos = [...first.repositories];
  let next = first.next;
  let truncated = false;
  for (let i = 0; next && !first.code; i++) {
    if (i >= PAGE_CAP) {
      truncated = true;
      break;
    }
    const p = await registryCatalog(t, id, { external: ext, after: next }, signal);
    repos.push(...p.repositories);
    next = p.next;
  }
  let cachedAt = first.cachedAt;
  let live = first.live;
  const repoCodes: Record<string, string> = {};
  const rows = first.code
    ? []
    : (
        await pool(repos, 4, async (repository) => {
          const out: D.DCatalogRow[] = [];
          let after = '';
          for (let i = 0; ; i++) {
            if (i >= PAGE_CAP) {
              truncated = true;
              break;
            }
            const p = await registryCatalog(t, id, { external: ext, repository, after: after || undefined, refresh: opts.refresh }, signal);
            if (p.code) {
              repoCodes[repository] = p.code;
              break;
            }
            if (p.cachedAt < cachedAt) cachedAt = p.cachedAt;
            live = live || p.live;
            out.push(...p.items);
            if (!p.next) break;
            after = p.next;
          }
          return out;
        })
      ).flat();
  return { kind: first.kind, id, external: ext, authority: first.authority, code: first.code, live, repositories: repos, items: groupRows(id, ext, rows), truncated, repoCodes, asOf: first.asOf, cachedAt };
};
export type RegistryImagePage = Awaited<ReturnType<typeof registryImagesAll>>;
/** 한 번에 32개까지라 나눠 묻는다. 응답은 요청 순서 그대로 */
export const imageUsage = async (t: string, refs: string[]) =>
  (
    await pool(
      Array.from({ length: Math.ceil(refs.length / 32) }, (_, i) => refs.slice(i * 32, i * 32 + 32)),
      3,
      async (part) => arr((await api.post<{ items: D.DImageUse[] | null }>(`/t/${enc(t)}/image-usage`, { refs: part })).items),
    )
  )
    .flat()
    .map((u) => ({ ref: u.ref, rows: arr(u.rows), truncated: !!u.truncated, archived: arr(u.archived) }));
export type ImageUse = Awaited<ReturnType<typeof imageUsage>>[number];
/** 삭제·GC·정리 작업의 실제 진행. 웹 작업 ID는 web-<opId> */
export const maintenancePath = (t: string, opId: string) => `/t/${enc(t)}/registry-maintenance/${enc(`web-${opId}`)}`;
export const maintenanceStatus = (t: string, opId: string, signal?: AbortSignal) => api.get<D.DMaintenanceStatus>(maintenancePath(t, opId), signal);
export const prunePreview = async (t: string, id: string, body: { external?: boolean; part: 'items' | 'retained'; conditions: D.DPruneConditions; preview?: string; after?: string }) => {
  const p = await api.post<D.DPrunePage>(`${registryPath(t, id)}/prune/preview`, body);
  return { ...p, rows: arr(p.rows), retainedRows: arr(p.retainedRows), next: p.next ?? '' };
};
export type PrunePage = Awaited<ReturnType<typeof prunePreview>>;
export const pruneResults = async (t: string, opId: string, after?: string, signal?: AbortSignal) => {
  const p = await api.get<D.DPrunePage>(`${maintenancePath(t, opId)}/items${q({ after })}`, signal);
  return { ...p, rows: arr(p.rows), retainedRows: arr(p.retainedRows), next: p.next ?? '' };
};

// ── 외부 저장소 (UI-83, sfcd 실제 계약 #232) ──
/** t ''는 클러스터 외부 저장소(/cluster/external-registries, 시스템 관리자, #1198). 본문·응답은 테넌트 경로와 같다 */
export const externalRegistryPath = (t: string, id?: string) => `${t ? `/t/${enc(t)}` : '/cluster'}/external-registries${id ? `/${enc(id)}` : ''}`;
/** 목록은 한 번에 다 온다(데몬이 끝까지 읽음) */
export const externalRegistries = async (t: string, signal?: AbortSignal) => {
  const p = await api.get<D.ListPage<D.DExternalRegistry>>(externalRegistryPath(t), signal);
  return {
    items: arr(p.items).map((r) => ({ ...r, repository: r.repository || '**', pulls: arr(r.pulls).map((x) => ({ ...x, completedAt: unixMs(x.completedAt), reportedAt: unixMs(x.reportedAt) })) })),
    revision: p.revision ?? 0,
    asOf: p.asOf ?? '',
  };
};
export type ExternalRegistry = Awaited<ReturnType<typeof externalRegistries>>['items'][number];
/** 이 정의로 로그인해 받는 이미지를 쓰는 곳(image-usages). 한 쪽씩 */
export const externalRegistryUsers = async (t: string, id: string, after?: string, signal?: AbortSignal) => {
  const p = await api.get<{ items: D.DExternalRegistryUse[] | null; next?: string }>(`${externalRegistryPath(t, id)}/users${q({ after: after || undefined })}`, signal);
  return { items: arr(p.items), next: p.next || undefined };
};
/** 연결된 노드가 대신 로그인해 본다. 연결된 노드가 없으면 409 not-bound */
export const testExternalRegistry = async (t: string, id: string, image?: string) => {
  const r = await api.post<D.DLoginTest>(`${externalRegistryPath(t, id)}/test`, image ? { image } : {});
  return { ...r, at: unixMs(r.at) ?? Date.now() };
};
export type LoginTest = Awaited<ReturnType<typeof testExternalRegistry>>;
export const externalBindApprovePath = (t: string, source: string, opId: string) => `${externalRegistryPath(t, source)}/bind/${enc(opId)}/approve`;

// ── 이미지 빌드 ──
const allPages = async <T>(path: string, signal?: AbortSignal) => {
  const items: T[] = [];
  let after = '';
  let first: D.ListPage<T> | undefined;
  for (let i = 0; i < 50; i++) {
    const p = await api.get<D.ListPage<T>>(`${path}${path.includes('?') ? q({ after }).replace('?', '&') : q({ after })}`, signal);
    first ??= p;
    items.push(...arr(p.items));
    if (!p.next) break;
    after = p.next;
  }
  return { items, revision: first?.revision ?? 0, asOf: first?.asOf ?? '' };
};
export const buildPath = (t: string, rest = '') => `/t/${enc(t)}${rest}`;
export const contextPath = (t: string, id: string, rest = '') => `/t/${enc(t)}/build-contexts/${enc(id)}${rest}`;
export const buildPolicy = async (t: string, signal?: AbortSignal) => {
  const p = await api.get<D.DBuildPolicy>(buildPath(t, '/build-policy'), signal);
  return { ...p, nodes: arr(p.nodes), platforms: arr(p.platforms), cleanup: p.cleanup ?? { highWaterPercent: 0, unusedDays: 0 } };
};
export type BuildPolicy = Awaited<ReturnType<typeof buildPolicy>>;
const isoMs = (v?: string) => (v ? Date.parse(v) : undefined);
const buildRow = (b: D.DBuild) => ({ ...b, label: `b${b.number}`, createdAt: isoMs(b.createdAt), closedAt: isoMs(b.closedAt), cancel: !!b.cancel });
export type Build = ReturnType<typeof buildRow>;
const versionRow = (v: D.DBuildVersion) => ({ ...v, at: isoMs(v.at) });
export type BuildVersion = ReturnType<typeof versionRow>;
export const buildContexts = async (t: string, signal?: AbortSignal) => {
  const p = await allPages<D.DBuildContext>(buildPath(t, '/build-contexts'), signal);
  return {
    ...p,
    items: p.items.map((c) => ({
      ...c,
      args: c.args ?? {},
      secrets: arr(c.secrets),
      tags: arr(c.tags),
      platforms: arr(c.platforms),
      versions: arr(c.versions).map(versionRow),
      gitCheck: c.gitCheck && { ...c.gitCheck, at: isoMs(c.gitCheck.at) },
      lastBuild: c.lastBuild && buildRow(c.lastBuild),
    })),
  };
};
export type BuildContext = Awaited<ReturnType<typeof buildContexts>>['items'][number];
export const builds = async (t: string, context?: string, signal?: AbortSignal) => {
  const p = await allPages<D.DBuild>(buildPath(t, `/builds${q({ context })}`), signal);
  return { ...p, items: p.items.map(buildRow) };
};
/** 초안(version 0)과 보존 버전 트리를 한 모양으로: 파일만, 폴더 행은 뺀다. dockerfile은 경로 */
export const buildTree = async (t: string, id: string, version?: number, signal?: AbortSignal) => {
  const p = await api.get<D.DBuildTree>(contextPath(t, id, `/tree${q({ version: version || undefined })}`), signal);
  const files = arr(p.entries)
    .filter((e) => !e.directory)
    .map((e) => ({ path: e.path, bytes: e.bytes, executable: e.executable, digest: e.digest }));
  const draft = !p.version;
  return { version: p.version, draft, revision: 'revision' in p ? p.revision : 0, initialized: 'initialized' in p ? p.initialized : true, files, dockerfile: p.dockerfile };
};
export type BuildTree = Awaited<ReturnType<typeof buildTree>>;
export const buildFilePath = (t: string, id: string, path: string, version?: number) => contextPath(t, id, `/file${q({ version: version || undefined, path })}`);
/** 컨텍스트 파일 내용. limits.fileReadBytes보다 크면 413 */
export const buildFileText = (t: string, id: string, path: string, version?: number, signal?: AbortSignal) => api.text(buildFilePath(t, id, path, version), signal);
export const verifyBuildContext = async (t: string, id: string) => {
  const p = await api.post<D.DBuildVerify>(contextPath(t, id, '/verify'), {});
  return { ...p, baseSources: arr(p.baseSources) };
};
/** 바이트 한 쪽. after는 앞 쪽의 next(불투명). after가 'tail'이면 마지막 한 쪽 */
export const buildLog = (t: string, id: string, after?: string, signal?: AbortSignal) =>
  api.get<D.DBuildLog>(buildPath(t, `/builds/${enc(id)}/log${after === 'tail' ? '?tail=1' : q({ after: after || undefined })}`), signal);
export type BuildLog = D.DBuildLog;
const usageRow = (u: D.DBuildCacheUsage) => ({ ...u, observedAt: isoMs(u.observedAt), lastAttemptAt: isoMs(u.lastAttemptAt), kinds: arr(u.kinds) });
export const buildCache = async (t: string, signal?: AbortSignal) => {
  const p = await api.get<D.DBuildCache>(buildPath(t, '/build-cache'), signal);
  return {
    ...p,
    cleanup: p.cleanup ?? { highWaterPercent: 0, unusedDays: 0 },
    nodes: arr(p.nodes),
    caches: arr(p.caches).map((c) => ({ ...c, usage: c.usage && usageRow(c.usage) })),
    cleaning: arr(p.cleaning).map((c) => ({ ...c, acceptedAt: isoMs(c.acceptedAt), closedAt: isoMs(c.closedAt), filter: { ...c.filter, ids: arr(c.filter?.ids) } })),
  };
};
export type BuildCache = Awaited<ReturnType<typeof buildCache>>;
export type BuildCacheScope = BuildCache['caches'][number];
export type BuildCleaning = BuildCache['cleaning'][number];
export const buildCacheEntries = async (t: string, node: string, cache: string, after?: string, signal?: AbortSignal) => {
  const p = await api.get<D.DBuildCacheEntries>(buildPath(t, `/build-cache/entries${q({ node, cache, after: after || undefined })}`), signal);
  return { ...p, observedAt: isoMs(p.observedAt), entries: arr(p.entries).map((e) => ({ ...e, createdAt: isoMs(e.createdAt), lastUsedAt: isoMs(e.lastUsedAt) })) };
};
export type BuildCacheEntries = Awaited<ReturnType<typeof buildCacheEntries>>;
export type BuildCacheEntry = BuildCacheEntries['entries'][number];

// ── 컨테이너 상세와 옮기기 전 검사 ──

/** 앱 Task는 /t/{t}/apps/{app}/task?service=&instance=, 단독 컨테이너는 /t/{t}/standalone/{name}/task */
export interface TaskRef {
  tenant: string;
  app: string;
  service: string;
  instance: string;
  standalone?: string;
}
const taskBase = (r: TaskRef, sub = '') => (r.standalone ? `/t/${enc(r.tenant)}/standalone/${enc(r.standalone)}/task${sub}` : `/t/${enc(r.tenant)}/apps/${enc(r.app)}/task${sub}`);
const taskSel = (r: TaskRef) => (r.standalone ? {} : { service: r.service, instance: r.instance });
export const taskDetail = (r: TaskRef, signal?: AbortSignal) => api.get<D.DTaskDetail>(`${taskBase(r)}${q(taskSel(r))}`, signal);
export const taskHistory = (r: TaskRef, limit = 0, signal?: AbortSignal) => api.get<D.DTaskHistory>(`${taskBase(r, '/history')}${q({ ...taskSel(r), limit: limit || undefined })}`, signal);
export const taskLogs = (r: TaskRef, cursor?: string, limit = 200, signal?: AbortSignal) => api.get<D.DTaskLogPage>(`${taskBase(r, '/logs')}${q({ ...taskSel(r), cursor, limit })}`, signal);
export const taskStats = async (r: TaskRef, signal?: AbortSignal) => arr((await api.get<{ items?: D.DTaskStats[] }>(`${taskBase(r, '/stats')}${q(taskSel(r))}`, signal)).items);
export const restartTaskPath = (tenant: string, app: string) => `/t/${enc(tenant)}/apps/${enc(app)}/task/restart`;
export const relocationCheck = (tenant: string, app: string, service: string, node: string, signal?: AbortSignal) => api.get<D.DRelocationCheck>(`/t/${enc(tenant)}/apps/${enc(app)}/relocation-check${q({ service, node })}`, signal);
/** 컨테이너 상세 화면 주소 */
export const containerPath = (tenant: string, app: string, service: string, instance: string) => `${appPath(tenant, app)}/c/${enc(service)}/${enc(instance)}`;
/** container-observe 로그 단발 읽기. tail은 줄 수, since는 Unix 초 */
export const observeLogs = (r: TaskRef, p: { tail?: number; since?: number; until?: number }) =>
  api.post<D.DObserveLogs>(r.standalone ? `/t/${enc(r.tenant)}/standalone/${enc(r.standalone)}/observe` : `/t/${enc(r.tenant)}/apps/${enc(r.app)}/observe`, { ...(r.standalone ? {} : { service: r.service, instance: r.instance }), kind: 'logs', ...p });
/** 로그 지우기(#761): 앱이나 단독 하나, 앱이면 service·key(작업 키)로 좁힌다 */
export interface LogsSelection {
  app?: string;
  standalone?: string;
  service?: string;
  key?: string;
}
/** 모든 멤버 노드에 바로 보내는 요청(opId·op 없음). 다시 보내도 같은 요청이다 */
export const clearLogs = (tenant: string, s: LogsSelection) => api.post<D.DLogsClear>(`/t/${enc(tenant)}/logs/clear`, s);
/** 노드별 보관소가 지닌 로그 목록(지워진 컨테이너 포함, 줄 내용 없음) */
export const storedLogs = (tenant: string, s: LogsSelection & { node?: string }, signal?: AbortSignal) => api.get<D.DStoredLogs>(`/t/${enc(tenant)}/logs/stored${q({ ...s })}`, signal);

// ── 이미지 올리기·레이어 보기·태그 추가 (UI-88·89) ──
const regBase = (t: string, id: string) => `/t/${enc(t)}/registries/${enc(id)}`;
export const imageManifest = (t: string, id: string, repository: string, ref: string, platform?: string, signal?: AbortSignal) => api.get<D.DImageManifest>(`${regBase(t, id)}/images/manifest${q({ repository, ref, platform })}`, signal);
export const layerFiles = (t: string, id: string, repository: string, digest: string, signal?: AbortSignal) => api.get<D.DLayerFiles>(`${regBase(t, id)}/images/layer${q({ repository, digest })}`, signal);
export const addImageTag = (t: string, id: string, body: { repository: string; digest: string; tag: string; overwrite?: boolean }) => api.post<{ repository: string; tag: string; digest: string }>(`${regBase(t, id)}/images/tag`, body);
export const uploadsPath = (t: string, id: string) => `${regBase(t, id)}/uploads`;
export const imageUploads = async (t: string, id: string, signal?: AbortSignal) => arr((await api.get<{ items?: D.DImageUpload[] }>(uploadsPath(t, id), signal)).items);
export const imageUpload = (t: string, id: string, uid: string, signal?: AbortSignal) => api.get<D.DImageUpload>(`${uploadsPath(t, id)}/${enc(uid)}`, signal);
export const startImageUpload = (t: string, id: string, fileName: string, bytes: number) => api.post<D.DImageUpload>(uploadsPath(t, id), { fileName, bytes });
export const putUploadChunk = (t: string, id: string, uid: string, n: number, blob: Blob) => api.raw<{ received: number; missing: number[] }>('PUT', `${uploadsPath(t, id)}/${enc(uid)}/chunks/${n}`, blob);
export const inspectUpload = (t: string, id: string, uid: string) => api.post<unknown>(`${uploadsPath(t, id)}/${enc(uid)}/inspect`, {});
export const pushUpload = (t: string, id: string, uid: string, body: { item: number; repository: string; tag: string; overwrite?: boolean }) => api.post<D.DImageUpload>(`${uploadsPath(t, id)}/${enc(uid)}/push`, body);
export const deleteUpload = (t: string, id: string, uid: string) => api.del<unknown>(`${uploadsPath(t, id)}/${enc(uid)}`);

// ── 웹 데이터 자동 백업 ──
/** account는 계정 이름(#119), accountId는 첫 로그인 뒤 채워짐(#122). 비면 위임할 때 이름으로 찾는다 */
export type AutoBackupView = Omit<D.DAutoBackup, 'account'> & { account?: { id: string; username: string } };
export const autoBackup = async (signal?: AbortSignal): Promise<AutoBackupView> => {
  const r = await api.get<D.DAutoBackup>('/system/auto-backup', signal);
  const { accountId, ...rest } = r;
  return { ...rest, account: typeof r.account === 'string' ? { id: accountId ?? '', username: r.account } : r.account };
};
/** 폴더 위임(file-grants)은 user ID를 받는다. 계정 이름으로 찾는다 */
export const userIdOf = async (username: string) => {
  const u = (await users()).items.find((x) => x.username === username);
  if (!u) throw new Error(tr('자동 작업 계정 {username}을 사용자 목록에서 찾지 못했습니다.', { username }));
  return u.id;
};
export const putAutoBackup = (b: { enabled: boolean; at: string; keep: number; tenant: string; volume: string }) => api.put<D.DAutoBackup>('/system/auto-backup', b);
export const runAutoBackup = () => api.post<{ running: boolean }>('/system/auto-backup/run', {});
export const restoreFrom = (b: { tenant: string; volume: string; path: string }) => api.post<{ restorePending: boolean; bytes: number }>('/system/restore-from', b);
/** 데이터 저장소 안 파일 목록(접두어 아래, 끝까지 이어 받음) */
export const volumeFiles = async (t: string, name: string, prefix: string, signal?: AbortSignal) => {
  const items: D.DVolumeFile[] = [];
  let after = '';
  for (let i = 0; i < 50; i++) {
    const p = await api.get<{ items: D.DVolumeFile[] | null; next?: string }>(`${volumePath(t, name)}/files${q({ prefix, after })}`, signal);
    items.push(...arr(p.items));
    if (!p.next) break;
    after = p.next;
  }
  return items;
};
export const volumeFileUrl = (t: string, name: string, path: string) => apiUrl(`${volumePath(t, name)}/file${q({ path })}`);
export const volumeFilePath = (t: string, name: string) => `${volumePath(t, name)}/file`;
export const fileGrantsPath = (t: string, name: string) => `${volumePath(t, name)}/file-grants`;

/** 계정 동작 범위. actions가 비면 제한 없음. u는 사용자 ID */
/** revision은 계정 revision(#461)이라 0이 아니다. PATCH expected에 그대로 쓴다 */
export type AccountScope = { user: string; actions: string[]; keyOnly: boolean; revision: number };
export const accountScope = async (u: string, signal?: AbortSignal): Promise<AccountScope> => {
  const r = await api.get<AccountScope>(`/users/${enc(u)}/scope`, signal);
  return { ...r, actions: arr(r.actions) };
};
/** 같은 동작 목록인지(노드는 정렬해 돌려주므로 순서는 보지 않는다) */
export const sameActions = (a: string[], b: string[]) => [...a].sort().join(',') === [...b].sort().join(',');
export const accountScopePath = (u: string) => `/users/${enc(u)}/scope`;
/** PATCH …/scope 본문: 읽은 범위 cur에서 actions·keyOnly로 가는 변경분. 목록 전체는 보내지 않는다.
 * actions가 비면 제한을 푼다(unlimited). 바뀐 것이 없으면 undefined */
export function scopeDelta(cur: AccountScope, actions: string[], keyOnly: boolean) {
  const add = actions.filter((a) => !cur.actions.includes(a));
  const remove = cur.actions.filter((a) => !actions.includes(a));
  const body: { expected: number; add?: string[]; remove?: string[]; unlimited?: boolean; keyOnly?: boolean } = { expected: cur.revision };
  if (!actions.length && cur.actions.length) body.unlimited = true;
  else {
    if (add.length) body.add = add;
    if (remove.length) body.remove = remove;
  }
  if (keyOnly !== cur.keyOnly) body.keyOnly = keyOnly;
  return Object.keys(body).length > 1 ? body : undefined;
}

// ── 자동 작업 계정 (REQ-9, 웹 데몬) ──
/** 개인키는 웹 봉인 파일에만 있고 여기에는 공개키·지문만 온다 */
export type AutomationView = {
  /** 보통 키를 등록할 때 거는 허용 동작 목록 */
  operations?: string[];
  /** 지금 등록된 보통 키 (GET만) */
  key?: { registered: boolean; unrestricted: boolean; missing?: string[]; systemAdmin: boolean };
  configured: boolean;
  sealReady: boolean;
  username?: string;
  userId?: string;
  publicKey?: string;
  fingerprint?: string;
  /** 빌리기 키(#1139): 웹은 이 키로만 공급자 계정 키를 빌린다. add-credential의 Operations에 borrowOperations를 그대로 넣어 등록한다 */
  borrowPublicKey?: string;
  borrowFingerprint?: string;
  borrowOperations?: string[];
  createdBy?: string;
  createdAt?: string;
  lastCheck?: { at: string; ok: boolean; user?: string; error?: string; reason?: string };
};
export type AutomationCheck = { ok: boolean; user?: string; username?: string; systemAdmin?: boolean; error?: string };
export const automation = (signal?: AbortSignal) => api.get<AutomationView>('/system/automation', signal);
export const putAutomation = (username: string, rotate?: boolean) => api.put<AutomationView>('/system/automation', { username, ...(rotate ? { rotate } : {}) });
export const checkAutomation = () => api.post<AutomationCheck>('/system/automation/check', {});
export const deleteAutomation = () => api.del<void>('/system/automation');
/** 공개키 로그인 수단을 더하는 add-credential 페이로드(관리자가 다른 계정에 더하므로 증명 없음). 이미 같은 키가 있으면 undefined */
export function withAutomationKey(u: D.DUserRecord, publicKey: string, opt: { base?: string; operations?: string[]; taken?: string[] } = {}) {
  const creds = arr(u.credentials);
  if (!publicKey || creds.some((c) => c.publicKey?.toLowerCase() === publicKey.toLowerCase())) return undefined;
  const ids = new Set([...creds.map((c) => c.id), ...(opt.taken ?? [])]);
  const base = opt.base ?? 'web-auto';
  let id = base;
  for (let n = 2; ids.has(id); n++) id = `${base}-${n}`;
  // sfcd access.CredentialAddition: Operations는 Credential 밖, payload 맨 위에 둔다
  return { id, payload: { User: u.id, Credential: { ID: id, Method: 'private-key', PublicKey: hexBytes(publicKey) }, ...(opt.operations?.length ? { Operations: opt.operations } : {}) } };
}
/** 자동 작업 계정에 등록할 키들: 보통 키와 빌리기 키(Operations 포함). 이미 있는 키는 뺀다 */
export function automationKeyAdds(u: D.DUserRecord, v: AutomationView) {
  const main = withAutomationKey(u, v.publicKey ?? '', { operations: v.operations });
  const borrow = withAutomationKey(u, v.borrowPublicKey ?? '', { base: 'web-borrow', operations: v.borrowOperations, taken: main ? [main.id] : [] });
  return [main && { ...main, fingerprint: v.fingerprint, borrow: false }, borrow && { ...borrow, fingerprint: v.borrowFingerprint, borrow: true }].filter((x): x is NonNullable<typeof x> => !!x);
}

// ── 노드 고급 동작. 계획을 읽고 그 plan을 그대로 보낸다(바뀌면 409 plan-changed) ──
// operation은 처음엔 비워 두고, 계획이 돌려준 operation을 다시 읽을 때와 보낼 때 그대로 쓴다.
const opQ = (operation?: string) => (operation ? `?${new URLSearchParams({ operation })}` : '');
export const nodeDrainPlan = async (node: string, signal?: AbortSignal, operation?: string) => {
  const r = await api.get<D.DNodeDrainPlan>(`/nodes/${enc(node)}/drain-plan${opQ(operation)}`, signal);
  return { ...r, tasks: arr(r.tasks), blockers: arr(r.blockers), jobs: arr(r.jobs) };
};
/** operation을 빼면 이 웹에서 그 노드에 보낸 마지막 비우기(없으면 404, 데몬 #338) */
export const nodeDrainStatus = async (node: string, operation?: string, signal?: AbortSignal) => {
  const r = await api.get<D.DNodeDrainStatus>(`/nodes/${enc(node)}/drain-status${opQ(operation)}`, signal);
  return { ...r, jobs: arr(r.jobs) };
};
export const nodeVoterPlan = async (node: string, signal?: AbortSignal) => {
  const r = await api.get<D.DNodeVoterPlan>(`/nodes/${enc(node)}/voter-plan`, signal);
  return { ...r, blockers: arr(r.blockers) };
};
export const nodeForceRemovePlan = async (node: string, signal?: AbortSignal, operation?: string): Promise<NodeForceRemovePlan> =>
  normRemovePlan(await api.get<NodeForceRemovePlan>(`/nodes/${enc(node)}/force-remove-plan${opQ(operation)}`, signal)) as NodeForceRemovePlan;
export const nodeActionPath = (node: string, action: 'drain' | 'demote' | 'rotate-identity' | 'force-remove') => `/nodes/${enc(node)}/${action}`;
export const nodeDiagnosticsUrl = (node: string) => `/api/v1/nodes/${enc(node)}/diagnostics`;

// ── 빌드 컨텍스트 zip 조각 올리기 ──
export type ZipUploadView = { upload: string; length: number; held: number; chunkBytes: number };
export type ZipUploadId = { upload: string; length: number; digest: string };
export const zipUploadsPath = (t: string, id: string) => contextPath(t, id, '/zip-uploads');
const zipRangePath = (t: string, id: string, u: ZipUploadId) => `${zipUploadsPath(t, id)}/${enc(u.upload)}?length=${u.length}&digest=${enc(u.digest)}`;
export const zipUpload = (t: string, id: string, u: ZipUploadId, signal?: AbortSignal) => api.get<ZipUploadView>(zipRangePath(t, id, u), signal);
export const putZipRange = (t: string, id: string, u: ZipUploadId, offset: number, blob: Blob) => api.raw<ZipUploadView>('PUT', `${zipRangePath(t, id, u)}&offset=${offset}`, blob);
export type ZipPartsView = { upload: string; context: string; length: number; digest: string; revision: number; partBytes: number; chunkBytes: number; chunks: number; missingChunks: number[] | null; complete: boolean; expiresAt?: string };
export const zipParts = (t: string, id: string, upload: string, signal?: AbortSignal) => api.get<ZipPartsView>(`${zipUploadsPath(t, id)}/${enc(upload)}`, signal);
export const putZipChunk = (t: string, id: string, upload: string, n: number, blob: Blob) => api.raw<ZipPartsView>('PUT', `${zipUploadsPath(t, id)}/${enc(upload)}/chunks/${n}`, blob);

// ── 합의 로그 수동 압축 ──
export interface RaftCompactNode {
  node: string;
  state: 'queued' | 'running' | 'done' | 'failed' | 'skipped';
  snapshotIndex?: number;
  snapshotBytes?: number;
  logBytesBefore?: number;
  logBytesAfter?: number;
  durationMs?: number;
  error?: string;
}
export interface RaftCompactRun {
  /** sfcd 작업 이름. 웹에서 보냈으면 op-<opId> (데몬 #387) */
  operation?: string;
  /** 이 웹에서 보낸 압축일 때만 있다 */
  id?: string;
  at: string;
  by: string;
  mode: 'keep' | 'minimal';
  state: 'running' | 'done' | 'failed';
  nodes: RaftCompactNode[];
}
export interface RaftCompactView {
  /** 스냅샷 뒤에 남기는 로그 건수(설정값) */
  retain: number;
  /** minimal에서 남기는 건수 */
  minimal: number;
  /** 노드마다 스냅샷 뒤 로그 건수 */
  entries: Record<string, number>;
  last?: RaftCompactRun;
}
/** 기능 집합(그룹 › 집합 › 버전)·노드별 알린 기능·클러스터 교집합 (UI-17) */
export const clusterFeatures = (signal?: AbortSignal) => api.get<D.DClusterFeatures>('/cluster/features', signal);
export const raftCompact = (signal?: AbortSignal) => api.get<RaftCompactView>('/raft/compact', signal);
/** 압축 미리보기 (데몬 #387). 수락 때 sfcd가 다시 검사한다 */
export interface RaftCompactPlan {
  mode: 'keep' | 'minimal';
  retain?: number;
  parallel: boolean;
  total: number;
  /** 실행 순서. 리더가 마지막 */
  nodes: string[];
  /** 미리보기 digest(64 hex, 데몬 #391). POST에 그대로 실어 보면 대상이 바뀐 걸 409 plan-changed로 안다 */
  plan: string;
}
export const raftCompactPlan = async (nodes: string[], mode: 'keep' | 'minimal', serial: boolean, signal?: AbortSignal): Promise<RaftCompactPlan> => {
  const r = await api.get<RaftCompactPlan>(`/raft/compact/plan?${new URLSearchParams({ nodes: nodes.join(','), mode, serial: String(serial) })}`, signal);
  return { ...r, nodes: arr(r.nodes) };
};
/** 한 압축 작업의 권위 있는 진행 (데몬 #387). snapshot·로그 수치는 GET /raft/compact에 있다 */
export interface RaftCompaction {
  operation: string;
  by?: string;
  at?: string;
  mode: 'keep' | 'minimal';
  retain?: number;
  sequential?: boolean;
  complete: boolean;
  total: number;
  queued: number;
  running: number;
  done: number;
  failed: number;
  skipped: number;
  nodes: { node: string; state: RaftCompactNode['state'] | string; code?: string; revision?: number }[];
}
export const raftCompaction = async (operation: string, signal?: AbortSignal): Promise<RaftCompaction> => {
  const r = await api.get<RaftCompaction>(`/raft/compactions/${enc(operation)}`, signal);
  return { ...r, nodes: arr(r.nodes) };
};

// ── 관리 변경 (UI-A1) ──
export const opActions = async (signal?: AbortSignal) => arr((await api.get<{ items: D.DOpAction[] | null }>('/ops/actions', signal)).items).map((a) => ({ ...a, fields: arr(a.fields) }));
export const opActionBase = (action: string, payload: unknown) => api.post<D.DOpBase>(`/ops/actions/${enc(action)}/base`, { payload });
export const opGet = async (id: string, signal?: AbortSignal) => toOp((await api.get<{ op: D.DOp }>(`/ops/${enc(id)}`, signal)).op);

/** 망 관리 DNS가 답하는 이름과 노드별 반영 상태 (docs/reference/web-api/50-network-dns-names.md) */
export interface NetworkDnsNames {
  managed: boolean;
  enabled: boolean;
  revision: number;
  zone?: string;
  names: { name: string; app: string; service: string; task?: string; family: 'ipv4' | 'ipv6' | string; address: string }[];
  /** 직접 더한 레코드(#631·#636, 바꿀 때는 PATCH …/dns/records로 변경분만). value는 zone 파일 형식 정규형, ttl은 레코드에 정한 TTL(없으면 망의 TTL). served=false면 같은 이름을 앱 서비스가 가져 쉬는 중 */
  records: DnsRecord[];
  servers: { node: string; state: 'ready' | 'not-ready' | 'unreachable' | 'unknown' | string; ready?: boolean; resolvers: string[] }[];
}

export const dnsRecordsPath = (t: string, name: string) => `/t/${enc(t)}/networks/${enc(name)}/dns/records`;
export const networkDnsNames = (t: string, name: string, signal?: AbortSignal) =>
  api.get<NetworkDnsNames>(`/t/${enc(t)}/networks/${enc(name)}/dns/names`, signal).then((r) => ({ ...r, names: arr(r.names), records: arr(r.records), servers: arr(r.servers).map((x) => ({ ...x, resolvers: arr(x.resolvers) })) }));

/** 테넌트 하나 (GET /tenants/{t}): 실시간 반영이 바뀐 테넌트만 다시 읽을 때 */
export const tenantOne = (t: string, signal?: AbortSignal) => api.get<V.TenantAccess>(`/tenants/${enc(t)}`, signal);

// ── 승인 대기 (docs/reference/web-api/62-approvals.md) ──
/** 클러스터 범위면 tenant 없이(시스템 관리자: 클러스터 + 모든 테넌트), 테넌트 범위면 그 테넌트 것만 */
export async function approvalsList(tenant: string | undefined, states: string[] = ['pending'], signal?: AbortSignal): Promise<{ items: Approval[]; asOf: string }> {
  const qs = states.map((s) => `state=${enc(s)}`).join('&');
  const path = tenant ? `/t/${enc(tenant)}/approvals` : '/approvals';
  const r = await api.get<{ items: Approval[] | null; asOf: string }>(`${path}${qs ? `?${qs}` : ''}`, signal);
  return { items: arr(r.items).map((a) => ({ ...a, deciders: arr(a.deciders), waiting: a.waiting ?? undefined, groups: a.groups ?? undefined })), asOf: r.asOf };
}
export const approveApproval = (a: Pick<Approval, 'kind' | 'id'>, body: ReturnType<typeof decideBody>) => api.post<unknown>(decidePath(a, 'approve'), body);
export const denyApproval = (a: Pick<Approval, 'kind' | 'id'>, body: ReturnType<typeof denyBody>) => api.post<unknown>(decidePath(a, 'deny'), body);
