// SPDX-License-Identifier: Apache-2.0

// 휴대폰 대시보드 · 알림 (캔버스 UI-M3 v2). 데스크톱 대시보드·알림과 같은 데이터다. 타일 2 × 2(주의 칸과 승인 대기 먼저) · 소속 테넌트 · 알람 순.
import { nodeName } from '../lib/nodeNames';
import { useState } from 'react';
import { Link, useNavigate } from 'react-router-dom';
import { useApprovalItems } from '../lib/approvalCounts';
import { myTurn } from '../lib/approvals';
import { deleteReadNotifications, markAllNotificationsRead, markNotificationRead, notifications } from '../api/endpoints';
import { home } from '../api/home';
import { TenantCard } from '../pages/Home';
import { tr } from '../i18n';
import type { NotificationView } from '../api/types';
import { useAuth, useSession } from '../auth/session';
import { Badge } from '../components/ui';
import { ErrorBand, Load } from '../components/states';
import { KIND_LABEL, PrefsCard } from '../pages/Notifications';
import { ago, dayTime, fmtTime } from '../lib/format';
import { usePoll } from '../lib/usePoll';
import { useMobileTop } from './top';
import { useOffline } from './MobileShell';
import { ActionSheet } from './Sheet';
import { MOpsAlertBand } from '../components/OpsAlertBand';
import { homeLive, notificationsLive } from '../lib/liveTopics';

interface MTileSpec {
  key: string;
  label: string;
  value: string;
  sub: string;
  warn: boolean;
  to?: string;
}

/** 대시보드 타일 (캔버스 UI-M3 ①): PC 클러스터 현황 중 주의가 있는 칸과 승인 대기를 먼저, 2 × 2 */
export function pickTiles(all: MTileSpec[], n = 4): MTileSpec[] {
  const appr = all.find((t) => t.key === 'approvals');
  const rest = all.filter((t) => t.key !== 'approvals');
  // 주의 칸 · 승인 대기 · 나머지 순 (같은 묶음 안에서는 원래 순서)
  return [...rest.filter((t) => t.warn), ...(appr ? [appr] : []), ...rest.filter((t) => !t.warn)].slice(0, n);
}

export function MHome() {
  const session = useSession();
  const { tenant } = useAuth();
  const offline = useOffline();
  // PC 홈 대시보드와 같은 요약(GET /home, web-api 59): 숫자는 내 권한 안에서 데몬이 센다
  const q = usePoll((s) => home(s), [], 0, homeLive);
  // 승인 대기 칸 = 내가 결정할 승인 (GET /approvals, 모든 범위)
  const appr = useApprovalItems();
  const mineAll = appr ? myTurn(appr, Date.now()) : [];
  const cname = session.cluster.displayName || session.cluster.name || session.cluster.id.slice(0, 8);
  const intro = tr('{user}님, 클러스터 {cluster}와 소속 테넌트 {n}곳의 지금 상태입니다.', { user: session.user.username, cluster: cname, n: session.tenants.length });
  useMobileTop({ title: tr('대시보드'), sub: intro, root: true }, [intro]);
  return (
    <>
      <MOpsAlertBand />
      <Load q={q} what={tr('대시보드를 불러오지 못했습니다')} rows={6}>
        {(h) => {
          const c = h.cluster;
          const admin = c.admin;
          const stale = offline ? tr('{ago} 값', { ago: ago(q.asOf?.toISOString()) }) : undefined;
          const ok = (st?: string) => (st === 'ok' ? tr('정상') : tr('문제 있음'));
          const base = tenant ? `/t/${encodeURIComponent(tenant)}` : '';
          const all: MTileSpec[] = [];
          if (c.nodes)
            all.push({
              key: 'nodes',
              label: tr('노드'),
              // 시스템 관리자가 아니면 정상 / 문제 있음만 (캔버스 UI-M3 ①)
              value: admin && c.nodes.total !== undefined ? `${c.nodes.ready ?? 0} / ${c.nodes.total}` : ok(c.nodes.state),
              sub: stale ?? (admin && c.nodes.warnings ? tr('주의 {w}{first}', { w: c.nodes.warnings, first: c.nodes.firstReason ? ` · ${nodeName(c.nodes.firstReason.node)} ${c.nodes.firstReason.reason}` : '' }) : admin ? tr('모두 정상') : tr('내가 쓸 수 있는 노드만 봅니다')),
              warn: c.nodes.state !== 'ok',
              to: admin ? '/c/nodes' : undefined,
            });
          if (c.consensus)
            all.push({
              key: 'consensus',
              label: tr('합의'),
              value: admin && c.consensus.voters !== undefined ? `voter ${c.consensus.responding ?? 0} / ${c.consensus.voters}` : ok(c.consensus.state),
              sub: stale ?? (admin && c.consensus.leader ? tr('리더 {leader}', { leader: c.consensus.leader }) : admin ? tr('리더 없음') : tr('시스템 관리자만 자세히 봅니다')),
              warn: c.consensus.state !== 'ok',
              to: admin ? '/c/nodes/consensus' : undefined,
            });
          if (c.certificates)
            all.push({
              key: 'certs',
              label: tr('인증서'),
              value: c.certificates.expiringSoon ? tr('만료 임박 {n}', { n: c.certificates.expiringSoon }) : tr('만료 임박 없음'),
              sub: c.certificates.nearest ? tr('{name} · {days}일', { name: c.certificates.nearest.name, days: c.certificates.nearest.daysLeft }) : tr('볼 수 있는 인증서 없음'),
              warn: c.certificates.expiringSoon > 0,
              to: admin ? '/c/domains/certs' : undefined,
            });
          if (c.ingress)
            all.push({ key: 'ingress', label: tr('인그레스 게이트웨이'), value: `${c.ingress.gatewaysReady} / ${c.ingress.gateways}`, sub: tr('요청 {rps}/s · 차단 {blocks}', { rps: Math.round(c.ingress.rps * 10) / 10, blocks: c.ingress.blocks }), warn: c.ingress.state !== 'ok', to: admin ? '/c/ingress' : undefined });
          if (c.resources) {
            const mem = c.resources.memTotal ? Math.round((c.resources.memUsed / c.resources.memTotal) * 100) : 0;
            all.push({ key: 'resources', label: tr('CPU · 메모리'), value: `${Math.round(c.resources.cpuPercent)}% · ${mem}%`, sub: tr('노드 {n}대 합', { n: c.resources.nodes }), warn: false, to: admin ? '/c/nodes' : undefined });
          }
          if (c.vps && admin && c.vps.top) all.push({ key: 'vps', label: tr('VPS 트래픽'), value: `${Math.round(c.vps.top.percent)}%`, sub: c.vps.top.name, warn: c.vps.state !== 'ok', to: '/c/nodes/vps' });
          all.push({
            key: 'approvals',
            label: tr('승인 대기'),
            value: appr ? String(appr.length) : '—',
            sub: offline ? tr('연결이 돌아오면 승인할 수 있습니다') : appr ? (appr.length ? tr('내가 결정 {n}', { n: mineAll.length }) : tr('기다리는 승인 없음')) : tr('불러오는 중…'),
            warn: false,
            to: base ? `${base}/approvals` : admin ? '/c/approvals' : undefined,
          });
          const tiles = pickTiles(all);
          const alarms = h.alarms?.items ?? [];
          return (
            <>
              {!offline && <div className="muted small">{tr('● 실시간 연결됨 · 마지막 보고 {ago}', { ago: ago(h.asOf) })}</div>}
              {h.errors.length > 0 && <div className="note wa small">{tr('일부를 읽지 못했습니다: {list}', { list: h.errors.map((e) => `${e.section} (${e.code})`).join(', ') })}</div>}
              <div className="mtiles">
                {tiles.map((t) => {
                  const inner = (
                    <>
                      <small>{t.label}</small>
                      <b>{t.value}</b>
                      <span>{t.sub}</span>
                    </>
                  );
                  const cls = `mtile${t.warn ? ' warn' : ''}`;
                  return t.to ? (
                    <Link key={t.key} to={t.to} className={cls}>
                      {inner}
                    </Link>
                  ) : (
                    <div key={t.key} className={cls}>
                      {inner}
                    </div>
                  );
                })}
              </div>
              {h.tenants.length > 0 && (
                <>
                  <div className="m-sec">
                    <span>{tr('소속 테넌트 ({n})', { n: h.tenants.length })}</span>
                    {admin && <Link to="/c/tenants">{tr('클러스터 › 테넌트 →')}</Link>}
                  </div>
                  {/* PC 소속 테넌트 카드 그대로 (숫자 3칸 + 사용량 막대, 캔버스 UI-M3 ②) */}
                  <div className="home-tens">
                    {h.tenants.map((t) => (
                      <TenantCard key={t.id} t={t} />
                    ))}
                  </div>
                </>
              )}
              <div className="m-sec">
                <span>{tr('알람')}</span>
                <Link to="/notifications">{tr('알람 전체 →')}</Link>
              </div>
              {alarms.length === 0 ? (
                <span className="muted small">{h.alarms ? tr('확인하지 않은 알림과 최근 하루 알림이 없습니다.') : tr('알림을 읽지 못했습니다.')}</span>
              ) : (
                <div className="li">
                  {alarms.slice(0, 6).map((a) => {
                    const inner = (
                      <>
                        <span className={`home-sev ${a.level}`} />
                        <span className="el">{a.title}</span>
                        <span className="r">{a.mine ? <Badge tone="pr">{tr('내 차례')}</Badge> : dayTime(new Date(a.at * 1000).toISOString())}</span>
                      </>
                    );
                    return a.link ? (
                      <Link key={a.id} to={a.link}>
                        {inner}
                      </Link>
                    ) : (
                      <div key={a.id}>{inner}</div>
                    );
                  })}
                </div>
              )}
            </>
          );
        }}
      </Load>
    </>
  );
}

// ── 알림 탭 ──
const dayOf = (iso: string) => {
  const d = new Date(iso);
  const t = new Date();
  const y = new Date(Date.now() - 86_400_000);
  if (d.toDateString() === t.toDateString()) return tr('오늘');
  if (d.toDateString() === y.toDateString()) return tr('어제');
  return d.toLocaleDateString('ko-KR', { month: 'long', day: 'numeric' });
};
const openLabel = (n: NotificationView) => (n.link?.startsWith('/incidents') ? tr('승인 카드 열기') : n.link?.includes('/cd') ? tr('후보 보기') : tr('열기'));

export function MNotifications() {
  const navigate = useNavigate();
  const [filter, setFilter] = useState<'all' | 'unread' | 'todo'>('all');
  const [kind, setKind] = useState<string>();
  const [kindSheet, setKindSheet] = useState(false);
  const [prefs, setPrefs] = useState(false);
  const [error, setError] = useState<unknown>();
  const q = usePoll((s) => notifications(s, false, 200), [], 0, notificationsLive);
  useMobileTop({ title: tr('알림'), sub: q.data ? tr('읽지 않음 {unread}', { unread: q.data.unread }) : undefined, root: true }, [q.data?.unread]);
  const act = async (f: () => Promise<unknown>) => {
    setError(undefined);
    try {
      await f();
    } catch (e) {
      setError(e);
    }
    q.refresh();
  };
  const open = (n: NotificationView) => {
    if (!n.read) void markNotificationRead(n.id).catch(() => undefined);
    // 자동 배포 알림은 요약 탭이 아니라 후보 화면(UI-M5 ③)으로 바로 연다
    if (n.link) navigate(/\/cd\/?$/.test(n.link) ? `${n.link.replace(/\/$/, '')}?view=candidate` : n.link);
    else q.refresh();
  };
  return (
    <Load q={q}>
      {(d) => {
        const all = [...d.items].sort((a, b) => b.at.localeCompare(a.at));
        const todo = all.filter((n) => n.todo && !n.read);
        const kinds = [...new Set(all.map((n) => n.kind))];
        const shown = all.filter((n) => (filter === 'unread' ? !n.read : filter === 'todo' ? n.todo && !n.read : true) && (!kind || n.kind === kind));
        const rest = shown.filter((n) => !(n.todo && !n.read));
        const groups: [string, NotificationView[]][] = [];
        for (const n of rest) {
          const g = dayOf(n.at);
          const last = groups[groups.length - 1];
          if (last && last[0] === g) last[1].push(n);
          else groups.push([g, [n]]);
        }
        return (
          <>
            <div className="mchips">
              <button type="button" className={`mchip${filter === 'all' ? ' on' : ''}`} onClick={() => setFilter('all')}>
                
                {tr('모두')} {all.length}
              </button>
              <button type="button" className={`mchip${filter === 'unread' ? ' on' : ''}`} onClick={() => setFilter('unread')}>
                
                {tr('읽지 않음')} {d.unread}
              </button>
              <button type="button" className={`mchip${filter === 'todo' ? ' on' : ''}`} onClick={() => setFilter('todo')}>
                
                {tr('승인 대기')} {todo.length}
              </button>
              <button type="button" className={`mchip${kind ? ' on' : ''}`} onClick={() => setKindSheet(true)}>
                {kind ? (KIND_LABEL[kind] ?? kind) : tr('종류')} ▾
              </button>
            </div>
            {error !== undefined && <ErrorBand error={error} what={tr('알림을 바꾸지 못했습니다')} />}
            {todo.length > 0 && filter !== 'unread' && (
              <>
                <div className="m-sec">
                  <span>{tr('지금 내가 할 일 ·')} {todo.length}</span>
                </div>
                {todo
                  .filter((n) => !kind || n.kind === kind)
                  .map((n) => (
                    <div key={n.id} className="mc ap">
                      <div className="hd">
                        <b>{n.title}</b>
                        <Badge tone="pr">{fmtTime(n.at)}</Badge>
                      </div>
                      {n.text && <div className="ln">{n.text}</div>}
                      <div className="ft">
                        <button type="button" className="mbtn sm pri" onClick={() => open(n)}>
                          {openLabel(n)}
                        </button>
                      </div>
                    </div>
                  ))}
              </>
            )}
            {groups.length === 0 && todo.length === 0 && <span className="muted small">{filter === 'all' && !kind ? tr('알림이 없습니다.') : tr('조건에 맞는 알림이 없습니다.')}</span>}
            {groups.map(([g, items], i) => (
              <div key={g} className="m-col" style={{ gap: 12 }}>
                <div className="m-sec">
                  <span>{g}</span>
                  {i === 0 && d.unread > 0 && (
                    <button type="button" onClick={() => void act(markAllNotificationsRead)}>
                      
                      {tr('모두 읽음')}
                    </button>
                  )}
                  {i === 0 && d.items.some((n) => n.read) && (
                    <button type="button" onClick={() => void act(deleteReadNotifications)}>
                      
                      {tr('확인한 것 삭제')}
                    </button>
                  )}
                </div>
                <div className="li">
                  {items.map((n) => (
                    <button key={n.id} type="button" onClick={() => open(n)}>
                      <span className="ic" style={{ color: 'var(--accent)' }}>
                        {n.read ? '' : '●'}
                      </span>
                      <span className="el">
                        {n.title}
                        {n.text ? ` · ${n.text}` : ''}
                      </span>
                      <span className="r">{fmtTime(n.at)}</span>
                    </button>
                  ))}
                </div>
              </div>
            ))}
            <div className="li">
              <button type="button" onClick={() => setPrefs(!prefs)}>
                
                {tr('알림 받는 방법')}<span className="r">{prefs ? tr('접기') : '›'}</span>
              </button>
            </div>
            {prefs && (
              <>
                <div className="bn info">{tr('브라우저 알림은 이 탭이 열려 있을 때만 옵니다(웹 푸시 아님). 휴대폰은 브라우저를 내리면 오지 않으므로, 팀이 받을 알림은 장애 대응 › 웹훅으로 보내세요.')}</div>
                <PrefsCard />
              </>
            )}
            {kindSheet && (
              <ActionSheet
                title={tr('종류')}
                onClose={() => setKindSheet(false)}
                items={[{ label: tr('모든 종류'), onSelect: () => setKind(undefined) }, ...kinds.map((k) => ({ label: KIND_LABEL[k] ?? k, onSelect: () => setKind(k) }))]}
              />
            )}
          </>
        );
      }}
    </Load>
  );
}
