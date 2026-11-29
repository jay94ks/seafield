// SPDX-License-Identifier: Apache-2.0

// root 컨테이너 관리자 허가(devel/design/root-containers.md). 계약: internal/web/server/root_grants.go.
// 노드가 root 컨테이너를 띄우려면 그 노드의 node.yaml containers.root 허용과 이 허가가 둘 다 있어야 한다.
// 관리자는 모두 보고, 다른 사용자는 자기 테넌트 것만 본다.
import { api } from './client';

export interface RootGrant {
  node: string;
  tenants: string[];
}
export interface RootGrantsView {
  revision: number;
  grants: RootGrant[];
}

export const rootGrants = (s?: AbortSignal) => api.get<RootGrantsView>('/cluster/root-grants', s);

/** node에 허가된 테넌트(정렬됨) */
export const grantedOn = (v: RootGrantsView | undefined, node: string) => v?.grants.find((g) => g.node === node)?.tenants ?? [];
