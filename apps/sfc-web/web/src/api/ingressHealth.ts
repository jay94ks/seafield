// SPDX-License-Identifier: Apache-2.0
import { api } from './client';

/** 인그레스 backend 건강 상태 (web-api 72). 시각은 모두 Unix 밀리초 */
export interface IngressDownBackend {
  node: string;
  key: string;
  /** 클러스터 앱은 없다 */
  tenant?: string;
  app?: string;
  service: string;
  backend: string;
  generation: number;
  /** 마지막으로 down을 확인한 때 */
  at?: number;
  /** 잡힌 재검사 */
  recheckAt?: number;
  /** 요청이 없을 때 대신 하는 검사(recheckAt과 둘 중 하나) */
  lateAt?: number;
}
export interface IngressHealthNode {
  node: string;
  down: number;
  /** 한 응답에 다 담지 못해 down과 items가 일부다 */
  truncated?: boolean;
  /** 그 노드에 인그레스가 없음 */
  unavailable?: boolean;
  error?: string;
  checked?: number;
}
export interface IngressHealth {
  items: IngressDownBackend[];
  nodes: IngressHealthNode[];
  /** 즉시 검사에서만: 검사한 수 합계 */
  checked?: number;
}

const norm = (r: Partial<IngressHealth> | null): IngressHealth => ({ ...r, items: r?.items ?? [], nodes: r?.nodes ?? [] });

export const ingressHealth = async (signal?: AbortSignal, node?: string): Promise<IngressHealth> =>
  norm(await api.get<IngressHealth>(`/ingress/health${node ? `?node=${encodeURIComponent(node)}` : ''}`, signal));
export const ingressHealthCheck = async (node?: string): Promise<IngressHealth> => norm(await api.post<IngressHealth>('/ingress/health/check', node ? { node } : {}));
