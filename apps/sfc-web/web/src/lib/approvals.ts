// SPDX-License-Identifier: Apache-2.0

// 승인 · 거절 · 대기 공통 계약 (devel/design/approvals.md, Jay 승인 2026-11-29, 단계 A4 준비).
// 화면 낱말과 항목 계산. 웹 경로는 docs/reference/web-api/62-approvals.md (GET /approvals, /t/{t}/approvals).
import { tr } from '../i18n';
import type { Tone } from '../components/ui';

export type ApprovalState = 'pending' | 'approved' | 'denied' | 'expired' | 'withdrawn' | 'revoked' | 'superseded';
export type ApprovalKind = 'secret-group' | 'cd-candidate' | 'ingress-host' | 'network-route' | 'virtual-bridge' | 'ai-change' | 'incident-action';
export type DeciderRole = 'system-admin' | 'tenant-admin' | 'tenant' | 'cd-approver' | 'password';

/** 계약 4절 Approval (JSON camelCase) */
export interface Approval {
  kind: ApprovalKind | string;
  id: string;
  scope: { level: 'cluster' | 'tenant' | 'app'; tenant?: string; app?: string };
  subject: string;
  effect: string;
  requestedBy: string;
  requestedAt: number;
  /** 0 = 만료 없음 */
  expiresAt: number;
  state: ApprovalState | string;
  decision?: { by: string; at: number; reason?: string };
  deciders: { role: DeciderRole | string; tenant?: string }[];
  proof: 'none' | 'password' | 'signature';
  canDecide: boolean;
  waiting?: { kind: string; op: string }[];
  revision: number;
  /** sfcd 항목이 보낼 명령 (보여 주기용) */
  approve?: { action: string; payload: unknown };
  deny?: { action: string; payload: unknown };
  groups?: { realm: string; group: string; services?: string[]; target?: string }[];
  /** 되돌릴 수 없는 AI 제안: 승인할 때 이 이름을 다시 입력받는다 */
  confirmName?: string;
}

export const APPROVAL_STATE: Record<ApprovalState, [Tone, string]> = {
  pending: ['wa', tr('승인 대기')],
  approved: ['ok', tr('승인됨')],
  denied: ['er', tr('거절됨')],
  expired: ['un', tr('만료됨')],
  withdrawn: ['un', tr('거둠')],
  revoked: ['un', tr('승인 거둠')],
  superseded: ['un', tr('새 요청에 밀림')],
};
export const approvalState = (s: string): [Tone, string] => APPROVAL_STATE[s as ApprovalState] ?? ['un', s];

export const APPROVAL_KIND: Record<ApprovalKind, string> = {
  'secret-group': tr('비밀값 묶음'),
  'cd-candidate': tr('자동 배포 후보'),
  'ingress-host': tr('인그레스 주소'),
  'network-route': tr('테넌트 간 연결'),
  'virtual-bridge': tr('가상 브릿지'),
  'ai-change': tr('코디네이터'),
  'incident-action': tr('장애 대응'),
};
export const approvalKind = (k: string) => APPROVAL_KIND[k as ApprovalKind] ?? k;

const ROLE: Record<DeciderRole, string> = {
  'system-admin': tr('시스템 관리자'),
  'tenant-admin': tr('테넌트 관리자'),
  tenant: tr('테넌트 구성원'),
  'cd-approver': tr('자동 배포 승인자'),
  password: tr('비밀번호를 아는 사람'),
};
/** 누가 결정하는가 한 줄. 테넌트가 붙은 역할은 "shop 테넌트 관리자" */
export const decidersText = (a: Pick<Approval, 'deciders'>) =>
  a.deciders.map((d) => (d.tenant && d.role !== 'system-admin' ? `${d.tenant} ${ROLE[d.role as DeciderRole] ?? d.role}` : (ROLE[d.role as DeciderRole] ?? d.role))).join(', ') || '—';

/** 비밀값 묶음은 거절 대신 배포 취소(계약 5절: Deny 없음) */
export const canDeny = (a: Pick<Approval, 'kind'>) => a.kind !== 'secret-group';

/** 만료가 지났으면 pending이라도 결정 단추를 끈다(7절). now는 ms */
export const decidable = (a: Pick<Approval, 'state' | 'canDecide' | 'expiresAt'>, now: number) => a.state === 'pending' && a.canDecide && !(a.expiresAt && a.expiresAt <= now);

/** 남은 시간 글. 만료 없음이면 undefined */
export function approvalLeft(expiresAt: number, now: number): string | undefined {
  if (!expiresAt) return undefined;
  const ms = expiresAt - now;
  if (ms <= 0) return tr('만료됨');
  const m = Math.ceil(ms / 60_000);
  if (m < 60) return tr('{m}분 남음', { m });
  const h = Math.floor(m / 60);
  if (h < 24) return tr('{h}시간 남음', { h });
  return tr('{d}일 남음', { d: Math.floor(h / 24) });
}

export const approvalKey = (a: Pick<Approval, 'kind' | 'id'>) => `${a.kind}/${a.id}`;

/** 거절 이유 상한(계약 4절) */
export const REASON_MAX = 300;

/**
 * 결정 본문. 결과 불명은 상태가 아니라 보낸 쪽이 op ID를 들고 있는 표시라, 다시 보낼 때는 같은 opId를 쓴다(3절).
 * 비밀번호는 이 본문으로만 보내고 어디에도 남기지 않는다.
 */
export function decideBody(a: Pick<Approval, 'revision'>, opId: string, reason?: string, passwords?: Record<string, string>, confirmName?: string) {
  const r = reason?.trim().slice(0, REASON_MAX);
  return {
    opId,
    expected: a.revision,
    ...(r ? { reason: r } : {}),
    ...(passwords && Object.keys(passwords).length ? { passwords } : {}),
    ...(confirmName ? { confirmName } : {}),
  };
}

/** 거절 본문 (opId 없음) */
export function denyBody(a: Pick<Approval, 'revision'>, reason?: string) {
  const r = reason?.trim().slice(0, REASON_MAX);
  return { expected: a.revision, ...(r ? { reason: r } : {}) };
}

/** '결과 확인 중': 이 항목에 대해 보낸 op가 아직 끝나지 않았다 (결정 단추를 두지 않는다) */
export const checking = (a: Pick<Approval, 'waiting'>) => !!a.waiting?.length;

/** 결정 경로 (id에 /가 들어 있어 통째로 감싼다) */
export const decidePath = (a: Pick<Approval, 'kind' | 'id'>, what: 'approve' | 'deny') => `/approvals/${encodeURIComponent(a.kind)}/${encodeURIComponent(a.id)}/${what}`;

/** 이 범위의 승인 대기 화면에 보일 항목. 클러스터는 클러스터 항목과 시스템 관리자가 결정하는 항목, 테넌트는 그 테넌트 항목 */
export function inScope(a: Pick<Approval, 'scope' | 'deciders'>, scope: { kind: 'cluster' } | { kind: 'tenant'; tenant: string }): boolean {
  if (scope.kind === 'tenant') return a.scope.tenant === scope.tenant;
  return a.scope.level === 'cluster' || a.deciders.some((d) => d.role === 'system-admin');
}

/** 내가 지금 결정할 수 있는 수 (아래 탭 · 메뉴 숫자) */
export const myTurn = (items: Approval[], now: number) => items.filter((a) => decidable(a, now) && !checking(a));
