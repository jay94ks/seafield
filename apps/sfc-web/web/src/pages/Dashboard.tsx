// SPDX-License-Identifier: Apache-2.0

import { TENANT_KIND, useTenantItems } from '../lib/pickSources';
import { Pick } from '../components/Selector';
import { useState } from 'react';
import { usePhone } from '../lib/viewport';
import { MHome } from '../mobile/MHome';
import { Link, useNavigate } from 'react-router-dom';
import { MCards, MTiles, useReadOnlyTop } from '../mobile/ReadOnly';
import { appPath, dashboard, opsList } from '../api/endpoints';
import { useScope } from '../layout/TopBar';
import { opsLive } from '../lib/liveTopics';
import type { AttentionItem, NodeView } from '../api/types';
import { useAuth, useSession } from '../auth/session';
import { Badge, OpBadge, HealthBadge, HelpBox, PageHeader, PhaseBadge, Tile, UsageBar, type Tone , cpuStealText, CPU_STEAL_TIP} from '../components/ui';
import { Load } from '../components/states';
import { Refresh } from '../components/Refresh';
import { usePoll, DEFAULT_POLL_MS } from '../lib/usePoll';
import { ago, fmtBytes, fmtTime, pct } from '../lib/format';
import { StartCard } from './StartCard';
import { dashboardLive } from '../lib/liveTopics';
import { tr } from '../i18n';
import { NodeName, nodeName } from '../lib/nodeNames';
import { paths } from '../lib/paths';

export const ATTN: Record<AttentionItem['kind'], [Tone, string]> = {
  approval: ['wa', tr('승인 대기')],
  problem: ['er', tr('오류')],
  disk: ['wa', tr('디스크')],
  'unknown-op': ['un', tr('결과 불명')],
  progress: ['pr', tr('진행 중')],
  incident: ['er', tr('사건')],
  'ingress-block': ['wa', tr('인그레스 차단')],
  cert: ['wa', tr('인증서')],
  webhook: ['un', tr('웹훅')],
};

export function NodeCard({ n, admin }: { n: NodeView; admin: boolean }) {
  const role = n.leader ? tr('리더') : n.voter ? tr('투표 노드') : tr('투표권 없음');
  return (
    <section className="card" style={{ padding: '16px 18px' }}>
      <div className="row between">
        <span className="row">
          {admin ? (
            <Link to={paths.node(n.id)} style={{ fontSize: 16, fontWeight: 600 }}>
              <NodeName id={n.id} />
            </Link>
          ) : (
            <b style={{ fontSize: 16 }}><NodeName id={n.id} /></b>
          )}
          {!n.roleUnknown && <Badge tone="tag">{role}</Badge>}
        </span>
        <span className="row">
          {n.stale && <Badge tone="wa">{tr('오래된 관측')}</Badge>}
          <PhaseBadge phase={n.phase} reason={n.phaseReason} />
        </span>
      </div>
      {n.endpoint && <span className="small muted break-any">{n.endpoint}</span>}
      <div className="col" style={{ gap: 8 }}>
        <UsageBar label="CPU" used={n.cpuPercent} total={n.cpuPercent === undefined ? undefined : 100} text={n.cpuPercent === undefined ? '—' : `${Math.round(n.cpuPercent)}%`} sub={cpuStealText(n.cpuStealPercent)} subTitle={CPU_STEAL_TIP} />
        <UsageBar label={tr('메모리')} used={n.memory?.used} total={n.memory?.total} text={n.memory ? `${fmtBytes(n.memory.used)} / ${fmtBytes(n.memory.total)}` : n.memUsed !== undefined ? tr('{fmtBytes} 사용', { fmtBytes: fmtBytes(n.memUsed) }) : '—'} />
        <UsageBar label={tr('디스크')} used={n.disk?.used} total={n.disk?.total} text={n.disk ? tr('{pct}% · {fmtBytes} 남음', { pct: pct(n.disk.used, n.disk.total), fmtBytes: fmtBytes(n.disk.total - n.disk.used) }) : '—'} />
      </div>
      <div className="row between small" style={{ borderTop: '1px solid var(--line-2)', paddingTop: 10 }}>
        {n.containers !== undefined ? (
          <span>
            
            {tr('컨테이너')} <b>{n.containers}</b>{tr('개')}
          </span>
        ) : (
          <span className="muted">{tr('관측 정보 없음')}</span>
        )}
        {n.observedAt && <span className="muted">{tr('마지막 보고')} {ago(n.observedAt)}</span>}
      </div>
    </section>
  );
}

/** 클러스터 개요의 테넌트 필터 (Selector ⑧): 시스템 관리자는 모든 테넌트 */
function TenantFilter({ value, onChange }: { value: string; onChange: (v: string) => void }) {
  const t = useTenantItems();
  return <Pick kind={TENANT_KIND} items={t.items} loading={t.loading} value={value} onChange={onChange} none={tr('전체')} where={tr('클러스터 › 개요 › 테넌트 필터')} />;
}

export function DashboardPage() {
  const phone = usePhone();
  const scope = useScope();
  if (!phone) return <DesktopDashboard />;
  return scope?.kind === 'cluster' ? <MClusterOverview /> : <MHome />;
}

/** 휴대폰 클러스터 개요: 노드·컨테이너·주의 요약과 노드 목록 (보기만) */
function MClusterOverview() {
  const navigate = useNavigate();
  const d = usePoll((s) => dashboard(undefined, s), [], DEFAULT_POLL_MS, dashboardLive);
  useReadOnlyTop(tr('개요'), tr('클러스터'), tr('노드 관리와 바꾸기는 넓은 화면에서'));
  return (
    <Load q={d} what={tr('대시보드를 불러오지 못했습니다')}>
      {(v) => {
        const ready = v.nodes.filter((n) => n.phase === 'ready').length;
        return (
          <>
            <MTiles
              items={[
                { label: tr('노드'), value: tr('{ready} / {length} 준비됨', { ready, length: v.nodes.length }), warn: ready !== v.nodes.length },
                { label: tr('컨테이너'), value: tr('{containers}개', { containers: v.nodes.reduce((a, n) => a + (n.containers ?? 0), 0) }) },
                { label: tr('주의'), value: tr('{length}건', { length: v.attention.length }), warn: v.attention.length > 0 },
              ]}
            />
            <MCards
              empty={tr('노드가 없습니다')}
              items={v.nodes.map((n) => ({
                key: n.id,
                title: nodeName(n.id),
                badge: n.phase === 'ready' ? ['ok', tr('준비됨')] : ['wa', tr('준비 안 됨')],
                lines: [tr('컨테이너 {n}개', { n: n.containers ?? 0 }) + (n.disk?.total ? tr(' · 디스크 {p}%', { p: pct(n.disk.used, n.disk.total) }) : '')],
                tone: n.phase === 'ready' ? undefined : 'wa',
                onOpen: () => navigate(`/c/nodes/${encodeURIComponent(n.id)}`),
              }))}
            />
          </>
        );
      }}
    </Load>
  );
}

function DesktopDashboard() {
  const session = useSession();
  const { tenant } = useAuth();
  const admin = session.user.systemAdmin;
  const [filter, setFilter] = useState<string>(admin ? '' : tenant);
  // 테넌트 범위(/t/…)면 그 테넌트의 홈, 클러스터 범위면 개요 (캔버스 v2 화면 지도)
  const sc = useScope();
  const inTenant = sc?.kind === 'tenant';
  const scopeTenant = inTenant ? sc.tenant : admin ? filter : tenant;
  const [sort, setSort] = useState<'name' | 'problem' | 'usage'>('name');
  const d = usePoll((s) => dashboard(scopeTenant || undefined, s), [scopeTenant], DEFAULT_POLL_MS, dashboardLive);

  return (
    <>
      <PageHeader title={inTenant ? tr('홈') : tr('개요')} ids={`UI-10 · ${inTenant ? tr('테넌트 사용자 보기') : tr('시스템 관리자 보기')}`} actions={<Refresh q={d} />} />
      <HelpBox terms={tr('노드 (node) · 리더 (leader) · 투표 노드 (voter) · 투표권 없음 (non-voter) · 컨테이너 (Task)')}>
        <b>{tr('이 화면은')}</b>  {tr('클러스터의 노드 현황을 한눈에 보여 줍니다. 보이는 범위는 로그인한 사용자의 권한을 따릅니다. 시스템 관리자는 모든 노드와 모든 테넌트를, 일반 사용자는 자기 테넌트에 허용된 노드와 그 테넌트의 컨테이너만 봅니다.')}
      </HelpBox>
      <div className="row card" style={{ padding: '10px 14px', flexDirection: 'row' }}>
        <b>{tr('보기 범위')}</b>
        <Badge tone="ok">{d.data?.scope === 'cluster' ? tr('클러스터 전체') : tr('테넌트 {v}', { v: scopeTenant || tenant })}</Badge>
        <span className="muted small">{admin ? tr('시스템 관리자 권한') : tr('선택한 테넌트의 허용 노드와 그 몫만')}</span>
        <span className="grow" />
        {admin && !inTenant && (
          <span className="row small">
            
            {tr('테넌트 필터')}
            <TenantFilter value={filter} onChange={setFilter} />
          </span>
        )}
      </div>
      <Load q={d} what={tr('대시보드를 불러오지 못했습니다')} rows={8}>
        {(v) => {
          const ready = v.nodes.filter((n) => n.phase === 'ready').length;
          const joining = v.nodes.filter((n) => n.phase === 'joining');
          const notReady = v.nodes.length - ready - joining.length;
          const containers = v.nodes.reduce((a, n) => a + (n.containers ?? 0), 0);
          const count = (h: string) => v.apps.filter((a) => a.health === h).length;
          const nodes = [...v.nodes].sort((a, b) =>
            sort === 'name' ? a.id.localeCompare(b.id) : sort === 'problem' ? Number(b.phase !== 'ready') - Number(a.phase !== 'ready') : pct(b.disk?.used, b.disk?.total) - pct(a.disk?.used, a.disk?.total),
          );
          return (
            <>
              {!scopeTenant && <StartCard v={v} />}
              <div className="grid tiles">
                <Tile label={inTenant ? tr('허용 노드') : tr('노드')} value={tr('{ready} / {length} 준비됨', { ready: ready, length: v.nodes.length })} sub={joining.length ? tr('가입 대기 {length} ({v})', { length: joining.length, v: joining.map((n) => n.name ?? n.id).join(', ') }) : notReady ? tr('준비 안 됨 {notReady}', { notReady: notReady }) : tr('모두 준비됨')} />
                <Tile label={tr('컨테이너')} value={tr('{containers}개', { containers: containers })} sub={tr('보이는 노드의 합')} />
                <Tile label={tr('앱')} value={v.apps.length} sub={tr('정상 {count} · 진행 중 {count2} · 일부 오류 {count3} · 오류 {count4}{v}', { count: count('healthy'), count2: count('progressing'), count3: count('degraded'), count4: count('unhealthy'), v: count('unknown') ? tr(' · 확인 불가 {count}', { count: count('unknown') }) : '' })} />
                <Tile label={tr('주의')} value={tr('{length}건', { length: v.attention.length })} tone={v.attention.length ? 'wa' : 'ok'} sub={v.attention.length ? (inTenant ? tr('위쪽 알림에서 봅니다') : tr('아래 목록 참고')) : tr('지금 주의할 것 없음')} />
              </div>
              <section className="col">
                <div className="row between">
                  <h2 style={{ fontSize: 17 }}>{scopeTenant ? tr('허용 노드 현황') : tr('노드 현황')}</h2>
                  <span className="row">
                    <select value={sort} onChange={(e) => setSort(e.target.value as typeof sort)} aria-label={tr('정렬')}>
                      <option value="name">{tr('정렬: 이름')}</option>
                      <option value="problem">{tr('정렬: 오류 많은 순')}</option>
                      <option value="usage">{tr('정렬: 사용률 높은 순')}</option>
                    </select>
                    {admin && (
                      <Link className="btn" to={paths.nodes()}>
                        
                        {tr('노드 관리')}
                      </Link>
                    )}
                  </span>
                </div>
                <div className="grid-3">
                  {nodes.map((n) => (
                    <NodeCard key={n.id} n={n} admin={admin} />
                  ))}
                </div>
              </section>
              <div className="grid-2">
                {inTenant && <TenantOpsCard tenant={scopeTenant} />}
                {!inTenant && (
                <section className="card">
                  <div className="card-head">
                    <h2>{tr('주의가 필요한 것')}</h2>
                    <Link to="/notifications" className="small">
                      
                      {tr('알림 모두 보기')}
                    </Link>
                  </div>
                  {v.attention.length === 0 ? (
                    <span className="muted small">{tr('지금 주의할 것이 없습니다.')}</span>
                  ) : (
                    <div className="table-wrap">
                      <table className="tbl">
                        <tbody>
                          {[...v.attention]
                            .sort((a, b) => (a.kind === 'approval' ? -1 : b.kind === 'approval' ? 1 : 0))
                            .map((a, i) => (
                              <tr key={i}>
                                <td style={{ width: 120 }}>
                                  <Badge tone={ATTN[a.kind][0]}>{ATTN[a.kind][1]}</Badge>
                                </td>
                                <td className="wrap">{a.link ? <Link to={a.link}>{a.text}</Link> : a.text}</td>
                                <td className="muted" style={{ width: 80 }}>
                                  {fmtTime(a.at)}
                                </td>
                              </tr>
                            ))}
                        </tbody>
                      </table>
                    </div>
                  )}
                </section>
                )}
                <section className="card">
                  <div className="card-head">
                    <h2>{tr('앱 상태')}</h2>
                    <Link to={inTenant ? `/t/${encodeURIComponent(scopeTenant)}/apps` : '/deploy'} className="small">
                      {tr('앱 목록')}
                    </Link>
                  </div>
                  {v.apps.length === 0 ? (
                    <span className="muted small">{tr('아직 배포된 앱이 없습니다.')}</span>
                  ) : (
                    <div className="table-wrap">
                      <table className="tbl">
                        <thead>
                          <tr>
                            <th>{tr('앱')}</th>
                            <th>{tr('테넌트')}</th>
                            <th>{tr('상태')}</th>
                            <th>{tr('버전')}</th>
                          </tr>
                        </thead>
                        <tbody>
                          {v.apps.map((a) => (
                            <tr key={`${a.tenant}/${a.app}`}>
                              <td>
                                <Link to={appPath(a.tenant, a.app)}>{a.app}</Link>
                              </td>
                              <td>{a.tenant}</td>
                              <td>
                                <HealthBadge health={a.health} reason={a.reason} />
                              </td>
                              <td>{a.revision}</td>
                            </tr>
                          ))}
                        </tbody>
                      </table>
                    </div>
                  )}
                </section>
              </div>
            </>
          );
        }}
      </Load>
    </>
  );
}

/** 테넌트 홈: 그 테넌트의 진행 중 · 최근 작업 (캔버스 v2 TenantHome ‘{t}의 진행 중 작업’) */
function TenantOpsCard({ tenant }: { tenant: string }) {
  const q = usePoll((s) => opsList(undefined, s), [], DEFAULT_POLL_MS, opsLive);
  const rows = (q.data ?? [])
    .filter((o) => o.tenant === tenant)
    .sort((a, b) => Number(b.state === 'pending' || b.state === 'running') - Number(a.state === 'pending' || a.state === 'running') || b.submittedAt.localeCompare(a.submittedAt))
    .slice(0, 6);
  return (
    <section className="card">
      <div className="card-head">
        <h2>{tr('{t}의 진행 중 작업', { t: tenant })}</h2>
        <Link to={`/t/${encodeURIComponent(tenant)}/log`} className="small">
          {tr('작업 기록')}
        </Link>
      </div>
      <Load q={q} what={tr('작업을 불러오지 못했습니다')} rows={3}>
        {() =>
          rows.length === 0 ? (
            <span className="muted small">{tr('이 테넌트에서 내가 보낸 작업이 아직 없습니다.')}</span>
          ) : (
            <div className="table-wrap">
              <table className="tbl">
                <tbody>
                  {rows.map((o) => (
                    <tr key={o.id}>
                      <td style={{ width: 110 }}>
                        <OpBadge state={o.state} rollout={o.rollout} />
                      </td>
                      <td className="wrap">
                        <Link to={`/t/${encodeURIComponent(tenant)}/log?focus=${encodeURIComponent(o.id)}`}>{o.target ? `${nodeName(o.target)} · ${o.action}` : o.action}</Link>
                      </td>
                      <td className="muted" style={{ width: 80 }}>
                        {fmtTime(o.submittedAt)}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )
        }
      </Load>
    </section>
  );
}
