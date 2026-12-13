// SPDX-License-Identifier: Apache-2.0

// 장애 대응 (W2.3) · 사건 (UI-B3 · B4, 캔버스 Incidents · IncidentsIx) · 정책 (UI-B5, 캔버스 IncidentPolicy · IncidentPolicyIx).
// 진단·영향 평가·정책·사건 기록은 웹 데몬 몫이고, 승인하면 승인한 사람 세션으로 서명한 sfcd op가 나간다.
// 계약 초안: /mnt/project-files/w2/incident-web-needs.md. 데몬 W2.3 초안이 오면 맞춘다.
import { useEffect, useState, type ReactNode } from 'react';
import { Link, useNavigate, useParams } from 'react-router-dom';
import { useV1Path } from '../layout/Scope';
import { ApiError, noEndpoint } from '../api/client';
import { accountScope, deleteAutomation } from '../api/endpoints';
import {
  IMPACT_NAME,
  decideChain,
  decideNowText,
  IMPACT_TONE,
  LEVEL_NAME,
  approveIncidentPath,
  deleteIncident,
  incident,
  incidents,
  policy,
  putPolicy,
  rejectIncident,
  resumeAll,
  stopAll,
  type Incident,
  type IncidentRow,
  type Level,
  type Policy,
  type TimelineItem,
  type Watcher,
  type MitigationAction,
  type RejectReason,
  REJECT_NAME,
} from '../api/incidents';
import { useSession } from '../auth/session';
import { useCoordinator } from '../components/Coordinator';
import { Dialog, ConfirmDialog } from '../components/Dialog';
import { Drawer } from '../components/Drawer';
import { MutationError, OpPanel, sendOp, useMutation } from '../components/OpPanel';
import { Popover } from '../components/Popover';
import { Tabs } from '../components/Tabs';
import { useToast } from '../components/Toast';
import { Badge, Field, HelpBox, OpId, PageHeader, Segmented, type Tone } from '../components/ui';
import { ErrorBand, Load, errorText } from '../components/states';
import { usePoll } from '../lib/usePoll';
import { AutomationWizard, useAutomation } from './Automation';
import { usePhone } from '../lib/viewport';
import { useMobileTop } from '../mobile/top';
import { ActionSheet, Sheet } from '../mobile/Sheet';
import { ApproveBar, ConfirmApproveSheet, needsConfirm } from '../mobile/Approve';
import { incidentLive, incidentsLive, webRecordLive } from '../lib/liveTopics';
import { tr } from '../i18n';
import { dayTime } from '../lib/format';
import { paths } from '../lib/paths';

const PAGE = 5;

/** 표의 시각: 오늘이면 13:02, 어제면 '어제', 그 전이면 11월 18일 */
export const shortWhen = (iso: string) => {
  const d = new Date(iso);
  const now = new Date();
  if (d.toDateString() === now.toDateString()) return d.toLocaleTimeString('ko-KR', { hour: '2-digit', minute: '2-digit', hour12: false });
  const y = new Date(now);
  y.setDate(now.getDate() - 1);
  if (d.toDateString() === y.toDateString()) return tr('어제');
  return tr('{p0}월 {p1}일', { p0: d.getMonth() + 1, p1: d.getDate() });
};
const hm = (iso: string) => new Date(iso).toLocaleTimeString('ko-KR', { hour: '2-digit', minute: '2-digit', hour12: false });
const minutesLeft = (iso?: string) => (iso ? Math.max(0, Math.ceil((Date.parse(iso) - Date.now()) / 60000)) : 0);

export const scopeText = (r: Pick<IncidentRow, 'scope' | 'app'>) => (r.scope === 'cluster' ? tr('클러스터') : tr('앱 · {app}', { app: r.app ?? '' }));
export function decisionText(d: IncidentRow['decision']) {
  switch (d.kind) {
    case 'auto':
      return tr('자동 실행{p0}', { p0: d.note ? ` · ${d.note}` : '' });
    case 'pending':
      return tr('승인 대기 · {p0}분 남음', { p0: minutesLeft(d.expiresAt) });
    case 'approved':
      return tr('승인됨{p0}{p1}', { p0: d.by ? ` · ${d.by}` : '', p1: d.note ? ` · ${d.note}` : '' });
    case 'rejected':
      return tr('반려{p0}', { p0: d.note ? ` · ${d.note}` : '' });
    case 'expired':
      return tr('만료 · 응답 없음');
    case 'stopped':
      return tr('모두 멈춤 중 · 실행 안 함');
    default:
      return tr('조치 없음');
  }
}
const STATE: Record<Incident['state'], [Tone, string]> = { open: ['wa', tr('열림')], mitigating: ['pr', tr('임시 조치 중')], recovered: ['ok', tr('회복됨')], closed: ['un', tr('닫힘')] };
export const LEVEL_TONE: Record<Level, Tone> = { off: 'un', suggest: 'wa', 'auto-low': 'ok' };

const WATCHER: Record<Exclude<Watcher['state'], 'running'>, string> = {
  stopped: tr('장애 감지가 멈춰 있습니다. 새 사건을 만들지 않습니다.'),
  'no-automation': tr('자동 대응 계정이 없어 장애 감지가 멈춰 있습니다. 정책 탭에서 계정을 만드세요.'),
  'login-failed': tr('자동 대응 계정으로 로그인하지 못해 장애 감지가 멈췄습니다. 정책 탭에서 계정을 확인하세요.'),
  'cursor-expired': tr('이벤트를 너무 오래 못 읽어 일부 신호를 놓쳤을 수 있습니다. 감지는 지금부터 다시 이어 갑니다.'),
};

// ── 머리 · 탭 ──
/** 자동화 탭 (캔버스 TenantAutoDeploy · TenantIncidents): 자동 배포 · 웹훅 · 장애 대응 · 행동 지침.
 *  장애 대응 안에는 사건 · 정책 하위 탭이 있다. */
export function IncidentTabs() {
  const v1 = useV1Path();
  const other = /^\/incidents\/(cd|guide|hooks)(\/|$)/.test(v1);
  const incident = !other;
  return (
    <>
      <Tabs
        label={tr('자동화 탭')}
        items={[
          { to: '/incidents/cd', label: tr('자동 배포'), end: false },
          { to: '/incidents/hooks', label: tr('웹훅') },
          { to: '/incidents', label: tr('장애 대응'), current: incident },
          { to: '/incidents/guide', label: tr('행동 지침') },
        ]}
      />
      {incident && (
        <Tabs
          sub
          label={tr('장애 대응 탭')}
          items={[
            { to: '/incidents', label: tr('사건'), current: !v1.startsWith('/incidents/policy') },
            { to: '/incidents/policy', label: tr('정책') },
          ]}
        />
      )}
    </>
  );
}

// ── 사건 (UI-B3 · B4) ──
const DECISIONS: [string, string][] = [
  ['', tr('결정: 전체')],
  ['pending', tr('승인 대기')],
  ['auto', tr('자동 실행')],
  ['rejected', tr('반려')],
  ['approved', tr('승인됨')],
  ['expired', tr('만료')],
];

export function IncidentsPage() {
  const { id } = useParams();
  const phone = usePhone();
  if (phone) return id ? <MIncident key={id} id={id} /> : <MIncidentList />;
  return <DesktopIncidents id={id} />;
}

// ── 휴대폰 (캔버스 UI-M5 ①②④) ──
const M_DECISIONS: [string, string][] = [
  ['', tr('전체')],
  ['pending', tr('승인 대기')],
  ['auto', tr('자동 실행')],
  ['rejected', tr('반려')],
];

/** 데몬은 gapAt을 지우지 않는다: 최근 24시간 안의 누락만 알린다 */
export const recentGap = (at: string | undefined, now = Date.now()) => !!at && now - Date.parse(at) < 24 * 3600_000;
/** 감시가 기록 누락을 지난 때: 조용한 안내 한 줄 (web-api 39 watcher.gapAt) */
function GapNote({ at }: { at: string }) {
  return <div className="small muted">{tr('{at} 무렵 이 구간의 기록이 빠졌을 수 있어요. 그 사이의 장애는 감지하지 못했을 수 있습니다.', { at: dayTime(at) })}</div>;
}

function MIncidentList() {
  const navigate = useNavigate();
  const [decision, setDecision] = useState('');
  const [scope, setScope] = useState<'' | 'app' | 'cluster'>('');
  const [scopeSheet, setScopeSheet] = useState(false);
  const [limit, setLimit] = useState(20);
  const list = usePoll((s) => incidents({ ...(scope ? { scope } : {}), ...(decision ? { decision } : {}), limit }, s), [scope, decision, limit], 30_000, incidentsLive);
  const level = list.data?.level;
  useMobileTop({ title: tr('장애 대응'), sub: list.data?.stopped ? tr('클러스터: 모두 멈춤') : level ? tr('클러스터: {p0}', { p0: LEVEL_NAME[level] }) : undefined, root: true }, [level, list.data?.stopped]);
  const watcher = list.data?.watcher;
  return (
    <>
      <IncidentTabs />
      <div className="mchips">
        {M_DECISIONS.map(([v, l]) => (
          <button key={v} type="button" className={`mchip${decision === v ? ' on' : ''}`} onClick={() => setDecision(v)}>
            {l}
            {v === 'pending' && list.data ? ` ${list.data.pending}` : ''}
          </button>
        ))}
        <button type="button" className={`mchip${scope ? ' on' : ''}`} onClick={() => setScopeSheet(true)}>
          {scope === 'app' ? tr('앱') : scope === 'cluster' ? tr('클러스터') : tr('앱 · 클러스터')} ▾
        </button>
      </div>
      {watcher && watcher.state !== 'running' && <div className="bn warn">{WATCHER[watcher.state]}</div>}
      {recentGap(watcher?.gapAt) && <GapNote at={watcher!.gapAt!} />}
      <Load q={list} rows={5} what={tr('사건을 불러오지 못했습니다')}>
        {(d) => {
          const rows = [...d.items].sort((a, b) => Number(b.decision.kind === 'pending') - Number(a.decision.kind === 'pending'));
          return rows.length === 0 ? (
            <span className="muted small">{decision || scope ? tr('맞는 사건이 없습니다.') : tr('아직 감지한 사건이 없습니다.')}</span>
          ) : (
            <>
              {rows.map((r) =>
                r.decision.kind === 'pending' ? (
                  <div key={r.id} className="mc ap">
                    <div className="hd">
                      <b>
                        {r.id} · {r.signal}
                      </b>
                      <Badge tone="pr">{tr('{n}분 남음', { n: minutesLeft(r.decision.expiresAt) })}</Badge>
                    </div>
                    <div className="ln">
                      {scopeText(r)} · {r.mitigation} {' '}{tr('· 영향')}{' '}{IMPACT_NAME[r.impact]}
                    </div>
                    <div className="ft">
                      <button type="button" className="mbtn sm pri" onClick={() => navigate(`/incidents/${encodeURIComponent(r.id)}`)}>
                        {tr('승인 카드 열기')}</button>
                    </div>
                  </div>
                ) : (
                  <Link key={r.id} to={`/incidents/${encodeURIComponent(r.id)}`} className="mc">
                    <div className="hd">
                      <b>
                        {r.id} · {r.scope === 'cluster' ? tr('클러스터') : r.app}
                      </b>
                      <Badge tone={r.decision.kind === 'rejected' ? 'er' : STATE[r.state][0]}>{r.decision.kind === 'rejected' ? tr('반려') : STATE[r.state][1]}</Badge>
                    </div>
                    <div className="ln">
                      {r.signal} → {r.mitigation} · {IMPACT_NAME[r.impact]} · {decisionText(r.decision)} · {shortWhen(r.at)}
                    </div>
                  </Link>
                ),
              )}
              {d.cursor && (
                <button type="button" className="mbtn" onClick={() => setLimit((n) => n + 20)}>
                  {tr('더 보기')}</button>
              )}
            </>
          );
        }}
      </Load>
      <span className="muted small" style={{ textAlign: 'center' }}>
        {tr('‘사건 기록 지우기…’는 넓은 화면에서')}</span>
      {scopeSheet && (
        <ActionSheet
          title={tr('범위')}
          onClose={() => setScopeSheet(false)}
          items={[
            { label: tr('앱 · 클러스터'), onSelect: () => setScope('') },
            { label: tr('앱'), onSelect: () => setScope('app') },
            { label: tr('클러스터'), onSelect: () => setScope('cluster') },
          ]}
        />
      )}
    </>
  );
}

function MIncident({ id }: { id: string }) {
  const q = usePoll((s) => incident(id, s), [id], 30_000, incidentLive(id));
  const x = q.data;
  const ap = x?.approval;
  const pending = !!ap && x?.decision.kind === 'pending';
  const left = minutesLeft(ap?.expiresAt);
  useMobileTop(
    {
      title: pending ? tr('{id} · 승인 요청', { id }) : id,
      sub: x ? (pending ? <span style={left < 5 ? { color: '#F2A35E' } : undefined}>{tr('영향')}{' '}{IMPACT_NAME[x.impact]} · {tr('{n}분 뒤 만료', { n: left })}</span> : `${x.scope === 'cluster' ? tr('클러스터') : x.app} · ${x.title}`) : undefined,
      menu: pending ? undefined : [{ label: tr('사건 기록 지우기…'), wide: true, danger: true }],
    },
    [id, pending, left, x?.impact, x?.state, x?.title],
  );
  return (
    <Load q={q} rows={6} what={tr('사건을 불러오지 못했습니다')}>
      {(v) => <MIncidentBody x={v} onDone={q.refresh} />}
    </Load>
  );
}

function MIncidentBody({ x, onDone }: { x: Incident; onDone: () => void }) {
  const session = useSession();
  const toast = useToast();
  const navigate = useNavigate();
  const m = useMutation();
  const [confirm, setConfirm] = useState(false);
  const [rejecting, setRejecting] = useState(false);
  const [facts, setFacts] = useState(false);
  const [drawer, setDrawer] = useState<TimelineItem>();
  const ap = x.approval;
  const pending = !!ap && x.decision.kind === 'pending';
  const allowed = x.scope === 'cluster' ? session.user.systemAdmin : session.user.systemAdmin || session.tenants.some((t) => t.id === x.tenant && t.role === 'manager');
  const need = x.scope === 'cluster' ? tr('시스템 관리자 권한이 필요합니다') : tr('이 테넌트의 관리자 권한이 필요합니다');
  const expiredNow = pending && Date.parse(ap!.expiresAt) <= Date.now();
  const expired = expiredNow || x.decision.kind === 'expired' || (m.error instanceof ApiError && (m.error.status === 410 || m.error.code === 'expired'));
  const changed = m.error instanceof ApiError && m.error.code === 'incident-changed';
  const isMcp = !!ap && (ap.action ?? x.mitigation).startsWith('mcp.');
  useEffect(() => {
    if (!m.mcp) return;
    setConfirm(false);
    toast(m.mcp.ok ? tr('{id} 승인 · mcp.{server}.{tool} 호출 성공', { id: x.id, server: m.mcp.server, tool: m.mcp.tool }) : tr('! {id} 승인했지만 mcp.{server}.{tool} 호출이 실패했습니다{p3}', { id: x.id, server: m.mcp.server, tool: m.mcp.tool, p3: m.mcp.error ? ` · ${m.mcp.error}` : '' }), m.mcp.ok ? 'info' : 'er');
    onDone();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [m.mcp]);
  const approve = async () => {
    if (!ap) return;
    const v = await sendOp(m, approveIncidentPath(x.id), { basisHash: ap.basisHash });
    setConfirm(false);
    if (v) {
      toast(
        <>
          <span>
            {tr('✓ 승인함 · 작업')}{' '}<span className="mono">{v.id.slice(0, 8)}</span> {v.state === 'applied' ? tr('완료') : v.state === 'failed' || v.state === 'rejected' ? tr('실패') : tr('진행 중')}
          </span>
          <Link to="/system/ops" style={{ marginLeft: 'auto' }}>
            {tr('작업 기록')}</Link>
        </>,
      );
      onDone();
    }
  };
  const a = x.assessment;
  const { openNew } = useCoordinator();
  // 이 사건을 맥락 칩으로 코디네이터 탭을 연다 (UI-M8 ①)
  const openCoord = async () => {
    try {
      await openNew({ incident: x.id });
      navigate('/coordinator', { state: { from: `/incidents/${x.id}` } });
    } catch (e) {
      toast(tr('코디네이터를 열지 못했습니다: {message}', { message: errorText(e).message }), 'er');
    }
  };
  return (
    <>
      {pending && ap ? (
        <div className="mc ap">
          <div className="hd">
            <b>{ap.title}</b>
            <Badge tone={IMPACT_TONE[x.impact]}>{tr('영향')}{' '}{IMPACT_NAME[x.impact]}</Badge>
          </div>
          <dl className="mkv">
            {ap.fields.map((f) => (
              <Frag key={f.label} k={f.label} v={f.value} />
            ))}
            <Frag k={tr('서명')} v={tr('내 세션 키 ({username})', { username: session.user.username })} />
          </dl>
        </div>
      ) : null}
      {expired && <div className="bn warn">{tr('만료됨 · 기록만 남음. 아무것도 실행하지 않았습니다.')}</div>}
      {changed && (
        <div className="bn warn">
          {tr('그사이 사건의 임시 조치나 대상이 바뀌어 승인하지 않았습니다.')}{' '}
          <button type="button" className="m-link" onClick={() => (m.reset(), onDone())}>
            {tr('새로 읽기')}</button>
        </div>
      )}
      {!changed && !confirm && <MutationError error={m.error} />}
      {m.op && <OpPanel op={m.op} onChange={m.setOp} />}
      {pending && a && (
        <>
          <div className="m-sec">
            <span>{tr('영향 평가 (별도 컨텍스트)')}</span>
          </div>
          <div className="mc">
            <div className="ln">
              {a.provider}
              {a.sameProvider === undefined ? '' : a.sameProvider ? tr(' · 진단과 같은 공급자') : tr(' · 진단과 다른 공급자')} {' '}{tr('· 확신')}{' '}{a.confidence.toFixed(2)}
            </div>
            {!!a.reasons?.length && <div className="ln">{tr('평가 근거:')}{' '}{a.reasons.join(' · ')}</div>}
            <button type="button" className="m-link" style={{ fontSize: 13 }} onClick={() => setFacts(true)}>
              {tr('입력 사실 · 규칙 하한 보기 ›')}</button>
          </div>
        </>
      )}
      {pending && !expired && <div className="bn info">{tr('승인하면 내 세션 키로 서명해 실행합니다. 응답이 없으면 만료되고 기록만 남습니다.')}</div>}
      {pending ? (
        <div className="m-sec">
          <span>{tr('타임라인')}</span>
          <button type="button" onClick={() => navigate('/system/ops')}>
            {tr('작업 기록 ›')}</button>
        </div>
      ) : null}
      <div className="mc">
        {!pending && (
          <>
            <div className="hd">
              <b>{STATE[x.state][1]}</b>
              <Badge tone={x.decision.kind === 'rejected' ? 'er' : IMPACT_TONE[x.impact]}>
                {IMPACT_NAME[x.impact]} · {DECISION_SHORT[x.decision.kind] ?? decisionText(x.decision)}
              </Badge>
            </div>
            <div className="ln">{incidentLine(x)}</div>
          </>
        )}
        <div className="tl">
          {x.timeline.map((t, i) => {
            const [color, name] = TL[t.kind];
            const open = t.kind === 'diagnose' || (t.kind === 'assess' && (pending || !a));
            return (
              <div key={i}>
                <span className="muted">{t.at ? hm(t.at) : ''}</span>
                <i style={{ background: color }} />
                {open ? (
                  <button type="button" className="textbtn plain" style={{ textAlign: 'left' }} onClick={() => setDrawer(t)}>
                    <b>{name}</b> · {t.text}
                  </button>
                ) : (
                  <span>
                    <b>{name}</b> · {t.text}
                    {t.op && (
                      <>
                        {' '}
                        {tr('· 작업')}{' '}<OpId id={t.op} />
                      </>
                    )}
                    {t.kind === 'assess' && a && !pending && (
                      <>
                        {' '}
                        <button type="button" className="m-link" onClick={() => setFacts(true)}>
                          {tr('자세히 ›')}</button>
                      </>
                    )}
                  </span>
                )}
              </div>
            );
          })}
        </div>
        {!pending && (
          <div className="ft">
            <button type="button" className="mbtn sm" onClick={() => void openCoord()}>
              {tr('✦ 코디네이터로 열기')}</button>
            <button type="button" className="mbtn sm" onClick={() => navigate('/incidents/guide')}>
              {tr('쓴 지침')}</button>
            <button type="button" className="mbtn sm" onClick={() => navigate('/system/ops')}>
              {tr('작업 기록')}</button>
          </div>
        )}
      </div>
      {pending && !expired && !m.op && (
        <ApproveBar
          note={allowed ? undefined : need}
          disabled={!allowed || changed}
          busy={m.busy}
          onReject={allowed ? () => setRejecting(true) : undefined}
          onApprove={() => (needsConfirm(x.impact) ? setConfirm(true) : void approve())}
        />
      )}
      {confirm && ap && (
        <ConfirmApproveSheet
          what={isMcp ? tr('MCP 도구 {p0} 부르기', { p0: ap.action ?? x.mitigation }) : ap.title}
          impact={x.impact}
          busy={m.busy}
          onClose={() => setConfirm(false)}
          onConfirm={() => void approve()}
        />
      )}
      {rejecting && <MRejectSheet x={x} onClose={() => setRejecting(false)} onDone={(r) => (toast(tr('{id}를 반려했습니다 · {r}', { id: x.id, r })), onDone())} />}
      {facts && a && <MAssessment x={x} onClose={() => setFacts(false)} />}
      {drawer && (
        <Drawer title={drawer.kind === 'diagnose' ? tr('진단 · 컨텍스트 A') : tr('영향 평가 · 컨텍스트 B')} onClose={() => setDrawer(undefined)}>
          <dl className="mkv">
            <dt>{tr('모델')}</dt>
            <dd>{drawer.model ?? '—'}</dd>
            <dt>{tr('입력')}</dt>
            <dd>{drawer.inputs?.length ? drawer.inputs.join(' · ') : '—'}</dd>
            {(drawer.candidates ?? []).map((c, i) => (
              <Frag key={i} k={tr('후보 {p0}', { p0: '①②③④⑤'[i] ?? i + 1 })} v={`${c.action} — ${c.note}`} />
            ))}
            {!drawer.candidates && <Frag k={tr('결과')} v={drawer.text} />}
          </dl>
        </Drawer>
      )}
    </>
  );
}

const DECISION_SHORT: Partial<Record<Incident['decision']['kind'], string>> = { auto: tr('자동 실행'), approved: tr('승인 실행'), rejected: tr('반려'), expired: tr('만료'), stopped: tr('모두 멈춤'), none: tr('조치 없음') };
/** 사건 카드 둘째 줄: 범위 · 감지 시각 · 회복 확인 시각 */
function incidentLine(x: Incident) {
  const det = x.timeline.find((t) => t.kind === 'detect')?.at ?? x.at;
  const rec = x.timeline.find((t) => t.kind === 'recover')?.at;
  return [scopeText(x), det && tr('{p0} 감지', { p0: hm(det) }), rec && tr('{p0} 회복 확인', { p0: hm(rec) })].filter(Boolean).join(' · ');
}

/** 영향 평가 자세히 (UI-M8 ②): 하위 화면, 보기만 */
function MAssessment({ x, onClose }: { x: Incident; onClose: () => void }) {
  const a = x.assessment!;
  const dataRisk = ({ none: tr('없음'), low: tr('낮음'), high: tr('높음') } as const)[a.dataRisk as 'none'] ?? a.dataRisk;
  return (
    <aside className="m-sub" aria-label={tr('영향 평가')}>
      <header className="m-top">
        <button type="button" className="ic" aria-label={tr('뒤로')} onClick={onClose}>
          ‹
        </button>
        <span className="tt">
          {tr('영향 평가')}<span className="sub">{x.id} {' '}{tr('· 별도 컨텍스트')}</span>
        </span>
      </header>
      <div className="m-body">
        <div className="mc">
          <div className="ln">
            {a.provider}
            {a.fallback ? tr(' (대체 모델)') : ''}
            {a.sameProvider === undefined ? '' : a.sameProvider ? tr(' · 진단과 같은 공급자') : tr(' · 진단과 다른 공급자')}
          </div>
          <div className="ln muted" style={{ fontSize: 12 }}>
            {tr('진단의 추론과 로그 원문은 보지 않고, 코드가 모은 사실만 받아 평가합니다. 대체 모델로 평가했으면 ‘(대체 모델)’이 붙습니다.')}</div>
        </div>
        <div className="m-sec">
          <span>{tr('입력 사실')}</span>
        </div>
        <div className="li">
          {a.facts.map((f) => (
            <div key={f.label}>
              <span style={{ width: 120, flex: 'none', color: 'var(--muted)' }}>{f.label}</span>
              <span className="el">{f.value}</span>
            </div>
          ))}
        </div>
        <div className="mc">
          <dl className="mkv">
            <dt>{tr('평가 결과')}</dt>
            <dd>
              <b>{IMPACT_NAME[a.level]}</b> · {a.reversible ? tr('되돌릴 수 있음') : tr('되돌릴 수 없음')} {' '}{tr('· 영향 범위')}{' '}{a.blast} {' '}{tr('· 데이터 위험')}{' '}{dataRisk} {' '}{tr('· 확신')}{' '}{a.confidence.toFixed(2)}
            </dd>
            {!!a.reasons?.length && (
              <>
                <dt>{tr('평가 근거')}</dt>
                <dd>{a.reasons.slice(0, 5).join(' · ')}</dd>
              </>
            )}
            <dt>{tr('규칙 하한')}</dt>
            <dd>
              {IMPACT_NAME[a.floor.level]} ({a.floor.reason})
            </dd>
            <dt>{tr('최종 등급')}</dt>
            <dd>
              <b>{IMPACT_NAME[a.final]}</b> {' '}{tr('= max(평가, 규칙)')}</dd>
            <dt>{tr('정책')}</dt>
            <dd>{a.policy}</dd>
          </dl>
        </div>
      </div>
    </aside>
  );
}

function MRejectSheet({ x, onClose, onDone }: { x: Incident; onClose: () => void; onDone: (reason: string) => void }) {
  const [reason, setReason] = useState<RejectReason>('handled-by-person');
  const [note, setNote] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>();
  const go = async () => {
    setBusy(true);
    setError(undefined);
    try {
      await rejectIncident(x.id, reason, note.trim() || undefined);
      onClose();
      onDone(REJECT_NAME[reason]);
    } catch (e) {
      setError(e);
    } finally {
      setBusy(false);
    }
  };
  return (
    <Sheet
      title={tr('{id} 반려', { id: x.id })}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="mbtn" onClick={onClose}>
            {tr('취소')}</button>
          <button type="button" className="mbtn dng" disabled={busy || (reason === 'other' && !note.trim())} onClick={() => void go()}>
            {busy ? tr('보내는 중…') : tr('반려')}
          </button>
        </>
      }
    >
      <label className="fld">
        {tr('사유')}<select className="in" value={reason} onChange={(e) => setReason(e.target.value as RejectReason)}>
          {(Object.keys(REJECT_NAME) as RejectReason[]).map((r) => (
            <option key={r} value={r}>
              {REJECT_NAME[r]}
            </option>
          ))}
        </select>
      </label>
      <label className="fld">
        {reason === 'other' ? tr('메모 (기타면 꼭 적어 주세요)') : tr('메모')}
        <input className="in" value={note} maxLength={256} onChange={(e) => setNote(e.target.value)} />
      </label>
      {error !== undefined && <ErrorBand error={error} what={tr('반려하지 못했습니다')} />}
    </Sheet>
  );
}

function DesktopIncidents({ id }: { id?: string }) {
  const navigate = useNavigate();
  const [scope, setScope] = useState<'' | 'app' | 'cluster'>('');
  const [decision, setDecision] = useState('');
  const [find, setFind] = useState('');
  const [from, setFrom] = useState(0);
  useEffect(() => setFrom(0), [scope, decision, find]);
  const list = usePoll((s) => incidents({ ...(scope ? { scope } : {}), ...(decision ? { decision } : {}), ...(find.trim() ? { q: find.trim() } : {}), ...(from ? { cursor: String(from) } : {}), limit: PAGE }, s), [scope, decision, find, from], 30_000, incidentsLive);
  const items = list.data?.items ?? [];
  const selId = id ?? items[0]?.id;
  const sel = usePoll((s) => (selId ? incident(selId, s) : Promise.resolve(undefined)), [selId], 0, incidentLive(selId));
  // 고른 사건이 승인 대기가 아니면 첫 승인 대기 사건의 승인 카드를 옆에 둔다
  const pend = usePoll((s) => incidents({ decision: 'pending', limit: 1 }, s), [list.data?.pending], 0, incidentsLive);
  const pendId = sel.data?.approval ? undefined : pend.data?.items[0]?.id;
  const pendQ = usePoll((s) => (pendId ? incident(pendId, s) : Promise.resolve(undefined)), [pendId], 0, incidentLive(pendId));
  const refresh = () => (list.refresh(), sel.refresh(), pend.refresh(), pendQ.refresh());
  const level = list.data?.level;
  const watcher = list.data?.watcher;
  const appr = sel.data?.approval ? sel.data : pendQ.data?.approval ? pendQ.data : undefined;
  return (
    <>
      <PageHeader title={tr('자동화')} ids="UI-B3 · UI-B4" after={level && (list.data?.stopped ? <Badge tone="er">{tr('클러스터: 모두 멈춤')}</Badge> : <Badge tone={level === 'off' ? 'un' : 'ok'}>{tr('클러스터:')}{' '}{LEVEL_NAME[level]}</Badge>)} />
      <IncidentTabs />
      <HelpBox terms={tr('사건 (incident) · 임시 조치 (mitigation) · 진단 (컨텍스트 A) · 영향 평가 (컨텍스트 B, impact assessment) · 규칙 하한 (rule floor)')}>
        <b>{tr('이 화면은')}</b> {' '}{tr('앱과 클러스터에서 감지한 장애와, 그에 대한 임시 조치를 모아 봅니다. 영향이 낮고 정책이 허용한 조치만 자동으로 실행하고, 보통이면 승인을 요청하며, 높으면 반려합니다. 영향 평가는 진단과 분리된 별도 컨텍스트에서 합니다. 기록은 지우기 전까지 남습니다.')}</HelpBox>
      {watcher && watcher.state !== 'running' && <div className="note wa small">{WATCHER[watcher.state]}{watcher.error ? ` (${watcher.error})` : ''}</div>}
      {recentGap(watcher?.gapAt) && <GapNote at={watcher!.gapAt!} />}
      <section className="card">
        <div className="row" style={{ gap: 8, flexWrap: 'wrap' }}>
          <Segmented label={tr('범위')} value={scope} options={[['', tr('전체')], ['app', tr('앱')], ['cluster', tr('클러스터')]]} onChange={setScope} />
          <select value={decision} onChange={(e) => setDecision(e.target.value)} aria-label={tr('결정')}>
            {DECISIONS.map(([v, l]) => (
              <option key={v} value={v}>
                {l}
              </option>
            ))}
          </select>
          <input placeholder={tr('사건·앱·노드 찾기')} value={find} onChange={(e) => setFind(e.target.value)} aria-label={tr('사건 찾기')} style={{ flex: '1 1 200px' }} />
          {list.data && (
            <button type="button" className="textbtn plain" style={{ color: 'var(--muted)', fontSize: 12 }} onClick={() => setDecision('pending')}>
              {tr('승인 대기')}{' '}{list.data.pending}
            </button>
          )}
        </div>
        <Load q={list} rows={6} what={tr('사건을 불러오지 못했습니다')}>
          {(d) => (
            <>
              <div style={{ overflowX: 'auto' }}>
                <div className="gtbl" style={{ minWidth: 980 }}>
                  <div className="gr th inc">
                    <span>{tr('사건')}</span>
                    <span>{tr('범위')}</span>
                    <span>{tr('신호')}</span>
                    <span>{tr('임시 조치 후보')}</span>
                    <span>{tr('영향')}</span>
                    <span>{tr('결정')}</span>
                    <span>{tr('시각')}</span>
                  </div>
                  {!d.items.length && <div className="gr muted">{decision || scope || find ? tr('맞는 사건이 없습니다.') : tr('아직 감지한 사건이 없습니다.')}</div>}
                  {d.items.map((r) => (
                    <div
                      key={r.id}
                      className={`gr inc click${r.id === selId ? ' on' : ''}`}
                      role="button"
                      tabIndex={0}
                      aria-current={r.id === selId}
                      onClick={() => navigate(`/incidents/${encodeURIComponent(r.id)}`)}
                      onKeyDown={(e) => e.key === 'Enter' && navigate(`/incidents/${encodeURIComponent(r.id)}`)}
                    >
                      <span className="mono">{r.id}</span>
                      <span>{scopeText(r)}</span>
                      <span className="el">{r.signal}</span>
                      <span className="el">{r.mitigation}</span>
                      <Badge tone={IMPACT_TONE[r.impact]}>{IMPACT_NAME[r.impact]}</Badge>
                      <span className="el">{decisionText(r.decision)}</span>
                      <span className="muted">{shortWhen(r.at)}</span>
                    </div>
                  ))}
                </div>
              </div>
              <div className="row between muted small">
                <span>{d.total ? `${from + 1}–${from + d.items.length} / ${d.total}` : '0 / 0'}</span>
                <span className="row" style={{ gap: 6 }}>
                  <button type="button" className="btn sm" disabled={!from} onClick={() => setFrom(Math.max(0, from - PAGE))}>
                    {tr('이전')}</button>
                  <button type="button" className="btn sm" disabled={!d.cursor} onClick={() => setFrom(Number(d.cursor))}>
                    {tr('다음')}</button>
                </span>
              </div>
            </>
          )}
        </Load>
      </section>
      {selId && (
        <div className="grid-3">
          <Load q={sel} rows={6} what={tr('사건을 불러오지 못했습니다')}>
            {(x) => (x ? <IncidentCard x={x} onDeleted={() => (navigate('/incidents'), refresh())} /> : null)}
          </Load>
          {sel.data?.assessment && <AssessmentCard x={sel.data} />}
          {appr && <ApprovalCard key={appr.id} x={appr} onDone={refresh} />}
        </div>
      )}
    </>
  );
}

const TL: Record<TimelineItem['kind'], [string, string]> = {
  detect: ['var(--faint)', tr('감지')],
  diagnose: ['var(--accent)', tr('진단 (컨텍스트 A)')],
  assess: ['#6E40C9', tr('영향 평가 (컨텍스트 B)')],
  auto: ['var(--ok-strong)', tr('자동 실행')],
  approve: ['var(--ok-strong)', tr('승인 · 실행')],
  reject: ['var(--danger)', tr('반려')],
  recover: ['var(--ok-strong)', tr('회복 확인')],
  propose: ['#BC4C00', tr('근본 조치 제안')],
  expire: ['var(--faint)', tr('만료')],
  notify: ['var(--faint)', tr('알림')],
  webhook: ['#BC4C00', tr('웹훅 판단')],
};

function IncidentCard({ x, onDeleted }: { x: Incident; onDeleted: () => void }) {
  const navigate = useNavigate();
  const { openNew } = useCoordinator();
  const toast = useToast();
  const [drawer, setDrawer] = useState<TimelineItem>();
  const [del, setDel] = useState(false);
  const [tone, label] = STATE[x.state];
  return (
    <section className="card">
      <div className="row between">
        <h2>
          {x.id} · {x.title}
        </h2>
        <Badge tone={tone}>{label}</Badge>
      </div>
      {x.decision.kind === 'expired' && <div className="note un">{x.id} {' '}{tr('승인 요청이 응답 없이 만료됐습니다. 아무것도 실행하지 않았습니다.')}</div>}
      <div className="tl">
        {x.timeline.map((t, i) => {
          const [color, name] = TL[t.kind];
          const open = t.kind === 'diagnose' || t.kind === 'assess';
          const body = (
            <>
              <b>{name}</b> · {t.text}
              {t.kind === 'webhook' && (
                <>
                  {' '}
                  · {t.webhook} {t.status ? `${t.status} ` : ''}
                  <Badge tone={t.accepted ? 'ok' : 'wa'}>{t.accepted ? tr('받아들임') : tr('버리고 규칙으로')}</Badge>
                  {t.reason ? ` · “${t.reason}”` : ''}
                </>
              )}
              {t.op && (
                <>
                  {' '}
                  {tr('· 작업')}{' '}<OpId id={t.op} />
                </>
              )}
              {t.signer && (
                <>
                  {' '}
                  {tr('· 서명')}{' '}<span className="mono">{t.signer}</span>
                </>
              )}
              {t.conversation && (
                <>
                  {' '}
                  <button type="button"
                    className="textbtn"
                    style={{ color: 'var(--accent)' }}
                    onClick={() => {
                      // 사건을 맥락 칩으로 붙여 새 대화를 연다(POST /ai/conversations {incident}). 근본 조치 제안 카드 연결은 W2.3 다음 단계
                      openNew({ incident: x.id }).catch((e) => toast(tr('코디네이터를 열지 못했습니다: {message}', { message: errorText(e).message })));
                    }}
                  >
                    {tr('코디네이터로 열기')}</button>
                </>
              )}
            </>
          );
          return (
            <div key={i}>
              <span className="muted">{hm(t.at)}</span>
              <i style={{ background: color }} />
              {open ? (
                <button type="button" className="textbtn plain" style={{ textAlign: 'left' }} onClick={() => setDrawer(t)}>
                  {body}
                </button>
              ) : (
                <span>{body}</span>
              )}
            </div>
          );
        })}
      </div>
      <div className="row" style={{ justifyContent: 'flex-end', gap: 8 }}>
        <button type="button" className="btn danger" onClick={() => setDel(true)}>
          {tr('사건 기록 지우기…')}</button>
        {(x.guides || x.mcpCalls) && (
          <Popover button={tr('쓴 지침')} label={tr('{id}에 쓴 지침', { id: x.id })} className="btn" align="right" width={280}>
            {() => (
              <div className="col" style={{ gap: 8, padding: '8px 10px' }}>
                <b style={{ fontSize: 13 }}>{tr('{id}에 쓴 지침', { id: x.id })}</b>
                <div className="kv2" style={{ gridTemplateColumns: '100px minmax(0,1fr)', fontSize: 12 }}>
                  <span className="muted">{tr('클러스터')}</span>
                  <span>{x.guides?.cluster ? `v${x.guides.cluster.version}` : tr('없음')}</span>
                  {x.tenant && (
                    <>
                      <span className="muted">{tr('테넌트')}{' '}{x.tenant}</span>
                      <span>{x.guides?.tenant ? `v${x.guides.tenant.version}` : tr('없음')}</span>
                    </>
                  )}
                  {x.app && (
                    <>
                      <span className="muted">{tr('앱')}{' '}{x.app}</span>
                      <span>{x.guides?.app ? `v${x.guides.app.version}${x.guides.app.current === 0 ? tr(' (지금은 지워짐)') : x.guides.app.current && x.guides.app.current !== x.guides.app.version ? tr(' (지금은 v{current})', { current: x.guides.app.current }) : ''}` : tr('없음')}</span>
                    </>
                  )}
                  <span className="muted">{tr('MCP 호출')}</span>
                  <span>{x.mcpCalls && Object.keys(x.mcpCalls).length ? Object.entries(x.mcpCalls).map(([k, n]) => `${k} ${n}`).join(' · ') : tr('없음')}</span>
                </div>
              </div>
            )}
          </Popover>
        )}
        <button type="button" className="btn" onClick={() => navigate('/system/ops')}>
          {tr('작업 기록 보기')}</button>
      </div>
      {drawer && (
        <Drawer title={drawer.kind === 'diagnose' ? tr('진단 · 컨텍스트 A') : tr('영향 평가 · 컨텍스트 B')} onClose={() => setDrawer(undefined)}>
          <dl className="kv">
            <dt>{tr('모델')}</dt>
            <dd>{drawer.model ?? '—'}</dd>
            <dt>{tr('입력')}</dt>
            <dd>{drawer.inputs?.length ? drawer.inputs.join(' · ') : '—'}</dd>
            {(drawer.candidates ?? []).map((c, i) => (
              <Frag key={i} k={tr('후보 {p0}', { p0: '①②③④⑤'[i] ?? i + 1 })} v={`${c.action} — ${c.note}`} />
            ))}
            {!drawer.candidates && (
              <>
                <dt>{tr('결과')}</dt>
                <dd>{drawer.text}</dd>
              </>
            )}
          </dl>
        </Drawer>
      )}
      {del && <DeleteDialog x={x} onClose={() => setDel(false)} onDone={onDeleted} />}
    </section>
  );
}
const Frag = ({ k, v }: { k: string; v: ReactNode }) => (
  <>
    <dt>{k}</dt>
    <dd>{v}</dd>
  </>
);

function DeleteDialog({ x, onClose, onDone }: { x: Incident; onClose: () => void; onDone: () => void }) {
  const [typed, setTyped] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>();
  const go = async () => {
    setBusy(true);
    try {
      await deleteIncident(x.id, typed);
      onClose();
      onDone();
    } catch (e) {
      setError(e);
      setBusy(false);
    }
  };
  return (
    <Dialog
      danger
      width={420}
      title={tr('{id} 기록을 지울까요?', { id: x.id })}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose}>
            {tr('취소')}</button>
          <button type="button" className="btn danger solid" disabled={busy || typed !== x.id} onClick={() => void go()}>
            {tr('지우기')}</button>
        </>
      }
    >
      <p style={{ margin: 0 }}>{tr('사건 타임라인과 진단·평가 기록을 지웁니다. 실행된 작업은 작업 기록에 남습니다.')}</p>
      <Field label={tr('확인하려면 {id} 을(를) 입력하세요', { id: x.id })}>
        <input value={typed} onChange={(e) => setTyped(e.target.value.trim())} autoComplete="off" />
      </Field>
      {error !== undefined && <ErrorBand error={error} what={tr('지우지 못했습니다')} />}
    </Dialog>
  );
}

function AssessmentCard({ x }: { x: Incident }) {
  const a = x.assessment!;
  return (
    <section className="card" style={{ borderColor: '#C9B8EB' }}>
      <div className="row between">
        <h2>{tr('영향 평가 (별도 컨텍스트)')}</h2>
        <span className="muted small">
          {a.provider}
          {a.fallback ? tr(' (대체 모델)') : ''}
          {a.sameProvider === undefined ? '' : a.sameProvider ? tr(' · 진단과 같은 공급자') : tr(' · 진단과 다른 공급자')}
        </span>
      </div>
      <span className="muted small">{tr('진단의 추론과 로그 원문은 보지 않고, 코드가 모은 사실만 받아 평가합니다.')}</span>
      <div className="gtbl">
        <div className="gr th facts">
          <span>{tr('입력 사실')}</span>
          <span>{tr('값')}</span>
        </div>
        {a.facts.map((f) => (
          <div key={f.label} className="gr facts">
            <span>{f.label}</span>
            <span>{f.value}</span>
          </div>
        ))}
      </div>
      <div className="kv2" style={{ gridTemplateColumns: '120px minmax(0,1fr)', fontSize: 12 }}>
        <span className="muted">{tr('평가 결과')}</span>
        <span>
          <Badge tone={IMPACT_TONE[a.level]}>{IMPACT_NAME[a.level]}</Badge> · {a.reversible ? tr('되돌릴 수 있음') : tr('되돌릴 수 없음')} {' '}{tr('· 영향 범위')}{' '}{a.blast} {' '}{tr('· 데이터 위험')}{' '}{({ none: tr('없음'), low: tr('낮음'), high: tr('높음') } as const)[a.dataRisk] ?? a.dataRisk} {' '}{tr('· 확신')}{' '}{a.confidence.toFixed(2)}
        </span>
        {!!a.reasons?.length && (
          <>
            <span className="muted">{tr('평가 근거')}</span>
            <span>{a.reasons.join(' · ')}</span>
          </>
        )}
        <span className="muted">{tr('규칙 하한')}</span>
        <span>
          {IMPACT_NAME[a.floor.level]} ({a.floor.reason})
        </span>
        <span className="muted">{tr('최종 등급')}</span>
        <span>
          <b>{IMPACT_NAME[a.final]}</b> {' '}{tr('= max(평가, 규칙)')}</span>
        <span className="muted">{tr('정책')}</span>
        <span>{a.policy}</span>
      </div>
    </section>
  );
}


function ApprovalCard({ x, onDone }: { x: Incident; onDone: () => void }) {
  const session = useSession();
  const toast = useToast();
  const m = useMutation();
  const [confirm, setConfirm] = useState(false);
  const ap = x.approval!;
  const allowed = x.scope === 'cluster' ? session.user.systemAdmin : session.user.systemAdmin || session.tenants.some((t) => t.id === x.tenant && t.role === 'manager');
  const need = x.scope === 'cluster' ? tr('시스템 관리자 권한이 필요합니다') : tr('이 테넌트의 관리자 권한이 필요합니다');
  // MCP 조치 후보는 op 대신 {mcp:{ok, server, tool, error?}}가 온다(#177)
  const isMcp = (ap.action ?? x.mitigation).startsWith('mcp.');
  useEffect(() => {
    if (!m.mcp) return;
    setConfirm(false);
    toast(m.mcp.ok ? tr('{id} 승인 · mcp.{server}.{tool} 호출 성공', { id: x.id, server: m.mcp.server, tool: m.mcp.tool }) : tr('! {id} 승인했지만 mcp.{server}.{tool} 호출이 실패했습니다{p3}', { id: x.id, server: m.mcp.server, tool: m.mcp.tool, p3: m.mcp.error ? ` · ${m.mcp.error}` : '' }), m.mcp.ok ? 'info' : 'er');
    onDone();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [m.mcp]);
  const approve = async () => {
    const v = await sendOp(m, approveIncidentPath(x.id), { basisHash: ap.basisHash });
    if (v) {
      setConfirm(false);
      toast(tr('{id} 승인 · 작업 {p1} {p2}', { id: x.id, p1: v.id.slice(0, 8), p2: v.state === 'applied' ? tr('완료') : v.state === 'failed' || v.state === 'rejected' ? tr('실패 · 작업 기록에서 까닭을 보세요') : tr('실행 중') }));
      onDone();
    }
  };
  const expired = m.error instanceof ApiError && (m.error.status === 410 || m.error.code === 'expired');
  const changed = m.error instanceof ApiError && m.error.code === 'incident-changed';
  const undo = ap.fields.find((f) => f.label === '되돌리기')?.value;
  return (
    <section className="card" style={{ borderColor: 'var(--wa-line)' }}>
      <div className="row between">
        <h2>{x.id} {' '}{tr('· 승인 요청')}</h2>
        <Badge tone={IMPACT_TONE[x.impact]}>{tr('영향')}{' '}{IMPACT_NAME[x.impact]}</Badge>
      </div>
      <div className="ap" style={{ borderColor: 'var(--wa-line)' }}>
        <header style={{ background: 'var(--wa-soft)', borderColor: 'var(--wa-line)' }}>
          <b>{ap.title}</b>
          <span className="muted small">{tr('{n}분 뒤 만료', { n: minutesLeft(ap.expiresAt) })}</span>
        </header>
        <div className="bd">
          <div className="kv2" style={{ fontSize: 12 }}>
            {ap.fields.map((f) => (
              <Frag2 key={f.label} k={f.label} v={f.value} />
            ))}
          </div>
          {m.op && <OpPanel op={m.op} onChange={m.setOp} />}
          {expired ? (
            <div className="note un small">{tr('승인 기한이 지나 만료됐습니다. 아무것도 실행하지 않았습니다.')}</div>
          ) : changed ? (
            <div className="note wa small">
              {tr('그사이 사건의 임시 조치나 대상이 바뀌어 승인하지 않았습니다.')}{' '}
              <button type="button" className="textbtn" onClick={() => (m.reset(), onDone())}>
                {tr('새로 읽기')}</button>
            </div>
          ) : (
            !confirm && <MutationError error={m.error} />
          )}
        </div>
        {!m.op && !expired && (
          <footer>
            <RejectPopover x={x} disabled={!allowed} title={allowed ? undefined : need} onDone={(r) => (toast(tr('{id}를 반려했습니다 · {r}', { id: x.id, r })), onDone())} />
            <button type="button" className="btn sm primary" disabled={!allowed || m.busy} title={allowed ? undefined : need} onClick={() => setConfirm(true)}>
              {tr('승인하고 실행')}</button>
          </footer>
        )}
      </div>
      <span className="muted small">{tr('승인하면 내 세션 키로 서명해 실행합니다. 응답이 없으면 만료되고 기록만 남습니다.')}</span>
      {confirm && (
        <Dialog
          danger
          width={420}
          title={tr('{p0}할까요?', { p0: ap.title.replace(/잠시 제외$/, tr('제외')) })}
          onClose={() => setConfirm(false)}
          footer={
            <>
              <button type="button" className="btn" onClick={() => setConfirm(false)}>
                {tr('취소')}</button>
              <button type="button" className="btn danger solid" disabled={m.busy} onClick={() => void approve()}>
                {m.busy ? tr('보내는 중…') : tr('승인하고 실행')}
              </button>
            </>
          }
        >
          <p style={{ margin: 0 }}>
            {isMcp ? tr('MCP 도구 {p0}을(를) 한 번 부릅니다. 결과 본문은 저장하지 않고 성공·실패만 사건에 남깁니다.', { p0: ap.action ?? x.mitigation }) : tr('내 세션 키로 서명해 실행합니다.{p0}', { p0: undo ? tr(' 되돌리기: {undo}.', { undo }) : '' })} {' '}{tr('승인 기한은 {n}분 남았습니다.', { n: minutesLeft(ap.expiresAt) })}</p>
          {!changed && <MutationError error={m.error} />}
        </Dialog>
      )}
    </section>
  );
}
const Frag2 = ({ k, v }: { k: string; v: ReactNode }) => (
  <>
    <span className="muted">{k}</span>
    <span>{v}</span>
  </>
);

function RejectPopover({ x, disabled, title, onDone }: { x: Incident; disabled?: boolean; title?: string; onDone: (reason: string) => void }) {
  const [reason, setReason] = useState<RejectReason>('handled-by-person');
  const [note, setNote] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>();
  return (
    <Popover button={tr('반려')} className="btn sm" label={tr('{id} 반려', { id: x.id })} width={300} align="right" disabled={disabled} title={title}>
      {(close) => (
        <div className="col" style={{ gap: 8, padding: 6 }}>
          <b style={{ fontSize: 13 }}>{x.id} {' '}{tr('반려')}</b>
          <Field label={tr('사유')}>
            <select value={reason} onChange={(e) => setReason(e.target.value as RejectReason)}>
              {(Object.keys(REJECT_NAME) as RejectReason[]).map((r) => (
                <option key={r} value={r}>
                  {REJECT_NAME[r]}
                </option>
              ))}
            </select>
          </Field>
          <Field label={reason === 'other' ? tr('메모 (기타면 꼭 적어 주세요)') : tr('메모')}>
            <input value={note} maxLength={256} onChange={(e) => setNote(e.target.value)} />
          </Field>
          {error !== undefined && <span className="small" style={{ color: 'var(--er)' }}>{errorText(error).message}</span>}
          <div className="row" style={{ justifyContent: 'flex-end', gap: 6 }}>
            <button type="button" className="btn sm" onClick={close}>
              {tr('취소')}</button>
            <button type="button"
              className="btn sm primary"
              disabled={busy || (reason === 'other' && !note.trim())}
              onClick={async () => {
                setBusy(true);
                setError(undefined);
                try {
                  await rejectIncident(x.id, reason, note.trim() || undefined);
                  close();
                  onDone(REJECT_NAME[reason]);
                } catch (e) {
                  setError(e);
                } finally {
                  setBusy(false);
                }
              }}
            >
              {tr('반려')}</button>
          </div>
        </div>
      )}
    </Popover>
  );
}

// ── 정책 (UI-B5) ──
const LEVEL_CONFIRM: Record<Level, (p: Policy) => [string, string]> = {
  'auto-low': (p) => {
    const on = p.apps.filter((a) => a.level === 'auto-low').map((a) => a.app);
    return [tr('낮은 영향 자동으로 바꿀까요?'), tr('앱별로 ‘낮은 영향 자동’을 고른 앱 {length}개{p1}에서 영향 평가가 ‘낮음’인 조치가 사람 승인 없이 실행됩니다.', { length: on.length, p1: on.length ? `(${on.join(', ')})` : '' })];
  },
  suggest: () => [tr('제안만으로 바꿀까요?'), tr('자동 실행을 멈추고 모든 임시 조치를 승인 요청으로 보냅니다. 감지와 기록은 계속합니다.')],
  off: () => [tr('장애 자동 대응을 끌까요?'), tr('모든 앱에서 임시 조치도 승인 요청도 만들지 않습니다. 감지와 사건 기록은 계속합니다.')],
};

export function IncidentPolicyPage() {
  const phone = usePhone();
  const q = usePoll((s) => policy(s), [], 0, webRecordLive('incident-policy'));
  if (phone) return <MPolicy q={q} />;
  return (
    <>
      <PageHeader title={tr('자동화')} ids="UI-B5" />
      <IncidentTabs />
      <HelpBox terms={tr('끔 · 제안만 (승인 요청만) · 낮은 영향 자동 · 자동 대응 계정 (automation account) · 차단기 (circuit breaker)')}>
        <b>{tr('이 화면은')}</b> {' '}{tr('클러스터 전체의 장애 자동 대응을 정하고 앱별 설정을 한눈에 봅니다. 앱 설정은 각 앱 페이지의 장애 대응 탭에서 바꿉니다. 클러스터가 끔이면 모든 앱이 멈추고, 앱은 클러스터가 허용한 범위 안에서만 자동 실행을 켤 수 있습니다. 자동 실행은 이 기능을 켤 때 만든 자동 대응 계정으로 서명합니다.')}</HelpBox>
      <Load q={q} rows={8} what={tr('정책을 불러오지 못했습니다')}>
        {(p) => <PolicyBody p={p} onChange={q.refresh} />}
      </Load>
    </>
  );
}

// ── 휴대폰 정책 탭 (UI-M8 ③): 보기만, '⏻ 지금 모두 멈추기'만 된다 ──
function MPolicy({ q }: { q: ReturnType<typeof usePoll<Policy>> }) {
  const navigate = useNavigate();
  const p = q.data;
  const [stop, setStop] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>();
  const [acts, setActs] = useState(false);
  useMobileTop({ title: tr('장애 대응'), sub: p ? (p.stopped ? tr('클러스터: 모두 멈춤') : tr('클러스터: {p0}', { p0: LEVEL_NAME[p.level] })) : undefined, root: true }, [p?.level, p?.stopped]);
  const stopGo = async () => {
    setBusy(true);
    setError(undefined);
    try {
      await stopAll();
      setStop(false);
      q.refresh();
    } catch (e) {
      setError(e);
    } finally {
      setBusy(false);
    }
  };
  return (
    <>
      <IncidentTabs />
      <Load q={q} rows={6} what={tr('정책을 불러오지 못했습니다')}>
        {(p) => {
          const autoOn = p.apps.filter((a) => a.level === 'auto-low').length;
          return (
            <>
              <div className="mc">
                <div className="hd">
                  <b>{tr('클러스터 정책')}</b>
                  <span className="ro">{tr('보기만')}</span>
                </div>
                <div className="mseg ro-seg" aria-label={tr('클러스터 장애 자동 대응')}>
                  {(['off', 'suggest', 'auto-low'] as Level[]).map((l) => (
                    <span key={l} className={p.level === l ? 'on' : ''}>
                      {LEVEL_NAME[l]}
                    </span>
                  ))}
                </div>
                <dl className="mkv">
                  <dt>{tr('횟수 한도')}</dt>
                  <dd>{tr('시간당')}{' '}{p.ratePerHour}{tr('회')}</dd>
                  <dt>{tr('승인 받는 사람')}</dt>
                  <dd>
                    {p.approvers.label} · {p.approvers.deadlineMinutes}{tr('분')}</dd>
                  <dt>{tr('자동 대응 계정')}</dt>
                  <dd>{p.automation?.configured ? tr('{p0} · 활성', { p0: p.automation.username ?? '—' }) : tr('없음')}</dd>
                </dl>
                {p.stopped ? (
                  <>
                    <div className="bn err">{tr('장애 자동 대응을 모두 멈춘 상태입니다. 새 조치는 승인 요청도 만들지 않습니다.')}</div>
                    <span className="muted small">{tr('‘⏵ 다시 켜기’는 넓은 화면에서')}</span>
                  </>
                ) : (
                  <button type="button" className="mbtn dng" style={{ width: '100%' }} onClick={() => (setError(undefined), setStop(true))}>
                    {tr('⏻ 지금 모두 멈추기')}</button>
                )}
              </div>
              <div className="li">
                <button type="button" onClick={() => setActs(true)}>
                  {tr('임시 조치')}<span className="r">{p.actions.length}{tr('개 ›')}</span>
                </button>
              </div>
              <div className="m-sec">
                <span>{tr('앱별 현황')}</span>
              </div>
              <div className="li">
                {!p.apps.length && <div className="muted">{tr('아직 앱이 없습니다.')}</div>}
                {p.apps.map((a) => (
                  <button key={`${a.tenant}/${a.app}`} type="button" onClick={() => navigate(`${paths.app(a.tenant, a.app)}/incident`)}>
                    <span className="el">
                      <b>{a.app}</b> · {a.tenant}
                    </span>
                    <span className="r">
                      {LEVEL_NAME[a.level]}
                      {a.level !== 'off' ? tr(' · {ratePerHour}/시간', { ratePerHour: a.ratePerHour }) : ''}
                    </span>
                  </button>
                ))}
              </div>
              {p.level !== 'auto-low' && autoOn > 0 && (
                <span className="muted small">
                  {p.level === 'off' ? tr('클러스터 정책이 ‘{level}’이라 지금은 ‘낮은 영향 자동’으로 둔 앱도 아무것도 하지 않습니다.', { level: LEVEL_NAME[p.level] }) : tr('클러스터 정책이 ‘{level}’이라 지금은 ‘낮은 영향 자동’으로 둔 앱도 승인 요청만 만듭니다.', { level: LEVEL_NAME[p.level] })}
                </span>
              )}
              <span className="muted small" style={{ textAlign: 'center' }}>
                {tr('정책·횟수 한도·임시 조치 바꾸기는 넓은 화면에서')}</span>
              {acts && (
                <Drawer title={tr('임시 조치 {length}개', { length: p.actions.length })} onClose={() => setActs(false)}>
                  {p.actions.map((a) => (
                    <div key={a.id} className="mc">
                      <div className="hd">
                        <b>{a.label}</b>
                        <Badge tone={IMPACT_TONE[a.floor]}>{IMPACT_NAME[a.floor]}</Badge>
                      </div>
                      <div className="ln">
                        {a.scope === 'app' ? tr('앱') : tr('클러스터')} · {a.auto === 'human' ? tr('사람만') : a.auto === 'allow' ? tr('자동 실행 허용') : tr('승인 필요')}
                      </div>
                    </div>
                  ))}
                </Drawer>
              )}
            </>
          );
        }}
      </Load>
      {stop && (
        <Dialog
          danger
          title={tr('장애 자동 대응을 모두 멈출까요?')}
          onClose={() => setStop(false)}
          footer={
            <>
              <button type="button" className="btn" onClick={() => setStop(false)}>
                {tr('취소')}</button>
              <button type="button" className="btn danger solid" disabled={busy} onClick={() => void stopGo()}>
                {busy ? tr('보내는 중…') : tr('모두 멈추기')}
              </button>
            </>
          }
        >
          <p style={{ margin: 0 }}>{tr('진행 중 자동 조치는 끝까지 하고, 새 조치는 승인 요청도 만들지 않습니다. 다시 켜기 전까지 유지됩니다.')}</p>
          {error !== undefined && <ErrorBand error={error} what={tr('바꾸지 못했습니다')} />}
        </Dialog>
      )}
    </>
  );
}

function PolicyBody({ p, onChange }: { p: Policy; onChange: () => void }) {
  const toast = useToast();
  const [lv, setLv] = useState<Level>();
  const [stop, setStop] = useState(false);
  const [detail, setDetail] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>();
  const base = { revision: p.revision, level: p.level, ratePerHour: p.ratePerHour, approvers: p.approvers, quiet: p.quiet, newAppDefault: p.newAppDefault };
  const save = async (b: Partial<typeof base> & { actions?: Record<string, MitigationAction['auto']> }, done?: () => void) => {
    setBusy(true);
    setError(undefined);
    try {
      await putPolicy({ ...base, ...b });
      done?.();
      onChange();
    } catch (e) {
      const stale = e instanceof ApiError && (e.code === 'stale' || e.code === 'revision-changed');
      if (stale) toast(tr('그사이 다른 사람이 정책을 바꿔 새로 읽었습니다. 다시 확인해 주세요.'));
      if (!done) toast(tr('정책을 저장하지 못했습니다: {message}', { message: errorText(e).message }));
      if (e instanceof ApiError && e.code === 'automation-missing') toast(tr('자동 대응 계정을 먼저 만들어야 끔 밖으로 올릴 수 있습니다.'));
      setError(e);
      if (stale) onChange();
    } finally {
      setBusy(false);
    }
  };
  const stopGo = async () => {
    setBusy(true);
    setError(undefined);
    try {
      await (p.stopped ? resumeAll() : stopAll());
      setStop(false);
      onChange();
    } catch (e) {
      setError(e);
    } finally {
      setBusy(false);
    }
  };
  const autoOn = p.apps.filter((a) => a.level === 'auto-low').length;
  return (
    <>
      <div className="grid-2">
        <section className="card">
          <div className="row between">
            <h2>{tr('클러스터 정책')}</h2>
            <span className="muted small">{tr('시스템 관리자')}</span>
          </div>
          <div className="row" style={{ gap: 10, flexWrap: 'wrap' }}>
            <Segmented label={tr('클러스터 장애 자동 대응')} value={p.level} options={(['off', 'suggest', 'auto-low'] as Level[]).map((l) => [l, LEVEL_NAME[l]])} onChange={(l) => l !== p.level && (setError(undefined), setLv(l))} />
            <button type="button" className="btn danger" onClick={() => (setError(undefined), setStop(true))}>
              {p.stopped ? tr('⏵ 다시 켜기') : tr('⏻ 지금 모두 멈추기')}
            </button>
          </div>
          {p.stopped && <div className="note er small">{tr('장애 자동 대응을 모두 멈춘 상태입니다. 새 조치는 승인 요청도 만들지 않습니다.')}</div>}
          <div className="kv2" style={{ gridTemplateColumns: '150px minmax(0,1fr)' }}>
            <span className="muted">{tr('클러스터 횟수 한도')}</span>
            <span>
              <button type="button" className="textbtn" onClick={() => setDetail(true)}>
                {tr('시간당')}{' '}{p.ratePerHour}{tr('회')}</button>{' '}
              {tr('(넘으면 승인 요청으로 전환)')}</span>
            <span className="muted">{tr('승인 요청 받는 사람')}</span>
            <span>
              <button type="button" className="textbtn" onClick={() => setDetail(true)}>
                {p.approvers.label} {' '}{tr('· 응답 기한')}{' '}{p.approvers.deadlineMinutes}{tr('분')}</button>
            </span>
            <span className="muted">{tr('자동 실행 막는 시간')}</span>
            <span>{p.quiet.length ? p.quiet.map((x) => tr('매일 {p0}', { p0: x.replace('-', '–') })).join(', ') : tr('없음')}</span>
            <span className="muted">{tr('판단 방식')}</span>
            <span>
              {decideChain(p.decide)}
              {p.decideNow && <span className="muted"> · {decideNowText(p.decideNow, p.decideSkip)}</span>} (<Link to="/incidents/hooks">{tr('웹훅')}</Link>)
            </span>
            <span className="muted">{tr('진단 · 영향 평가 모델')}</span>
            <span>
              {p.models?.diagnosis ?? '—'} · {p.models?.impact?.split(' ')[0] ?? '—'} (<Link to="/system/ai">{tr('AI 설정')}</Link>{tr('에서 변경)')}</span>
          </div>
        </section>
        <AutomationCard p={p} />
      </div>
      <section className="card">
        <h2>{tr('임시 조치 목록')}</h2>
        <span className="muted small">{tr('목록 밖의 작업은 장애 자동 대응이 만들 수 없습니다. 지우기·데이터 저장소·비밀값·사용자·cluster.yaml·합의 변경은 목록에 넣을 수 없습니다.')}</span>
        <div className="gtbl">
          <div className="gr th acts">
            <span>{tr('수준')}</span>
            <span>{tr('임시 조치')}</span>
            <span>{tr('규칙 하한')}</span>
            <span>{tr('자동 실행 허용')}</span>
          </div>
          {p.actions.map((a) => (
            <div key={a.id} className="gr acts">
              <span>{a.scope === 'app' ? tr('앱') : tr('클러스터')}</span>
              <span>{a.label}</span>
              <Badge tone={IMPACT_TONE[a.floor]}>{IMPACT_NAME[a.floor]}</Badge>
              {a.floor === 'low' && a.auto !== 'human' ? (
                <label className="check">
                  <input type="checkbox" checked={a.auto === 'allow'} disabled={busy} onChange={(e) => void save({ actions: { [a.id]: e.target.checked ? 'allow' : 'approval' } })} />
                  {tr('허용')}</label>
              ) : (
                <span className="muted small">{a.auto === 'human' ? tr('사람만 (자동 대응이 제안하지 않음)') : tr('승인 필요 (자동 불가)')}</span>
              )}
            </div>
          ))}
        </div>
      </section>
      <section className="card">
        <div className="row between">
          <h2>{tr('앱별 현황')}</h2>
          <span className="muted small">{tr('바꾸기는 각 앱 페이지의 장애 대응 탭에서 (테넌트 관리자) · 새 앱 기본값:')}{' '}{LEVEL_NAME[p.newAppDefault]}</span>
        </div>
        <div style={{ overflowX: 'auto' }}>
          <div className="gtbl" style={{ minWidth: 820 }}>
            <div className="gr th apps">
              <span>{tr('테넌트')}</span>
              <span>{tr('앱')}</span>
              <span>{tr('장애 자동 대응')}</span>
              <span>{tr('횟수 한도')}</span>
              <span>{tr('자동 실행 막는 시간')}</span>
              <span>{tr('자동 배포 후 되돌리기')}</span>
              <span />
            </div>
            {!p.apps.length && <div className="gr muted">{tr('아직 앱이 없습니다.')}</div>}
            {p.apps.map((a) => {
              const to = `${paths.app(a.tenant, a.app)}/incident`;
              return (
                <div key={`${a.tenant}/${a.app}`} className="gr apps">
                  <span>{a.tenant}</span>
                  <Link to={to}>{a.app}</Link>
                  <Badge tone={LEVEL_TONE[a.level]}>{LEVEL_NAME[a.level]}</Badge>
                  <span>{a.level === 'off' ? '—' : tr('{ratePerHour}/시간', { ratePerHour: a.ratePerHour })}</span>
                  <span className="muted">{a.quiet.length ? a.quiet.map((x) => tr('매일 {p0}', { p0: x.replace('-', '–') })).join(', ') : '—'}</span>
                  <span className={a.cdRollback.enabled ? '' : 'muted'}>{a.cdRollback.enabled ? tr('{p0} · {windowMinutes}분', { p0: a.cdRollback.alwaysApprove ? tr('승인') : tr('자동'), windowMinutes: a.cdRollback.windowMinutes }) : a.cdRollback.alwaysApprove ? tr('끔 · 항상 승인') : tr('끔')}</span>
                  <Link to={to} className="small">
                    {tr('설정 ›')}</Link>
                </div>
              );
            })}
          </div>
        </div>
        {p.level !== 'auto-low' && autoOn > 0 && <span className="muted small">{p.level === 'off' ? tr('클러스터 정책이 ‘{level}’이라 지금은 ‘낮은 영향 자동’으로 둔 앱도 아무것도 하지 않습니다.', { level: LEVEL_NAME[p.level] }) : tr('클러스터 정책이 ‘{level}’이라 지금은 ‘낮은 영향 자동’으로 둔 앱도 승인 요청만 만듭니다.', { level: LEVEL_NAME[p.level] })}</span>}
      </section>
      {lv && (
        <Dialog
          danger={lv === 'auto-low'}
          width={420}
          title={LEVEL_CONFIRM[lv](p)[0]}
          onClose={() => setLv(undefined)}
          footer={
            <>
              <button type="button" className="btn" onClick={() => setLv(undefined)}>
                {tr('취소')}</button>
              <button type="button" className={`btn ${lv === 'auto-low' ? 'danger solid' : 'primary'}`} disabled={busy} onClick={() => void save({ level: lv }, () => setLv(undefined))}>
                {tr('바꾸기')}</button>
            </>
          }
        >
          <p style={{ margin: 0 }}>{LEVEL_CONFIRM[lv](p)[1]}</p>
          {error !== undefined && <ErrorBand error={error} what={tr('바꾸지 못했습니다')} />}
        </Dialog>
      )}
      {stop && (
        <Dialog
          danger={!p.stopped}
          width={420}
          title={p.stopped ? tr('장애 자동 대응을 다시 켤까요?') : tr('장애 자동 대응을 모두 멈출까요?')}
          onClose={() => setStop(false)}
          footer={
            <>
              <button type="button" className="btn" onClick={() => setStop(false)}>
                {tr('취소')}</button>
              <button type="button" className={`btn ${p.stopped ? 'primary' : 'danger solid'}`} disabled={busy} onClick={() => void stopGo()}>
                {p.stopped ? tr('다시 켜기') : tr('모두 멈추기')}
              </button>
            </>
          }
        >
          <p style={{ margin: 0 }}>{p.stopped ? tr('클러스터 정책 ‘{p0}’으로 다시 동작합니다.', { p0: LEVEL_NAME[p.level] }) : tr('진행 중 자동 조치는 끝까지 하고, 새 조치는 승인 요청도 만들지 않습니다. 다시 켜기 전까지 유지됩니다.')}</p>
          {error !== undefined && <ErrorBand error={error} what={tr('바꾸지 못했습니다')} />}
        </Dialog>
      )}
      {detail && <PolicyDetail p={p} busy={busy} error={error} onClose={() => (setDetail(false), setError(undefined))} onSave={(b) => void save(b, () => setDetail(false))} />}
    </>
  );
}

function PolicyDetail({ p, busy, error, onClose, onSave }: { p: Policy; busy: boolean; error: unknown; onClose: () => void; onSave: (b: { ratePerHour: number; approvers: Policy['approvers'] }) => void }) {
  const [rate, setRate] = useState(String(p.ratePerHour));
  const [deadline, setDeadline] = useState(p.approvers.deadlineMinutes);
  const [banner, setBanner] = useState(p.approvers.banner);
  const opts = p.approverOptions ?? [];
  const [to, setTo] = useState(p.approvers.to ?? opts[0]?.to);
  const n = Number(rate);
  const bad = !Number.isInteger(n) || n < 1 || n > 30;
  return (
    <Dialog
      title={tr('클러스터 정책 상세')}
      width={420}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose}>
            {tr('취소')}</button>
          <button type="button" className="btn primary" disabled={busy || bad} onClick={() => onSave({ ratePerHour: n, approvers: { ...p.approvers, ...(opts.length && to ? { to } : {}), deadlineMinutes: deadline, banner } })}>
            {tr('저장')}</button>
        </>
      }
    >
      <Field label={tr('횟수 한도 (시간당)')} error={bad ? tr('1에서 30 사이 정수') : undefined}>
        <input type="number" min={1} max={30} value={rate} onChange={(e) => setRate(e.target.value)} />
      </Field>
      <Field label={tr('승인 요청 받는 사람')} hint={opts.length ? tr('앱 사건은 앱 설정의 받는 사람을 따릅니다') : tr('웹 기능 준비 중')}>
        {opts.length ? (
          <select value={to} onChange={(e) => setTo(e.target.value as typeof to)}>
            {opts.map((o) => (
              <option key={o.to} value={o.to}>
                {o.label.replace(/ (\d+)명/, tr(' ($1명)'))}
              </option>
            ))}
          </select>
        ) : (
          <select value={p.approvers.label} disabled>
            <option>{p.approvers.label}</option>
          </select>
        )}
      </Field>
      <Field label={tr('응답 기한')}>
        <select value={deadline} onChange={(e) => setDeadline(Number(e.target.value))}>
          {[10, 30, 60, 120].map((m) => (
            <option key={m} value={m}>
              {m}{tr('분')}</option>
          ))}
        </select>
      </Field>
      <label className="check">
        <input type="checkbox" checked={banner} onChange={(e) => setBanner(e.target.checked)} />
        {tr('승인 요청을 대시보드 상단 띠로도 알리기')}</label>
      {error !== undefined && <ErrorBand error={error} what={tr('저장하지 못했습니다')} />}
    </Dialog>
  );
}

function AutomationCard({ p }: { p: Policy }) {
  const q = useAutomation();
  const a = q.data;
  const sc = usePoll(async (s) => (a?.userId ? accountScope(a.userId, s) : undefined), [a?.userId]);
  const [wiz, setWiz] = useState(false);
  const [revoke, setRevoke] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>();
  const allowed = p.actions.filter((x) => x.auto === 'allow').map((x) => x.id);
  const fp = a?.fingerprint?.replace(/^SHA256:/, '') ?? '';
  return (
    <section className="card">
      <div className="row between">
        <h2>{tr('자동 대응 계정')}</h2>
        {a && (a.configured ? <Badge tone={a.lastCheck && !a.lastCheck.ok ? 'er' : 'ok'}>{a.lastCheck && !a.lastCheck.ok ? tr('로그인 실패') : tr('활성')}</Badge> : <Badge tone="un">{tr('없음')}</Badge>)}
      </div>
      {q.error !== undefined ? (
        <span className="muted">{noEndpoint(q.error) ? tr('서버 기능 대기') : tr('읽지 못했습니다')}</span>
      ) : !a ? (
        <span className="muted">{tr('읽는 중…')}</span>
      ) : !a.configured ? (
        <span className="muted small">{tr('자동 실행은 이 계정의 키로 서명합니다. 계정을 만들기 전에는 ‘낮은 영향 자동’이어도 승인 요청만 만듭니다.')}</span>
      ) : (
        <div className="kv2" style={{ gridTemplateColumns: '120px minmax(0,1fr)' }}>
          <span className="muted">{tr('계정')}</span>
          <span className="mono">{a.username}</span>
          <span className="muted">{tr('키')}</span>
          <span className="mono">
            ed25519 · …{fp.slice(-4)}
            {a.createdAt ? tr(' · {p0}월 {p1}일', { p0: new Date(a.createdAt).getMonth() + 1, p1: new Date(a.createdAt).getDate() }) : ''}
            {a.createdBy ? tr(' {createdBy} 생성', { createdBy: a.createdBy }) : ''}
          </span>
          <span className="muted">{tr('키 보관')}</span>
          <span>{tr('sfc-web 컨테이너 봉인 파일 (밖으로 나가지 않음)')}</span>
          <span className="muted">{tr('허용 동작')}</span>
          <span>{sc.data ? (sc.data.actions.length ? sc.data.actions.join(', ') : tr('없음')) : allowed.join(', ')}</span>
          <span className="muted">{tr('테넌트')}</span>
          <span>
            <Link to="/system/users">{tr('사용자')}</Link> {' '}{tr('화면의 테넌트 소속을 따름')}</span>
        </div>
      )}
      {a && (
        <div className="row" style={{ justifyContent: 'flex-end', gap: 8 }}>
          {a.configured ? (
            <>
              <button type="button" className="btn" onClick={() => setWiz(true)}>
                {tr('키 교체')}</button>
              <button type="button" className="btn" onClick={() => setWiz(true)}>
                {tr('설정 다시 하기')}</button>
              <button type="button" className="btn danger" onClick={() => setRevoke(true)}>
                {tr('계정 키 무효화…')}</button>
            </>
          ) : (
            <button type="button" className="btn primary" disabled={!a.sealReady} title={a.sealReady ? undefined : tr('웹 앱 설정에서 봉인 키를 먼저 준비하세요')} onClick={() => setWiz(true)}>
              {tr('자동 대응 계정 만들기…')}</button>
          )}
        </div>
      )}
      {wiz && <AutomationWizard cur={a?.configured ? a : undefined} onClose={() => (setWiz(false), q.refresh())} />}
      {revoke && a?.username && (
        <ConfirmDialog
          title={tr('{username} 키를 무효화할까요?', { username: a.username })}
          target={a.username}
          actionLabel={tr('무효화')}
          busy={busy}
          onClose={() => setRevoke(false)}
          onConfirm={async () => {
            setBusy(true);
            setError(undefined);
            try {
              await deleteAutomation();
              setRevoke(false);
              q.refresh();
            } catch (e) {
              setError(e);
            } finally {
              setBusy(false);
            }
          }}
        >
          {tr('자동 대응이 즉시 멈춥니다. 다시 쓰려면 ‘설정 다시 하기’로 새 키를 만들어야 합니다.')}{error !== undefined && <ErrorBand error={error} what={tr('무효화하지 못했습니다')} />}
        </ConfirmDialog>
      )}
    </section>
  );
}

// ── 행동 지침 · 웹훅: 데몬 W2.3 초안이 오면 만든다 ──
