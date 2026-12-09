// SPDX-License-Identifier: Apache-2.0

// 홈 대시보드 (캔버스 v2 공통 › HomeDashboard): 로그인 직후 첫 화면.
// 세 부분(클러스터 현황 · 소속 테넌트 · 알람)은 순서·구성이 고정이다. 숫자는 데몬이 내 권한 안에서 센 GET /home 그대로다.
// 클러스터 › 개요와 테넌트 › 홈은 그대로 두고, 여기는 요약만 한다.

import { nodeName } from '../lib/nodeNames';
import { useState, type ReactNode } from 'react';
import { Link } from 'react-router-dom';
import { home, sectionError, type HomeAlarm, type HomeCluster, type HomeTenant, type HomeUse, type HomeView } from '../api/home';
import { useSession } from '../auth/session';
import { Badge, PageHeader, type Tone } from '../components/ui';
import { Load } from '../components/states';
import { Refresh } from '../components/Refresh';
import { MoreRow, TxEnd } from '../components/Overflow';
import { tr } from '../i18n';
import { dayTime, fmtBytes } from '../lib/format';
import type { HomePreviousLogin } from '../api/home';
import { homeLive } from '../lib/liveTopics';
import { usePoll } from '../lib/usePoll';
import { OpsAlertBand } from '../components/OpsAlertBand';

const iso = (sec: number | undefined) => (sec ? new Date(sec * 1000).toISOString() : undefined);
const ROLE: Record<string, () => string> = { manager: () => tr('관리자'), viewer: () => tr('보기만'), developer: () => tr('개발자') };
const LEVEL: Record<HomeAlarm['level'], [string, Tone]> = { danger: [tr('위험'), 'er'], warning: [tr('주의'), 'wa'], info: [tr('알림'), 'pr'] };

export function HomePage() {
  const session = useSession();
  const q = usePoll((s) => home(s), [], 0, homeLive);
  const cluster = session.cluster.displayName || session.cluster.name;
  return (
    <div className="col home">
      <OpsAlertBand />
      <PageHeader title={tr('대시보드')} ids="UI-10 v2 · HomeDashboard" actions={<Refresh q={q} />} />
      <Load q={q} what={tr('대시보드를 불러오지 못했습니다')} rows={8}>
        {(h) => (
          <>
            <div className="home-help">
              <span>
                {tr('{user}님, 클러스터 {cluster}와 소속 테넌트 {n}곳의 지금 상태입니다.', { user: session.user.username, cluster, n: h.tenants.length })}
                {h.previousLogin && <> {lastLoginText(h.previousLogin)}</>}
              </span>
            </div>
            {h.errors.length > 0 && <div className="note wa small">{tr('일부를 읽지 못했습니다: {list}', { list: h.errors.map((e) => `${e.section} (${e.code})`).join(', ') })}</div>}
            <ClusterCard h={h} name={cluster} />
            <TenantsCard tenants={h.tenants} />
            <AlarmsCard h={h} />
          </>
        )}
      </Load>
    </div>
  );
}

function Tile({ k, v, s, warn, to }: { k: string; v: ReactNode; s?: ReactNode; warn?: boolean; to?: string }) {
  const body = (
    <>
      <span className="k">{k}</span>
      <span className="v">{v}</span>
      {s && <span className="s">{s}</span>}
    </>
  );
  const cls = `home-tile${warn ? ' w' : ''}`;
  return to ? (
    <Link className={cls} to={to}>
      {body}
    </Link>
  ) : (
    <div className={cls}>{body}</div>
  );
}

/** 읽지 못한 칸: 권한이 없으면(errors에 없음) '볼 권한 없음', 실패면 그 코드 */
const missing = (h: HomeView, section: string) => {
  const e = sectionError(h, section);
  return e ? tr('읽지 못함 · {code}', { code: e.code }) : tr('볼 권한 없음');
};
const stateText = (state: string) => (state === 'ok' ? tr('정상') : tr('문제 있음'));

function ClusterCard({ h, name }: { h: HomeView; name: string }) {
  const c: HomeCluster = h.cluster;
  const admin = c.admin;
  const n = c.nodes;
  const co = c.consensus;
  const r = c.resources;
  const ig = c.ingress;
  const ce = c.certificates;
  const vp = c.vps;
  const memPct = r && r.memTotal ? Math.round((r.memUsed / r.memTotal) * 100) : 0;
  return (
    <section className="card">
      <div className="card-head">
        <h2>{tr('클러스터 현황')}</h2>
        {admin && (
          <Link to="/c" className="small" title={name}>
            {tr('클러스터 › 개요 →')}
          </Link>
        )}
      </div>
      <div className="home-tiles">
        {!n ? (
          <Tile k={tr('노드')} v="—" s={missing(h, 'cluster.nodes')} />
        ) : admin && n.total !== undefined ? (
          <Tile
            k={tr('노드')}
            v={`${n.ready ?? 0} / ${n.total}`}
            warn={n.state !== 'ok'}
            to="/c/nodes"
            s={n.warnings ? tr('정상 {ok} · 주의 {w}{first}', { ok: n.ready ?? 0, w: n.warnings, first: n.firstReason ? ` (${nodeName(n.firstReason.node)} ${n.firstReason.reason})` : '' }) : tr('모두 정상')}
          />
        ) : (
          <Tile k={tr('노드')} v={stateText(n.state)} warn={n.state !== 'ok'} s={tr('내가 쓸 수 있는 노드만 봅니다')} />
        )}
        {!co ? (
          <Tile k={tr('합의')} v="—" s={missing(h, 'cluster.consensus')} />
        ) : admin && co.voters !== undefined ? (
          <Tile k={tr('합의')} v={`voter ${co.responding ?? 0} / ${co.voters}`} warn={co.state !== 'ok'} to="/c/nodes/consensus" s={tr('리더 {leader} · 마지막 관찰 {at}', { leader: co.leader || '—', at: co.appliedAt ? dayTime(iso(co.appliedAt)) : '—' })} />
        ) : (
          <Tile k={tr('합의')} v={stateText(co.state)} warn={co.state !== 'ok'} />
        )}
        {!r ? (
          <Tile k={tr('CPU · 메모리')} v="—" s={missing(h, 'cluster.resources')} />
        ) : (
          <Tile k={tr('CPU · 메모리')} v={`${Math.round(r.cpuPercent)}% · ${memPct}%`} to={admin ? '/c/nodes' : undefined} s={tr('노드 {n}대 합 · 메모리 {mem}', { n: r.nodes, mem: fmtBytes(r.memTotal) })} />
        )}
        {!ig ? (
          <Tile k={tr('인그레스 게이트웨이')} v="—" s={missing(h, 'cluster.ingress')} />
        ) : (
          <Tile
            k={tr('인그레스 게이트웨이')}
            v={`${ig.gatewaysReady} / ${ig.gateways}`}
            warn={ig.state !== 'ok'}
            to={admin ? '/c/ingress' : undefined}
            s={tr('요청 {rps}/s · 오류 {err}% · 차단 {blocks}', { rps: Math.round(ig.rps * 10) / 10, err: Math.round(ig.errorRate * 1000) / 10, blocks: ig.blocks })}
          />
        )}
        {!ce ? (
          <Tile k={tr('인증서')} v="—" s={missing(h, 'cluster.certificates')} />
        ) : (
          <Tile
            k={tr('인증서')}
            v={ce.expiringSoon ? tr('만료 임박 {n}', { n: ce.expiringSoon }) : tr('만료 임박 없음')}
            warn={ce.expiringSoon > 0}
            to={admin ? '/c/domains/certs' : undefined}
            s={ce.nearest ? tr('{name} · {days}일 남음', { name: ce.nearest.name, days: ce.nearest.daysLeft }) : tr('볼 수 있는 인증서 없음')}
          />
        )}
        {!vp ? (
          <Tile k={tr('VPS 트래픽')} v="—" s={missing(h, 'cluster.vps')} />
        ) : admin && vp.top ? (
          <Tile k={tr('VPS 트래픽')} v={`${Math.round(vp.top.percent)}%`} warn={vp.state !== 'ok'} to="/c/nodes/vps" s={tr('{name} · 이번 달 무료 트래픽 대비', { name: vp.top.name })} />
        ) : (
          <Tile k={tr('VPS 트래픽')} v={admin ? tr('VPS 없음') : stateText(vp.state)} warn={vp.state !== 'ok'} />
        )}
      </div>
      <span className="note-sm">
        {admin ? tr('타일을 누르면 그 화면으로 갑니다. 자세한 현황은 클러스터 › 개요에 있습니다.') : tr('시스템 관리자가 아니면 노드 · 합의 · VPS 타일은 ‘정상 / 문제 있음’만 보이고 누를 수 없습니다.')}
      </span>
    </section>
  );
}

/** 카드 칸이 좁아 GiB 숫자만 쓰고 단위는 한도 쪽에 한 번 붙인다(캔버스 26 / 32 GiB) */
const gib = (n: number) => String(Math.round((n / 1024 ** 3) * 10) / 10);

function UseRow({ label, u, text, unit = '' }: { label: string; u: HomeUse; text: (n: number) => string; unit?: string }) {
  const p = u.limit ? Math.min(100, Math.round((u.used / u.limit) * 100)) : 0;
  return (
    <>
      <span>{label}</span>
      <span className="home-bar">
        <i className={p > 80 ? 'w' : ''} style={{ width: `${p}%` }} />
      </span>
      <span title={u.limit === null ? `${text(u.used)}${unit}` : undefined}>{u.limit === null ? `${text(u.used)} / ${tr('무제한')}` : `${text(u.used)} / ${text(u.limit)}${unit}`}</span>
    </>
  );
}

export function TenantCard({ t }: { t: HomeTenant }) {
  const lc = t.lastChange;
  return (
    <Link className="home-ten" to={`/t/${encodeURIComponent(t.id)}`}>
      <div className="hd">
        <b>
          <TxEnd>{t.id}</TxEnd>
        </b>
        <span className="muted small">{ROLE[t.role]?.() ?? t.role}</span>
        <Badge tone={t.state === 'ok' ? 'ok' : 'wa'}>{t.state === 'ok' ? tr('정상') : t.problems ? tr('문제 {n}', { n: t.problems }) : tr('문제 있음')}</Badge>
      </div>
      <div className="nums">
        <span>
          <b>{t.apps}</b>
          {tr('앱')}
        </span>
        <span>
          <b>{t.containers}</b>
          {tr('컨테이너')}
        </span>
        <span>
          <b>{t.problems}</b>
          {tr('문제')}
        </span>
      </div>
      {t.usage ? (
        <div className="rs">
          <UseRow label="CPU" u={t.usage.cpu} text={(n) => String(Math.round(n * 10) / 10)} unit={tr(' 코어')} />
          <UseRow label={tr('메모리')} u={t.usage.memory} text={gib} unit=" GiB" />
          <UseRow label={tr('데이터')} u={t.usage.data} text={gib} unit=" GiB" />
        </div>
      ) : (
        <span className="muted small">{tr('이 테넌트의 사용량을 읽지 못했습니다.')}</span>
      )}
      <div className="last">
        <TxEnd>{lc ? tr('최근: {what} 버전 {version}{failed} · {at}{by}', { what: lc.what, version: lc.version, failed: lc.failed ? ` (${tr('실패')})` : '', at: dayTime(iso(lc.at)), by: lc.by ? ` · ${lc.by}` : '' }) : tr('최근 배포 없음')}</TxEnd>
      </div>
    </Link>
  );
}

function TenantsCard({ tenants }: { tenants: HomeTenant[] }) {
  return (
    <section className="card">
      <div className="card-head">
        <h2>{tr('소속 테넌트 ({n})', { n: tenants.length })}</h2>
      </div>
      {tenants.length ? (
        <div className="home-tens">
          {tenants.map((t) => (
            <TenantCard key={t.id} t={t} />
          ))}
        </div>
      ) : (
        <span className="muted small">{tr('구성원인 테넌트가 아직 없습니다.')}</span>
      )}
      <span className="note-sm">{tr('내가 구성원인 테넌트만 나옵니다(시스템 관리자도 구성원인 곳만 · 전체는 클러스터 › 테넌트). 카드를 누르면 그 테넌트 홈으로 들어갑니다. 한도가 없으면 ‘무제한’, 80%를 넘으면 막대가 주황입니다.')}</span>
    </section>
  );
}

type AlarmFilter = 'all' | 'mine' | 'danger' | 'cluster' | 'tenant';
const FILTERS: [AlarmFilter, () => string, (a: HomeAlarm) => boolean][] = [
  ['all', () => tr('전체'), () => true],
  ['mine', () => tr('내 차례'), (a) => a.mine],
  ['danger', () => tr('위험'), (a) => a.level === 'danger'],
  ['cluster', () => tr('클러스터'), (a) => a.scope.kind === 'cluster'],
  ['tenant', () => tr('테넌트'), (a) => a.scope.kind === 'tenant'],
];
const COLS = '0.6fr 0.9fr minmax(0,2.6fr) 0.7fr 0.8fr 0.8fr';

function AlarmsCard({ h }: { h: HomeView }) {
  const [f, setF] = useState<AlarmFilter>('all');
  const al = h.alarms;
  const count = (k: AlarmFilter, test: (a: HomeAlarm) => boolean) => (k === 'all' ? al!.counts.all : k === 'mine' ? al!.counts.mine : k === 'danger' ? al!.counts.danger : al!.items.filter(test).length);
  const test = FILTERS.find((x) => x[0] === f)![2];
  const items = al ? al.items.filter(test) : [];
  return (
    <section className="card">
      <div className="card-head">
        <h2>{tr('알람')}</h2>
      </div>
      {!al ? (
        <span className="muted small">{missing(h, 'alarms')}</span>
      ) : (
        <>
          <div className="home-tool" role="group" aria-label={tr('알람 거르기')}>
            {FILTERS.map(([k, label, t]) => (
              <button key={k} type="button" className={`chip${f === k ? ' on' : ''}`} aria-pressed={f === k} onClick={() => setF(k)}>
                {label()} {count(k, t)}
              </button>
            ))}
            <span className="grow" />
            <Link to="/notifications" className="small">
              {tr('알림 전체 보기 →')}
            </Link>
          </div>
          {items.length === 0 ? (
            <span className="muted small">{f === 'all' ? tr('확인하지 않은 알림과 최근 하루 알림이 없습니다.') : tr('이 조건에 맞는 알림이 없습니다.')}</span>
          ) : (
            <div className="table-wrap">
              <div className="gtbl" style={{ minWidth: 760 }}>
                <div className="gr th" style={{ gridTemplateColumns: COLS }}>
                  <span>{tr('수준')}</span>
                  <span>{tr('어디')}</span>
                  <span>{tr('내용')}</span>
                  <span>{tr('언제')}</span>
                  <span>{tr('상태')}</span>
                  <span />
                </div>
                {items.map((a) => (
                  <div key={a.id} className="gr" style={{ gridTemplateColumns: COLS }}>
                    <span>
                      <span className={`home-sev ${a.level}`} />
                      {LEVEL[a.level]?.[0] ?? a.level}
                    </span>
                    <span>{a.scope.kind === 'tenant' ? tr('테넌트 {t}', { t: a.scope.tenant }) : tr('클러스터')}</span>
                    <TxEnd>{a.title}</TxEnd>
                    <span className="small">{dayTime(iso(a.at))}</span>
                    <span>{a.mine ? <Badge tone="pr">{tr('내 차례')}</Badge> : a.state === 'new' ? <Badge tone={LEVEL[a.level]?.[1] ?? 'un'}>{tr('새')}</Badge> : <span className="muted small">{tr('읽음')}</span>}</span>
                    <span>{a.link ? <Link to={a.link}>{a.mine ? tr('승인하기') : tr('보기')}</Link> : null}</span>
                  </div>
                ))}
              </div>
            </div>
          )}
          {f === 'all' && <MoreRow rest={al.more}>{(label) => <Link to="/notifications">{label}</Link>}</MoreRow>}
          <span className="note-sm">{tr('위쪽 막대 🔔과 같은 알림 목록입니다. 확인하지 않은 것과 최근 하루 것만 최대 10개 보입니다. ‘내 차례’는 내 승인·응답이 필요한 것입니다.')}</span>
        </>
      )}
    </section>
  );
}

/** 보안 확인용 한 줄(캔버스 v2 HomeDashboard): 마지막 로그인 어제 22:14 (192.168.1.50). */
export function lastLoginText(p: HomePreviousLogin): string {
  const when = dayTime(new Date(p.at * 1000).toISOString());
  return p.address ? tr('마지막 로그인 {when} ({address}).', { when, address: p.address }) : tr('마지막 로그인 {when}.', { when });
}
