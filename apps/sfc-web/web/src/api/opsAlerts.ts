// SPDX-License-Identifier: Apache-2.0

// 운영 경보 (X14, web-api 63-ops-alerts.md). 웹 데몬이 sfcd 이벤트를 30초마다 읽어 연 경보다.
// 대시보드 맨 위 띠가 쓴다(캔버스 v2 공통 › OpsAlerts). 시스템 관리자만, 다른 사용자는 403.
import { api } from './client';
import { tr } from '../i18n';
import type { Tone } from '../components/ui';

export type OpsAlertKind = 'node-down' | 'quorum-degraded' | 'disk-low' | 'memory-low' | 'certificate-expiring' | 'certificate-expired' | 'start-gave-up' | 'start-waiting' | 'alerts-blind' | 'automation-denied';

export interface OpsAlert {
  key: string;
  /** 모르는 종류도 올 수 있다(새 데몬). 그때는 주황·이름 그대로 */
  kind: OpsAlertKind | string;
  scope: 'cluster' | 'tenant' | 'app' | string;
  /** 읽는 사람의 언어로 데몬이 만든 한 줄 */
  title: string;
  openedAt: string;
  node?: string;
  fs?: string;
  tenant?: string;
  app?: string;
  host?: string;
  /** start-gave-up: 컨테이너("서비스/인스턴스")와 종료 코드 */
  task?: string;
  exitCode?: number;
  /** node-down: 그 노드에 앱이 있던 테넌트별 앱 */
  apps?: Record<string, string[]>;
  /** 장애 대응이 같은 노드·같은 신호로 연 사건 ID */
  incident?: string;
}

export const opsAlerts = (signal?: AbortSignal) => api.get<{ items: OpsAlert[] | null }>('/ops-alerts', signal);
/** 앱 화면의 열린 start-gave-up 경보 (그 앱을 보는 사람 누구나) */
export const appAlerts = (tenant: string, app: string, signal?: AbortSignal) => api.get<{ items: OpsAlert[] | null }>(`/t/${encodeURIComponent(tenant)}/apps/${encodeURIComponent(app)}/alerts`, signal).then((r) => r.items ?? []);

const ERROR_KINDS = new Set(['node-down', 'start-gave-up', 'quorum-degraded', 'certificate-expired', 'alerts-blind', 'automation-denied']);
/** error = 빨강, warning = 주황 (캔버스 ①) */
export const alertTone = (a: OpsAlert): Extract<Tone, 'er' | 'wa'> => (ERROR_KINDS.has(a.kind) ? 'er' : 'wa');

/** 펼친 목록 줄의 꼬리표 (캔버스 ②) */
export function alertTag(a: OpsAlert): string {
  switch (a.kind) {
    case 'node-down':
      return tr('노드 끊김');
    case 'quorum-degraded':
      return tr('합의');
    case 'disk-low':
      return tr('디스크');
    case 'memory-low':
      return tr('메모리');
    case 'certificate-expiring':
    case 'certificate-expired':
      return tr('인증서');
    case 'alerts-blind':
      return tr('경보 못 받음');
    case 'start-gave-up':
      return tr('시작 포기');
    case 'automation-denied':
      return tr('자동 작업 거절');
    case 'start-waiting':
      return tr('시작 대기');
    default:
      return a.kind;
  }
}

/** 새 것부터, alerts-blind는 늘 맨 위 (캔버스 ③) */
export function sortAlerts(items: OpsAlert[]): OpsAlert[] {
  return [...items].sort((a, b) => Number(b.kind === 'alerts-blind') - Number(a.kind === 'alerts-blind') || b.openedAt.localeCompare(a.openedAt));
}

/** 앱 수 (node-down) */
export const alertAppCount = (a: OpsAlert) => Object.values(a.apps ?? {}).reduce((n, l) => n + l.length, 0);
/** "shop: php-shop, worker / internal: api" */
export const alertAppsText = (a: OpsAlert) =>
  Object.entries(a.apps ?? {})
    .filter(([, l]) => l.length)
    .map(([t, l]) => `${t}: ${l.join(', ')}`)
    .join(' / ');

/**
 * 링크: 사건이 있으면 사건, 없으면 그 노드·디스크·인증서 화면 (캔버스 ①③).
 * 사건·장애 대응 설정은 v1 주소로 주고 화면이 지금 범위 주소로 바꾼다(useToV2).
 */
export function alertLink(a: OpsAlert): { to: string; label: string } | undefined {
  const node = a.node ? `/c/nodes/${encodeURIComponent(a.node)}` : undefined;
  if (a.kind === 'alerts-blind') return { to: '/incidents/policy', label: tr('장애 대응 설정') };
  if (a.kind === 'automation-denied') return { to: '/c/settings/backup', label: tr('웹 앱 설정 › 자동 작업 계정') };
  if (a.incident) return { to: `/incidents/${encodeURIComponent(a.incident)}`, label: tr('사건 보기') };
  switch (a.kind) {
    case 'start-gave-up':
    case 'start-waiting':
      return a.tenant && a.app ? { to: `/t/${encodeURIComponent(a.tenant)}/apps/${encodeURIComponent(a.app)}`, label: tr('앱') } : undefined;
    case 'node-down':
    case 'memory-low':
      return node ? { to: node, label: tr('노드') } : undefined;
    case 'disk-low':
      return node ? { to: `${node}/disks`, label: tr('노드 디스크') } : undefined;
    case 'quorum-degraded':
      return { to: '/c/nodes/consensus', label: tr('합의 상태') };
    case 'certificate-expiring':
    case 'certificate-expired':
      return { to: '/c/domains/certs', label: tr('인증서') };
    default:
      return node ? { to: node, label: tr('노드') } : undefined;
  }
}
