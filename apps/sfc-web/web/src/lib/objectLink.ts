// SPDX-License-Identifier: Apache-2.0

import { paths } from './paths';

// 작업(op)이 가리키는 객체의 화면 주소 (UI 개편 계획 P1). op의 target은 화면에 보이려고 붙인 글이라
// 호출한 곳마다 모양이 달라서(`node/<id>`, `app/<이름>`, 사용자 이름, 라벨 …), 확실한 모양만 객체로 읽고
// 나머지는 링크 없이 글로 둔다. 잘못된 곳으로 보내는 것보다 링크가 없는 편이 낫다.

export interface ObjectRef {
  kind: 'node' | 'app' | 'volumes';
  /** 그 객체의 화면 */
  to: string;
}

/** target이 맨 id로 노드를 가리키는 동작(그 동작을 보낸 화면이 노드 id를 target으로 넣는다) */
const NODE_ACTIONS = new Set([
  'invite-node', 'promote-node', 'demote-node', 'cordon-node', 'uncordon-node', 'drain-node', 'isolate-node', 'restore-node',
  'remove-node', 'force-remove-node', 'resume-node-operation', 'rotate-node-operations', 'rotate-node-identity', 'reconnect-tunnel',
  'set-node-cli-policy', 'add-node-storage', 'set-node-storage-policy', 'set-node-archive-default', 'drain-node-storage', 'remove-node-storage',
]);

/** op의 대상 객체. 알 수 없으면 undefined */
export function opObject(op: { action: string; tenant?: string; target?: string }): ObjectRef | undefined {
  const target = (op.target ?? '').trim();
  if (!target) return undefined;
  const slash = target.indexOf('/');
  if (slash > 0) {
    const kind = target.slice(0, slash);
    const name = target.slice(slash + 1);
    if (!name || name.includes('/')) return undefined;
    switch (kind) {
      case 'node':
        return { kind: 'node', to: paths.node(name) };
      case 'app':
        return op.tenant ? { kind: 'app', to: paths.app(op.tenant, name) } : undefined;
      case 'volume':
        return op.tenant ? { kind: 'volumes', to: paths.volumes(op.tenant) } : undefined;
    }
    return undefined;
  }
  if (NODE_ACTIONS.has(op.action) && !/\s/.test(target)) return { kind: 'node', to: paths.node(target) };
  return undefined;
}
