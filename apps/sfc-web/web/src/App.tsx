// SPDX-License-Identifier: Apache-2.0

import { Navigate, Route, Routes, useLocation } from 'react-router-dom';
import { useAuth } from './auth/session';
import { AppShell } from './layout/AppShell';
import { LoginPage } from './pages/Login';
import { LoginInvitePage } from './pages/LoginInvite';
import { DashboardPage } from './pages/Dashboard';
import { HomePage } from './pages/Home';
import { usePhone } from './lib/viewport';
import { MHome } from './mobile/MHome';
import { AccountPage } from './pages/Account';
import { ServersPage, ConsensusPage } from './pages/Servers';
import { ClusterAppsPage } from './pages/ClusterApps';
import { VpsNodesPage } from './pages/VpsNodes';
import { OwnedVpsPage } from './pages/OwnedVps';
import { ServerDetailPage } from './pages/ServerDetail';
import { NodeShellListPage } from './pages/NodeShell';
import { TenantsPage, TenantDetailPage } from './pages/Tenants';
import { UsersPage } from './pages/Users';
import { DeployedAppsPage } from './pages/Deploy';
import { ArchivedAppsPage } from './pages/ArchivedApps';
import { DeployNewPage } from './pages/DeployNew';
import { AppContainerPage } from './pages/AppContainer';
import { AppDetailPage } from './pages/AppDetail';
import { IncidentPolicyPage, IncidentsPage } from './pages/Incidents';
import { IncidentGuidePage } from './pages/IncidentGuide';
import { AutoDeployRoute } from './pages/AutoDeploy';
import { ClusterFirewallPage } from './pages/ClusterPolicy';
import { BackupStoresPage, WebBackupPage } from './pages/ClusterBackup';
import { IncidentHooksPage } from './pages/IncidentHooks';
import { NetworkRoutesPage, NetworksPage, VolumesPage } from './pages/Shared';
import { NetworkDetailPage } from './pages/NetworkDetail';

import { VolumeDetailPage } from './pages/VolumeDetail';
import { NetworkBridgesPage } from './pages/Bridges';
import { NetworkDnsPage } from './pages/NetworkDns';
import { NetworkUpstreamsPage } from './pages/NetworkUpstreams';
import { NetworkUpstreamFailuresPage } from './pages/NetworkUpstreamStatus';
import { NetworkEgressPage } from './pages/NetworkEgress';
import { ClusterExternalRegistriesPage, ClusterRegistriesPage, ClusterSharedImagesPage } from './pages/ClusterRegistries';
import { VaultPage } from './pages/Vault';
import { LifecyclePage } from './pages/Lifecycle';
import { NetworkChangePage } from './pages/NetworkChange';
import { ImagesPage } from './pages/Images';
import { StandalonePage } from './pages/Standalone';
import { StandaloneNewPage } from './pages/StandaloneNew';
import { OpsResourcesPage } from './pages/OpsTabs';
import { OpsChangesPage } from './pages/OpsChanges';
import { OperationsPage } from './pages/Operations';
import { NotificationsPage, NotifyPrefsPage } from './pages/Notifications';
import { WebSettingsPage } from './pages/WebSettings';
import { ProvidersPage } from './pages/Providers';
import { AccessPolicyPage } from './pages/AccessPolicy';
import { AuditPage } from './pages/Audit';
import { OpsTrashPage } from './pages/OpsTrash';
import { Moved } from './components/Moved';
import { SETTINGS_MOVES } from './lib/moved';
import { ClusterScope, NodesHome, TenantScope, V1Redirect } from './layout/Scope';
import { IngressPage } from './pages/Ingress';
import { IngressDetailPage } from './pages/IngressDetail';
import { IngressHostPage } from './pages/IngressHost';
import { DomainsPage } from './pages/Domains';
import { DomainDetailPage } from './pages/DomainDetail';
import { CertsPage } from './pages/Certs';
import { CertDetailPage } from './pages/CertDetail';
import { AiSettingsPage } from './pages/AiSettings';
import { AiMcpPage } from './pages/AiMcp';
import { CoordinatorListPage, CoordinatorPage } from './pages/CoordinatorFull';
import { ApprovalsPage } from './pages/Approvals';
import { MKeySetupPage } from './mobile/MLogin';
import { RecoverPage } from './pages/Recover';

/** 홈: 넓은 화면은 홈 대시보드, 휴대폰은 MHome */
function HomeIndex() {
  return usePhone() ? <MHome /> : <HomePage />;
}

function RequireAuth({ children }: { children: JSX.Element }) {
  const { session, loading } = useAuth();
  const loc = useLocation();
  if (loading) return null;
  if (!session) return <Navigate to="/login" replace state={{ from: loc.pathname + loc.search }} />;
  // 복구 로그인은 새 수단을 정하는 화면 밖으로 가지 않는다 (web-api 65)
  if (session.method === 'recovery') return <Navigate to="/login/recover" replace />;
  return children;
}

export function App() {
  return (
    <Routes>
      <Route path="/login" element={<LoginPage />} />
      <Route path="/login/invite" element={<LoginInvitePage />} />
      <Route path="/login/recover" element={<RecoverPage />} />
      <Route
        path="/login/key"
        element={
          <RequireAuth>
            <MKeySetupPage />
          </RequireAuth>
        }
      />
      <Route
        element={
          <RequireAuth>
            <AppShell />
          </RequireAuth>
        }
      >
        {/* 로그인 직후 첫 화면: 홈 대시보드(캔버스 v2 HomeDashboard). 휴대폰은 MHome */}
        <Route index element={<HomeIndex />} />
        <Route path="account" element={<AccountPage />} />
        <Route path="account/notify" element={<NotifyPrefsPage />} />
        <Route path="notifications" element={<NotificationsPage />} />
        <Route path="coordinator" element={<CoordinatorPage />} />
        <Route path="coordinator/list" element={<CoordinatorListPage />} />
        {/* 옛 휴대폰 '더보기' 탭은 메뉴 서랍으로 바뀌었다 (캔버스 UI-M0 v2) */}
        <Route path="more/*" element={<Navigate to="/" replace />} />

        {/* 클러스터 범위 (캔버스 v2 Shell · Map) */}
        <Route path="c" element={<ClusterScope />}>
          <Route index element={<DashboardPage />} />
          <Route path="nodes" element={<NodesHome full={<ServersPage />} shell={<NodeShellListPage />} />} />
          <Route path="nodes/consensus" element={<ConsensusPage />} />
          <Route path="nodes/cluster-apps" element={<ClusterAppsPage />} />
          <Route path="nodes/vps" element={<VpsNodesPage />} />
          <Route path="nodes/owned-vps" element={<OwnedVpsPage />} />
          <Route path="nodes/:id/*" element={<ServerDetailPage />} />
          <Route path="tenants" element={<TenantsPage />} />
          <Route path="ingress" element={<IngressPage />} />
          <Route path="domains" element={<DomainsPage />} />
          <Route path="domains/certs" element={<CertsPage />} />
          <Route path="domains/certs/:name" element={<CertDetailPage />} />
          <Route path="domains/:domain/*" element={<DomainDetailPage />} />
          <Route path="images" element={<ClusterRegistriesPage />} />
          <Route path="images/shared" element={<ClusterSharedImagesPage />} />
          <Route path="images/external" element={<ClusterExternalRegistriesPage />} />
          <Route path="settings/policy" element={<NetworkEgressPage />} />
          <Route path="settings/policy/upstreams" element={<NetworkUpstreamsPage />} />
          <Route path="settings/policy/firewall" element={<ClusterFirewallPage />} />
          <Route path="settings/backup" element={<BackupStoresPage />} />
          <Route path="settings/backup/web" element={<WebBackupPage />} />
          {/* 정책·백업은 설정 안으로 접었다(UI P5): 옛 주소는 같은 화면의 새 주소로 */}
          {SETTINGS_MOVES.map(([from, to]) => (
            <Route key={from} path={`${from.slice('/c/'.length)}/*`} element={<Moved from={from} to={to} />} />
          ))}
          <Route path="users" element={<UsersPage />} />
          {/* 클러스터 기록 탭: 관리 변경 · 내 작업 · 전체 · 웹 설정 변경 · 지운 것 (캔버스 v39 Map). 기본은 관리 변경 */}
          <Route path="log" element={<Navigate to="changes" replace />} />
          <Route path="log/mine" element={<OperationsPage />} />
          <Route path="log/changes" element={<OpsChangesPage />} />
          <Route path="log/web" element={<AuditPage />} />
          <Route path="log/trash" element={<OpsTrashPage />} />
          <Route path="log/resources" element={<OpsResourcesPage />} />
          <Route path="approvals" element={<ApprovalsPage />} />
          <Route path="settings" element={<WebSettingsPage />} />
          <Route path="settings/ai" element={<AiSettingsPage />} />
          <Route path="settings/ai/mcp" element={<AiMcpPage />} />
          <Route path="settings/providers" element={<ProvidersPage />} />
          <Route path="settings/access" element={<AccessPolicyPage />} />
        </Route>

        {/* 테넌트 범위 */}
        <Route path="t/:tenant" element={<TenantScope />}>
          <Route index element={<DashboardPage />} />
          <Route path="apps" element={<DeployedAppsPage />} />
          <Route path="apps/-/new/*" element={<DeployNewPage />} />
          <Route path="apps/-/archived" element={<ArchivedAppsPage />} />
          <Route path="apps/-/lifecycle" element={<LifecyclePage />} />
          <Route path="apps/:app/c/:service/:instance/*" element={<AppContainerPage />} />
          <Route path="apps/:app/*" element={<AppDetailPage />} />
          <Route path="containers" element={<StandalonePage />} />
          <Route path="containers/-/new" element={<StandaloneNewPage />} />
          <Route path="automation" element={<IncidentsPage />} />
          <Route path="automation/cd" element={<AutoDeployRoute />} />
          <Route path="automation/cd/:app" element={<AutoDeployRoute />} />
          <Route path="automation/policy" element={<IncidentPolicyPage />} />
          <Route path="automation/guide" element={<IncidentGuidePage />} />
          <Route path="automation/hooks" element={<IncidentHooksPage />} />
          <Route path="automation/:id" element={<IncidentsPage />} />
          <Route path="images/*" element={<ImagesPage />} />
          <Route path="network" element={<NetworksPage />} />
          <Route path="network/dns" element={<NetworkDnsPage />} />
          <Route path="network/upstreams" element={<NetworkUpstreamsPage />} />
          <Route path="network/upstreams/failures" element={<NetworkUpstreamFailuresPage />} />
          <Route path="network/egress" element={<NetworkEgressPage />} />
          <Route path="network/bridges" element={<NetworkBridgesPage />} />
          <Route path="network/routes" element={<NetworkRoutesPage />} />
          <Route path="network/:name/change" element={<NetworkChangePage />} />
          <Route path="network/-/:name/*" element={<NetworkDetailPage />} />
          <Route path="ingress" element={<IngressPage />} />
          <Route path="ingress/-/:app/:host" element={<IngressHostPage />} />
          <Route path="ingress/:app" element={<IngressDetailPage />} />
          <Route path="data" element={<VolumesPage />} />
          <Route path="data/vault" element={<VaultPage />} />
          <Route path="data/-/:name/*" element={<VolumeDetailPage />} />
          <Route path="log" element={<OperationsPage />} />
          <Route path="log/changes" element={<OpsChangesPage />} />
          <Route path="log/resources" element={<OpsResourcesPage />} />
          <Route path="log/web" element={<AuditPage />} />
          <Route path="log/trash" element={<OpsTrashPage />} />
          <Route path="approvals" element={<ApprovalsPage />} />
          <Route path="settings/*" element={<TenantDetailPage />} />
        </Route>

        {/* 옛 주소(v1)는 같은 화면의 새 주소로 넘긴다 */}
        <Route path="*" element={<V1Redirect />} />
      </Route>
    </Routes>
  );
}
