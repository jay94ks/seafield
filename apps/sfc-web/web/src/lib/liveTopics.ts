// SPDX-License-Identifier: Apache-2.0

import { home, type HomeView } from '../api/home';
import { homeAsk, homeMoves, mergeHome } from './homeSections';
import { ApiError } from '../api/client';
import { tenantOne } from '../api/endpoints';
import type * as V from '../api/types';
import type { LiveRef } from './live';
import type { LiveTopic } from './usePoll';

/**
 * 목록 하나를 바뀐 항목만으로 고친다. 지운 항목과 더는 볼 수 없는 항목(403·404)은 빼고,
 * 바뀐 항목은 그 자리에서, 새 항목은 key 순서 자리에 넣는다.
 */
export async function patchList<T>(list: T[], refs: LiveRef[], key: (x: T) => string, read: (r: LiveRef) => Promise<T>): Promise<T[]> {
  let out = list.slice();
  for (const r of refs) {
    let next: T | undefined;
    if (!r.deleted) {
      try {
        next = await read(r);
      } catch (e) {
        if (!(e instanceof ApiError) || (e.status !== 404 && e.status !== 403)) throw e;
      }
    }
    const at = out.findIndex((x) => key(x) === r.name);
    if (next === undefined) {
      if (at >= 0) out = out.filter((_, i) => i !== at);
    } else if (at >= 0) out[at] = next;
    else {
      const k = key(next);
      const pos = out.findIndex((x) => key(x) > k);
      out.splice(pos < 0 ? out.length : pos, 0, next);
    }
  }
  return out;
}

/** 테넌트 목록 (GET /tenants) */
export const tenantsLive: LiveTopic<V.TenantAccess[]> = {
  match: (r) => r.kind === 'tenant',
  patch: (list, refs, signal) => patchList(list, refs, (t) => t.id, (r) => tenantOne(r.name, signal)),
};

// 웹 데몬 자체 기록(bbolt). 목록은 거르기·순서가 화면마다 달라 바뀌면 그 목록을 한 번 다시 읽는다.

/** 내 알림 (GET /notifications). 이름이 비어 있으면 여러 건이 한꺼번에 바뀐 것(모두 읽음) */
export const notificationsLive: LiveTopic<never> = { match: (r) => r.kind === 'notification' };
/** 내 작업 기록 (GET /ops) */
export const opsLive: LiveTopic<never> = { match: (r) => r.kind === 'op' };
/** 장애 대응 사건 목록 (GET /incidents) */
export const incidentsLive: LiveTopic<never> = { match: (r) => r.kind === 'incident' };
/** 사건 하나 (GET /incidents/{id}) */
export const incidentLive = (id: string | undefined): LiveTopic<never> => ({ match: (r) => r.kind === 'incident' && !!id && r.name === id });

// 노드 보고(sfcd가 받아 저장한 값이 바뀜)와 노드 기록. name은 노드 ID다.
// engine.*는 그 노드 엔진의 사건(컨테이너 시작·종료·OOM·압박·health, 엔진 재시작·사건 밀림)
// node-observation는 구조가 바뀔 때만 온다(상태·health·용량·버전). 노드가 라운드마다 재는 수치(CPU·메모리·디스크 사용량·RTT·합의 위치)는
// node-measured로 따로 오고, 그 수치를 보이는 조회만 serversUsage/serverUsage/serversMeasured로 읽는다(Jay: 잰 값은 보일 때만).
const SERVER_KINDS = new Set(['node', 'node-observation', 'node-report', 'diagnostic', 'engine.container', 'engine.node']);
const usageKind = (r: LiveRef) => SERVER_KINDS.has(r.kind) || r.kind === 'node-measured';
/** 노드가 잰 수치(CPU·메모리·디스크 사용량)를 보이는 목록·요약 */
export const serversUsage: LiveTopic<never> = { match: usageKind };
/** 노드 하나의 잰 수치(디스크·저장소 사용량) */
export const serverUsage = (id: string | undefined): LiveTopic<never> => ({ match: (r) => usageKind(r) && !!id && r.name === id });

/** 노드 목록·요약 */
export const serversLive: LiveTopic<never> = { match: (r) => SERVER_KINDS.has(r.kind) };
/**
 * 노드 이름만 쓰는 읽기(AppShell). 이름은 노드 기록(들어옴·이름 바뀜·나감)이 바뀔 때만 달라지므로
 * 노드가 30초마다 보내는 관측·엔진 알림에는 반응하지 않는다(그때마다 모든 노드를 다시 읽던 것이 idle 부하였다).
 */
export const nodeNamesLive: LiveTopic<never> = { match: (r) => r.kind === 'node' };
/** 노드 하나의 상세·작업·디스크 */
export const serverLive = (id: string | undefined): LiveTopic<never> => ({ match: (r) => SERVER_KINDS.has(r.kind) && !!id && r.name === id });
/** 대시보드: 보이는 것이 거의 모든 것을 모아 만든 값이라 내 작업 기록·알림 말고는 다 다시 읽는다 */
export const dashboardLive: LiveTopic<never> = { match: (r) => r.kind !== 'op' && r.kind !== 'notification' };
/** 홈 대시보드 요약 (GET /home, web-api 59): 이 ref가 오면 요약을 다시 읽는다 */
export const homeLive: LiveTopic<HomeView> = {
  match: homeMoves,
  spaced: true,
  patch: async (now, refs, signal) => {
    const ask = homeAsk(refs);
    return mergeHome(now, await home(signal, ask), ask);
  },
};

// 테넌트 자원. 앱은 앱 기록과 그 앱 작업의 노드 관측(상태가 바뀜)으로 다시 읽는다.
const appObs = (r: LiveRef, tenant: string, app?: string) =>
  (r.kind === 'node-observation' || r.kind === 'engine.container') && r.tenant === tenant && !!r.app && (app === undefined || r.app === app);

/** 테넌트의 앱 목록 */
export const appsLive = (tenant: string | undefined): LiveTopic<never> => ({ match: (r) => !!tenant && ((r.kind === 'app' && r.tenant === tenant) || appObs(r, tenant)) });
/**
 * 테넌트의 단독 컨테이너(목록·상세·CD). 웹이 sfcd 안의 범위 이름을 숨겨 이름 없이 테넌트만 온다(web-api 56).
 * 단독 컨테이너의 엔진 사건에는 app이 없다
 */
export const standaloneLive = (tenant: string | undefined): LiveTopic<never> => ({
  match: (r) => !!tenant && r.tenant === tenant && (r.kind === 'standalone' || ((r.kind === 'node-observation' || r.kind === 'engine.container') && !r.app)),
});
/** 앱 하나(상세·작업·버전) */
export const appLive = (tenant: string | undefined, app: string | undefined): LiveTopic<never> => ({ match: (r) => !!tenant && !!app && ((r.kind === 'app' && r.tenant === tenant && r.name === app) || appObs(r, tenant, app)) });
/** 테넌트의 데이터 저장소 */
export const volumesLive = (tenant: string | undefined): LiveTopic<never> => ({ match: (r) => !!tenant && r.kind === 'volume' && r.tenant === tenant });
/** 테넌트의 망 (시스템 망 구성원 바뀜 포함) */
export const networksLive = (tenant: string | undefined): LiveTopic<never> => ({ match: (r) => !!tenant && r.kind === 'network' && (r.tenant === tenant || !r.tenant) });

/** 테넌트의 연결(cross-tenant route): 상대 테넌트가 제안·승인·닫아도 이 테넌트 몫으로 알림이 온다. 망 바뀜도 함께 */
export const routesLive = (tenant: string | undefined): LiveTopic<never> => ({
  match: (r) => !!tenant && ((r.kind === 'route' && r.tenant === tenant) || networksLive(tenant).match(r)),
});

/** 웹 데몬 자체 기록 종류로 고르기 (웹훅·연결·장애 대응 안내·AI 대화·MCP 서버·웹 설정) */
export const kindsLive = (...kinds: string[]): LiveTopic<never> => ({ match: (r) => kinds.includes(r.kind) });
/** 웹훅 하나의 배달 기록 */
export const deliveriesLive = (webhook: string | undefined): LiveTopic<never> => ({ match: (r) => r.kind === 'webhook-delivery' && !!webhook && r.name === webhook });

// 클러스터 기록(sfcd 책)에서 오는 종류. ingress 이름은 그 부분: block/<id>, host-policy, balance/…, drain/…,
// gateway/<노드>, history. 앱 매핑은 앱 기록이 바뀌면 같이 바뀐다.

/** 테넌트의 노드별 한도 */
export const tenantLimitsLive = (tenant: string | undefined): LiveTopic<never> => ({ match: (r) => r.kind === 'tenant-limit' && !!tenant && r.tenant === tenant });
/** 테넌트 멤버 화면(멤버십과 계정 상태가 함께 보인다) */
export const tenantMembersLive = (tenant: string | undefined): LiveTopic<never> => ({ match: (r) => r.kind === 'tenant-members' && !!tenant && r.name === tenant });
/** 계정 목록 (시스템 관리자) */
export const usersLive: LiveTopic<never> = { match: (r) => r.kind === 'user' };

/**
 * 정책 책의 리비전이 움직였다는 알림(내용은 오지 않는다). 키는 sfcd의 책 키.
 * 그 책을 읽는 화면은 움직였을 때만 다시 읽는다.
 */
export const BOOK = {
  egress: 'control/egress',
  dnsUpstreams: 'control/dns-upstreams',
  firewall: 'control/firewall',
  rootGrants: 'control/root-grants',
  lifecycle: 'control/checker-lifecycle',
  externalRegistries: 'control/external-registries',
  registrySources: 'control/tenant-registry-sources',
  imageMerge: 'control/image-merge',
  backupStores: 'control/backup-stores',
  vault: 'control/vault',
} as const;
export const bookLive = (...keys: string[]): LiveTopic<never> => ({ match: (r) => r.kind === 'book' && keys.includes(r.name) });
/** 여러 topic 가운데 하나라도 맞으면 */
export const anyLive = (...topics: LiveTopic<never>[]): LiveTopic<never> => ({ match: (r) => topics.some((t) => t.match(r)) });
/** 테넌트 기록 하나(허용 노드·이미지 출처 신뢰 규칙) */
export const tenantRecordLive = (tenant: string | undefined): LiveTopic<never> => ({ match: (r) => r.kind === 'tenant' && !!tenant && r.name === tenant });

/** 이미지 빌드 기록(작업·컨텍스트·정책·올림): 그 테넌트 몫만. 정리 작업은 buildCacheLive */
export const buildsLive = (tenant: string | undefined): LiveTopic<never> => ({
  match: (r) => !!tenant && r.tenant === tenant && (r.kind === 'build' || r.kind === 'build-context' || r.kind === 'build-policy' || r.kind === 'build-upload'),
});

/** 테넌트의 내장 Registry 목록·상세 (정리 작업 포함) */
export const registriesLive = (tenant: string | undefined): LiveTopic<never> => ({
  match: (r) => !!tenant && (r.kind === 'registry' || r.kind === 'registry-maintenance') && r.tenant === tenant,
});
const ingressRef = (r: LiveRef, tenant?: string) =>
  (r.kind === 'ingress' && (tenant === undefined || r.tenant === tenant || !r.tenant)) || (r.kind === 'app' && (tenant === undefined || r.tenant === tenant)) || r.kind === 'node';
/**
 * 공개 경로 화면(ingress 보기·차단·앱 경로). 요청 수·지연·노드별 적용 상태는 노드에서 잰 값이라
 * 주기를 남기고(measured), 설정이 바뀌면 바로 다시 읽는다.
 */
export const ingressLive = (tenant?: string): LiveTopic<never> => ({ match: (r) => ingressRef(r, tenant), measured: true });
/**
 * 긴급 차단 목록. 차단이 바뀌거나 노드가 들고 나면 다시 읽는다. 앱·분산·배출의 변화는 차단 목록을 바꾸지 않는다.
 * 노드별 적용 상태는 잰 값이라 주기를 남긴다(measured)
 */
export const ingressBlocksLive = (tenant?: string): LiveTopic<never> => ({
  match: (r) => r.kind === 'node' || (r.kind === 'ingress' && r.name.startsWith('block/') && ingressRef(r, tenant)),
  measured: true,
});

/** 도메인 화면의 인그레스 노드 카드: 노드와 그 게이트웨이 설정, 앱 경로가 바뀔 때만. 분산·차단·배출은 카드를 바꾸지 않는다 */
export const ingressServersLive: LiveTopic<never> = {
  match: (r) => r.kind === 'node' || r.kind === 'app' || (r.kind === 'ingress' && r.name.startsWith('gateway/')),
};
/** 인그레스 트리 기록(mappable·slot)이 바뀌면 */
export const ingressTreeLive: LiveTopic<never> = { match: (r) => r.kind === 'ingress-point' || r.kind === 'ingress-slot' };
/** 공개 변경 이력 (새 기록이 붙으면 history가 바뀐다) */
export const ingressHistoryLive: LiveTopic<never> = { match: (r) => r.kind === 'ingress' && r.name === 'history' };
/** 망 하나의 관리 DNS 이름: DNS 설정과, 이름이 되는 그 테넌트 앱. 노드마다 반영 상태는 잰 값이라 주기를 남긴다 */
export const networkDnsLive = (tenant: string | undefined, network: string | undefined): LiveTopic<never> => ({
  measured: true,
  match: (r) => !!tenant && r.tenant === tenant && ((r.kind === 'dns' && r.name === network) || r.kind === 'app' || (r.kind === 'network' && r.name === network)),
});
/** 인증서 저장소 (인증서·클러스터 도메인 목록·HTTP-01 응답 주소) */
export const certStoreLive: LiveTopic<never> = { match: (r) => r.kind === 'certificate' || r.kind === 'domain' || r.kind === 'acme-responder' };
/** 인증서 하나 */
export const certLive = (id: string | undefined): LiveTopic<never> => ({ match: (r) => (r.kind === 'certificate' && !!id && r.name === id) || r.kind === 'domain' });
/** 도메인 목록: 클러스터 도메인 목록(domain)과 웹이 가진 외부 DNS 연결(dns-domain), 연결된 인증서 */
export const domainListLive: LiveTopic<never> = { match: (r) => r.kind === 'domain' || r.kind === 'dns-domain' || r.kind === 'certificate' };
/** 도메인 하나: 그 행·관리 표시·변경 이력·노드 연결. 레코드 값은 DNS 업체가 가진 것이라 오지 않는다 */
export const domainLive = (domain: string | undefined): LiveTopic<never> => ({ match: (r) => !!domain && r.name === domain && (r.kind === 'dns-domain' || r.kind === 'domain') });
/** DNS 업체 연결 */
/** 도메인 레코드 기록·게시 상태 (web-api 71) */
export const dnsRecordsLive = (domain: string | undefined): LiveTopic<never> => ({ match: (r) => !!domain && r.kind === 'dns-records' && r.name === domain });

export const dnsProvidersLive: LiveTopic<never> = { match: (r) => r.kind === 'dns-provider' };
/** ACME 인증서(발급 정의·주문)와 계정. 발급 상태는 인증서 저장소 쪽도 본다 */
export const acmeLive: LiveTopic<never> = { match: (r) => r.kind === 'acme-cert' || r.kind === 'acme-account' || r.kind === 'certificate' };
/** ACME 인증서 하나 */
export const acmeCertLive = (name: string | undefined): LiveTopic<never> => ({ match: (r) => (r.kind === 'acme-cert' && !!name && r.name === name) || r.kind === 'certificate' });

// 잰 값이 섞인 조회: 관련 기록·보고가 바뀌면 바로 다시 읽고, 주기도 남긴다(measured).
const measured = (t: LiveTopic<never>): LiveTopic<never> => ({ match: t.match, measured: true });

/** 노드 Raft·로그 장부·압축 상태: 적용 번호 같은 값은 쓰기마다 움직여 주기를 남긴다 */
export const raftLive = measured(serversUsage);

/** 빌드 캐시 정리 작업: 진행 상태가 바뀔 때만 다시 읽는다. */
export const buildCacheLive = (tenant: string | undefined): LiveTopic<never> => ({ match: (r) => r.kind === 'build-cache' && !!tenant && r.tenant === tenant });

/** Raft 로그 압축 작업: 진행 상태가 바뀔 때만 다시 읽는다. */
export const raftCompactLive: LiveTopic<never> = { match: (r) => r.kind === 'raft-compact' || SERVER_KINDS.has(r.kind) };
/** 노드 비우기 진행: 노드 기록, 옮겨지는 앱, 노드 보고 */
export const drainLive: LiveTopic<never> = { match: (r) => SERVER_KINDS.has(r.kind) || r.kind === 'app', measured: true };
/** 망 하나의 바뀜 적용 진행·터널 상태: 망 기록과 노드 기록. 노드별 적용·터널 상태는 잰 값이다 */
export const networkStateLive = (tenant: string | undefined): LiveTopic<never> => ({ match: (r) => r.kind === 'node' || networksLive(tenant).match(r), measured: true });
/** 데이터 저장소 하나의 상세(노드별 사용량은 잰 값) */
export const volumeDetailLive = (tenant: string | undefined) => measured(volumesLive(tenant));
/** 테넌트 하나에 속한 모든 것 (자원 목록·퇴역 진행) */
export const tenantAllLive = (tenant: string | undefined): LiveTopic<never> => ({ match: (r) => !!tenant && r.tenant === tenant });
/** 테넌트 퇴역 진행: 그 테넌트의 기록이 줄어드는 것을 따라가고, 노드 쪽 정리는 잰 값이라 주기를 남긴다 */
export const tenantRetireLive = (tenant: string | undefined) => measured(tenantAllLive(tenant));
/** 내린 앱 보관 목록 (남겨 둔 데이터 저장소 포함) */
export const archivedLive = (tenant: string | undefined): LiveTopic<never> => ({ match: (r) => !!tenant && r.tenant === tenant && (r.kind === 'archived-app' || r.kind === 'volume') });
/** 휴지통: 웹이 지운 것과 내린 앱 */
export const trashLive: LiveTopic<never> = { match: (r) => r.kind === 'trash' || r.kind === 'archived-app' };
/**
 * 노드가 말이 없어진 것(연결 끊김·보고 오래됨)은 읽을 때 관측 나이로 계산해 알림이 오지 않는다.
 * 그런 값을 보이는 조회는 노드 보고에 맞춰 바로 다시 읽고 주기도 남긴다.
 */
export const serversMeasured = measured(serversUsage);
export const serverMeasured = (id: string | undefined) => measured(serverUsage(id));
export const dashboardMeasured = measured(dashboardLive);
export const appMeasured = (tenant: string | undefined, app: string | undefined) => measured(appLive(tenant, app));
/** 앱 자동 배포(CD): 앱 기록과 그 작업의 보고, 웹이 남긴 배포 전후 점검 */
export const cdLive = (tenant: string | undefined, app: string | undefined): LiveTopic<never> => ({
  match: (r) => appLive(tenant, app).match(r) || (r.kind === 'cd-check' && r.tenant === tenant && r.name === app),
});
/** CD 상태: Git 확인 시각처럼 노드가 그때 아는 값이 섞여 주기도 남긴다 */
export const cdStateLive = (tenant: string | undefined, app: string | undefined) => measured(cdLive(tenant, app));
/** 노드 셸 정책·노드별 준비 상태 */
export const nodeShellLive: LiveTopic<never> = { match: (r) => r.kind === 'node-shell' };
/** 노드 셸 세션 (내 것, 관리자는 전부). 끊김은 잰 값이라 주기도 남긴다 */
export const nodeShellSessionsLive: LiveTopic<never> = { match: (r) => r.kind === 'node-shell-session' || r.kind === 'node-shell', measured: true };
/** VPS 계정·노드 기록. 업체 쪽 상태는 잰 값이다 */
export const vpsLive: LiveTopic<never> = { match: (r) => r.kind === 'vps' || r.kind === 'node', measured: true };
/** 웹 감사 기록 첫 쪽 (테넌트를 고르면 그 테넌트 것만) */
export const auditLive = (tenant: string | undefined): LiveTopic<never> => ({ match: (r) => r.kind === 'audit' && (!tenant || r.tenant === tenant) });

/**
 * 외부 이름 확인 서버 상태·실패 기록(#1089): 노드 관측 ref {kind node-observation, name 노드, source dns-upstream[/테넌트], tenant?}.
 * 화면에 보이는 변화에만, 노드·테넌트당 1초에 한 번까지 온다. tenant를 주면 그 테넌트 몫만
 */
export const dnsUpstreamLive = (tenant?: string): LiveTopic<never> => ({
  match: (r) => r.kind === 'node-observation' && (r.source === 'dns-upstream' || !!r.source?.startsWith('dns-upstream/')) && (!tenant || r.tenant === tenant),
});

/** 승인 대기 (GET /approvals, 62-approvals.md 실시간): 웹 항목은 ref approval, sfcd 항목은 그 기록의 ref(host-grant · network · app)로 다시 읽는다 */
/**
 * 참조 종류마다 승인 목록(GET /approvals)이 달라질 수 있는지. 표에 없는 종류는 다시 읽는다.
 * 새 참조 종류를 더하면 여기에도 적는다(liveTopics.test.ts가 확인한다).
 */
export const APPROVAL_REFS: Record<string, boolean> = {
  approval: true,
  app: true,
  bridge: true,
  book: true,
  'host-grant': true,
  incident: true,
  'ingress-point': true,
  'ingress-slot': true,
  network: true,
  'node-shell': true,
  route: true,
  tenant: true,
  'tenant-members': true,
  'acme-account': false,
  'acme-auto': false,
  'acme-cert': false,
  'acme-responder': false,
  'ai-conversation': false,
  'archived-app': false,
  audit: false,
  'auto-backup': false,
  build: false,
  'build-cache': false,
  'build-context': false,
  'build-policy': false,
  'build-upload': false,
  'cd-check': false,
  certificate: false,
  'cluster-name': false,
  diagnostic: false,
  dns: false,
  'dns-domain': false,
  'dns-provider': false,
  'dns-records': false,
  domain: false,
  'engine.container': false,
  'engine.node': false,
  guide: false,
  ingress: false,
  'login-record': false,
  'mcp-oauth': false,
  'mcp-server': false,
  node: false,
  'node-measured': false,
  'node-observation': false,
  'node-report': false,
  'node-shell-session': false,
  notification: false,
  op: false,
  'ops-alert': false,
  'own-account': false,
  'port-permit': false,
  'transit-permit': false,
  'provider-account': false,
  'raft-compact': false,
  registry: false,
  'registry-maintenance': false,
  settings: false,
  standalone: false,
  'tenant-limit': false,
  trash: false,
  user: false,
  volume: false,
  vps: false,
  'vps-dns-hold': false,
  'web-record': false,
  webhook: false,
  'webhook-delivery': false,
  'webhook-link': false,
};
export const approvalsLive: LiveTopic<never> = { match: (r) => APPROVAL_REFS[r.kind] !== false };

/** 운영 경보 (GET /ops-alerts). 열림·풀림마다 시스템 관리자에게 알림도 가서, 알림 바뀜에도 다시 읽는다 */
export const opsAlertsLive: LiveTopic<never> = { match: (r) => r.kind === 'ops-alert' || r.kind === 'notification' };
/** 인그레스 backend 건강 상태 (web-api 72): sfcd가 ingress-backend-down·up을 진단 기록으로 남기면 다시 읽는다. 시간마다 읽지 않는다 */
export const ingressHealthLive: LiveTopic<never> = { match: (r) => r.kind === 'diagnostic' };

/** 웹 데몬 자체 기록(알림 설정·AI 설정/사용량/감사·사건 정책). 이름은 데몬이 붙인다 */
export const webRecordLive = (...names: string[]): LiveTopic<never> => ({ match: (r) => r.kind === 'web-record' && names.includes(r.name) });
/** 앱 하나의 사건 정책·버전 표시. 버전 목록은 sfcd 앱 기록에서 오므로 그 앱의 변경도 따른다 */
export const appIncidentLive = (tenant: string | undefined, app: string | undefined): LiveTopic<never> => ({
  match: (r) => !!tenant && !!app && r.tenant === tenant && ((r.kind === 'web-record' && r.name === `app-incident/${app}`) || (r.kind === 'app' && r.name === app)),
});

/** 내 로그인 기록이 늘었다(어느 서버가 판정했든, 내 로그인에게만 온다) */
export const loginRecordLive: LiveTopic<never> = { match: (r) => r.kind === 'login-record' };

/** 내 계정 하나의 자격 증명·세션 철회 (자기 로그인만 받는다) */
export const ownAccountLive = (user: string | undefined): LiveTopic<never> => ({ match: (r) => r.kind === 'own-account' && !!user && r.name === user });
