// SPDX-License-Identifier: Apache-2.0

// 방화벽 기본값 화면의 노드별 값: 노드 하나가 보낸 알림에는 그 노드만 다시 묻는다.

import type { DFirewall } from '../api/dto';
import type { LiveTopic } from './usePoll';
import { serversLive } from './liveTopics';

export type FirewallRow = { id: string; fw?: DFirewall; error?: boolean };

/**
 * all: 노드 목록과 모든 노드의 방화벽. one: 노드 하나(실패는 error 줄).
 * 노드 기록(들어옴·나감)이 바뀌면 all, 그 밖의 노드 알림은 그 노드의 줄만 one으로 바꾼다.
 */
export const firewallRowsLive = (all: (s: AbortSignal) => Promise<FirewallRow[]>, one: (id: string, s: AbortSignal) => Promise<FirewallRow>): LiveTopic<FirewallRow[]> => ({
  match: serversLive.match,
  spaced: true,
  patch: async (rows, refs, signal) => {
    if (refs.some((r) => r.kind === 'node')) return all(signal);
    const changed = new Set(refs.map((r) => r.name));
    return Promise.all(rows.map((row) => (changed.has(row.id) ? one(row.id, signal) : row)));
  },
});
