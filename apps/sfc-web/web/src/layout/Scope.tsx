// SPDX-License-Identifier: Apache-2.0

// 범위 주소(/c/…, /t/{테넌트}/…)를 화면 상태와 잇는다 (캔버스 v2 Shell).
import { createContext, useCallback, useContext, useEffect } from 'react';
import { Link, Navigate, Outlet, useLocation, useNavigate, useParams } from 'react-router-dom';
import { useAuth, useSession } from '../auth/session';
import { isV1Path, OPEN_SCOPE_EVENT, toV1, toV2 } from '../lib/scopePaths';
import { ErrorScreen } from '../components/ErrorScreen';
import http404 from '../assets/brand/http/404.webp';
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
  if (!allowed) return <NoTenant name={want} />;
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

// 오류 화면 ① ② ③ (캔버스 v2 '공통 · 오류 화면'). 위쪽 막대와 왼쪽 메뉴는 그대로 두고 본문 자리에 그린다.

/** ① 없는 화면 */
function NotFound({ path }: { path: string }) {
  const navigate = useNavigate();
  return (
    <ErrorScreen
      code="404"
      image={http404}
      title={tr('없는 화면이에요')}
      why={path}
      actions={
        <>
          <Link to="/" className="btn primary">{tr('대시보드로')}</Link>
          <button type="button" className="btn" onClick={() => navigate(-1)}>{tr('뒤로')}</button>
        </>
      }
    >
      {tr('주소가 바뀌었거나 지워진 화면입니다. 왼쪽 메뉴에서 찾거나 대시보드로 가세요.')}
    </ErrorScreen>
  );
}

/** ② 없는 테넌트. 없음과 권한 없음을 같은 문구로 보여 이름이 있는지 알리지 않는다 */
function NoTenant({ name }: { name: string }) {
  const session = useSession();
  // 위쪽 범위 메뉴는 고를 것이 있을 때만 열린다(TopBar ScopeButton과 같은 조건)
  const shellOnly = useShellOnly();
  const canPick = session.user.systemAdmin || shellOnly || session.tenants.length > 1;
  return (
    <ErrorScreen
      code="404"
      image={http404}
      title={tr('테넌트 ‘{name}’을 열 수 없어요', { name })}
      why={`/t/${name}`}
      actions={
        <>
          {canPick && (
            <button type="button" className="btn primary" onClick={() => window.dispatchEvent(new Event(OPEN_SCOPE_EVENT))}>
              {tr('범위 바꾸기')}
            </button>
          )}
          <Link to="/" className={canPick ? 'btn' : 'btn primary'}>{tr('대시보드로')}</Link>
        </>
      }
    >
      {tr('없는 테넌트이거나 볼 권한이 없습니다. 위쪽 범위 버튼에서 다른 테넌트를 고르세요.')}
    </ErrorScreen>
  );
}

/** ③ 속한 테넌트 없음. 코드 없이 그림과 안내만, 테넌트 만들기는 시스템 관리자에게만 */
function NoTenants() {
  const session = useSession();
  return (
    <ErrorScreen
      title={tr('아직 속한 테넌트가 없어요')}
      size={180}
      actions={session.user.systemAdmin ? <Link to="/c/tenants" className="btn primary">{tr('클러스터 › 테넌트 만들기')}</Link> : undefined}
    >
      {tr('테넌트 관리자에게 구성원으로 넣어 달라고 요청하세요.')}
    </ErrorScreen>
  );
}

/** 옛 주소로 들어오면 같은 화면의 새 주소로 넘긴다. 없는 주소면 '없는 화면' */
export function V1Redirect() {
  const loc = useLocation();
  const { tenant, session } = useAuth();
  // 웹 데몬 알림이 작업을 /ops/{id}로 가리킨다(검수 5회차 #4). 작업 기록에서 그 줄을 연다.
  const op = /^\/ops\/([^/]+)\/?$/.exec(loc.pathname);
  if (op) {
    const admin = !!session?.user.systemAdmin;
    const to = tenant ? toV2('/system/ops', { tenant, admin }) : admin ? '/c/log' : undefined;
    if (to) return <Navigate to={`${to}?focus=${encodeURIComponent(decodeURIComponent(op[1]))}`} state={loc.state} replace />;
  }
  if (isV1Path(loc.pathname)) {
    const to = toV2(loc.pathname, { tenant, admin: !!session?.user.systemAdmin });
    if (to) return <Navigate to={to + loc.search + loc.hash} state={loc.state} replace />;
    return <NoTenants />;
  }
  return <NotFound path={loc.pathname} />;
}
