// SPDX-License-Identifier: Apache-2.0

// 네트워크 화면의 틀 (캔버스 v2 화면 지도 · TenantNetworks 외 5): 제목 '네트워크', 탭 한 줄(망 · 도메인 이름 · 바깥 연결 · 외부 이름 확인 · 테넌트 간 연결 · 가상 브릿지),
// 탭마다 자기 설명(이 화면은)과 자기 내용. 가상 브릿지 탭(UI-5D)은 #704 계약.
import type { ReactNode } from 'react';
import { useScope } from '../layout/TopBar';
import { PolicyTabs } from './ClusterPolicy';
import { useTenantRole } from '../auth/session';
import { bridges, networks } from '../api/endpoints';
import type { Page, NetworkView } from '../api/types';
import { PageHeader } from '../components/ui';
import { Refresh } from '../components/Refresh';
import { Tabs } from '../components/Tabs';
import { usePoll } from '../lib/usePoll';
import { NoTenant } from './Deploy';
import { useRoutes, type RoutesQ } from './Routes';
import { networksLive } from '../lib/liveTopics';
import { tr } from '../i18n';

export const NET_NEED = tr('테넌트 관리자 권한 필요');

const emptyNets = (): Page<NetworkView> => ({ items: [], next: '', revision: 0, asOf: new Date().toISOString() });

/** 탭 줄 숫자와 화면 내용이 같이 쓰는 두 목록 */
export function useNetLists() {
  const role = useTenantRole();
  // 클러스터 범위(정책)에서는 테넌트 단계를 보이지 않는다
  const tenant = useScope()?.kind === 'cluster' ? '' : role.tenant;
  const nq = usePoll((s) => (tenant ? networks(tenant, s) : Promise.resolve(emptyNets())), [tenant], 0, networksLive(tenant));
  const rq = useRoutes(tenant ?? '');
  const bq = usePoll((s) => (tenant ? bridges(tenant, s) : Promise.resolve({ items: [], revision: 0 })), [tenant], 0, networksLive(tenant));
  return { tenant, nq, rq, bq };
}
export type BridgesQ = ReturnType<typeof useNetLists>['bq'];
export type NetsQ = ReturnType<typeof useNetLists>['nq'];

const count = (n?: number) => (n === undefined ? '' : ` (${n})`);

export function netTabs(nets?: number, routes?: number, brs?: number) {
  return [
    { to: '/shared/networks', label: tr('망{p0}', { p0: count(nets) }) },
    { to: '/shared/networks/dns', label: tr('도메인 이름') },
    { to: '/shared/networks/egress', label: tr('바깥 연결') },
    { to: '/shared/networks/upstreams', label: tr('외부 이름 확인') },
    { to: '/shared/networks/routes', label: tr('테넌트 간 연결{p0}', { p0: count(routes) }) },
    { to: '/shared/networks/bridges', label: tr('가상 브릿지{p0}', { p0: count(brs) }) },
  ];
}

export function NetFrame({ ids, actions, help, q, nq, rq, bq, children }: { ids: string; actions?: ReactNode; help: ReactNode; q: Parameters<typeof Refresh>[0]['q']; nq: NetsQ; rq: RoutesQ; bq?: BridgesQ; children: ReactNode }) {
  const { tenant } = useTenantRole();
  // 클러스터 범위(/c/settings/policy…)에서는 같은 화면이 정책 틀로 보인다: 제목 '정책', 정책 탭, 클러스터 단계만
  if (useScope()?.kind === 'cluster')
    return (
      <>
        <PageHeader title={tr('정책')} ids={ids} actions={<><Refresh q={q} />{actions}</>} />
        <PolicyTabs />
        {help}
        {children}
      </>
    );
  return (
    <>
      <PageHeader
        title={tr('네트워크')}
        ids={ids}
        actions={
          <>
            <Refresh q={q} />
            {tenant && actions}
          </>
        }
      />
      <Tabs label={tr('네트워크 탭')} items={netTabs(nq.data?.items.length, rq.data?.items.length, bq?.data?.items.length)} />
      {help}
      {!tenant ? <NoTenant /> : children}
    </>
  );
}
