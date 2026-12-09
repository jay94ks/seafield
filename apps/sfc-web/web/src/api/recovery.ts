// SPDX-License-Identifier: Apache-2.0

// 복구 카드 웹 API (docs/reference/web-api/65-recovery-cards.md).
// 응답의 card(칸 값 100개)는 부른 화면의 메모리에만 둔다. 저장소·로그·URL·초안에 넣지 않는다.
import { api, enc, newOpId } from './client';
import type { DOp } from './dto';
import type { RecoveryCardSheet } from '../lib/recoveryCard';

export interface RecoveryChallenge {
  ticketId: string;
  /** 물을 칸 번호 10개(00–99). 이 순서대로 답한다 */
  cells: number[];
  deadline: string;
}
export type RecoveryAnswerReply = { matched: true; card: RecoveryCardSheet; expiresAt: string; user: { id: string; username: string } } | { matched: false; left: number };

/** 로그인 없이: 물을 칸 10개. 어떤 거절이든 403 denied */
export const recoveryChallenge = (username: string) => api.post<RecoveryChallenge>('/auth/recovery/challenge', { username });
/** 일련번호와 10칸. ticketId는 한 번만 쓴다(결과와 상관없이). 다시 보내지 않는다 */
export const recoveryAnswer = (ticketId: string, serial: string, answers: number[]) => api.post<RecoveryAnswerReply>('/auth/recovery/answer', { ticketId, serial, answers });
/** 복구 로그인에서 새 비밀번호. 비밀번호는 이 요청에만 싣고 어디에도 두지 않는다 */
export const recoveryPassword = (expected: number, password: string, opId = newOpId()) => api.post<{ op: DOp; credential: string }>('/auth/recovery/password', { opId, expected, password });

/** 첫 카드: credential은 sfcd 카탈로그 줄(PascalCase) 그대로 add-credential·issue-initial-credential의 RecoveryCard에 돌려보낸다 */
export interface NewRecoveryCard {
  credential: Record<string, unknown>;
  card: RecoveryCardSheet;
}
/** 본인 첫 키와 함께. 이미 키·비밀번호를 가진 적 있으면 403 denied (카드 단계 없이 진행) */
export const newMyRecoveryCard = () => api.post<NewRecoveryCard>('/me/recovery-card', {});
/** 시스템 관리자가 새 계정의 첫 비밀번호와 함께 */
export const newUserRecoveryCard = (username: string) => api.post<NewRecoveryCard>(`/users/${enc(username)}/recovery-card`, {});

/** 카드 줄 상태 (method recovery-card) */
export interface RecoveryState {
  /** 일련번호 앞 4자 (전체는 카드에만 있다) */
  serialPrefix: string;
  issuedAt: string;
  failures: number;
  locked: boolean;
}
/** 틀릴 수 있는 횟수: 3번 넘게 틀리면 잠김 */
export const RECOVERY_TRIES = 3;
export type CardStatus = 'ok' | 'off' | 'locked';
export const cardStatus = (enabled: boolean, r: RecoveryState | undefined): CardStatus => (r?.locked ? 'locked' : enabled ? 'ok' : 'off');
/** 화면에 보이는 일련번호: 앞 4자 (T72T-…) */
export const serialHead = (prefix: string) => `${prefix.replace(/[^0-9A-Za-z]/g, '').toUpperCase().slice(0, 4)}-…`;
