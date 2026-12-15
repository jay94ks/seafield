// SPDX-License-Identifier: Apache-2.0

// v2 화면 주소를 만드는 곳. 화면은 주소를 손으로 이어 붙이지 않고 여기서 받는다
// (UI 개편 계획 P0, devel/notes/ui-overhaul.md). 옛 v1 주소(/servers, /deploy …)로 링크를 만들면
// 들어올 때마다 넘김(V1Redirect)을 거치고 테넌트를 잃을 수 있다.

const enc = encodeURIComponent;

export const paths = {
  nodes: () => '/c/nodes',
  node: (id: string) => `/c/nodes/${enc(id)}`,
  clusterLog: () => '/c/log',
  apps: (tenant: string) => `/t/${enc(tenant)}/apps`,
  appsArchived: (tenant: string) => `/t/${enc(tenant)}/apps/-/archived`,
  app: (tenant: string, app: string) => `/t/${enc(tenant)}/apps/${enc(app)}`,
  /** 앱 버전 비교: from < to. 두 버전의 원문 차이를 연다 */
  appCompare: (tenant: string, app: string, from: number, to: number) => `/t/${enc(tenant)}/apps/${enc(app)}/revisions?from=${Math.min(from, to)}&to=${Math.max(from, to)}`,
  networks: (tenant: string) => `/t/${enc(tenant)}/network`,
  /** 허브. 망 이름이 dns·routes 같은 고정 주소나 change와 겹쳐도 닿도록 '-' 칸을 둔다(apps/-/new와 같은 방식) */
  network: (tenant: string, name: string) => `/t/${enc(tenant)}/network/-/${enc(name)}`,
  networkChange: (tenant: string, name: string) => `/t/${enc(tenant)}/network/${enc(name)}/change`,
  networkDns: (tenant: string, name?: string) => `/t/${enc(tenant)}/network/dns${name ? `?net=${enc(name)}` : ''}`,
  ingress: (tenant: string) => `/t/${enc(tenant)}/ingress`,
  ingressApp: (tenant: string, app: string) => `/t/${enc(tenant)}/ingress/${enc(app)}`,
  /** 호스트 허브. 호스트 이름이 앱 이름 칸과 겹치지 않도록 '-' 칸을 둔다 */
  ingressHost: (tenant: string, app: string, host: string) => `/t/${enc(tenant)}/ingress/-/${enc(app)}/${enc(host)}`,
  /** 도메인 상세 (시스템 > 도메인·인증서). 주소 끝이 '.com'이라 탭 이름을 늘 붙인다 */
  domain: (domain: string) => `/system/domains/${enc(domain)}/records`,
  certs: () => '/system/domains/certs',
  cert: (id: string) => `/system/domains/certs/${enc(id)}`,
  volumes: (tenant: string) => `/t/${enc(tenant)}/data`,
  /** 허브. 볼륨 이름이 vault 같은 고정 주소와 겹쳐도 닿도록 '-' 칸을 둔다(apps/-/new와 같은 방식) */
  volume: (tenant: string, name: string) => `/t/${enc(tenant)}/data/-/${enc(name)}`,
  vault: (tenant: string) => `/t/${enc(tenant)}/data/vault`,
  /** 테넌트의 작업 기록. op를 주면 그 작업 줄을 연다 */
  log: (tenant: string, op?: string) => `/t/${enc(tenant)}/log${op ? `?focus=${enc(op)}` : ''}`,
};
