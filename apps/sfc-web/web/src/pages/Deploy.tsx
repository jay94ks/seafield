// SPDX-License-Identifier: Apache-2.0

import { useState } from 'react';
import { Link, useNavigate } from 'react-router-dom';
import { appPath, apps as fetchApps, archived as fetchArchived } from '../api/endpoints';
import type { AppView, ArchivedApp, Page } from '../api/types';

const emptyPage = <T,>(): Page<T> => ({ items: [], next: '', revision: 0, asOf: new Date().toISOString() });
import { useTenantRole } from '../auth/session';
import { Badge, HealthBadge, HelpBox, PageHeader, Segmented } from '../components/ui';
import { Empty, Load } from '../components/states';
import { Refresh } from '../components/Refresh';
import { Tabs } from '../components/Tabs';
import { DataTable } from '../components/DataTable';
import { usePoll, DEFAULT_POLL_MS } from '../lib/usePoll';
import { ago } from '../lib/format';
import { usePhone } from '../lib/viewport';
import { useMobileTop } from '../mobile/top';
import { appsLive, archivedLive } from '../lib/liveTopics';
import { tr } from '../i18n';
import { useUserNames } from '../lib/userNames';

/** 앱 화면 묶음의 탭 (캔버스 v2 화면 지도: 앱 · 보관함 · 상태 검사 규칙). 새 앱 배포는 탭이 아니라 주 행동 단추 */
export function DeployTabs({ archivedCount }: { archivedCount?: number }) {
  return (
    <Tabs
      label={tr('앱 탭')}
      items={[
        { to: '/deploy', label: tr('앱') },
        { to: '/deploy/archived', label: tr('보관함{p0}', { p0: archivedCount ? ` (${archivedCount})` : '' }) },
        { to: '/shared/lifecycle', label: tr('상태 검사 규칙') },
      ]}
    />
  );
}

export function NoTenant() {
  return <Empty kind="scope" title={tr('테넌트를 고르세요')}>{tr('상단 바에서 테넌트를 고르면 그 테넌트의 앱이 보입니다. 접근할 수 있는 테넌트가 없으면 관리자에게 요청하세요.')}</Empty>;
}

type Who = (id: string | undefined) => string | undefined;

function LastOp({ a, who }: { a: AppView; who: Who }) {
  if (!a.lastOp) return <>{tr('최근 작업 없음')}</>;
  const tone = a.lastOp.failed ? 'er' : a.health === 'progressing' ? 'pr' : 'ok';
  return (
    <>
      <Badge tone={tone}>{a.lastOp.status || '—'}</Badge> {who(a.lastOp.submitter) ?? ''}
      {a.lastOp.at ? ` · ${ago(a.lastOp.at)}` : ''}
    </>
  );
}

function AppCard({ a, who }: { a: AppView; who: Who }) {
  return (
    <Link to={appPath(a.tenant, a.app)} className="card" style={{ textDecoration: 'none', color: 'inherit', padding: '16px 18px' }}>
      <div className="row between">
        <b style={{ fontSize: 16 }}>{a.app}</b>
        <HealthBadge health={a.health} reason={a.reason} />
      </div>
      <span className="small muted">
        {tr('배포 구성')}{' '}{a.deployment} {' '}{tr('· 버전')}{' '}{a.revision}
        {a.claims ? tr(' · 점유 자원 {claims}', { claims: a.claims }) : ''}
      </span>
      {a.observedAt && <span className="small muted">{tr('마지막 관측')}{' '}{ago(a.observedAt)}</span>}
      <div className="row small muted" style={{ borderTop: '1px solid var(--line-2)', paddingTop: 8 }}>
        <LastOp a={a} who={who} />
        {a.cd && <Badge tone="tag">{tr('자동 배포')}{a.cd.paused ? tr(' · 멈춤') : ''}</Badge>}
      </div>
    </Link>
  );
}

/** 휴대폰 배포된 앱 (UI-M4 ①): 카드 목록, 승인 대기·사건 같은 할 일을 한 줄로 */
function MAppsList() {
  const { tenant } = useTenantRole();
  const navigate = useNavigate();
  const [find, setFind] = useState<string>();
  const apps = usePoll((s) => (tenant ? fetchApps(tenant, s) : Promise.resolve(emptyPage<AppView>())), [tenant], DEFAULT_POLL_MS, appsLive(tenant));
  const archived = usePoll((s) => (tenant ? fetchArchived(tenant, s) : Promise.resolve(emptyPage<ArchivedApp>())), [tenant], 0, archivedLive(tenant));
  useMobileTop(
    {
      title: tr('배포된 앱'),
      sub: tr('테넌트 {p0}', { p0: tenant || '—' }),
      right: (
        <button type="button" className="ic" aria-label={tr('찾기')} onClick={() => setFind((f) => (f === undefined ? '' : undefined))}>
          🔍
        </button>
      ),
    },
    [tenant],
  );
  if (!tenant) return <NoTenant />;
  return (
    <>
      {find !== undefined && <input type="search" className="m-find" autoFocus placeholder={tr('앱 이름 찾기')} value={find} onChange={(e) => setFind(e.target.value)} />}
      <div className="mchips">
        <button type="button" className="mchip on">
          {tr('배포된 앱')}{' '}{apps.data?.items.length ?? ''}
        </button>
        <button type="button" className="mchip" onClick={() => navigate('/deploy/archived')}>
          {tr('보관된 앱')}{' '}{archived.data?.items.length ?? ''}
        </button>
      </div>
      <Load q={apps} what={tr('앱 목록을 불러오지 못했습니다')}>
        {(p) => {
          const rows = p.items.filter((a) => !find || a.app.includes(find.trim()));
          return rows.length === 0 ? (
            <span className="muted small">{p.items.length ? tr('조건에 맞는 앱이 없습니다.') : tr('아직 배포된 앱이 없습니다.')}</span>
          ) : (
            <>
              {rows.map((a) => {
                const bad = a.health === 'unhealthy' || a.health === 'degraded';
                return (
                  <Link key={a.app} to={appPath(a.tenant, a.app)} className={`mc${bad ? ' xer' : ''}`}>
                    <div className="hd">
                      <b>{a.app}</b>
                      <HealthBadge health={a.health} reason={a.reason} />
                    </div>
                    <div className="ln">
                      {tr('버전')}{' '}{a.revision} {' '}{tr('· 배포 구성')}{' '}{a.deployment}
                      {a.cd ? tr(' · Git 자동 배포{p0}', { p0: a.cd.paused ? tr(' (멈춤)') : '' }) : ''}
                    </div>
                    {a.cd?.candidate && <div className="ln" style={{ color: 'var(--pr)' }}>{tr('자동 배포 후보 ·')}{' '}{a.cd.candidate.slice(0, 7)}</div>}
                    {a.lastOp?.failed && <div className="ln" style={{ color: 'var(--er)' }}>{tr('최근 작업 실패 ·')}{' '}{a.lastOp.status}{a.lastOp.at ? ` · ${ago(a.lastOp.at)}` : ''}</div>}
                  </Link>
                );
              })}
            </>
          );
        }}
      </Load>
      <div className="muted small" style={{ textAlign: 'center' }}>
        {tr('‘새 앱 배포’는 넓은 화면에서')}</div>
    </>
  );
}

export function DeployedAppsPage() {
  return usePhone() ? <MAppsList /> : <DesktopDeployedApps />;
}

function DesktopDeployedApps() {
  const { tenant, canDeploy } = useTenantRole();
  const who = useUserNames(tenant);
  const navigate = useNavigate();
  const [view, setView] = useState<'cards' | 'table'>('cards');
  const apps = usePoll((s) => (tenant ? fetchApps(tenant, s) : Promise.resolve(emptyPage<AppView>())), [tenant], DEFAULT_POLL_MS, appsLive(tenant));
  const archived = usePoll((s) => (tenant ? fetchArchived(tenant, s) : Promise.resolve(emptyPage<ArchivedApp>())), [tenant], 0, archivedLive(tenant));
  return (
    <>
      <PageHeader
        title={tr('앱')}
        ids="UI-30 · UI-32"
        actions={
          <>
            <Refresh q={apps} />
            <button type="button" className="btn primary" disabled={!canDeploy} title={canDeploy ? undefined : tr('이 테넌트의 배포 권한이 필요합니다')} onClick={() => navigate('/deploy/new')}>
              {tr('새 앱 배포')}</button>
          </>
        }
      />
      <DeployTabs archivedCount={archived.data?.items.length} />
      <HelpBox terms={tr('앱 (app) · 배포 구성 (deployment) · 목표 (Desired) · 적용됨 (Applied) · 실제 상태 (Observed)')}>
        <b>{tr('이 탭은')}</b> {' '}{tr('테넌트')}{' '}<b>{tenant || '—'}</b>{tr('에 배포된 앱입니다. 앱을 고르면 개요 · 편집 · 배치 · 자동 배포 · 버전 기록 탭이 열립니다.')}</HelpBox>
      {!tenant ? (
        <NoTenant />
      ) : (
        <Load q={apps} what={tr('앱 목록을 불러오지 못했습니다')}>
          {(p) =>
            p.items.length === 0 ? (
              <Empty title={tr('아직 배포된 앱이 없습니다')} action={canDeploy ? <Link className="btn primary" to="/deploy/new">{tr('새 앱 배포')}</Link> : undefined}>
                {tr('app.yaml을 올리거나 폼으로 첫 앱을 배포하세요.')}</Empty>
            ) : (
              <>
                <div className="row between">
                  <Segmented
                    label={tr('보기')}
                    value={view}
                    onChange={setView}
                    options={[
                      ['cards', tr('카드')],
                      ['table', tr('표')],
                    ]}
                  />
                  <span className="small muted">
                    {p.items.length}{tr('개 · 기준 버전')}{' '}{p.revision}
                  </span>
                </div>
                {view === 'cards' ? (
                  <div className="grid-3">
                    {p.items.map((a) => (
                      <AppCard key={a.app} a={a} who={who} />
                    ))}
                  </div>
                ) : (
                  <DataTable
                    rows={p.items}
                    rowKey={(a) => a.app}
                    pageInfo={p}
                    onRowClick={(a) => navigate(appPath(a.tenant, a.app))}
                    columns={[
                      { key: 'app', header: tr('앱'), value: (a) => a.app, render: (a) => <b>{a.app}</b> },
                      { key: 'dep', header: tr('배포 구성'), value: (a) => a.deployment, render: (a) => a.deployment },
                      { key: 'h', header: tr('상태'), value: (a) => a.health, render: (a) => <HealthBadge health={a.health} reason={a.reason} /> },
                      { key: 'rev', header: tr('버전'), value: (a) => a.revision, render: (a) => a.revision },
                      { key: 'obs', header: tr('마지막 관측'), value: (a) => a.observedAt ?? '', render: (a) => (a.observedAt ? ago(a.observedAt) : '—') },
                      { key: 'op', header: tr('최근 작업'), render: (a) => <LastOp a={a} who={who} /> },
                      { key: 'cd', header: tr('자동 배포'), value: (a) => (a.cd ? 1 : 0), render: (a) => (a.cd ? `${a.cd.branch} · ${a.cd.mode}` : '—') },
                    ]}
                  />
                )}
              </>
            )
          }
        </Load>
      )}
    </>
  );
}
