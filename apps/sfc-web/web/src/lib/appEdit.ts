// SPDX-License-Identifier: Apache-2.0

/** 앱 편집 폼이 모델을 바꾸는 동작 */
import { nodeId, type AppGraph, type EdgeKind, type GEdge, type GNode, type NodeKind } from './appGraph';

/** 아무 서비스도 쓰지 않게 된 공유 자원 선언을 함께 뺀다(이 동작이 마지막 연결을 끊은 것만) */
function dropOrphans(g: AppGraph, gone: GEdge[]): AppGraph {
  const lost = new Set(gone.filter((e) => e.kind === 'network' || e.kind === 'volume' || e.kind === 'secret').map((e) => e.to));
  for (const e of g.edges) lost.delete(e.to);
  return { ...g, nodes: g.nodes.filter((n) => !lost.has(n.id)) };
}

/** 연결 줄의 화면 키: 그 줄에서 고치는 값(경로·마운트)은 넣지 않는다. 넣으면 한 글자마다 줄이 새로 만들어져 입력 칸의 초점이 빠진다 */
export const edgeKey = (g: AppGraph, e: GEdge) => `${e.kind}:${e.from}:${e.to}:${g.edges.indexOf(e)}`;

export function removeEdge(g: AppGraph, id: string): AppGraph {
  return dropOrphans({ ...g, edges: g.edges.filter((e) => e.id !== id) }, g.edges.filter((e) => e.id === id));
}

export function removeService(g: AppGraph, id: string): AppGraph {
  const gone = g.edges.filter((e) => e.from === id || e.to === id);
  return dropOrphans({ nodes: g.nodes.filter((n) => n.id !== id), edges: g.edges.filter((e) => !gone.includes(e)) }, gone);
}

/** 서비스에 공유 자원이나 먼저 띄울 서비스를 잇는다 */
export function addLink(g: AppGraph, kind: Exclude<EdgeKind, 'route'>, from: string, name: string, id: string, props: (k: EdgeKind, to: GNode) => GEdge['props']): AppGraph {
  const toKind: NodeKind = kind === 'depends' ? 'service' : kind;
  const toId = nodeId(toKind, name);
  const old = g.nodes.find((n) => n.id === toId);
  const to: GNode = old ?? { id: toId, kind: toKind, name };
  return { nodes: old ? g.nodes : [...g.nodes, to], edges: [...g.edges, { id, kind, from, to: toId, props: props(kind, to) }] };
}
