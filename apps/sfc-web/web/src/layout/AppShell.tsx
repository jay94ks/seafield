// SPDX-License-Identifier: Apache-2.0

import { applyPrefs, loadPrefs } from '../lib/uiPrefs';
import { useEffect, useRef, useState, type ReactNode } from 'react';
import { Link, Outlet, useLocation, useNavigate } from 'react-router-dom';
import { API_MODE } from '../api/client';
import { nodesOverview, notifications, notifyPrefs, webSettings } from '../api/endpoints';
import { useAuth, useSession } from '../auth/session';
import { usePoll, DEFAULT_POLL_MS } from '../lib/usePoll';
import { ReloginDialog } from '../pages/Login';
import { SessionBand } from '../components/SessionBand';
import { MockBar } from './MockBar';
import { CoordinatorPanel, CoordinatorProvider } from '../components/Coordinator';
import { nodeShellPolicy } from '../api/nodeShell';
import { useViewport } from '../lib/viewport';
import { MobileShell } from '../mobile/MobileShell';
import { ApprovalCountsProvider } from '../lib/approvalCounts';
import { MobileTopProvider } from '../mobile/top';
import { GlobalSearch, useSearchHotkey } from '../components/GlobalSearch';
import { LiveBand } from '../components/LiveIndicator';
import { ScopeNav, TopBar } from './TopBar';
import { ShellOnlyContext } from './Scope';
import { startLive } from '../lib/live';
import { auditLive, nodeShellLive, notificationsLive, serversLive } from '../lib/liveTopics';
import { tr } from '../i18n';
import { DisconnectedScreen } from '../components/DisconnectedScreen';

interface NavItem {
  to: string;
  label: string;
  admin?: boolean;
  /** 노드 셸 권한만 받은 사람(시스템 관리자 아님)에게만 */
  shellOnly?: boolean;
  later?: string;
}
/** v1 메뉴. 휴대폰 틀(v1 그대로)과 찾기가 쓴다. 넓은 화면의 v2 메뉴는 TopBar.tsx의 ScopeNav */
export const NAV: { sect?: string; items: NavItem[] }[] = [
  {
    items: [
      { to: '/', label: tr('대시보드') },
      { to: '/servers', label: tr('노드'), admin: true },
      { to: '/deploy', label: tr('배포') },
      { to: '/node-shell', label: tr('노드 셸'), shellOnly: true },
      { to: '/standalone', label: tr('단독 컨테이너') },
      { to: '/images', label: tr('이미지 관리') },
      { to: '/incidents', label: tr('장애 대응') },
    ],
  },
  {
    sect: tr('공유 자원'),
    items: [
      { to: '/shared/networks', label: tr('망 · 연결') },
      { to: '/shared/ingress', label: tr('인그레스') },
      { to: '/shared/volumes', label: tr('데이터 저장소') },
      { to: '/shared/vault', label: tr('비밀값 보관함') },
      { to: '/shared/lifecycle', label: tr('상태 검사') },
    ],
  },
  {
    sect: tr('시스템'),
    items: [
      { to: '/system/tenants', label: tr('테넌트') },
      { to: '/system/domains', label: tr('외부 도메인'), admin: true },
      { to: '/system/users', label: tr('사용자'), admin: true },
      { to: '/system/ops', label: tr('작업 기록') },
      { to: '/system/ai', label: tr('AI 설정'), admin: true },
      { to: '/system/web', label: tr('웹 앱 설정'), admin: true },
    ],
  },
];

function useNow(ms: number) {
  const [, setT] = useState(0);
  useEffect(() => {
    const t = setInterval(() => setT((x) => x + 1), ms);
    return () => clearInterval(t);
  }, [ms]);
}

/** 알림 설정에서 브라우저 알림을 켰으면, 탭이 열려 있는 동안 새로 온 읽지 않은 알림을 띄운다(웹 푸시 없음). */
function useBrowserNotify(items: { id: string; title: string; text: string }[] | undefined) {
  const seen = useRef<Set<string> | null>(null);
  useEffect(() => {
    if (!items) return;
    const first = seen.current === null;
    const fresh = first ? [] : items.filter((n) => !seen.current!.has(n.id));
    seen.current = new Set([...(seen.current ?? []), ...items.map((n) => n.id)]);
    if (!fresh.length || typeof Notification === 'undefined' || Notification.permission !== 'granted') return;
    void notifyPrefs()
      .then((p) => {
        if (!p.prefs.browser) return;
        for (const n of fresh.slice(0, 3)) new Notification(n.title, { body: n.text, tag: n.id });
      })
      .catch(() => undefined);
  }, [items]);
}

export function AppShell() {
  return (
    <CoordinatorProvider>
      <MobileTopProvider>
        <ShellOnlyProvider>
          <ApprovalCountsProvider>
            <Shell />
          </ApprovalCountsProvider>
        </ShellOnlyProvider>
      </MobileTopProvider>
    </CoordinatorProvider>
  );
}


/** 노드 셸 권한만 받은 사람인지 (허용 노드가 0개면, 또는 403이면 아님). 클러스터 범위를 노드(셸)만으로 연다 */
function ShellOnlyProvider({ children }: { children: ReactNode }) {
  const session = useSession();
  const admin = session.user.systemAdmin;
  const shellGrant = usePoll((s) => (admin ? Promise.resolve(0) : nodeShellPolicy(s).then((p) => p.nodes.length).catch(() => 0)), [admin, session.user.username], 0, nodeShellLive);
  return <ShellOnlyContext.Provider value={admin ? false : shellGrant.data === undefined ? undefined : shellGrant.data > 0}>{children}</ShellOnlyContext.Provider>;
}

function Shell() {
  const session = useSession();
  const { expired, disconnected, clearDisconnected } = useAuth();
  const navigate = useNavigate();
  useNow(30_000);
  // 내 화면 설정(시간대·자동 갱신 주기·표 줄 간격)을 로그인한 계정 것으로 맞춘다
  useEffect(() => {
    const ctl = new AbortController();
    loadPrefs(ctl.signal).then(applyPrefs, () => undefined);
    return () => ctl.abort();
  }, [session.user.username]);
  // 실시간 반영 소켓: 로그인한 동안 하나
  // 세션이 만료되면 닫고, 그 자리에서 다시 로그인하면 새로 연다
  useEffect(() => (expired ? undefined : startLive()), [session.user.username, expired]);
  const notes = usePoll((s) => notifications(s, true, 20), [session.user.username], DEFAULT_POLL_MS, notificationsLive);
  // 노드 이름(#1587): 화면 곳곳이 노드 id 대신 이름을 보이도록 노드 목록을 한 번 읽어 둔다(노드가 바뀌면 다시)
  const { tenant: curTenant } = useAuth();
  usePoll((s) => (session.user.systemAdmin || curTenant ? nodesOverview(s, session.user.systemAdmin ? undefined : curTenant).catch(() => undefined) : Promise.resolve(undefined)), [session.user.systemAdmin, curTenant], 0, serversLive);
  const unread = notes.data?.unread ?? 0;
  useBrowserNotify(notes.data?.items);
  const vp = useViewport();
  const [finding, setFinding] = useState(false);
  useSearchHotkey(setFinding);
  // 노드 셸 권한만 받은 사람에게 '노드 셸' 메뉴. 허용 노드가 0개면(또는 403) 없다

  if (vp === 'phone')
    return (
      <div className="m-root">
        {API_MODE === 'mock' && <MockBar />}
        <MobileShell unread={unread} onFind={() => setFinding(true)} />
        {finding && <GlobalSearch onClose={() => setFinding(false)} />}
        {expired && <ReloginDialog onLoggedOut={() => navigate('/login')} />}
        <DisconnectedScreen />
      </div>
    );

  return (
    <div className="shell">
      <TopBar unread={unread} onFind={() => setFinding(true)} />
      <SessionBand />
      {API_MODE === 'mock' && <MockBar />}
      {disconnected && (
        <div className="banner-global" role="alert">
          <b>{tr('sfcd 연결이 끊겼습니다.')}</b> {' '}{tr('변경은 잠시 막아 둡니다. 보이는 내용은 마지막으로 읽은 값입니다. 다시 이어지면 이 띠는 저절로 사라지고 화면을 다시 읽습니다.')}<button type="button" className="btn sm" onClick={clearDisconnected}>
            {tr('다시 확인')}</button>
        </div>
      )}
      <LiveBand />
      {session.user.systemAdmin && <RestorePendingBand />}
      <div className="body">
        <ScopeNav />
        <main className="main" id="main">
          <div className="page">
            <Outlet />
          </div>
        </main>
        <PanelSlot />
      </div>
      {finding && <GlobalSearch onClose={() => setFinding(false)} />}
      {expired && <ReloginDialog onLoggedOut={() => navigate('/login')} />}
      <DisconnectedScreen />
    </div>
  );
}

/** 웹 데이터 되살리기가 대기 중이면 모든 시스템 관리자에게 위쪽 띠로 알린다(검수 5회차 #8). 되살리기 준비·취소는 설정 변경 기록에 남아 그 알림으로 다시 읽는다 */
function RestorePendingBand() {
  const q = usePoll((s) => webSettings(s).catch(() => undefined), [], 60_000, auditLive(undefined));
  if (!q.data?.info.restorePending) return null;
  return (
    <div className="banner-global" role="status">
      <b>{tr('웹 데이터 되살리기 대기 중')}</b> {' '}{tr('웹 서버를 다시 시작하면 고른 백업으로 바뀝니다. 그 전까지 바꾼 웹 설정은 되살린 뒤 사라집니다.')}{' '}
      <Link className="btn sm" to="/c/backup">
        {tr('웹 백업 열기')}</Link>
    </div>
  );
}

function PanelSlot() {
  const loc = useLocation();
  return loc.pathname.startsWith('/coordinator') ? null : <CoordinatorPanel />;
}
