// SPDX-License-Identifier: Apache-2.0

// 휴대폰 틀 (캔버스 UI-M0 v2): PC와 같은 위쪽 막대(로고 · 범위 · 찾기 · 계정) + 화면 머리 + 아래 탭 5개(대시보드 · 승인 대기 · 알림 · 코디네이터 · 메뉴).
// 왼쪽 메뉴만 메뉴 서랍으로 바뀌고, 데이터·권한·주소는 데스크톱과 같다.
import { retryDelay } from '../lib/backoff';
import { createContext, useContext, useEffect, useRef, useState, type ReactNode } from 'react';
import { Link, NavLink, Outlet, useLocation, useNavigate } from 'react-router-dom';
import { toV1, type Scope } from '../lib/scopePaths';
import { api } from '../api/client';
import { opsList } from '../api/endpoints';
import { useApprovalCount, useApprovalItems } from '../lib/approvalCounts';
import { inScope, myTurn } from '../lib/approvals';
import { BrandMark } from '../components/BrandMark';
import { groupNav } from '../layout/navGroups';
import { clusterItems, Kind, tenantItems, useScope, type NavItem } from '../layout/TopBar';
import { useShellOnly } from '../layout/Scope';
import { usePoll } from '../lib/usePoll';
import { opsLive } from '../lib/liveTopics';
import { useAuth, useSession } from '../auth/session';
import { ago, until } from '../lib/format';
import { refreshAll } from '../lib/usePoll';
import { useToast } from '../components/Toast';
import { useCoordinator } from '../components/Coordinator';
import { ReloginDialog } from '../pages/Login';
import { ActionSheet, Sheet } from './Sheet';
import { isTabRoot, isWideOnly, parentOf, tabOf, titleFor, useMobileTopState } from './top';
import { tr } from '../i18n';
import { SessionBand } from '../components/SessionBand';

// ── 연결 상태: 끊기면 승인 단추를 흐리게 한다 (UI-M7) ──
const OfflineCtx = createContext(false);
export const useOffline = () => useContext(OfflineCtx);

function useConnection() {
  const { disconnected, clearDisconnected } = useAuth();
  const [online, setOnline] = useState(() => (typeof navigator === 'undefined' ? true : navigator.onLine));
  const [since, setSince] = useState<string>();
  const [tries, setTries] = useState(0);
  const off = !online || disconnected;
  useEffect(() => {
    const up = () => setOnline(true);
    const down = () => setOnline(false);
    window.addEventListener('online', up);
    window.addEventListener('offline', down);
    return () => {
      window.removeEventListener('online', up);
      window.removeEventListener('offline', down);
    };
  }, []);
  useEffect(() => {
    if (!off) {
      setSince(undefined);
      setTries(0);
      return;
    }
    setSince((s) => s ?? new Date().toISOString());
    // 다시 연결: 세션을 물어 되면 바로 새로 읽는다. 간격은 시도마다 늘린다(10→20→40→최대 60초)
    let n = 0;
    let t: number | undefined;
    let stopped = false;
    const arm = () => {
      t = window.setTimeout(() => {
        n += 1;
        setTries(n);
        api
          .get('/auth/session')
          .then(() => {
            setOnline(true);
            clearDisconnected();
            refreshAll();
          })
          .catch(() => undefined)
          .finally(() => {
            if (!stopped) arm();
          });
      }, retryDelay(n));
    };
    arm();
    return () => {
      stopped = true;
      window.clearTimeout(t);
    };
  }, [off, clearDisconnected]);
  return { off, since, tries };
}

// ── 끌어 내려 새로 고침 ──
function usePullToRefresh(ref: React.RefObject<HTMLDivElement>) {
  const [pull, setPull] = useState(0);
  const [busy, setBusy] = useState(false);
  const st = useRef<{ y: number; on: boolean }>({ y: 0, on: false });
  useEffect(() => {
    const el = ref.current;
    if (!el) return;
    const start = (e: TouchEvent) => {
      st.current = { y: e.touches[0].clientY, on: el.scrollTop <= 0 };
    };
    const move = (e: TouchEvent) => {
      if (!st.current.on) return;
      const dy = e.touches[0].clientY - st.current.y;
      setPull(dy > 0 ? Math.min(dy, 90) : 0);
    };
    const end = () => {
      if (st.current.on) {
        setPull((p) => {
          if (p >= 60) {
            setBusy(true);
            refreshAll();
            window.setTimeout(() => setBusy(false), 900);
          }
          return 0;
        });
      }
      st.current.on = false;
    };
    el.addEventListener('touchstart', start, { passive: true });
    el.addEventListener('touchmove', move, { passive: true });
    el.addEventListener('touchend', end);
    return () => {
      el.removeEventListener('touchstart', start);
      el.removeEventListener('touchmove', move);
      el.removeEventListener('touchend', end);
    };
  }, [ref]);
  return { pull, busy };
}

const svg = (body: ReactNode) => (
  <svg width={22} height={22} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
    {body}
  </svg>
);
const ICON = {
  dash: svg(<><rect x="3" y="3" width="7" height="7" rx="1" /><rect x="14" y="3" width="7" height="7" rx="1" /><rect x="3" y="14" width="7" height="7" rx="1" /><rect x="14" y="14" width="7" height="7" rx="1" /></>),
  appr: svg(<><path d="M9 11l3 3 8-8" /><path d="M20 12v7a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h11" /></>),
  noti: svg(<><path d="M6 8a6 6 0 1 1 12 0c0 7 3 9 3 9H3s3-2 3-9" /><path d="M10.3 21a1.9 1.9 0 0 0 3.4 0" /></>),
  coord: svg(<path d="M12 3l1.8 5.2L19 10l-5.2 1.8L12 17l-1.8-5.2L5 10l5.2-1.8z" />),
  menu: svg(<path d="M4 6h16M4 12h16M4 18h16" />),
};
const TABS: { key: keyof typeof ICON; label: string }[] = [
  { key: 'dash', label: tr('대시보드') },
  { key: 'appr', label: tr('승인 대기') },
  { key: 'noti', label: tr('알림') },
  { key: 'coord', label: tr('코디네이터') },
  { key: 'menu', label: tr('메뉴') },
];

/** 지금 범위의 첫 화면 주소 (대시보드 · 승인 대기 탭이 쓴다) */
const scopeBase = (s?: Scope) => (s?.kind === 'cluster' ? '/c' : s ? `/t/${encodeURIComponent(s.tenant)}` : '');

export function MobileShell({ unread, onFind }: { unread: number; onFind?: () => void }) {
  const session = useSession();
  const loc = useLocation();
  const navigate = useNavigate();
  const top = useMobileTopState();
  const conn = useConnection();
  const scope = useScope();
  const body = useRef<HTMLDivElement>(null);
  const { pull, busy } = usePullToRefresh(body);
  const [sheet, setSheet] = useState<'scope' | 'me' | 'menu' | 'drawer' | 'relogin'>();
  const path = toV1(loc.pathname);
  const root = top?.root ?? isTabRoot(loc.pathname);
  const wide = isWideOnly(path);
  const tab = sheet === 'drawer' ? 'menu' : tabOf(loc.pathname);
  // 승인 대기 탭 숫자: 지금 범위에서 내가 결정할 승인 수 (GET /approvals)
  const approvals = useApprovalCount(scope);

  // 화면이 바뀌면 맨 위로
  useEffect(() => {
    body.current?.scrollTo({ top: 0 });
    setSheet(undefined);
  }, [loc.pathname]);
  // 브라우저를 내렸다가 다시 열면 바로 새로 읽는다
  useEffect(() => {
    const vis = () => document.visibilityState === 'visible' && refreshAll();
    document.addEventListener('visibilitychange', vis);
    return () => document.removeEventListener('visibilitychange', vis);
  }, []);

  const back = () => {
    const idx = (window.history.state as { idx?: number } | null)?.idx ?? 0;
    if (idx > 0) navigate(-1);
    else navigate(parentOf(path));
  };
  const go = (k: (typeof TABS)[number]['key']) => {
    if (k === 'menu') return setSheet((x) => (x === 'drawer' ? undefined : 'drawer'));
    const to = k === 'dash' ? '/' : k === 'appr' ? `${scopeBase(scope) || '/c'}/approvals` : k === 'noti' ? '/notifications' : '/coordinator';
    // 같은 탭을 다시 누르면 맨 위로 · 하위 화면이면 탭 첫 화면으로
    if (tab === k && loc.pathname === to) body.current?.scrollTo({ top: 0, behavior: 'smooth' });
    else navigate(to);
  };
  const title = top?.title ?? titleFor(path);

  return (
    <OfflineCtx.Provider value={conn.off}>
      <div className="m-shell">
        <header className="m-tb">
          <Link to="/" className="m-brand" aria-label={tr('대시보드')}>
            <BrandMark size={22} onDark />
          </Link>
          <ScopeChip onOpen={() => setSheet('scope')} />
          <span className="grow" />
          {onFind && (
            <button type="button" className="tb-btn tb-icon m-tbi" aria-label={tr('찾기')} onClick={onFind}>
              <svg width={16} height={16} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" aria-hidden="true">
                <circle cx="11" cy="11" r="7" />
                <path d="M20 20l-3.5-3.5" />
              </svg>
            </button>
          )}
          <button type="button" className="tb-btn tb-user m-tbi" onClick={() => setSheet('me')} aria-label={tr('내 계정')}>
            <span className="av">{session.user.username.slice(0, 1).toUpperCase()}</span>
          </button>
        </header>
        {conn.off && (
          <div className="m-off" role="status">
            <span>{tr('연결 끊김 · 다시 연결 중')}{conn.tries ? tr(' ({tries}번째)', { tries: conn.tries }) : ''}</span>
            {conn.since && <span>{tr('마지막 보고')} {ago(conn.since)}</span>}
          </div>
        )}
        {!conn.off && <SessionBand phone />}
        <main className="m-body" id="main" ref={body}>
          {(pull > 0 || busy) && (
            <div className="m-ptr" style={{ height: busy ? 32 : pull / 2 }}>
              <i />
              {busy || pull >= 60 ? tr('새로 읽는 중') : tr('끌어 내려 새로 고침')}
            </div>
          )}
          <div className="m-ph">
            {top?.left ? (
              <div className="crumb">{top.left}</div>
            ) : top?.crumb ? (
              <div className="crumb">{top.crumb}</div>
            ) : (
              !root && (
                <button type="button" className="crumb m-back" onClick={back}>
                  ‹ {titleFor(parentOf(path))}
                </button>
              )
            )}
            <div className="m-h1">
              <h1>{title}</h1>
              {top?.right}
              {top?.menu?.length ? (
                <button type="button" className="m-more" aria-label={tr('더 보기')} onClick={() => setSheet('menu')}>
                  ⋯
                </button>
              ) : null}
            </div>
            {top?.sub && <div className="help muted">{top.sub}</div>}
          </div>
          {top?.tabs}
          {top?.wide ? (
            <div className="m-wide" style={{ padding: '10px 12px' }}>
              <span>{tr('보기만 ·')} {top.wide}</span>
            </div>
          ) : (
            wide && <WideBand />
          )}
          {wide && !top?.wide ? (
            <fieldset className="m-ro" disabled>
              <Outlet />
            </fieldset>
          ) : (
            <Outlet />
          )}
        </main>
        <nav className="m-tabbar" aria-label={tr('아래 탭')}>
          {TABS.map((t) => {
            const n = t.key === 'noti' ? unread : t.key === 'appr' ? approvals : 0;
            return (
              <button
                key={t.key}
                type="button"
                className={tab === t.key ? 'on' : ''}
                aria-current={tab === t.key && t.key !== 'menu' ? 'page' : undefined}
                aria-expanded={t.key === 'menu' ? sheet === 'drawer' : undefined}
                onClick={() => go(t.key)}
              >
                <b>{ICON[t.key]}</b>
                {t.label}
                {n > 0 && <em>{n > 99 ? '99+' : n}</em>}
              </button>
            );
          })}
        </nav>
        {sheet === 'drawer' && <MenuDrawer onClose={() => setSheet(undefined)} />}
        {sheet === 'scope' && <ScopeSheet onClose={() => setSheet(undefined)} />}
        {sheet === 'me' && <AccountSheet onClose={() => setSheet(undefined)} />}
        {sheet === 'relogin' && <ReloginDialog title={tr('다시 로그인')} onClose={() => setSheet(undefined)} onLoggedOut={() => navigate('/login')} />}
        {sheet === 'menu' && top?.menu && <ActionSheet title={title} items={top.menu} onClose={() => setSheet(undefined)} />}
      </div>
    </OfflineCtx.Provider>
  );
}

/** 위쪽 막대 범위 버튼 (PC ScopeButton과 같은 이름표). 고를 것이 없으면 이름만 */
function ScopeChip({ onOpen }: { onOpen: () => void }) {
  const session = useSession();
  const scope = useScope();
  const shellOnly = useShellOnly();
  const admin = session.user.systemAdmin || shellOnly;
  const cname = session.cluster.name;
  const label =
    scope?.kind === 'cluster' ? (
      <>
        <Kind k="c" dark />
        {cname && <b>{cname}</b>}
      </>
    ) : scope ? (
      <>
        <Kind k="t" dark />
        <b>{scope.tenant}</b>
      </>
    ) : (
      <b>{tr('테넌트 없음')}</b>
    );
  if (!admin && session.tenants.length <= 1) return <span className="tb-btn tb-scope tb-label m-scope">{label}</span>;
  return (
    <button type="button" className="tb-btn tb-scope m-scope" aria-haspopup="dialog" aria-label={tr('범위 바꾸기')} onClick={onOpen}>
      {label}
      <svg width={14} height={14} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" aria-hidden="true">
        <path d="M6 9l6 6 6-6" />
      </svg>
    </button>
  );
}

const ROLE_TEXT: Record<string, string> = { manager: tr('관리자'), viewer: tr('보기만') };

/** 범위 바꾸기 시트 (캔버스 UI-M0 v2 ③): 클러스터는 관리자에게만, 테넌트 줄 아래는 내 권한. 고르면 그 범위의 첫 화면으로 */
function ScopeSheet({ onClose }: { onClose: () => void }) {
  const session = useSession();
  const scope = useScope();
  const navigate = useNavigate();
  const shellOnly = useShellOnly();
  const admin = session.user.systemAdmin || shellOnly;
  const pick = (to: string) => {
    onClose();
    navigate(to);
  };
  const on = (s: Scope) => scope?.kind === s.kind && (s.kind === 'cluster' || (scope.kind === 'tenant' && scope.tenant === s.tenant));
  const all = useApprovalItems() ?? [];
  const count = (s: Scope) => myTurn(all.filter((a) => inScope(a, s)), Date.now()).length;
  const withCount = (text: string, s: Scope) => (count(s) ? tr('{text} · 승인 대기 {count}', { text: text, count: count(s) }) : text);
  return (
    <Sheet title={tr('범위 바꾸기')} onClose={onClose} closeText>
      {admin && (
        <>
          <div className="m-sec">
            <span>{tr('클러스터')}{session.user.systemAdmin ? tr(' (시스템 관리자)') : tr(' (노드 셸)')}</span>
          </div>
          <div className="m-rads">
            <button type="button" className="rad" aria-pressed={on({ kind: 'cluster' })} onClick={() => pick('/c')}>
              <i className={on({ kind: 'cluster' }) ? 'y' : ''} />
              <span>
                {session.cluster.name || session.cluster.id.slice(0, 8)}
                <small>{shellOnly ? tr('노드') : withCount(clusterItems().filter((it) => !it.approvals).slice(0, 4).map((it) => it.label).join(' · '), { kind: 'cluster' })}</small>
              </span>
            </button>
          </div>
        </>
      )}
      {session.tenants.length > 0 && (
        <div className="m-sec">
          <span>{tr('테넌트')}</span>
        </div>
      )}
      <div className="m-rads">
        {session.tenants.length === 0 && <span className="muted">{tr('들어갈 수 있는 테넌트가 없습니다.')}</span>}
        {session.tenants.map((t) => {
          const s: Scope = { kind: 'tenant', tenant: t.id };
          return (
            <button key={t.id} type="button" className="rad" aria-pressed={on(s)} onClick={() => pick(`/t/${encodeURIComponent(t.id)}`)}>
              <i className={on(s) ? 'y' : ''} />
              <span>
                {t.id}
                <small>{withCount(ROLE_TEXT[t.role] ?? t.role, s)}</small>
              </span>
            </button>
          );
        })}
      </div>
      <div className="note">{tr('고르면 그 범위의 첫 화면(클러스터 개요 · 테넌트 홈)으로 갑니다. 주소는 PC와 같은 /c/… · /t/…입니다.')}</div>
    </Sheet>
  );
}

/** 메뉴 서랍 (캔버스 UI-M0 v2 ②): PC 왼쪽 메뉴와 같은 항목·순서. 보기만 화면 표시 · 맨 아래 계정 */
function MenuDrawer({ onClose }: { onClose: () => void }) {
  const session = useSession();
  const scope = useScope();
  const shellOnly = useShellOnly();
  const { logout } = useAuth();
  const navigate = useNavigate();
  const ref = useRef<HTMLElement>(null);
  const x0 = useRef<number>();
  const ops = usePoll((s) => opsList('unknown', s).catch(() => []), [], 0, opsLive);
  const unknown = ops.data?.length ?? 0;
  const approvals = useApprovalCount(scope);
  // 폴링으로 다시 그려져도 포커스를 첫 링크로 되돌리지 않게, 열 때 한 번만
  const closeRef = useRef(onClose);
  closeRef.current = onClose;
  useEffect(() => {
    ref.current?.querySelector<HTMLElement>('a')?.focus();
    const esc = (e: KeyboardEvent) => e.key === 'Escape' && closeRef.current();
    window.addEventListener('keydown', esc);
    return () => window.removeEventListener('keydown', esc);
  }, []);
  const here = useLocation().pathname;
  const items = scope?.kind === 'cluster' ? (shellOnly ? clusterItems().filter((it) => it.to === '/c/nodes') : clusterItems()) : scope ? tenantItems(scope.tenant) : [];
  const link = (it: NavItem) => {
    const ro = isWideOnly(toV1(it.to));
    const log = /\/log$/.test(it.to) && unknown > 0;
    const appr = it.approvals && approvals > 0;
    return (
      <NavLink key={it.to} to={it.to} end={it.end} className={({ isActive }) => (isActive || (it.match && (here === it.match || here.startsWith(`${it.match}/`))) ? 'm-row on' : 'm-row')} onClick={onClose}>
        {it.label}
        {(ro || log || appr) && <small>{appr ? approvals : log ? tr('{unknown} 불명', { unknown: unknown }) : tr('보기만')}</small>}
      </NavLink>
    );
  };
  return (
    <>
      <div className="m-ov" onClick={onClose} />
      <nav
        ref={ref}
        className="m-drw"
        aria-label={tr('주 메뉴')}
        onTouchStart={(e) => (x0.current = e.touches[0].clientX)}
        onTouchEnd={(e) => {
          if (x0.current !== undefined && e.changedTouches[0].clientX - x0.current < -60) onClose();
          x0.current = undefined;
        }}
      >
        <NavLink to="/" end className={({ isActive }) => (isActive ? 'm-row on' : 'm-row')} onClick={onClose}>
          
          {tr('대시보드')}
        </NavLink>
        {/* 클러스터 범위는 '클러스터' 묶음 제목과 겹쳐 그리지 않는다. 테넌트 범위는 테넌트 이름을 보여준다 */}
        {scope?.kind === 'tenant' && <span className="g">{tr('테넌트 {tenant}', { tenant: scope.tenant })}</span>}
        {groupNav(items).map((g) => (
          <div key={g.id ?? 'loose'} role="group" aria-label={g.title}>
            {g.title && <span className="g sub">{g.title}</span>}
            {g.items.map(link)}
          </div>
        ))}
        <span className="g">{tr('계정')}</span>
        <NavLink to="/account" className="m-row" onClick={onClose}>
          {session.user.username}  {tr('· 세션')} {until(session.expiresAt)}
        </NavLink>
        <button type="button" className="m-row red" onClick={() => void logout().then(() => navigate('/login'))}>
          
          {tr('로그아웃')}
        </button>
      </nav>
    </>
  );
}

/** 넓은 화면에서 열기 띠 (UI-M1 ④) */
function WideBand() {
  const loc = useLocation();
  const navigate = useNavigate();
  const toast = useToast();
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(window.location.href);
      toast(tr('주소를 복사했습니다.'));
    } catch {
      toast(tr('주소를 복사하지 못했습니다.'), 'er');
    }
  };
  return (
    <div className="m-wide">
      <b>{tr('이 화면은 넓은 화면에서 고칩니다')}</b>
      <span>{tr('폭이 768px 이상인 화면(태블릿 가로 · PC)에서 같은 주소로 열면 고칠 수 있습니다. 여기서는 지금 내용을 읽기만 합니다.')}</span>
      <div className="ft">
        <button type="button" className="mbtn sm" onClick={() => void copy()}>
          
          {tr('주소 복사')}
        </button>
        <button type="button" className="mbtn sm" onClick={() => navigate('/coordinator', { state: { from: loc.pathname } })}>
          
          {tr('✦ 코디네이터에게 부탁')}
        </button>
      </div>
    </div>
  );
}

function AccountSheet({ onClose }: { onClose: () => void }) {
  const session = useSession();
  const { logout } = useAuth();
  const navigate = useNavigate();
  return (
    <ActionSheet
      title={session.user.username}
      onClose={onClose}
      items={[
        { label: tr('세션 만료 {until}', { until: until(session.expiresAt) }), sub: session.user.systemAdmin ? tr('시스템 관리자') : undefined },
        { label: tr('계정'), onSelect: () => navigate('/account') },
        {
          label: tr('로그아웃'),
          danger: true,
          onSelect: () => {
            void logout().then(() => navigate('/login'));
          },
        },
      ]}
    />
  );
}

/** 탭 첫 화면 공통: 위쪽 막대 아래 본문 */
export function MSection({ title, link, children }: { title: ReactNode; link?: ReactNode; children?: ReactNode }) {
  return (
    <>
      <div className="m-sec">
        <span>{title}</span>
        {link}
      </div>
      {children}
    </>
  );
}

/** 코디네이터 패널은 휴대폰에서 탭이 되므로, 패널을 열려던 동작은 코디네이터 탭으로 옮긴다 */
export function useOpenCoordinatorTab() {
  const navigate = useNavigate();
  const loc = useLocation();
  const { setOpen } = useCoordinator();
  return () => {
    setOpen(false);
    navigate('/coordinator', { state: { from: loc.pathname } });
  };
}
