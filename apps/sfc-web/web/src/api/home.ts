// SPDX-License-Identifier: Apache-2.0

// 홈 대시보드 요약 GET /home (web-api 59, 캔버스 v2 HomeDashboard·MHome).
// 숫자는 데몬이 로그인한 사용자 권한 안에서 센다. 읽지 못한 칸은 null이고 errors[]에 한 줄이 남는다.

import { api } from './client';

export type HomeState = 'ok' | 'problem';
export interface HomeNodes {
  state: HomeState;
  ready?: number;
  total?: number;
  warnings?: number;
  firstReason?: { node: string; reason: string };
}
export interface HomeConsensus {
  state: HomeState;
  responding?: number;
  voters?: number;
  leader?: string;
  /** 마지막 관찰 시각(Unix 초) */
  appliedAt?: number;
}
export interface HomeResources {
  cpuPercent: number;
  memUsed: number;
  memTotal: number;
  nodes: number;
}
export interface HomeIngress {
  state: HomeState;
  gatewaysReady: number;
  gateways: number;
  rps: number;
  /** 0~1 */
  errorRate: number;
  blocks: number;
}
export interface HomeCertificates {
  nearest?: { name: string; daysLeft: number };
  expiringSoon: number;
}
export interface HomeVps {
  state: HomeState;
  top?: { name: string; percent: number };
}
export interface HomeCluster {
  admin: boolean;
  nodes: HomeNodes | null;
  consensus: HomeConsensus | null;
  resources: HomeResources | null;
  ingress: HomeIngress | null;
  certificates: HomeCertificates | null;
  vps: HomeVps | null;
}
export interface HomeUse {
  used: number;
  /** null이면 무제한 */
  limit: number | null;
}
export interface HomeTenant {
  id: string;
  role: string;
  state: HomeState;
  problems: number;
  apps: number;
  containers: number;
  /** 카드를 읽지 못하면 null */
  usage: { cpu: HomeUse; memory: HomeUse; data: HomeUse } | null;
  lastChange?: { what: string; version: number; kind: string; status: string; failed?: boolean; at: number; by?: string };
}
export type AlarmLevel = 'danger' | 'warning' | 'info';
export interface HomeAlarm {
  id: string;
  level: AlarmLevel;
  scope: { kind: 'cluster' } | { kind: 'tenant'; tenant: string };
  mine: boolean;
  state: 'new' | 'read';
  title: string;
  link?: string;
  /** Unix 초 */
  at: number;
}
export interface HomeAlarms {
  items: HomeAlarm[];
  more: number;
  mine: number;
  counts: { all: number; mine: number; danger: number; warning: number; info: number };
}
/** 이번 세션 바로 앞의 성공한 로그인(web-api 59). 첫 로그인이거나 읽지 못하면 null */
export interface HomePreviousLogin {
  /** Unix 초 */
  at: number;
  address?: string;
  client?: string;
  method?: string;
  node?: string;
}
export interface HomeView {
  cluster: HomeCluster;
  tenants: HomeTenant[];
  alarms: HomeAlarms | null;
  previousLogin?: HomePreviousLogin | null;
  errors: { section: string; code: string; message?: string }[];
  asOf: string;
  /** ?sections= 응답에만 있다: 읽은 칸 */
  sections?: string[];
}

/** ask를 주면 그 칸만 읽는다(응답의 sections가 읽은 칸) */
export const home = (signal?: AbortSignal, ask?: { sections: string[]; tenants: string[] }) =>
  api.get<HomeView>(ask ? `/home?sections=${ask.sections.join(',')}${ask.tenants.map((t) => `&tenant=${encodeURIComponent(t)}`).join('')}` : '/home', signal).then((h) => ({ ...h, tenants: h.tenants ?? [], errors: h.errors ?? [], alarms: h.alarms ? { ...h.alarms, items: h.alarms.items ?? [] } : null }));

/** 이 칸을 읽다 실패했는지(권한 없음은 errors에 남지 않는다) */
export const sectionError = (h: HomeView, section: string) => h.errors.find((e) => e.section === section);
