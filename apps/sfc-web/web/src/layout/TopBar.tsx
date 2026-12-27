// SPDX-License-Identifier: Apache-2.0

// 넓은 화면의 공통 틀: 위쪽 막대(범위 전환) · 범위마다 하나인 왼쪽 메뉴 (캔버스 v2 Shell).
import { nodeName } from '../lib/nodeNames';
import { groupNav, type NavGroup } from './navGroups';
import { useEffect, useRef, useState, type ReactNode } from 'react';
import { Link, NavLink, useLocation, useNavigate } from 'react-router-dom';
import { useAuth, useSession } from '../auth/session';
import { useCoordinator } from '../components/Coordinator';
import { BrandMark } from '../components/BrandMark';
import { LiveIndicator } from '../components/LiveIndicator';
import { useLiveStatus } from '../lib/live';
import { until } from '../lib/format';
import { OPEN_SCOPE_EVENT, scopeOf, switchTenantPath, type Scope } from '../lib/scopePaths';
import { browserChoice, commitLang, currentLang, LANG_NAME, tr, type Lang } from '../i18n';
import { useToast } from '../components/Toast';
import { savePrefs } from '../lib/uiPrefs';
import { applyTheme, storedTheme, type Theme } from '../lib/theme';
import { ReloginDialog } from '../pages/Login';
import { useShellOnly } from './Scope';
import { useApprovalCount } from '../lib/approvalCounts';
import { usePoll } from '../lib/usePoll';
import { ingressHealthLive } from '../lib/liveTopics';
import { ingressHealth, ingressHealthCheck, type IngressDownBackend, type IngressHealth } from '../api/ingressHealth';
import { errorText } from '../components/states';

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

export const Kind = ({ k, dark }: { k: 'c' | 't'; dark?: boolean }) => <span className={`k ${k}${dark ? '' : ' lt'}`}>{k === 'c' ? tr('클러스터') : tr('테넌트')}</span>;

function ScopeButton() {
  const session = useSession();
  const scope = useScope();
  const navigate = useNavigate();
  const path = useLocation().pathname;
  const { open, setOpen, ref } = useDropdown();
  // 오류 화면의 '범위 바꾸기' 단추가 이 메뉴를 연다
  useEffect(() => {
    const show = () => setOpen(true);
    window.addEventListener(OPEN_SCOPE_EVENT, show);
    return () => window.removeEventListener(OPEN_SCOPE_EVENT, show);
  }, [setOpen]);
  // 노드 셸 권한만 받은 사람도 클러스터 범위가 있다(그 안에는 노드만)
  const shellOnly = useShellOnly();
  const admin = session.user.systemAdmin || shellOnly;
  // 클러스터 이름은 웹이 가진 표시 이름, 없으면 ID 앞 8자 (캔버스 v2 Shell · Overflow: 최대 200px 말줄임)
  const cname = session.cluster.name;
  const label = scope?.kind === 'cluster' ? <><Kind k="c" dark />{cname && <b className="tb-cname" title={session.cluster.displayName ? `${cname} · ${session.cluster.id.slice(0, 8)}` : session.cluster.id}>{cname}</b>}</> : scope ? <><Kind k="t" dark /><b>{scope.tenant}</b></> : <b>{tr('테넌트 없음')}</b>;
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
                {cname && <span className="tb-cname">{cname}</span>}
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
          title={tr('로그인을 연장할까요?')}
          extend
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

const downRow = (i: IngressDownBackend) => {
  const next = i.recheckAt ?? i.lateAt;
  const when = next ? (next > Date.now() ? tr('{in} 다시 검사', { in: until(new Date(next).toISOString()) }) : tr('곧 다시 검사')) : '';
  return `${nodeName(i.node)} · ${i.tenant ? `${i.tenant}/` : ''}${i.app ?? i.key} ${i.service} → ${i.backend}${when ? ` (${when})` : ''}`;
};

/**
 * 인그레스 backend 건강 (web-api 72): 건강하지 않은 backend가 있을 때만 '전체 즉시 검사'가 보인다.
 * 그 backend는 재검사 시간(기본 3분)까지 503으로 답하니, 고친 뒤 기다리지 않고 바로 다시 검사하게 한다.
 * 진단 기록(ingress-backend-down·up)이 오면 다시 읽는다. 시간마다 읽지 않는다.
 */
function IngressHealthButton() {
  const q = usePoll((s) => ingressHealth(s), [], 0, ingressHealthLive);
  const toast = useToast();
  const [busy, setBusy] = useState(false);
  const [after, setAfter] = useState<IngressHealth>();
  // 즉시 검사 답은 목록과 같은 모양이라 다음 읽기가 오기 전까지 그것을 보인다
  const data = after ?? q.data;
  useEffect(() => setAfter(undefined), [q.data]);
  const items = data?.items ?? [];
  if (!items.length) return null;
  const check = async () => {
    setBusy(true);
    try {
      const r = await ingressHealthCheck();
      setAfter(r);
      const partial = r.nodes.some((n) => n.truncated);
      const counts = { checked: r.checked ?? 0, left: r.items.length };
      const left = partial ? tr('backend {checked}개를 다시 검사했습니다 · 아직 응답 없음 {left}개 이상', counts) : tr('backend {checked}개를 다시 검사했습니다 · 아직 응답 없음 {left}개', counts);
      toast(r.items.length ? left : tr('backend {checked}개를 다시 검사했습니다 · 모두 응답합니다', counts), 'info');
    } catch (e) {
      toast(errorText(e).title, 'er');
    } finally {
      setBusy(false);
    }
  };
  // 한 응답에 다 담지 못한 노드가 있으면 개수는 '이상'이다
  const cut = (data?.nodes ?? []).filter((n) => n.truncated);
  const list = [...cut.map((n) => `${nodeName(n.node)} · ${tr('{n}개 이상', { n: n.down })}`), ...items.map(downRow)].join('\n');
  return (
    <button
      type="button"
      className="tb-btn tb-health"
      disabled={busy}
      onClick={() => void check()}
      aria-label={cut.length ? tr('인그레스 backend {n}개 이상 응답 없음, 전체 즉시 검사', { n: items.length }) : tr('인그레스 backend {n}개 응답 없음, 전체 즉시 검사', { n: items.length })}
      title={`${tr('응답하지 않는 인그레스 backend입니다. 다시 검사할 때까지 503으로 답합니다. 누르면 지금 모두 다시 검사합니다.')}\n${list}`}
    >
      <span aria-hidden>⚠</span>
      <span className="tb-text">{busy ? tr('검사하는 중…') : tr('전체 즉시 검사')}</span>
      <span className="dot">{items.length > 99 ? '99+' : cut.length ? `${items.length}+` : items.length}</span>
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
      <IngressHealthButton />
      <CoordButton />
      <AccountMenu />
    </header>
  );
}

export interface NavItem {
  to: string;
  label: string;
  end?: boolean;
  /** 이 주소 아래면 켜진 것으로 (to가 하위 탭을 가리킬 때) */
  match?: string;
  /** 옆에 내가 결정할 승인 수를 단다 */
  approvals?: boolean;
  /** 왼쪽 메뉴의 묶음(layout/navGroups.ts) */
  group?: NavGroup;
}

export function clusterItems(): NavItem[] {
  return [
    { to: '/c', label: tr('개요'), end: true, group: 'overview' },
    { to: '/c/approvals', label: tr('승인 대기'), approvals: true, group: 'overview' },
    { to: '/c/nodes', label: tr('노드'), group: 'cluster' },
    { to: '/c/tenants', label: tr('테넌트'), group: 'cluster' },
    { to: '/c/ingress', label: tr('인그레스'), group: 'network' },
    { to: '/c/domains', label: tr('도메인·인증서'), group: 'network' },
    { to: '/c/images', label: tr('이미지'), group: 'apps' },
    { to: '/c/users', label: tr('사용자'), group: 'cluster' },
    { to: '/c/log', label: tr('기록'), group: 'log' },
    { to: '/c/settings', label: tr('설정'), group: 'settings' },
  ];
}

export function tenantItems(t: string): NavItem[] {
  const b = `/t/${encodeURIComponent(t)}`;
  return [
    { to: b, label: tr('홈'), end: true, group: 'overview' },
    { to: `${b}/approvals`, label: tr('승인 대기'), approvals: true, group: 'overview' },
    { to: `${b}/apps`, label: tr('앱'), group: 'apps' },
    { to: `${b}/containers`, label: tr('컨테이너'), group: 'apps' },
    { to: `${b}/automation/cd`, label: tr('자동화'), match: `${b}/automation`, group: 'apps' },
    { to: `${b}/images`, label: tr('이미지'), group: 'apps' },
    { to: `${b}/network`, label: tr('네트워크'), group: 'network' },
    { to: `${b}/ingress`, label: tr('인그레스'), group: 'network' },
    { to: `${b}/data`, label: tr('데이터'), group: 'data' },
    { to: `${b}/log`, label: tr('기록'), group: 'log' },
    { to: `${b}/settings`, label: tr('테넌트 설정'), group: 'settings' },
  ];
}

/** 왼쪽 메뉴: 대시보드 + 지금 범위의 메뉴 하나. 묶음 제목은 범위 이름 하나뿐 */
export function ScopeNav() {
  const scope = useScope();
  const shellOnly = useShellOnly();
  const count = useApprovalCount(scope);
  const here = useLocation().pathname;
  const link = (it: NavItem) => (
    <NavLink key={it.to} to={it.to} end={it.end} className={({ isActive }) => (isActive || (it.match && (here === it.match || here.startsWith(`${it.match}/`))) ? 'active' : '')}>
      {it.label}
      {it.approvals && count > 0 && <small className="nav-n">{count}</small>}
    </NavLink>
  );
  const grouped = (g: { id?: string; title?: string; items: NavItem[] }) => (
    <div key={g.id ?? 'loose'} className="nav-grp" role="group" aria-label={g.title}>
      {g.title && <span className="grp sub">{g.title}</span>}
      {g.items.map(link)}
    </div>
  );
  // 노드 셸 권한만 받은 사람의 클러스터 메뉴는 '노드' 하나 (캔버스 v2 Shell)
  const cluster = shellOnly ? clusterItems().filter((it) => it.to === '/c/nodes') : clusterItems();
  return (
    <nav className="nav" aria-label={scope?.kind === 'cluster' ? `${tr('주 메뉴')} · ${tr('클러스터')}` : scope ? `${tr('주 메뉴')} · ${tr('테넌트 {t}', { t: scope.tenant })}` : tr('주 메뉴')}>
      {link({ to: '/', label: tr('대시보드'), end: true })}
      {scope?.kind === 'cluster' && (
        <>
          {groupNav(cluster).map(grouped)}
        </>
      )}
      {scope?.kind === 'tenant' && (
        <>
          {groupNav(tenantItems(scope.tenant)).map(grouped)}
        </>
      )}
    </nav>
  );
}
