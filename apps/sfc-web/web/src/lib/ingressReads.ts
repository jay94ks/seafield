// SPDX-License-Identifier: Apache-2.0
// 인그레스 화면(데스크톱)이 지금 보이는 것에 필요한 조회.

export interface IngressShown {
  /** 테넌트 화면 */
  inTenant: boolean;
  /** 경로·도메인 탭(트리 기록으로 그린다) */
  treeTab: boolean;
  /** 고른 노드·테넌트(테넌트 화면이면 그 테넌트) */
  pick: string;
  /** 긴급 차단 창이 열림 */
  dialog: boolean;
  /** 걸린 차단 중에 host만 가리켜 앱 이름을 목록에서 찾아야 하는 것이 있음 */
  hostBlocks: boolean;
}

/** all: 거르지 않은 GET /ingress(선택 칸·차단 창), filtered: 거른 GET /ingress, blocks: GET /ingress/blocks */
export const ingressReads = (s: IngressShown) => ({
  all: s.dialog || (!s.inTenant && (!s.treeTab || s.hostBlocks)),
  filtered: !!s.pick && !s.treeTab,
  blocks: !s.inTenant,
});
