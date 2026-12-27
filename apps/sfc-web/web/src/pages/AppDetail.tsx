// SPDX-License-Identifier: Apache-2.0

import { NodeName, nodeName } from '../lib/nodeNames';
import { changedLines, DraftBand, useStoredDraft, useUnsaved } from '../components/Unsaved';
import { createContext, useContext, useEffect, useMemo, useRef, useState } from 'react';
import { Link, Route, Routes, useLocation, useNavigate, useParams } from 'react-router-dom';
import { enc } from '../api/client';
import { app as fetchApp, appBasePath, appPath, appRevisions, appSource, appTasks, containerPath, appOpLines, failureLine } from '../api/endpoints';
import { usePhone } from '../lib/viewport';
import { useMobileTop } from '../mobile/top';
import type { AppRevision, AppView, DiffLine, TaskView } from '../api/types';
import { useAuth, useTenantRole } from '../auth/session';
import { Badge, Card, HealthBadge, HelpBox, KV, PageHeader, Segmented } from '../components/ui';
import { GraphView } from '../components/graph/GraphView';
import { AppEditForm } from '../components/AppEditForm';
import { Empty, ErrorBand, Load } from '../components/states';
import { Refresh } from '../components/Refresh';
import { Tabs } from '../components/Tabs';
import { Drawer } from '../components/Drawer';
import { ConfirmDialog, Dialog } from '../components/Dialog';
import { YamlEditor } from '../components/Code';
import { casFailed, MutationError, OpPanel, useMutation } from '../components/OpPanel';
import { usePoll, DEFAULT_POLL_MS, type Loaded } from '../lib/usePoll';
import { lineDiff } from '../lib/diff';
import { iGa } from '../lib/josa';
import { ago, fmtTime } from '../lib/format';
import { TaskTable } from './ServerDetail';
import { DeployFlow, Steps, type FlowStep } from './DeployFlow';
import { PlacementTab } from './Placement';
import { CdPauseDialog, CdTab } from './AppCd';
import { AppIncidentTab } from './AppIncident';
import { AppGaveUp } from '../components/AppGaveUp';
import { AppStartWaits } from '../components/AppStartWaits';
import { AppEgressTab, AppIngressTab } from './AppTabs';
import { appLive, ingressLive, opsLive } from '../lib/liveTopics';
import { ingress } from '../api/ingress';
import { HistoryOps } from './HistoryOps';
import { tr } from '../i18n';
import { RelatedStrip } from '../components/RelatedStrip';
import { appRelations } from '../lib/relations';
import { useNodeName } from '../lib/nodeNames';
import { AppSecretsTab } from './AppSecretsTab';
import { useOpenFromQuery } from '../lib/openFromQuery';
import { useUserNames } from '../lib/userNames';
import { useComparePick } from '../lib/compareQuery';
import { paths } from '../lib/paths';
import { shapeOf, type Shape } from '../lib/appShape';
import { changeLine, dayTime, monthDay, ORIGIN_CHIPS, originOf, useSources, whoOf } from '../lib/revisions';
import { AppVersions } from '../components/AppVersions';
import { VersionChange } from '../components/VersionChange';

/** app.yaml에서 화면에 그릴 앱 구성을 뽑는다. 원문이 기준이고, 모르는 키는 무시한다. */
function DownDialog({ a, volumes, onClose }: { a: AppView; volumes: string[]; onClose: () => void }) {
  const { session } = useAuth();
  const navigate = useNavigate();
  const m = useMutation();
  const down = () =>
    void m.run(`/t/${enc(a.tenant)}/apps/${enc(a.app)}/down`, {
      action: 'down-app',
      principal: session?.user.id ?? '',
      expected: a.revision,
      payload: { Tenant: a.tenant, App: a.app, Operation: `down-${m.opId.slice(0, 8)}` },
      rootRevision: 0,
      tenant: a.tenant,
      target: a.app,
      volumes,
    });
  if (m.op)
    return (
      <Dialog
        title={tr('앱 내리기')}
        width={560}
        onClose={onClose}
        footer={
          m.op.state === 'applied' ? (
            <button type="button" className="btn primary" onClick={() => navigate(paths.appsArchived(a.tenant))}>
              {tr('보관된 앱으로')}</button>
          ) : (
            <button type="button" className="btn" onClick={onClose}>
              {tr('닫기')}</button>
          )
        }
      >
        {casFailed(m.op) && <div className="note wa small">{tr('그사이 앱 버전이 바뀌어 내리지 않았습니다. 새로 읽은 뒤 다시 해 주세요.')}</div>}
        <OpPanel op={m.op} onChange={m.setOp} />
      </Dialog>
    );
  return (
    <ConfirmDialog title={tr('앱 내리기')} target={a.app} actionLabel={tr('내리기')} busy={m.busy} onClose={onClose} onConfirm={down}>
      <p>
        {tr('앱')}{' '}<b>{a.app}</b>{tr('의 컨테이너를 모두 멈추고 지웁니다. 내리기 직전 실행 중 app.yaml(버전')}{' '}{a.revision}{tr(')을 웹 앱에 보관하므로 \'보관된 앱\'에서 다시 올릴 수 있습니다.')}</p>
      {volumes.length > 0 && <div className="note un small">{tr('데이터 저장소')}{' '}{volumes.join(', ')}{tr('는 지우지 않고 남깁니다.')}</div>}
      <MutationError error={m.error} />
    </ConfirmDialog>
  );
}

/** 허브가 한 번 읽은 이 앱의 작업. 개요 탭과 '관련' 줄이 같은 읽기를 쓴다(앱 이벤트마다 두 번 읽지 않도록) */
const HubTasks = createContext<Loaded<Awaited<ReturnType<typeof appTasks>>> | undefined>(undefined);
function useHubTasks() {
  const q = useContext(HubTasks);
  if (!q) throw new Error('HubTasks provider missing');
  return q;
}

export function AppDetailPage() {
  const { tenant = '', app = '' } = useParams();
  const { canDeploy } = useTenantRole();
  const phone = usePhone();
  const navigate = useNavigate();
  const loc = useLocation();
  const a = usePoll((s) => fetchApp(tenant, app, s), [tenant, app], DEFAULT_POLL_MS, appLive(tenant, app));
  const srcQ = usePoll((s) => appSource(tenant, app, 0, s), [tenant, app, a.data?.revision], 0);
  // 제출로 버전이 오르면 실행 중 app.yaml을 다시 읽는다. 그동안 탭이 '읽는 중'으로 바뀌면
  // 편집 탭의 진행 패널이 내려가 1단계로 돌아가므로(qa4) 같은 앱의 마지막 값을 계속 쓴다.
  const lastSrc = useRef<{ key: string; data?: typeof srcQ.data }>({ key: '' });
  if (lastSrc.current.key !== `${tenant}/${app}`) lastSrc.current = { key: `${tenant}/${app}` };
  if (srcQ.data) lastSrc.current.data = srcQ.data;
  const src = { ...srcQ, data: srcQ.data ?? lastSrc.current.data };
  const [downing, setDowning] = useState(false);
  // 테넌트 종료 진행 카드의 '앱 내리기…'는 ?down=1로 이 확인 창을 연다
  useOpenFromQuery('down', a.data && canDeploy ? [a.data] : undefined, () => '1', () => setDowning(true));
  const [pausing, setPausing] = useState(false);
  const base = appPath(tenant, app);
  const shape = useMemo(() => (src.data ? shapeOf(src.data.yaml) : undefined), [src.data]);
  const hubTasks = usePoll((s) => appTasks(tenant, app, s), [tenant, app], DEFAULT_POLL_MS, appLive(tenant, app));
  // 인그레스 탭과 같은 읽기·같은 주제를 허브가 한 번만 읽어 탭과 '관련' 줄이 나눠 쓴다
  const hubIngress = usePoll((s) => ingress({ tenant }, s), [tenant], 30_000, ingressLive(tenant));
  const nodeLabelOf = useNodeName();
  const relations = useMemo(
    () => appRelations(tenant, app, hubTasks.data?.items, shape, nodeLabelOf, hubIngress.data),
    [tenant, app, hubTasks.data, shape, nodeLabelOf, hubIngress.data],
  );
  // 휴대폰 위쪽 막대: 앱 이름 · 배포 구성 · 버전, ⋯에는 앱 머리 단추 (UI-M4 ②)
  useMobileTop(
    phone
      ? {
          title: app,
          sub: a.data ? tr('배포 구성 {deployment} · 버전 {revision}', { deployment: a.data.deployment, revision: a.data.revision }) : tenant,
          menu: [
            ...(a.data?.cd ? [{ label: a.data.cd.paused ? tr('자동 배포 다시 켜기') : tr('자동 배포 일시정지'), onSelect: () => (canDeploy ? setPausing(true) : undefined) }] : []),
            { label: tr('✦ 코디네이터에게 물어보기'), onSelect: () => navigate('/coordinator', { state: { from: loc.pathname } }) },
            { label: tr('앱 내리기'), wide: true, danger: true },
          ],
        }
      : undefined,
    [phone, app, a.data?.deployment, a.data?.revision, a.data?.cd?.paused, canDeploy],
  );
  return (
    <>
      <PageHeader
        crumbs={
          <>
            <Link to="/deploy">{tr('앱')}</Link> › {app}
          </>
        }
        title={
          <span className="row">
            {app} {a.data && <HealthBadge health={a.data.health} reason={a.data.reason} />}
          </span>
        }
        sub={a.data ? tr('배포 구성 {deployment} · 버전 {revision}', { deployment: a.data.deployment, revision: a.data.revision }) : undefined}
        ids="UI-31 · UI-35 · UI-38"
        actions={
          phone ? undefined : <>
            <Refresh q={a} />
            {(() => {
              const why = !canDeploy ? tr('이 테넌트의 배포 권한이 필요합니다') : !a.data ? tr('앱을 읽는 중') : undefined;
              return (
                <button type="button" className="btn" disabled={!!why} title={why} onClick={() => setDowning(true)}>
                  {tr('앱 내리기')}
                </button>
              );
            })()}
          </>
        }
      />
      <AppGaveUp tenant={tenant} app={app} />
      <AppStartWaits rows={a.data?.startTries} tasks={hubTasks.data?.items} />
      {!phone && <RelatedStrip relations={relations} />}
      <Tabs
        label={tr('앱 탭')}
        items={[
          // 캔버스 v2: 개요가 처음, 기록이 마지막 (#1137)
          { to: base, label: tr('개요') },
          { to: `${base}/edit`, label: tr('구성') },
          { to: `${base}/place`, label: tr('배치') },
          { to: `${base}/revisions`, label: tr('버전 기록') },
          { to: `${base}/cd`, label: tr('자동 배포') },
          { to: `${base}/incident`, label: tr('장애 대응') },
          { to: `${base}/ingress`, label: tr('인그레스') },
          { to: `${base}/egress`, label: tr('바깥 연결') },
          { to: `${base}/secrets`, label: tr('비밀값') },
          { to: `${base}/history`, label: tr('기록') },
        ]}
      />
      <HubTasks.Provider value={hubTasks}>
      <Load q={a} what={tr('앱을 불러오지 못했습니다')}>
        {(v) => (
          <Routes>
            <Route index element={phone ? <MOverview a={v} shape={shape} /> : <Overview a={v} shape={shape} srcError={src.error} />} />
            <Route path="edit" element={<Edit a={v} current={src.data?.yaml} />} />
            <Route path="place" element={<PlacementTab a={v} current={src.data?.yaml} services={shape?.services} />} />
            <Route path="revisions" element={phone ? <MRevisions a={v} /> : <AppVersions a={v} />} />
            <Route path="cd" element={<CdTab a={v} current={src.data?.yaml} />} />
            <Route path="incident" element={<AppIncidentTab a={v} />} />
            <Route path="ingress" element={<AppIngressTab a={v} q={hubIngress} />} />
            <Route path="egress" element={<AppEgressTab a={v} />} />
            <Route path="secrets" element={<AppSecretsTab a={v} current={src.data?.yaml} />} />
            <Route path="history" element={<HistoryOps base={appBasePath(v.tenant, v.app)} live={{ match: (r) => appLive(v.tenant, v.app).match(r) || opsLive.match(r) }} versionsTo={`${base}/revisions`} />} />
          </Routes>
        )}
      </Load>
      </HubTasks.Provider>
      {pausing && a.data && <CdPauseDialog a={a.data} onClose={() => (setPausing(false), a.refresh())} />}
      {downing && a.data && <DownDialog a={a.data} volumes={shape?.volumes ?? []} onClose={() => (setDowning(false), a.refresh())} />}
    </>
  );
}

/** 휴대폰 앱 개요 (UI-M4 ②): 목표·적용됨·실제, 컨테이너 목록, 빌린 자원. 리소스 트리는 넓은 화면에서 */
function MOverview({ a, shape }: { a: AppView; shape?: Shape }) {
  const tasks = useHubTasks();
  const list = tasks.data?.items ?? [];
  const running = list.filter((t) => t.observed === 'running' && !t.stale).length;
  const unknown = list.filter((t) => t.stale || t.observed === 'unknown').length;
  const other = list.length - running - unknown;
  const tone = (t: TaskView) => (t.observed === 'running' && !t.stale ? 'ok' : t.observed === 'exited' ? 'er' : t.observed === 'restarting' || t.observed === 'starting' ? 'pr' : 'un');
  const label = (t: TaskView) => (t.stale ? tr('확인 불가') : { running: tr('실행'), starting: tr('시작 중'), restarting: tr('재시작 중'), exited: tr('종료'), unknown: tr('확인 불가') }[t.observed]);
  const shared = shape ? [...new Set(shape.services.flatMap((s) => s.networks))] : [];
  const vols = shape ? [...new Set(shape.services.flatMap((s) => s.volumes).filter(Boolean))] : [];
  const secrets = shape ? [...new Set(shape.services.flatMap((s) => s.secrets).filter(Boolean))] : [];
  return (
    <>
      <div className="li">
        <div>
          <span style={{ width: 72, color: 'var(--muted)', flex: 'none' }}>{tr('목표')}</span>
          <span className="el">
            {tr('버전')}{' '}{a.revision}
            {shape ? ` · ${shape.services.map((s) => `${s.name} ×${s.replicas}`).join(', ')}` : ''}
          </span>
        </div>
        <div>
          <span style={{ width: 72, color: 'var(--muted)', flex: 'none' }}>{tr('적용됨')}</span>
          <span className="el">
            {tr('버전')}{' '}{a.revision}
            {tasks.data ? ` · ${running}/${list.length}` : ''}
          </span>
        </div>
        <div>
          <span style={{ width: 72, color: 'var(--muted)', flex: 'none' }}>{tr('실제')}</span>
          <span className="el">
            <HealthBadge health={a.health} /> {' '}{tr('실행 중')}{' '}{running}
            {other > 0 && tr(' · 그 밖 {other}', { other })}
            {unknown > 0 && <b style={{ color: 'var(--wa)' }}> {' '}{tr('· 확인 불가')}{' '}{unknown}</b>}
          </span>
        </div>
      </div>
      <VersionChange tenant={a.tenant} app={a.app} version={a.revision} lead={tr('마지막 변경')} />
      {a.lastOp?.failed && <div className="bn err">{tr('마지막 작업이 실패했습니다. 버전 기록에서 바뀐 점을 확인하세요.')}</div>}
      <div className="m-sec">
        <span>{tr('컨테이너')}{' '}{list.length}</span>
        <span className="muted">{tr('목록 · 트리는 넓은 화면에서')}</span>
      </div>
      <Load q={tasks}>
        {() =>
          list.length === 0 ? (
            <span className="muted small">{tr('컨테이너가 없습니다.')}</span>
          ) : (
            <div className="li">
              {list.map((t) => (
                <Link key={t.id} to={containerPath(t.tenant, t.app, t.service, t.instance)}>
                  <Badge tone={tone(t)}>{label(t)}</Badge>
                  <span className="el">
                    {t.service}-{t.instance} @ {t.node ? <NodeName id={t.node} /> : '—'}
                  </span>
                  <span className="r">›</span>
                </Link>
              ))}
            </div>
          )
        }
      </Load>
      {(shared.length > 0 || vols.length > 0 || secrets.length > 0) && (
        <>
          <div className="m-sec">
            <span>{tr('빌린 자원 · 연결')}</span>
          </div>
          <div className="li">
            {shared.map((n) => (
              <Link key={`n-${n}`} to="/shared/networks">
                <span className="ic">⇄</span>{tr('망')}{' '}{n}
                <span className="r">{tr('공유 자원')}</span>
              </Link>
            ))}
            {vols.map((n) => (
              <Link key={`v-${n}`} to={`/t/${enc(a.tenant)}/data`}>
                <span className="ic">▤</span>{tr('데이터 저장소')}{' '}{n}
                <span className="r">{tr('빌림')}</span>
              </Link>
            ))}
            {secrets.map((n) => (
              <Link key={`s-${n}`} to={`/t/${enc(a.tenant)}/data/vault`}>
                <span className="ic">⚿</span>{tr('비밀값 묶음')}{' '}{n}
                <span className="r" />
              </Link>
            ))}
          </div>
        </>
      )}
    </>
  );
}

function Overview({ a, shape, srcError }: { a: AppView; shape?: Shape; srcError?: unknown }) {
  const who = useUserNames(a.tenant);
  const tasks = useHubTasks();
  // 건강하지 않으면 왜인지: 지금 작업의 실패한 단계와 사유
  const sick = a.health === 'healthy' ? undefined : a.lastOp?.id;
  const why = usePoll((s) => (sick ? appOpLines(a.tenant, a.app, sick, s) : Promise.resolve(undefined)), [a.tenant, a.app, sick, a.observedAt], 0, appLive(a.tenant, a.app)).data;
  return (
    <>
      <HelpBox terms={tr('앱 (app) · 서비스 (service) · 컨테이너 (Task) · 망 · 데이터 저장소 · 비밀값 (이름 참조)')}>
        <b>{tr('이 탭은')}</b> {' '}{tr('앱의 지금 상태와 app.yaml이 가리키는 자원을 함께 보여 줍니다. 망·데이터 저장소·비밀값은 테넌트의 공유 자원을 이름으로 빌려 씁니다.')}</HelpBox>
      <div className="grid-2">
        <Card title={tr('상태')}>
          <KV
            items={[
              [tr('상태'), <HealthBadge health={a.health} reason={a.reason} />],
              [tr('실행 중 버전'), a.revision],
              [tr('마지막 변경'), <VersionChange tenant={a.tenant} app={a.app} version={a.revision} />],
              [tr('배포 구성'), a.deployment],
              [tr('최근 작업'), a.lastOp ? `${a.lastOp.status} · ${who(a.lastOp.submitter) ?? '—'}${a.lastOp.at ? ` · ${fmtTime(a.lastOp.at)}` : ''}` : '—'],
              [tr('최근 작업 ID'), a.lastOp ? <code>{a.lastOp.id}</code> : '—'],
              [tr('마지막 관측'), a.observedAt ? ago(a.observedAt) : '—'],
              [tr('점유 자원'), a.claims],
            ]}
          />
          {sick && !!why?.waiting.length && (
            <div className="note wa small">
              <b>{tr('지금 기다리는 것')}</b>
              <ul>
                {why.waiting.map((line) => (
                  <li key={line}>{line}</li>
                ))}
              </ul>
            </div>
          )}
          {sick && !!why?.failures.length && (
            <ul className="note er small">
              {why.failures.map((line) => (
                <li key={line}>{failureLine(line)}</li>
              ))}
            </ul>
          )}
          {a.lastOp?.failed && <div className="note er small">{tr('마지막 작업이 실패했습니다. 버전 기록에서 바뀐 점을 확인하세요.')}</div>}
        </Card>
        <Card title={tr('앱 구성 (app.yaml 기준)')}>
          {srcError ? (
            <ErrorBand error={srcError} what={tr('실행 중 app.yaml을 읽지 못했습니다')} />
          ) : !shape ? (
            <span className="small muted">{tr('원문을 읽는 중이거나 해석하지 못했습니다.')}</span>
          ) : (
            <ul className="res-tree">
              {shape.services.map((s) => (
                <li key={s.name}>
                  <b>{s.name}</b> <span className="small muted">×{s.replicas}{s.node ? ` · ${nodeName(s.node)}` : ''}</span>
                  <div className="small">
                    <code title={s.image}>{s.image.replace(/@sha256:(.{8}).*/, '@sha256:$1…')}</code>
                  </div>
                  <div className="row small" style={{ gap: 4 }}>
                    {s.networks.map((n) => (
                      <Badge key={`n-${n}`} tone="tag">
                        {tr('망')}{' '}{n}
                      </Badge>
                    ))}
                    {s.volumes.filter(Boolean).map((n) => (
                      <Badge key={`v-${n}`} tone="tag">
                        {tr('저장소')}{' '}{n}
                      </Badge>
                    ))}
                    {s.secrets.filter(Boolean).map((n) => (
                      <Badge key={`s-${n}`} tone="tag">
                        {tr('비밀값')}{' '}{n}
                      </Badge>
                    ))}
                  </div>
                </li>
              ))}
            </ul>
          )}
        </Card>
      </div>
      <Card title={tr('컨테이너')} actions={<Refresh q={tasks} />}>
        <Load q={tasks}>{(p) => <TaskTable tasks={p.items} showNode showApp={false} />}</Load>
      </Card>
    </>
  );
}

function Edit({ a, current }: { a: AppView; current?: string }) {
  const { canDeploy } = useTenantRole();
  const loc = useLocation();
  const carried = (loc.state as { yaml?: string; from?: string } | null) ?? null;
  const [text, setText] = useState<string>();
  const [step, setStep] = useState<FlowStep>(1);
  const [view, setView] = useState<'yaml' | 'form' | 'graph'>('yaml');
  const value = text ?? carried?.yaml ?? current ?? '';
  const scope = `${a.tenant}/${a.app}`;
  const stored = useStoredDraft<string>('app-edit', carried?.yaml ? undefined : scope);
  const dirty = current !== undefined && value !== current && step < 4;
  const lines = current !== undefined ? changedLines(current, value) : 0;
  const un = useUnsaved({ dirty, what: tr('{app} 앱 편집', { app: a.app }), count: lines, unit: tr('줄'), draft: { kind: 'app-edit', scope, value, rev: a.revision } });
  // 제출하면 초안은 필요 없다
  useEffect(() => {
    if (step === 4) (un.clear(), stored.drop());
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [step]);
  if (current === undefined && !carried?.yaml) return <Empty title={tr('실행 중 app.yaml을 읽는 중입니다')} />;
  return (
    <>
      {un.guard}
      {stored.draft && text === undefined && <DraftBand draft={stored.draft} what={a.app} rev={a.revision} unit={tr('줄')} onResume={() => (setText(stored.draft!.value), stored.drop())} onDiscard={stored.drop} />}
      <HelpBox terms={tr('변경 미리보기 (plan / diff) · 배포 구성 (deployment)')}>
        <b>{tr('이 탭은')}</b> {' '}{tr('실행 중인 app.yaml을 고쳐 새 버전으로 올립니다. 새 앱 배포와 같은 경로(검사 → 변경 미리보기 → 업로드 → 제출)를 탑니다.')}</HelpBox>
      {carried?.from && <div className="note un small">{carried.from}{tr('의 원문으로 시작했습니다.')}</div>}
      {!canDeploy && <div className="note wa small">{tr('이 테넌트에서는 읽기 권한만 있어 검사까지만 할 수 있습니다.')}</div>}
      <div className="row">
        <Segmented
          label={tr('편집 방식')}
          value={view}
          onChange={setView}
          options={[
            ['yaml', 'app.yaml'],
            ['form', tr('폼')],
            ['graph', tr('그래프')],
          ]}
        />
        <span className="grow" />
        {un.badge}
      </div>
      <Steps step={step} />
      {view === 'form' && <AppEditForm tenant={a.tenant} yaml={value} onChange={setText} />}
      {view === 'graph' && <GraphView tenant={a.tenant} yaml={value} onChange={setText} app={{ name: a.app, deployment: a.deployment }} canSave={canDeploy} />}
      <div className="main-side">
        <div className="primary col" style={{ gap: 16 }}>
          <YamlEditor value={value} onChange={setText} />
          {value !== current && current !== undefined && (
            <button type="button" className="btn sm" style={{ alignSelf: 'flex-start' }} onClick={() => setText(current)}>
              {tr('실행 중 원문으로 되돌리기')}</button>
          )}
        </div>
        <div className="aside">
          <DeployFlow tenant={a.tenant} yaml={value} canDeploy={canDeploy} onStep={setStep} deployment={a.deployment} currentVersion={a.revision} gitWarning={!!a.cd} before={current} />
        </div>
      </div>
    </>
  );
}

// ── 휴대폰 버전 기록 (UI-M9 ② ③) ──────────────────────

/** 바뀐 줄과 앞뒤 한 줄만, 사이는 접는다 */
function changedOnly(lines: DiffLine[]) {
  const keep = lines.map((l, i) => l.op !== ' ' || lines[i - 1]?.op === '+' || lines[i - 1]?.op === '-' || lines[i + 1]?.op === '+' || lines[i + 1]?.op === '-');
  const out: (DiffLine | null)[] = [];
  lines.forEach((l, i) => (keep[i] ? out.push(l) : out[out.length - 1] !== null && out.push(null)));
  return out;
}

function MRevisions({ a }: { a: AppView }) {
  const list = usePoll((s) => appRevisions(a.tenant, a.app, s), [a.tenant, a.app], 0, appLive(a.tenant, a.app));
  const [chip, setChip] = useState('');
  const [shown, setShown] = useState(10);
  const [pick, setPick] = useComparePick();
  const [open, setOpen] = useState<{ v: number; with?: number }>();
  const press = useRef<{ t?: number; long?: boolean }>({});
  const all = list.data?.items ?? [];
  const rows = all.filter((r) => !chip || ORIGIN_CHIPS.find(([k]) => k === chip)?.[1](r));
  const view = rows.slice(0, shown);
  // 각 카드의 바뀐 점은 바로 앞 버전 원문과 견줘 만든다
  const prevOf = (v: number) => all.find((r) => r.version < v)?.version;
  const src = useSources(a, [...new Set(view.flatMap((r) => [r.version, prevOf(r.version)].filter((x): x is number => x !== undefined)))]);
  const toggle = (v: number) => setPick((p) => (p.includes(v) ? p.filter((x) => x !== v) : [...p, v].slice(-2)));
  const down = (v: number) => {
    press.current = { t: window.setTimeout(() => ((press.current.long = true), toggle(v), navigator.vibrate?.(20)), 500) };
  };
  const up = () => window.clearTimeout(press.current.t);
  const tap = (v: number) => {
    if (press.current.long) return void (press.current.long = false);
    if (pick.length) return toggle(v);
    setOpen({ v });
  };
  const [lo, hi] = [...pick].sort((x, y) => x - y);
  return (
    <>
      {view.some((r) => src(r.version) === false) && (
        <div className="bn info">
          {tr('원문을 읽지 못했습니다')}{' '}
          <button type="button" className="linkish" onClick={src.retry}>
            {tr('다시 읽기')}
          </button>
        </div>
      )}
      <div className="mchips">
        <button type="button" className={`mchip${chip === '' ? ' on' : ''}`} onClick={() => setChip('')}>
          {tr('전체')}{' '}{all.length}
        </button>
        {ORIGIN_CHIPS.map(([k]) => (
          <button key={k} type="button" className={`mchip${chip === k ? ' on' : ''}`} onClick={() => setChip(chip === k ? '' : k)}>
            {k}
          </button>
        ))}
      </div>
      <Load q={list} what={tr('버전 기록을 읽지 못했습니다')}>
        {() =>
          view.length === 0 ? (
            <span className="muted small">{all.length ? tr('고른 조건에 맞는 버전이 없습니다.') : tr('기록된 버전이 없습니다.')}</span>
          ) : (
            <>
              {view.map((r) => {
                const cur = src(r.version);
                const prev = prevOf(r.version);
                const pv = prev === undefined ? undefined : src(prev);
                const failed = r.status === 'failed';
                const [label, tone]: [string, 'ok' | 'er' | 'pr' | 'un'] =
                  r.version === a.revision ? [tr('실행 중'), 'ok'] : failed ? [tr('실패'), 'er'] : r.status === 'running' || r.status === 'pending' ? [tr('진행 중'), 'pr'] : [tr('이전'), 'un'];
                const on = pick.includes(r.version);
                return (
                  <button
                    key={r.version}
                    type="button"
                    className={`mc${failed ? ' xer' : ''}`}
                    style={{ textAlign: 'left', font: 'inherit', ...(on ? { outline: '2px solid var(--accent)', outlineOffset: -1 } : {}) }}
                    aria-pressed={pick.length ? on : undefined}
                    onPointerDown={() => down(r.version)}
                    onPointerUp={up}
                    onPointerLeave={up}
                    onContextMenu={(e) => e.preventDefault()}
                    onClick={() => tap(r.version)}
                  >
                    <div className="hd">
                      <b>{tr('버전')}{' '}{r.version}</b>
                      <span className="row" style={{ gap: 4 }}>
                        {cur === null && <Badge tone="un">{tr('원문 없음')}</Badge>}
                        <Badge tone={tone}>{label}</Badge>
                      </span>
                    </div>
                    <div className="ln">{cur === null ? tr('원문이 이력 정리로 회수됐습니다') : pv === null ? tr('앞 버전 원문이 없어 바뀐 점을 모릅니다') : cur === false || pv === false ? tr('원문을 읽지 못했습니다') : prev === undefined && list.data?.next ? tr('앞 버전이 이 목록에 없어 바뀐 점을 모릅니다') : cur === undefined || (prev !== undefined && pv === undefined) ? '…' : changeLine(pv, cur)}</div>
                    <div className="ln muted" style={{ fontSize: 12 }}>
                      {dayTime(r.at)} · {whoOf(r)}
                      {originOf(r) === 'user' && r.operation ? ` · ${r.operation}` : ''}
                    </div>
                  </button>
                );
              })}
              {rows.length > shown && (
                <button type="button" className="linkish muted" style={{ fontSize: 12, alignSelf: 'center' }} onClick={() => setShown((n) => n + 10)}>
                  {tr('이전 기록 더 보기')}</button>
              )}
              <span className="muted small" style={{ textAlign: 'center' }}>
                {tr('카드를 길게 눌러 두 버전을 고르면 비교합니다 · 이력 회수 설정은 넓은 화면에서')}</span>
            </>
          )
        }
      </Load>
      {pick.length > 0 && (
        <div className="m-stick">
          <div className="m-stick-note" style={{ color: 'var(--muted)' }}>
            {pick.length === 1 ? tr('버전 {p0}을 골랐습니다. 하나 더 길게 누르세요.', { p0: pick[0] }) : tr('버전 {lo}과 {hi}를 비교합니다.', { lo, hi })}
          </div>
          <div className="mbar" style={{ borderTop: 0 }}>
            <button type="button" className="mbtn fl" onClick={() => setPick([])}>
              {tr('고르기 취소')}</button>
            <button type="button" className="mbtn fl pri" disabled={pick.length < 2} onClick={() => setOpen({ v: hi, with: lo })}>
              {tr('비교')}</button>
          </div>
        </div>
      )}
      {open && (
        <MVersion
          a={a}
          r={all.find((x) => x.version === open.v)}
          version={open.v}
          against={open.with ?? (open.v === a.revision ? prevOf(open.v) : a.revision)}
          onClose={() => (setOpen(undefined), setPick([]))}
        />
      )}
    </>
  );
}

function MVersion({ a, r, version, against, onClose }: { a: AppView; r?: AppRevision; version: number; against?: number; onClose: () => void }) {
  const src = useSources(a, against === undefined ? [version] : [version, against]);
  const [raw, setRaw] = useState(false);
  const cur = src(version);
  const other = against === undefined ? undefined : src(against);
  const revisions = usePoll((s) => appRevisions(a.tenant, a.app, s), [a.tenant, a.app], 0, appLive(a.tenant, a.app)).data;
  const next = revisions?.items.find((x) => x.version === version + 1);
  const result = !r ? '—' : r.status === 'failed' ? tr('실패') : r.status === 'running' || r.status === 'pending' ? tr('진행 중') : version === a.revision ? tr('완료 · 실행 중') : next ? tr('완료 → {p0}에 버전 {version}{p2} 대체', { p0: dayTime(next.at).replace(/^(오늘|어제) /, ''), version: next.version, p2: iGa(String(next.version)) }) : tr('완료');
  // 비교는 옛 버전 → 새 버전 방향
  const [from, to] = against === undefined ? [undefined, cur] : against < version ? [other, cur] : [cur, other];
  const lines = typeof from === 'string' && typeof to === 'string' ? lineDiff(from, to) : undefined;
  const add = lines?.filter((l) => l.op === '+').length ?? 0;
  const del = lines?.filter((l) => l.op === '-').length ?? 0;
  const download = () => {
    if (typeof cur !== 'string') return;
    const url = URL.createObjectURL(new Blob([cur], { type: 'text/yaml' }));
    const el = document.createElement('a');
    el.href = url;
    el.download = `${a.app}-v${version}.yaml`;
    el.click();
    URL.revokeObjectURL(url);
  };
  const tone = !r ? 'un' : r.status === 'failed' ? 'er' : version === a.revision ? 'ok' : 'un';
  return (
    <Drawer
      title={
        <>
          {tr('버전')}{' '}{version}
          <span className="sub">{a.app}</span>
        </>
      }
      onClose={onClose}
    >
      <div className={`mc${r?.status === 'failed' ? ' xer' : ''}`}>
        <div className="hd">
          <b>{tr('버전')}{' '}{version}</b>
          <Badge tone={tone}>{version === a.revision ? tr('실행 중') : r?.status === 'failed' ? tr('실패') : tr('이전')}</Badge>
        </div>
        <dl className="mkv">
          <dt>{tr('올린 시각')}</dt>
          <dd>{r ? (/^(오늘|어제)/.test(dayTime(r.at)) ? `${dayTime(r.at)} (${monthDay(r.at)})` : dayTime(r.at)) : '—'}</dd>
          <dt>{tr('누가')}</dt>
          <dd>{r ? whoOf(r) : '—'}</dd>
          <dt>{tr('결과')}</dt>
          <dd>{result}</dd>
          <dt>{tr('작업 기록')}</dt>
          <dd>{r?.operation ? <Link to={paths.log(a.tenant, r.operation)} className="mono">{r.operation}</Link> : '—'}</dd>
          <dt>{tr('원문 지문')}</dt>
          <dd className="mono">{r?.digest ? `${r.digest.replace(/^(sha256:)?(.{4}).*(.{4})$/, 'sha256:$2…$3')}` : '—'}</dd>
        </dl>
      </div>
      {cur === null ? (
        <div className="bn info">{tr('이 버전의 원문은 이력 정리로 회수돼 비교할 수 없습니다.')}</div>
      ) : cur === false || other === false ? (
        <div className="bn info">
          {tr('원문을 읽지 못했습니다')}{' '}
          <button type="button" className="linkish" onClick={src.retry}>
            {tr('다시 읽기')}
          </button>
        </div>
      ) : (
        <>
          <div className="m-sec">
            <span>{raw ? tr('원문') : against === undefined ? (revisions?.next ? tr('앞 버전 모름') : tr('처음 올린 버전')) : tr('버전 {against}와 비교 · 바뀐 줄만', { against })}</span>
            <button type="button" className="linkish" onClick={() => setRaw(!raw)}>
              {raw ? tr('바뀐 줄만') : tr('원문 보기')}
            </button>
          </div>
          {raw || against === undefined ? (
            typeof cur === 'string' ? (
              <div className="mdif">
                {cur.replace(/\n$/, '').split('\n').map((l, i) => (
                  <div key={i}>{l || ' '}</div>
                ))}
              </div>
            ) : (
              <span className="muted small">{tr('원문을 읽는 중…')}</span>
            )
          ) : other === null ? (
            <div className="bn info">{tr('버전')}{' '}{against}{tr('의 원문이 회수돼 비교할 수 없습니다.')}</div>
          ) : !lines ? (
            <span className="muted small">{tr('원문을 읽는 중…')}</span>
          ) : add + del === 0 ? (
            <span className="muted small">{tr('두 버전의 원문이 같습니다.')}</span>
          ) : (
            <div className="mdif">
              {changedOnly(lines).map((l, i) =>
                l === null ? (
                  <div key={i} className="c">
                    {'  · · ·'}
                  </div>
                ) : (
                  <div key={i} className={l.op === '+' ? 'a' : l.op === '-' ? 'r' : 'c'}>
                    {l.op === ' ' ? ' ' : l.op} {l.text}
                  </div>
                ),
              )}
              <div className="c">
                {'  · · · '}{tr('추가')}{' '}{add}{tr('줄 · 삭제')}{' '}{del}{tr('줄')}</div>
            </div>
          )}
        </>
      )}
      <div className="li">
        <button type="button" disabled={typeof cur !== 'string'} onClick={download}>
          {tr('원문 내려받기')}<span className="r">⇩</span>
        </button>
        <div style={{ color: 'var(--faint)' }}>
          {tr('이 버전으로 되돌리기…')}<span className="r">{tr('넓은 화면에서')}</span>
        </div>
      </div>
    </Drawer>
  );
}
