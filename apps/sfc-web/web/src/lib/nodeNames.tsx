// SPDX-License-Identifier: Apache-2.0
import { useSyncExternalStore } from 'react';

/**
 * 노드 내부 id(16자리 16진수) → 사람이 부르는 이름 (#1587). 노드 목록을 읽을 때마다 채운다(nodesOverview).
 * 화면은 이름을 보이고, 주소(URL)와 요청에는 계속 id를 쓴다. 모르는 id는 id 그대로 보인다.
 */
const names = new Map<string, string>();
const listeners = new Set<() => void>();
let version = 0;

export function rememberNodeNames(nodes: { id: string; name?: string }[]) {
  let changed = false;
  for (const n of nodes) {
    if (!n.id || !n.name || n.name === n.id || names.get(n.id) === n.name) continue;
    names.set(n.id, n.name);
    changed = true;
  }
  if (!changed) return;
  version++;
  for (const l of listeners) l();
}

/** 지금 아는 이름(없으면 id). 문장 안 자리값처럼 다시 그리지 않아도 되는 곳에 쓴다 */
export const nodeName = (id: string | undefined): string => (id ? (names.get(id) ?? id) : '');

/** 이름 (짧은 id…): 기록처럼 어느 노드인지 id로도 대조해야 하는 곳. 이름을 모르면 id 그대로 */
export const nodeLabel = (id: string | undefined): string => {
  if (!id) return '';
  const n = names.get(id);
  return n && n !== id ? `${n} (${id.length > 8 ? `${id.slice(0, 8)}…` : id})` : id;
};

const subscribe = (l: () => void) => (listeners.add(l), () => void listeners.delete(l));
/** 이름이 늦게 들어와도 다시 그린다 */
export function useNodeName(): (id: string | undefined) => string {
  useSyncExternalStore(subscribe, () => version);
  return nodeName;
}

/** 노드 이름을 보인다. title에는 내부 id */
export function NodeName({ id, className }: { id: string | undefined; className?: string }) {
  const name = useNodeName()(id);
  return (
    <span className={className} title={id && name !== id ? id : undefined}>
      {name}
    </span>
  );
}

/** 시험용 */
export function resetNodeNames() {
  names.clear();
  version++;
}

/** 확인용으로 적은 글이 이 노드인지: 이름이나 내부 id 둘 다 받는다 */
export const typedNode = (typed: string, id: string) => typed === id || typed === nodeName(id);
