// SPDX-License-Identifier: Apache-2.0

// 넓은 화면의 공통 틀: 위쪽 막대(범위 전환) · 범위마다 하나인 왼쪽 메뉴 (캔버스 v2 Shell).
import { useEffect, useRef, useState, type ReactNode } from 'react';
import { Link, NavLink, useLocation, useNavigate } from 'react-router-dom';
import { useAuth, useSession } from '../auth/session';
import { useCoordinator } from '../components/Coordinator';
import { BrandMark } from '../components/BrandMark';
import { LiveIndicator } from '../components/LiveIndicator';
import { useLiveStatus } from '../lib/live';
import { until } from '../lib/format';
import { scopeOf, switchTenantPath, type Scope } from '../lib/scopePaths';
import { browserChoice, commitLang, currentLang, LANG_NAME, tr, type Lang } from '../i18n';
import { useToast } from '../components/Toast';
import { savePrefs } from '../lib/uiPrefs';
import { applyTheme, storedTheme, type Theme } from '../lib/theme';
import { ReloginDialog } from '../pages/Login';
import { useShellOnly } from './Scope';

const svg = (size: number, body: ReactNode) => (
  <svg width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
    {body}
  </svg>
);
const Chevron = () => svg(14, <path d="M6 9l6 6 6-6" />);
const SearchIcon = () => svg(15, <><circle cx="11" cy="11" r="7" /><path d="M20 20l-3.5-3.5" /></>);
const BellIcon = () => svg(16, <><path d="M6 8a6 6 0 1 1 12 0c0 7 3 9 3 9H3s3-2 3-9" /><path d="M10.3 21a1.9 1.9 0 0 0 3.4 0" /></>);
const SparkIcon = () => svg(16, <path d="M12 3l1.8 5.2L19 10l-5.2 1.8L12 17l-1.8-5.2L5 10l5.2-1.8z" />);

/** 바깥을 누르거나 Esc면 닫히는 아래 펼침 */
function useDropdown() {
  const [open, setOpen] = useState(false);
  const ref = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!open) return;
    const away = (e: MouseEvent) => !ref.current?.contains(e.target as Node) && setOpen(false);
    const esc = (e: KeyboardEvent) => e.key === 'Escape' && setOpen(false);
    document.addEventListener('mousedown', away);
    document.addEventListener('keydown', esc);
    return () => {
      document.removeEventListener('mousedown', away);
      document.removeEventListener('keydown', esc);
    };
  }, [open]);
  return { open, setOpen, ref };
}

/** 지금 범위. 범위 밖 화면(대시보드·알림·내 계정)에서는 마지막 범위를 그대로 둔다 */
export function useScope(): Scope | undefined {
  const session = useSession();
  const { tenant } = useAuth();
  const path = useLocation().pathname;
  const here = scopeOf(path);
  const [last, setLast] = useState<Scope | undefined>(here);
  useEffect(() => {
    if (here) setLast(here);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [here?.kind, here?.kind === 'tenant' ? here.tenant : '']);
  const shellOnly = useShellOnly();
  const s = here ?? last;
  if (s?.kind === 'cluster' && (session.user.systemAdmin || shellOnly)) return s;
  if (s?.kind === 'tenant') return { kind: 'tenant', tenant: here ? s.tenant : tenant || s.tenant };
  if (tenant) return { kind: 'tenant', tenant };
  return session.user.systemAdmin || shellOnly ? { kind: 'cluster' } : undefined;
}

const Kind = ({ k, dark }: { k: 'c' | 't'; dark?: boolean }) => <span className={`k ${k}${dark ? '' : ' lt'}`}>{k === 'c' ? tr('클러스터') : tr('테넌트')}</span>;

function ScopeButton() {
  const session = useSession();
  const scope = useScope();
  const navigate = useNavigate();
  const path = useLocation().pathname;
  const { open, setOpen, ref } = useDropdown();
  // 노드 셸 권한만 받은 사람도 클러스터 범위가 있다(그 안에는 노드만)
  const shellOnly = useShellOnly();
  const admin = session.user.systemAdmin || shellOnly;
  const label = scope?.kind === 'cluster' ? <Kind k="c" dark /> : scope ? <><Kind k="t" dark /><b>{scope.tenant}</b></> : <b>{tr('테넌트 없음')}</b>;
  // 클러스터 관리자가 아니고 테넌트가 하나뿐이면 고를 것이 없으니 이름표만
  if (!admin && session.tenants.length <= 1) return <span className="tb-btn tb-scope tb-label">{label}</span>;
  const pick = (s: Scope) => {
    setOpen(false);
    navigate(s.kind === 'cluster' ? '/c' : switchTenantPath(path, s.tenant));
  };
  const now = (s: Scope) => (scope?.kind === s.kind && (s.kind === 'cluster' || (scope.kind === 'tenant' && scope.tenant === s.tenant)));
  return (
    <div className="menu-wrap" ref={ref}>
      <button type="button" className="tb-btn tb-scope" aria-haspopup="menu" aria-expanded={open} aria-label={tr('범위 바꾸기')} onClick={() => setOpen((o) => !o)}>
        {label}
        <Chevron />
      </button>
      {open && (
        <div className="menu popbox scope-menu" role="menu">
          {admin && (
            <>
              <div className="grp">{tr('범위')}</div>
              <button type="button" role="menuitem" className={`pick${now({ kind: 'cluster' }) ? ' on' : ''}`} onClick={() => pick({ kind: 'cluster' })}>
                <Kind k="c" />
                <span className="tag-r">{now({ kind: 'cluster' }) ? tr('지금') : shellOnly ? tr('노드 셸') : tr('관리자만')}</span>
              </button>
              {session.tenants.length > 0 && <hr />}
            </>
          )}
          {session.tenants.length > 0 && <div className="grp">{tr('테넌트')}</div>}
          {session.tenants.map((t) => {
            const s: Scope = { kind: 'tenant', tenant: t.id };
            return (
              <button key={t.id} type="button" role="menuitem" className={`pick${now(s) ? ' on' : ''}`} onClick={() => pick(s)}>
                <Kind k="t" />
                {t.id}
                {(now(s) || t.role === 'viewer') && <span className="tag-r">{now(s) ? tr('지금') : tr('읽기')}</span>}
              </button>
            );
          })}
        </div>
      )}
    </div>
  );
}

const themes = (): [Theme, string][] => [
  ['system', tr('시스템')],
  ['light', tr('밝게')],
  ['dark', tr('어둡게')],
];

/** 계정 메뉴 (캔버스 v2 Shell '계정 메뉴'): 이름·역할 · 실시간 · 세션 만료(연장) · 내 계정 · 알림 설정 · 화면 테마 · 언어 · 로그아웃 */
function AccountMenu() {
  const session = useSession();
  const { logout } = useAuth();
  const live = useLiveStatus();
  const navigate = useNavigate();
  const toast = useToast();
  const { open, setOpen, ref } = useDropdown();
  const [relogin, setRelogin] = useState(false);
  const [theme, setTheme] = useState<Theme>(storedTheme);
  const name = session.user.username;
  const dot = live.state === 'live' ? '#3FB950' : live.state === 'retrying' ? '#D29922' : live.state === 'down' ? '#F85149' : '';
  const go = (to: string) => {
    setOpen(false);
    navigate(to);
  };
  // 화면 테마와 언어는 내 계정의 화면 설정과 같은 값이다(다른 키는 그대로 두고 저장)
  const pickTheme = (t: Theme) => {
    setTheme(t);
    applyTheme(t);
    savePrefs({ theme: t }).catch(() => toast(tr('화면 테마를 계정에 저장하지 못했습니다. 이 브라우저에서만 바뀌었습니다.'), 'er'));
  };
  const pickLang = (l: Lang) => {
    if (l === currentLang()) return;
    savePrefs({ language: l })
      .then(() => commitLang(l, browserChoice()))
      .catch(() => toast(tr('언어를 계정에 저장하지 못했습니다.'), 'er'));
  };
  const out = async () => {
    setOpen(false);
    try {
      await logout();
    } finally {
      navigate('/login');
    }
  };
  const seg = <T extends string>(items: [T, string][], on: T, pick: (v: T) => void, label: string) => (
    <span className="seg-mini" role="group" aria-label={label}>
      {items.map(([v, l]) => (
        <button key={v} type="button" className={v === on ? 'on' : ''} aria-pressed={v === on} onClick={() => pick(v)}>
          {l}
        </button>
      ))}
    </span>
  );
  return (
    <div className="menu-wrap" ref={ref}>
      <button type="button" className="tb-btn tb-user" aria-haspopup="menu" aria-expanded={open} aria-label={tr('내 계정')} onClick={() => setOpen((o) => !o)}>
        <span className="av">
          {name.slice(0, 1).toUpperCase()}
          {dot && <i style={{ background: dot }} />}
        </span>
        <span className="tb-name">{name}</span>
        <Chevron />
      </button>
      {open && (
        <div className="menu popbox account-menu" role="menu">
          <div className="who">
            <b>{name}</b>
            <span>
              {session.user.systemAdmin ? tr('시스템 관리자') : tr('일반 사용자')} · {tr('테넌트 {n}곳', { n: session.tenants.length })}
            </span>
          </div>
          <hr />
          {live.state !== 'off' && (
            <div className="info">
              <LiveIndicator />
            </div>
          )}
          <div className="info" title={new Date(session.expiresAt).toLocaleString()}>
            {tr('세션 만료')}
            <span className="tag-r">
              {until(session.expiresAt)} ·{' '}
              <button type="button" className="linkish" onClick={() => setRelogin(true)}>
                {tr('연장')}
              </button>
            </span>
          </div>
          <hr />
          <button type="button" role="menuitem" className="pick" onClick={() => go('/account')}>
            {tr('내 계정 · 브라우저 키')}
          </button>
          <button type="button" role="menuitem" className="pick" onClick={() => go('/account/notify')}>
            {tr('알림 설정')}
          </button>
          <div className="info row-item">
            {tr('화면 테마')}
            {seg(
              themes(),
              theme,
              pickTheme,
              tr('화면 테마'),
            )}
          </div>
          <div className="info row-item">
            {tr('언어')}
            {seg<Lang>(
              [
                ['ko', LANG_NAME.ko],
                ['en', LANG_NAME.en],
              ],
              currentLang(),
              pickLang,
              tr('언어'),
            )}
          </div>
          <hr />
          <button type="button" role="menuitem" className="pick danger" onClick={() => void out()}>
            {tr('로그아웃')}
          </button>
        </div>
      )}
      {relogin && (
        <ReloginDialog
          title={tr('세션을 새로 받을까요?')}
          onLoggedOut={() => navigate('/login')}
          onClose={() => {
            setRelogin(false);
            setOpen(false);
          }}
        />
      )}
    </div>
  );
}

function CoordButton() {
  const { open, setOpen } = useCoordinator();
  const full = useLocation().pathname.startsWith('/coordinator');
  const on = open && !full;
  return (
    <button type="button" className={`tb-btn tb-coord${on ? ' on' : ''}`} aria-pressed={on} aria-label={tr('코디네이터')} onClick={() => setOpen(full ? true : !open)}>
      <SparkIcon />
      <span className="tb-text">{tr('코디네이터')}</span>
    </button>
  );
}

/** 위쪽 막대: 왼쪽은 제품과 범위, 오른쪽은 찾기 · 알림 · 코디네이터 · 내 계정 */
export function TopBar({ unread, onFind }: { unread: number; onFind: () => void }) {
  return (
    <header className="tb">
      <Link to="/" className="tb-brand" aria-label={tr('대시보드')}>
        <BrandMark size={22} onDark />
        <b>Seafield</b>
      </Link>
      <span className="tb-div" />
      <ScopeButton />
      <span className="grow" />
      <button type="button" className="tb-btn tb-search" onClick={onFind} aria-label={tr('찾기')} aria-keyshortcuts="/ Control+K Meta+K">
        <SearchIcon />
        <span className="tb-text">{tr('찾기')}</span>
        <span className="kbd2 tb-text">/</span>
      </button>
      <Link to="/notifications" className="tb-btn tb-icon" aria-label={tr('알림, 읽지 않음 {unread}건', { unread })} title={tr('알림 {unread}건', { unread })}>
        <BellIcon />
        {unread > 0 && <span className="dot">{unread > 99 ? '99+' : unread}</span>}
      </Link>
      <CoordButton />
      <AccountMenu />
    </header>
  );
}

interface Item {
  to: string;
  label: string;
  end?: boolean;
}

function clusterItems(): Item[] {
  return [
    { to: '/c', label: tr('개요'), end: true },
    { to: '/c/nodes', label: tr('노드') },
    { to: '/c/tenants', label: tr('테넌트') },
    { to: '/c/ingress', label: tr('인그레스') },
    { to: '/c/domains', label: tr('도메인·인증서') },
    { to: '/c/policy', label: tr('정책') },
    { to: '/c/backup', label: tr('백업') },
    { to: '/c/users', label: tr('사용자') },
    { to: '/c/log', label: tr('기록') },
    { to: '/c/settings', label: tr('설정') },
  ];
}

function tenantItems(t: string): Item[] {
  const b = `/t/${encodeURIComponent(t)}`;
  return [
    { to: b, label: tr('홈'), end: true },
    { to: `${b}/apps`, label: tr('앱') },
    { to: `${b}/containers`, label: tr('컨테이너') },
    { to: `${b}/automation`, label: tr('자동화') },
    { to: `${b}/images`, label: tr('이미지') },
    { to: `${b}/network`, label: tr('네트워크') },
    { to: `${b}/ingress`, label: tr('인그레스') },
    { to: `${b}/data`, label: tr('데이터') },
    { to: `${b}/log`, label: tr('기록') },
    { to: `${b}/settings`, label: tr('테넌트 설정') },
  ];
}

/** 왼쪽 메뉴: 대시보드 + 지금 범위의 메뉴 하나. 묶음 제목은 범위 이름 하나뿐 */
export function ScopeNav() {
  const scope = useScope();
  const shellOnly = useShellOnly();
  const link = (it: Item) => (
    <NavLink key={it.to} to={it.to} end={it.end} className={({ isActive }) => (isActive ? 'active' : '')}>
      {it.label}
    </NavLink>
  );
  // 노드 셸 권한만 받은 사람의 클러스터 메뉴는 '노드' 하나 (캔버스 v2 Shell)
  const cluster = shellOnly ? clusterItems().filter((it) => it.to === '/c/nodes') : clusterItems();
  return (
    <nav className="nav" aria-label={tr('주 메뉴')}>
      {link({ to: '/', label: tr('대시보드'), end: true })}
      {scope?.kind === 'cluster' && (
        <>
          <span className="grp">{tr('클러스터')}</span>
          {cluster.map(link)}
        </>
      )}
      {scope?.kind === 'tenant' && (
        <>
          <span className="grp">{tr('테넌트 {t}', { t: scope.tenant })}</span>
          {tenantItems(scope.tenant).map(link)}
        </>
      )}
    </nav>
  );
}
