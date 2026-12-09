// SPDX-License-Identifier: Apache-2.0

// 승인 대기 숫자 (메뉴 · 아래 탭 · 범위 시트 · 대시보드가 같이 쓴다). GET /approvals 한 번으로 읽는 사람이 보는 모든 범위를 받는다.
import { createContext, useContext, type ReactNode } from 'react';
import { approvalsList } from '../api/endpoints';
import { useSession } from '../auth/session';
import { inScope, myTurn, type Approval } from './approvals';
import { approvalsLive } from './liveTopics';
import { DEFAULT_POLL_MS, usePoll } from './usePoll';
import type { Scope } from './scopePaths';

const Ctx = createContext<Approval[] | undefined>(undefined);

export function ApprovalCountsProvider({ children }: { children: ReactNode }) {
  const session = useSession();
  const q = usePoll((s) => approvalsList(undefined, ['pending'], s).then((r) => r.items).catch(() => undefined), [session.user.username], DEFAULT_POLL_MS, approvalsLive);
  return <Ctx.Provider value={q.data}>{children}</Ctx.Provider>;
}

/** 이 범위에서 내가 결정할 승인 수. 아직 읽지 못했으면 0 */
export function useApprovalCount(scope: Scope | undefined): number {
  const items = useContext(Ctx);
  if (!items || !scope) return 0;
  return myTurn(items.filter((a) => inScope(a, scope)), Date.now()).length;
}

/** 읽는 사람이 보는 모든 범위의 승인 대기 (아직 읽지 못했으면 undefined) */
export const useApprovalItems = () => useContext(Ctx);
