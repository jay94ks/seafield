// SPDX-License-Identifier: Apache-2.0

// 범위 주소(/c/…, /t/{테넌트}/…)를 화면 상태와 잇는다 (캔버스 v2 Shell).
import { createContext, useCallback, useContext, useEffect } from 'react';
import { Link, Navigate, Outlet, useLocation, useParams } from 'react-router-dom';
import { useAuth, useSession } from '../auth/session';
import { isV1Path, toV1, toV2 } from '../lib/scopePaths';
import { PageHeader } from '../components/ui';
import { Empty } from '../components/states';
import { tr } from '../i18n';

/** 지금 주소를 v1 주소로. 화면 안에서 "지금 어느 탭인가"를 v1 주소로 판단하는 곳에 쓴다 */
export function useV1Path(): string {
  return toV1(useLocation().pathname);
}

/** v1 주소를 지금 범위의 v2 주소로 바꾸는 함수. 바꿀 수 없으면(테넌트 없음) 그대로 둔다 */
export function useToV2(): (to: string) => string {
  const { tenant, session } = useAuth();
  const admin = !!session?.user.systemAdmin;
  return useCallback((to: string) => (to.startsWith('/') ? (toV2(to, { tenant, admin }) ?? to) : to), [tenant, admin]);
}

/** /t/{테넌트}/… : 주소의 테넌트를 지금 테넌트로 맞춘 뒤에 화면을 그린다 */
export function TenantScope() {
  const { tenant: want = '' } = useParams();
  const { tenant, setTenant } = useAuth();
  const session = useSession();
  const allowed = session.user.systemAdmin || session.tenants.some((t) => t.id === want);
  useEffect(() => {
    if (allowed && want && want !== tenant) setTenant(want);
  }, [allowed, want, tenant, setTenant]);
  if (!allowed) return <Nothing title={tr('없는 테넌트')} what={tr('이 테넌트가 없거나 구성원이 아닙니다.')} />;
  if (want !== tenant) return null;
  return <Outlet />;
}

/** 노드 셸 권한만 받은 사람(클러스터 관리자 아님, 허용 노드 1개 이상) */
// undefined: 아직 읽는 중 (클러스터 주소로 바로 들어왔을 때 읽기 전에 내보내지 않게)
export const ShellOnlyContext = createContext<boolean | undefined>(false);
export const useShellOnly = () => !!useContext(ShellOnlyContext);

const NODE_SUBPAGES = new Set(['consensus', 'cluster-apps', 'vps', 'owned-vps']);

/** /c/… : 클러스터 범위는 클러스터 관리자만. 노드 셸 권한만 받은 사람은 노드(셸)만 */
export function ClusterScope() {
  const session = useSession();
  const known = useContext(ShellOnlyContext);
  const shellOnly = !!known;
  const path = useLocation().pathname.split('/').filter(Boolean);
  if (session.user.systemAdmin) return <Outlet />;
  if (known === undefined) return null;
  if (!shellOnly) return <Navigate to="/" replace />;
  if (path[1] !== 'nodes' || NODE_SUBPAGES.has(path[2] ?? '')) return <Navigate to="/c/nodes" replace />;
  return <Outlet />;
}

/** /c/nodes: 노드 셸 권한만 받은 사람에게는 셸을 열 수 있는 노드만 */
export function NodesHome({ full, shell }: { full: JSX.Element; shell: JSX.Element }) {
  return useShellOnly() ? shell : full;
}

function Nothing({ title, what }: { title: string; what: string }) {
  return (
    <>
      <PageHeader title={title} />
      <Empty kind="scope" title={title} action={<Link to="/" className="btn sm">{tr('대시보드로')}</Link>}>
        {what}
      </Empty>
    </>
  );
}

/** 옛 주소로 들어오면 같은 화면의 새 주소로 넘긴다. 없는 주소면 '없는 화면' */
export function V1Redirect() {
  const loc = useLocation();
  const { tenant, session } = useAuth();
  if (isV1Path(loc.pathname)) {
    const to = toV2(loc.pathname, { tenant, admin: !!session?.user.systemAdmin });
    if (to) return <Navigate to={to + loc.search + loc.hash} state={loc.state} replace />;
    return <Nothing title={tr('테넌트가 없습니다')} what={tr('이 화면은 테넌트 안에서 엽니다. 테넌트 구성원이 되면 볼 수 있습니다.')} />;
  }
  return <Nothing title={tr('없는 화면')} what={tr('주소를 확인해 주세요.')} />;
}
