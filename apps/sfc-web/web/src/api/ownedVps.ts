// SPDX-License-Identifier: Apache-2.0

// 노드 › 보유 VPS (UI-12C, Hostinger). 계약: docs/reference/web-api/54-vps.md "보유 VPS (Hostinger)". 시스템 관리자만.
// 클러스터는 VPS를 사거나 지우지 않는다. 붙이기·빼기·보호 방식만 opId를 붙인 작업으로 보낸다.
// API 토큰은 보낼 때만 쓰고 화면 상태·초안·주소 어디에도 남기지 않는다. 시각은 Unix 초, 대역폭은 MB.
import { api } from './client';
import type { VpsAccount } from './vps';
import { tr } from '../i18n';

export type OwnedInstall = 'ssh' | 'manual' | 'existing';
export type OwnedProtect = 'exclude' | 'low-weight';
export type OwnedPhase = 'installing' | 'running' | 'failed';

export interface OwnedLimit {
  at: number;
  /** UTC "2006-01" */
  month: string;
  mode: OwnedProtect | string;
  usedMB: number;
  monthMB: number;
  /** 지금 속도로 다 쓰는 때(0 = 이미 넘음) */
  reachAt?: number;
}
export interface OwnedServer {
  name: string;
  account: string;
  instanceID: string;
  install: OwnedInstall | string;
  voter?: boolean;
  port?: number;
  protect: OwnedProtect | string;
  phase: OwnedPhase | string;
  failure?: string;
  publicIP?: string;
  limit?: OwnedLimit | null;
  restored?: { at: number; month: string; by?: string } | null;
  attachedBy?: string;
  attachedAt?: number;
  updatedBy?: string;
  updatedAt?: number;
}
export interface OwnedServerStatus {
  name: string;
  updatedAt: number;
  usedMB: number;
  monthMB: number;
  /** 0 = 아직 모름 또는 트래픽 없음 */
  reachAt?: number;
  plan?: string;
  zone?: string;
  image?: string;
  /** pending · active · working · off · error */
  instanceStatus?: string;
  subscriptionStatus?: string;
  expiresAt?: number;
  autoRenew?: boolean;
  currency?: string;
  /** currency의 최소 단위(USD면 센트) */
  renewalCost?: number;
  failure?: string;
  failureAt?: number;
}
export interface OwnedView {
  revision: number;
  accounts: VpsAccount[];
  servers: OwnedServer[];
  /** 노드 이름 → 1–4, 0 = 실패 */
  installSteps: Record<string, number>;
  /** 직접 설치 명령의 CLUSTER_HOST 후보: 클러스터 인그레스 트리에서 클러스터 앱으로 보내는 secured 자리의 호스트(패턴 제외, 정렬) (#997, #1173) */
  enrollHosts: string[];
  status: { leader: string; servers: OwnedServerStatus[] } | null;
  statusError?: string;
}
export interface OwnedInstance {
  id: string;
  plan: string;
  zone: string;
  publicIP: string;
  image: string;
  status: string;
  expiresAt?: number;
  /** 그 VM을 쓰는 보유 VPS 이름(비어 있으면 붙일 수 있음) */
  attached?: string;
}

const enc = encodeURIComponent;
const arr = <T,>(x: T[] | null | undefined): T[] => x ?? [];

export const ownedVpsView = async (s?: AbortSignal): Promise<OwnedView> => {
  const r = await api.get<OwnedView>('/system/owned-vps', s);
  return {
    ...r,
    accounts: arr(r.accounts),
    servers: arr(r.servers),
    installSteps: r.installSteps ?? {},
    enrollHosts: arr(r.enrollHosts),
    status: r.status ? { ...r.status, servers: arr(r.status.servers) } : null,
  };
};
export const ownedInstances = async (account: string, s?: AbortSignal): Promise<OwnedInstance[]> =>
  arr((await api.get<{ instances: OwnedInstance[] | null }>(`/system/owned-vps/accounts/${enc(account)}/instances`, s)).instances);

// 변경 경로(sendOp으로 보낸다)
export const OWNED = {
  /** 계정 연결·키 교체·지우기는 외부 공급자 경로(60-providers.md) */
  accounts: '/system/providers',
  account: (a: string) => `/system/providers/${enc(a)}`,
  rotate: (a: string) => `/system/providers/${enc(a)}/rotate-key`,
  servers: '/system/owned-vps/servers',
  server: (n: string) => `/system/owned-vps/servers/${enc(n)}`,
};

export const OWNED_ERROR: Record<string, string> = {
  'in-use': tr('붙은 노드가 있어 지울 수 없습니다. 노드를 먼저 클러스터에서 빼세요.'),
  'not-limited': tr('지금은 보류 중이 아닙니다.'),
  exists: tr('같은 이름이 이미 있습니다.'),
  'not-found': tr('찾을 수 없습니다. 이미 지워졌을 수 있습니다.'),
};

export const OWNED_FAILURE: Record<string, string> = {
  EXPIRED: tr('구독이 끝나 VPS가 사라짐'),
  INSTANCE_NOT_FOUND: tr('Hostinger에 그 VPS가 없음'),
  NOT_RUNNING: tr('VPS가 켜져 있지 않음'),
  NO_PUBLIC_IP: tr('VPS에 공인 IP가 없음'),
  IP_MISMATCH: tr('가입 요청 주소가 VPS IP와 다름'),
  TIMEOUT: tr('30분 안에 가입하지 않음'),
};
export const failureText = (f?: string) => (f ? OWNED_FAILURE[f] ?? f : '');

export const INSTALL_TEXT: Record<string, string> = { ssh: tr('SSH 자동 설치'), manual: tr('직접 설치'), existing: tr('이미 가입한 노드에 묶기') };
export const PROTECT_TEXT: Record<string, string> = { exclude: tr('잠시 빼기'), 'low-weight': tr('낮은 비중') };

/** 붙일 수 있는 운영체제: Ubuntu 24.04·26.04 LTS (sfcd도 붙일 때 거절한다) */
export const supportedImage = (image: string) => /ubuntu[\s-]*(24|26)\.?04/i.test(image);

/** 대역폭(MB, 1000 단위) */
export function bwText(mb: number | undefined): string {
  if (mb === undefined || !Number.isFinite(mb)) return '—';
  const r1 = (n: number) => (n >= 10 ? Math.round(n) : Math.round(n * 10) / 10);
  if (mb >= 1e6) return `${r1(mb / 1e6)} TB`;
  if (mb >= 1e3) return `${r1(mb / 1e3)} GB`;
  return `${Math.round(mb)} MB`;
}

/** 통화 최소 단위 금액 → "$59.88". 모르는 통화는 "12.34 XYZ" */
export function money(minor: number, currency: string): string {
  try {
    const f = new Intl.NumberFormat('en-US', { style: 'currency', currency });
    const digits = f.resolvedOptions().maximumFractionDigits ?? 2;
    return f.format(minor / 10 ** digits);
  } catch {
    return `${(minor / 100).toFixed(2)} ${currency}`;
  }
}

/** 다음 달 1일(UTC, 공급자가 새로 세는 날) */
export function nextMonthStart(now = new Date()): Date {
  return new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth() + 1, 1));
}
export const monthOf = (d = new Date()) => d.toISOString().slice(0, 7);

/** 남은 날(올림). 지났으면 음수 */
export const daysLeft = (unix: number, now = Date.now()) => Math.ceil((unix * 1000 - now) / 86_400_000);

/** 보류·느려짐 판단: 다 씀(느려짐) > 보류 중 > 평소 */
export function protectState(s: OwnedServer, x?: OwnedServerStatus, now = new Date()): 'slow' | 'held' | 'normal' {
  if (x && x.monthMB > 0 && x.usedMB >= x.monthMB) return 'slow';
  if (s.limit && s.limit.month === monthOf(now)) return 'held';
  return 'normal';
}

/** 직접 설치 명령(installSteps 2·3) */
export const installCommand = (host: string, name: string) => `curl -fsS "https://${host || 'CLUSTER_HOST'}/.well-known/sfc/node/install.sh?name=${enc(name)}" | sh`;
