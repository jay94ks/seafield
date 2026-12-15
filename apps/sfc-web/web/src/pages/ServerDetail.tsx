// SPDX-License-Identifier: Apache-2.0

import { FailureCauses } from '../components/FailureCauses';
import { createContext, useContext, useEffect, useMemo, useState } from 'react';
import { ForwardBlocksNotice } from '../components/forwardBlocks';
import { usePhone } from '../lib/viewport';
import { useMobileTop } from '../mobile/top';
import { ErrorBand } from '../components/states';
import { Link, Navigate, Route, Routes, useNavigate, useParams, useSearchParams } from 'react-router-dom';
import { useV1Path } from '../layout/Scope';
import { buildText, nodeDevices, appPath, containerPath, node as fetchNode, nodeCordonPath, nodeDiagnosticsUrl, nodeDrainStatus, nodeIsolatePath, nodeRemovePlan, nodeRemovePath, nodeDisks, imagePrune, nodeImagePrunePath, nodeImagePrunePlan, nodeStorage, nodeStorageSpace, nodeTasks, nodeFirewall, opsList, tenantList, type StorageProblemCode } from '../api/endpoints';
import { API_MODE, ApiError, noEndpoint } from '../api/client';
import { grantedOn, rootGrants } from '../api/rootGrants';
import { useToast } from '../components/Toast';
import { drainRunning, drainStateText } from '../lib/drain';
import { DemoteDialog, DrainDialog, ForceRemoveDialog, RotateIdentityDialog } from './NodeAdvanced';
import { eulReul, iGa } from '../lib/josa';
import type { NodeView, OpView, StorageRoot, TaskView } from '../api/types';
import { CLUSTER_APP_REASON, CLUSTER_APP_STATE, ClusterAppAddress, ClusterAppImage, clusterAppNote } from '../components/clusterApps';
import { Badge, Card, Field, HelpBox, KV, OpBadge, PageHeader, PhaseBadge, Tile, UsageBar, Hash, type Tone , cpuStealText, CPU_STEAL_TIP} from '../components/ui';
import { HostPathInput } from '../components/HostPathInput';
import { Load } from '../components/states';
import { LevelStrip } from '../components/LevelStrip';
import { Refresh } from '../components/Refresh';
import { Tabs } from '../components/Tabs';
import { NodeShellTab, ShellBadges } from './NodeShell';
import { Dialog } from '../components/Dialog';
import { Menu } from '../components/Menu';
import { DataTable } from '../components/DataTable';
import { MutationError, OpPanel, sendOp, uncertain, useMutation } from '../components/OpPanel';
import { usePoll, DEFAULT_POLL_MS, type Loaded } from '../lib/usePoll';
import { ago, fmtBytes, fmtTime, pct } from '../lib/format';
import { DisksTable } from './Servers';
import { GatewayDialog } from './Ingress';
import { EngineTab } from './NodeEngine';
import { FirewallTab } from './NodeFirewall';
import { DiskGroups, type DiskDlg } from './NodeDisks';
import { AddRootDialog } from './StorageRootAdd';
import { DiskActionDialog } from './DiskActions';
import { GW_NAME, gwCounters, ingress, ingressMissing, listenerList, type Gateway as GatewayKind, type GatewayConf, type IngressNode } from '../api/ingress';
import { ContainerConsole } from '../components/ContainerConsole';
import { useSession, useTenantRole } from '../auth/session';
import { Sheet } from '../mobile/Sheet';
import { M_BADGE, opLine, opTitle } from './Operations';
import { BOOK, bookLive, drainLive, ingressLive, opsLive, serverLive, serverMeasured, serverUsage, tenantsLive } from '../lib/liveTopics';
import { ImageNotes } from '../lib/imageFresh';
import { tr } from '../i18n';
import { RelatedStrip } from '../components/RelatedStrip';
import { nodeRelations } from '../lib/relations';
import { NodeName, nodeName, typedNode } from '../lib/nodeNames';

export function TaskTable({ tasks, showNode = false, showApp = true }: { tasks: TaskView[]; showNode?: boolean; showApp?: boolean }) {
  const session = useSession();
  const [open, setOpen] = useState<TaskView>();
  const canExec = (t: TaskView) => session.user.systemAdmin || session.tenants.some((x) => x.id === t.tenant && x.role === 'manager');
  const tone = (t: TaskView) => (t.observed === 'running' && !t.stale ? 'ok' : t.observed === 'exited' ? 'er' : t.observed === 'restarting' || t.observed === 'starting' ? 'pr' : 'un');
  const label: Record<TaskView['observed'], string> = { running: tr('실행 중'), starting: tr('시작 중'), restarting: tr('재시작 중'), exited: tr('종료됨'), unknown: tr('확인 불가') };
  return (
    <>
    <DataTable
      rows={tasks}
      rowKey={(t) => t.id}
      searchPlaceholder={tr('컨테이너·앱·서비스 찾기')}
      emptyTitle={tr('이 범위에 컨테이너가 없습니다')}
      columns={[
        { key: 'name', header: tr('컨테이너'), value: (t) => `${t.app}-${t.service}-${t.instance}`, render: (t) => (t.standalone ? <code>{t.standalone}</code> : <Link to={containerPath(t.tenant, t.app, t.service, t.instance)} onClick={(e) => e.stopPropagation()}><code>{`${t.app}-${t.service}-${t.instance}`}</code></Link>) },
        ...(showApp
          ? [
              {
                key: 'app',
                header: tr('앱 / 서비스'),
                value: (t: TaskView) => `${t.tenant}/${t.app}/${t.service}`,
                render: (t: TaskView) => (
                  <Link to={appPath(t.tenant, t.app)}>
                    {t.tenant} / {t.app} / {t.service}
                  </Link>
                ),
              },
            ]
          : []),
        ...(showNode ? [{ key: 'node', header: tr('노드'), value: (t: TaskView) => t.node, render: (t: TaskView) => <NodeName id={t.node} /> }] : []),
        {
          key: 'state',
          header: tr('목표 / 실제'),
          value: (t) => t.observed,
          render: (t) => (
            <span className="row" style={{ flexWrap: 'nowrap' }}>
              <span className="muted small">{t.desired === 'running' ? tr('실행') : tr('정지')} →</span>
              <Badge tone={tone(t)}>{t.stale ? tr('확인 불가 (보고 늦음)') : label[t.observed]}</Badge>
            </span>
          ),
        },
        { key: 'health', header: tr('상태 검사'), value: (t) => t.health ?? '', render: (t) => (t.health === 'pass' ? tr('통과') : t.health === 'fail' ? <span style={{ color: 'var(--er)' }}>{tr('실패')}</span> : '—') },
        { key: 'restarts', header: tr('재시작'), value: (t) => t.restarts, render: (t) => tr('{restarts}회{p1}', { restarts: t.restarts, p1: t.exitCode !== undefined ? tr(' · 종료 코드 {exitCode}', { exitCode: t.exitCode }) : '' }) },
        { key: 'gen', header: tr('세대'), value: (t) => t.generation, render: (t) => t.generation },
        { key: 'image', header: tr('이미지'), value: (t) => t.image, render: (t) => (
            <>
              <code title={t.imageDigest ? `${t.image}\n${t.imageDigest}` : t.image}>{t.image.replace(/@sha256:(.{8}).*/, '@sha256:$1…')}</code>
              <ImageNotes x={t} />
            </>
          ) },
        { key: 'obs', header: tr('마지막 보고'), value: (t) => t.observedAt, render: (t) => <span className="muted">{ago(t.observedAt)}</span> },
        { key: 'check', header: tr('마지막 검사'), value: (t) => t.lastCheck ?? '', render: (t) => <span className="muted small">{t.lastCheck ?? '—'}</span> },
        {
          key: 'console',
          header: '',
          render: (t) => (
            <button type="button" className="btn sm" onClick={(e) => (e.stopPropagation(), setOpen(t))} title={tr('로그 따라가기 · 자원 사용 · 프로세스 · 터미널')}>
              {tr('로그 · 터미널')}</button>
          ),
        },
      ]}
    />
    {open && <ContainerConsole task={open} canExec={canExec(open)} onClose={() => setOpen(undefined)} />}
    </>
  );
}

/** 진단 묶음은 sfcd가 만든 tar.gz를 그대로 내려받는다. 웹은 저장하지 않는다 */
function downloadDiagnostics(node: string, toast: (s: string) => void) {
  const a = document.createElement('a');
  a.href = nodeDiagnosticsUrl(node);
  a.download = '';
  document.body.appendChild(a);
  a.click();
  a.remove();
  toast(tr('{node} 진단 묶음을 내려받습니다. 비밀값·개인키는 들어 있지 않습니다.', { node: nodeName(node) }));
}

type LatestDrain = ReturnType<typeof useLatestDrain>;

/**
 * 이 노드의 가장 최근 비우기. 노드 행의 drain.operation(데몬 #341)으로 drain-status를 읽는다. 노드 행에 비우기가 없으면 읽지 않는다.
 * 기록이 없으면(404) null이다. 비우는 중일 때만 노드 보고에 맞춰 다시 읽고, 기록이 없거나 끝났으면 다시 읽지 않는다
 * (노드 보고마다 404를 다시 받지 않게). 노드 행의 비우기가 바뀌거나 이 화면에서 비우기를 보내면 다시 읽는다.
 */
function useLatestDrain(node: string | undefined, operation: string | undefined, rowState: string | undefined) {
  const [follow, setFollow] = useState(true);
  const q = usePoll(
    async (s) => {
      // 노드 행에 비우기가 없으면 기록도 없다(데몬 #341). 404를 되풀이해 받지 않게 묻지 않는다(검수 5회차 #5).
      if (!node || !operation) return null;
      try {
        return await nodeDrainStatus(node, operation, s);
      } catch (e) {
        if (e instanceof ApiError && e.status === 404) return null;
        throw e;
      }
    },
    [node, operation, rowState],
    follow ? 10_000 : 0,
    follow ? drainLive : undefined,
  );
  const running = !!q.data && drainRunning(q.data.state);
  const settled = q.data !== undefined && !running;
  const { setInterval: setPollInterval } = q;
  useEffect(() => {
    setFollow(!settled);
    setPollInterval(settled ? 0 : 10_000);
  }, [settled, setPollInterval]);
  return q;
}

function NodeActions({ node, drain: ds, onDone }: { node: NodeView; drain: LatestDrain; onDone: () => void }) {
  const [act, setAct] = useState<'isolate' | 'restore'>();
  // 창을 연 순간의 노드 revision이 expected
  const [actRev, setActRev] = useState<number>();
  const openAct = (a: 'isolate' | 'restore') => (setActRev(node.revision), setAct(a));
  // 격리·복귀가 진행 중이면 같은 동작을 다시 보내지 않는다
  const busyPhase = node.phase === 'isolating' || node.phase === 'restoring';
  const [dlg, setDlg] = useState<'cordon' | 'uncordon' | 'prune' | 'remove' | 'drain' | 'demote' | 'rotate' | 'force'>();
  const drainState = ds.data?.state ?? node.drain?.state;
  const drainBusy = !!drainState && drainRunning(drainState);
  const toast = useToast();
  const navigate = useNavigate();
  const m = useMutation();
  // 노드 목록 줄 ⋯에서 온 ?act=isolate|drain|remove 는 그 창을 바로 연다
  const [params, setParams] = useSearchParams();
  useEffect(() => {
    const a = params.get('act');
    if (!a) return;
    params.delete('act');
    setParams(params, { replace: true });
    if (a === 'isolate' && node.phase !== 'isolated' && node.phase !== 'isolating' && node.phase !== 'restoring') openAct('isolate');
    else if (a === 'drain' || a === 'remove') setDlg(a);
    // 한 번만
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);
  const close = () => {
    setAct(undefined);
    m.reset();
    onDone();
  };
  const titles = { isolate: tr('{id} 격리', { id: nodeName(node.id) }), restore: tr('{id}{p1} 복귀할까요?', { id: nodeName(node.id), p1: eulReul(node.id) }) };
  const labels = { isolate: tr('격리'), restore: tr('복귀') };
  const body = {
    isolate: tr('{id}{p1} 격리하면 새 작업을 받지 않습니다. 시스템 관리자의 복구 로그인과 조회, 이미 시작한 작업을 마치거나 다른 노드로 넘기는 일만 할 수 있습니다. 실행 중인 컨테이너는 정책에 따라 정리됩니다.', { id: nodeName(node.id), p1: eulReul(node.id) }),
    restore: tr('격리를 풀고 새 배치를 다시 받습니다. 옮겨 간 컨테이너는 되돌아오지 않습니다(다음 배포·재배치 때 고루 놓임).'),
  };
  return (
    <>
      <button type="button" className="btn" onClick={() => openAct('isolate')} disabled={node.phase === 'isolated' || busyPhase} title={node.phase === 'isolated' ? tr('이미 격리됨') : busyPhase ? tr('{p0}입니다. 끝난 뒤 다시 하세요', { p0: PHASE_KO[node.phase] }) : undefined}>
        {tr('격리')}</button>
      <button type="button" className="btn" onClick={() => openAct('restore')} disabled={node.phase !== 'isolated'} title={busyPhase ? tr('{p0}입니다. 끝난 뒤 다시 하세요', { p0: PHASE_KO[node.phase] }) : node.phase !== 'isolated' ? tr('격리된 노드만') : undefined}>
        {tr('복귀')}</button>
      <button type="button" className="btn" onClick={() => setDlg('drain')} disabled={drainBusy} title={drainBusy ? tr('비우는 중 ({p0})', { p0: ds.data ? `${ds.data.moved}/${ds.data.total}` : drainStateText(drainState!) }) : tr('이 노드의 컨테이너를 다른 노드로 옮깁니다')}>
        {tr('비우기 (drain)')}</button>
      <button type="button" className="btn danger" onClick={() => setDlg('remove')}>
        {tr('노드 제거')}</button>
      <Menu
        label={tr('고급')}
        button={tr('고급 ▾')}
        className="btn"
        items={[
          node.cordoned
            ? { label: tr('새 배치 다시 받기…'), onSelect: () => setDlg('uncordon') }
            : { label: tr('새 배치 막기…'), onSelect: () => setDlg('cordon'), disabledReason: node.phase === 'isolated' ? tr('격리된 노드는 이미 새 배치를 받지 않습니다') : undefined },
          { label: tr('이미지 캐시 정리…'), onSelect: () => setDlg('prune') },
          { label: '', sep: true },
          { label: tr('투표 노드에서 내리기…'), onSelect: () => setDlg('demote'), disabledReason: !node.voter ? tr('투표 노드가 아닙니다') : undefined },
          { label: tr('노드 신원 교체…'), onSelect: () => setDlg('rotate') },
          { label: tr('sfcd 진단 묶음 받기'), onSelect: () => downloadDiagnostics(node.id, toast), disabledReason: API_MODE === 'mock' ? tr('목업에는 내려받을 파일이 없습니다') : undefined },
          { label: '', sep: true },
          { label: tr('강제 제거…'), danger: true, onSelect: () => setDlg('force') },
        ]}
      />
      {(dlg === 'cordon' || dlg === 'uncordon') && <CordonDialog node={node} on={dlg === 'cordon'} onClose={() => (setDlg(undefined), onDone())} />}
      {dlg === 'remove' && <RemoveDialog node={node} onClose={() => (setDlg(undefined), onDone())} />}
      {dlg === 'drain' && <DrainDialog node={node} onClose={() => (setDlg(undefined), onDone(), ds.refresh())} />}
      {dlg === 'demote' && <DemoteDialog node={node} onClose={() => (setDlg(undefined), onDone())} />}
      {dlg === 'rotate' && <RotateIdentityDialog node={node} onClose={() => (setDlg(undefined), onDone())} />}
      {dlg === 'force' && <ForceRemoveDialog node={node} onClose={() => setDlg(undefined)} onRemoved={() => navigate('/c/nodes')} />}
      {dlg === 'prune' && <PruneDialog node={node.id} onClose={() => setDlg(undefined)} />}
      {act ? (
        <Dialog
          title={titles[act]}
          onClose={close}
          width={560}
          footer={
            m.op?.state === 'applied' ? (
              <button type="button" className="btn primary" onClick={close}>
                {tr('닫기')}</button>
            ) : (
              <>
                <button type="button" className="btn" onClick={close}>
                  {tr('취소')}</button>
                <button type="button" className={act === 'isolate' ? 'btn danger solid' : 'btn primary'} disabled={m.busy} onClick={() => void sendOp(m, nodeIsolatePath(node.id, act), actRev ? { expected: actRev } : {})}>
                  {m.busy ? tr('보내는 중…') : labels[act]}
                </button>
              </>
            )
          }
        >
          <p>{body[act]}</p>
          {m.error instanceof ApiError && m.error.code === 'unchanged' ? <div className="note small">{act === 'isolate' ? tr('이미 격리된 노드입니다.') : tr('격리된 노드가 아닙니다.')}</div> : <MutationError error={m.error} />}
          {m.op && <OpPanel op={m.op} onChange={(o: OpView) => m.setOp(o)} />}
        </Dialog>
      ) : null}
    </>
  );
}

/** 노드 제거 (remove-node). 미리 보기 remove-plan의 blockers가 있으면 막고, 같은 코드가 op 결과로도 온다 */
function RemoveDialog({ node, onClose }: { node: NodeView; onClose: () => void }) {
  const m = useMutation();
  const navigate = useNavigate();
  const [typed, setTyped] = useState('');
  const [rev] = useState(node.revision);
  const done = m.op?.state === 'applied';
  const unchanged = m.error instanceof ApiError && m.error.code === 'unchanged';
  const send = () => sendOp(m, nodeRemovePath(node.id), rev ? { expected: rev } : {});
  const plan = usePoll((sig) => nodeRemovePlan(node.id, sig), [node.id], 0, serverLive(node.id));
  const p = plan.data;
  // 데이터가 없는 저장 경로(노드가 스스로 등록한 default 포함)는 여기서 바로 비운다.
  // 비우면 노드가 닫힘을 알리고, 닫힌 경로는 제거를 막지 않는다.
  const emptyRoots = (p?.storage ?? []).filter((x) => !x.draining && !x.closed && !x.retained && !(Array.isArray(x.volumes) ? x.volumes.length : Number(x.volumes ?? 0)));
  const [draining, setDraining] = useState(false);
  const [drainErr, setDrainErr] = useState<unknown>();
  const drainEmpty = async () => {
    setDraining(true);
    setDrainErr(undefined);
    try {
      const { api, newOpId } = await import('../api/client');
      for (const r of emptyRoots) {
        await api.post(`/nodes/${encodeURIComponent(node.id)}/storage/${encodeURIComponent(r.id)}/drain`, { opId: newOpId(), expected: r.revision });
      }
    } catch (e) {
      setDrainErr(e);
    } finally {
      setDraining(false);
      plan.refresh();
    }
  };
  return (
    <Dialog
      title={tr('{id}{p1} 클러스터에서 제거할까요?', { id: nodeName(node.id), p1: eulReul(node.id) })}
      width={560}
      onClose={done ? () => navigate('/c/nodes') : onClose}
      footer={
        done ? (
          <button type="button" className="btn primary" onClick={() => navigate('/c/nodes')}>
            {tr('노드 목록으로')}</button>
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              {tr('취소')}</button>
            <button type="button" className="btn danger solid" disabled={m.busy || !typedNode(typed, node.id) || (!!p && !p.removable)} onClick={() => void send()}>
              {m.busy ? tr('보내는 중…') : tr('제거')}
            </button>
          </>
        )
      }
    >
      {plan.error && !noEndpoint(plan.error) ? (
        <ErrorBand error={plan.error} what={tr('제거 계획을 읽지 못했습니다')} onRetry={plan.refresh} />
      ) : !p ? (
        <>
          <p style={{ margin: 0 }}>
            {node.voter ? tr('투표 노드라 제거하면 투표 노드가 한 대 줄고, 견딜 수 있는 장애 수가 줄 수 있습니다. ') : ''}
            {tr('이 노드의 컨테이너와 저장 경로를 먼저 비워야 합니다. 막히는 이유는 작업 결과로 옵니다.')}</p>
          {plan.error ? <div className="note small">{tr('제거 전 미리 보기를 읽지 못했습니다. 막히는 이유는 작업 결과로 확인합니다.')}</div> : <span className="muted">{tr('읽는 중…')}</span>}
        </>
      ) : (
        <>
          <p style={{ margin: 0 }}>
            {p.votersBefore !== p.votersAfter
              ? tr('투표 노드라 제거하면 투표 노드가 {votersBefore}대 → {votersAfter}대가 되고, 견딜 수 있는 장애가 {p2}대 → {faultToleranceAfter}대가 됩니다. ', { votersBefore: p.votersBefore, votersAfter: p.votersAfter, p2: Math.floor((p.votersBefore - 1) / 2), faultToleranceAfter: p.faultToleranceAfter })
              : ''}
            {p.tasks.length || p.storage.some((x) => !x.closed)
              ? tr('이 노드의 {p0}를 먼저 비워야 합니다.', { p0: [p.tasks.length ? tr('컨테이너 {length}개', { length: p.tasks.length }) : '', p.storage.filter((x) => !x.closed).length ? tr('닫히지 않은 저장 경로 {length}개{p1}', { length: p.storage.filter((x) => !x.closed).length, p1: p.storage.some((x) => x.draining && !x.closed) ? tr('(비우는 중 포함)') : '' }) : ''].filter(Boolean).join(tr('와 ')) })
              : tr('이 노드에는 컨테이너와 저장 경로가 없습니다.')}
          </p>
          {emptyRoots.length > 0 && (
            <div className="note wa small">
              {tr('데이터가 없는 저장 경로 {length}개({ids})가 열려 있습니다. 비우면 노드가 닫고, 그 뒤 제거할 수 있습니다.', { length: emptyRoots.length, ids: emptyRoots.map((x) => x.id).join(', ') })}{' '}
              <button type="button" className="btn sm" disabled={draining || m.busy} onClick={() => void drainEmpty()}>
                {draining ? tr('비우는 중…') : tr('빈 저장 경로 비우기')}
              </button>
            </div>
          )}
          {drainErr !== undefined && <MutationError error={drainErr} />}
          {!p.removable && (
            <div className="note er small">
              {tr('지금은 제거할 수 없습니다:')}<ul style={{ margin: '4px 0 0', paddingLeft: 18 }}>
                {p.blockers.map((b) => (
                  <li key={b.code + (b.detail ?? '')}>
                    {REMOVE_WHY[b.code] ?? b.code}
                    {b.detail ? ` (${b.detail})` : ''}
                  </li>
                ))}
              </ul>
            </div>
          )}
        </>
      )}
      <Field label={tr('확인하려면 {id} 을(를) 입력하세요', { id: nodeName(node.id) })}>
        <input className="mono" value={typed} disabled={m.busy || done} onChange={(e) => setTyped(e.target.value.trim())} />
      </Field>
      {unchanged ? <div className="note small">{tr('이미 제거된 노드입니다.')}</div> : <MutationError error={m.error} />}
      {m.op?.errorCode && REMOVE_WHY[m.op.errorCode] && <div className="note wa small">{REMOVE_WHY[m.op.errorCode]}</div>}
      {m.op && <OpPanel op={m.op} onChange={(o: OpView) => m.setOp(o)} />}
    </Dialog>
  );
}
const REMOVE_WHY: Record<string, string> = {
  LAST_VOTER: tr('마지막 투표 노드라 제거할 수 없습니다. 다른 노드를 투표 노드로 올린 뒤 하세요.'),
  QUORUM_LOSS: tr('제거하면 투표 노드 과반을 잃어 제거할 수 없습니다. 투표 노드를 먼저 늘리세요.'),
  SELF_REMOVAL: tr('지금 응답하는 sfcd 서버 자신은 제거할 수 없습니다. 다른 노드에 연결된 웹에서 하세요.'),
  NODE_OPERATION_PENDING: tr('이 노드에 진행 중인 작업이 있습니다. 끝난 뒤 다시 하세요.'),
  FIXED_VOLUME_PRESENT: tr('이 노드에 고정 데이터 저장소가 남아 있습니다. 먼저 옮기거나 지우세요.'),
  NODE_STORAGE_NOT_DRAINED: tr('이 노드의 저장 경로를 아직 비우지 않았습니다. 저장 경로 탭에서 먼저 비우세요.'),
};

/** 막은 사람·시각. 아직 없으면 사유만 */
const cordonWho = (n: NodeView) => [n.cordonedBy, n.cordonedAt && fmtTime(n.cordonedAt)].filter(Boolean).join(' · ');
/** '새 배치 막음' 배지 툴팁: 사유 · 누가 · 언제 */
const IDENTITY_PHASE: Record<string, string> = { preparing: tr('준비 중'), prepared: tr('준비됨'), activated: tr('새 키 사용 중'), installed: tr('끝남') };
/** 신원 교체 단계 (데몬 #380): Preparing → Prepared → Activated → Installed */
const identityText = (phase: string) => IDENTITY_PHASE[phase.toLowerCase()] ?? phase;
export const cordonNote = (n: NodeView) => [n.cordonReason, cordonWho(n)].filter(Boolean).join(' · ') || undefined;

/** 새 배치 제외. 지금 도는 컨테이너는 그대로 두고, 새 컨테이너만 이 노드에 놓지 않는다 */
function CordonDialog({ node, on, onClose }: { node: NodeView; on: boolean; onClose: () => void }) {
  const m = useMutation();
  const [reason, setReason] = useState('');
  // 연 순간의 막기 행 revision이 expected(데몬 #380). 없으면 데몬이 그 값을 쓴다
  const [rev] = useState(node.schedulingRevision);
  const long = [...reason].length > 256;
  const send = () => sendOp(m, nodeCordonPath(node.id, on), { ...(on && reason.trim() ? { reason: reason.trim() } : {}), ...(rev ? { expected: rev } : {}) });
  const done = m.op?.state === 'applied';
  const unchanged = m.error instanceof ApiError && m.error.code === 'unchanged';
  return (
    <Dialog
      title={on ? tr('{id}에 새 배치 막기', { id: nodeName(node.id) }) : tr('{id}{p1} 새 배치를 다시 받게 할까요?', { id: nodeName(node.id), p1: iGa(node.id) })}
      width={560}
      onClose={onClose}
      footer={
        done ? (
          <button type="button" className="btn primary" onClick={onClose}>
            {tr('닫기')}</button>
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              {tr('취소')}</button>
            <button type="button" className="btn primary" disabled={m.busy || long} onClick={() => void send()}>
              {m.busy ? tr('보내는 중…') : on ? tr('새 배치 막기') : tr('다시 받기')}
            </button>
          </>
        )
      }
    >
      <p style={{ margin: 0 }}>
        {on
          ? tr('이미 도는 컨테이너는 그대로 두고, 새 배포·재배치·단독 컨테이너가 이 노드에 놓이지 않게 합니다. 비우기(drain)와 달리 아무것도 옮기지 않습니다.')
          : tr('{p0}{p1}. 이미 다른 노드로 간 컨테이너는 돌아오지 않습니다.', { p0: node.cordonReason ? tr('사유 “{cordonReason}”로 막아 둔 것을 풉니다', { cordonReason: node.cordonReason }) : tr('막아 둔 것을 풉니다'), p1: cordonWho(node) ? `(${cordonWho(node)})` : '' })}
      </p>
      {on ? (
        <Field label={tr('사유')} hint={tr('최대 256자 · 노드 목록과 이 화면 머리에 보입니다')} error={long ? tr('256자를 넘었습니다') : undefined}>
          <input value={reason} disabled={m.busy || done} placeholder={tr('예: 디스크 교체 예정')} onChange={(e) => setReason(e.target.value)} />
        </Field>
      ) : null}
      {unchanged ? <div className="note small">{tr('이미 {a} 노드입니다.', { a: on ? tr('새 배치를 막은') : tr('새 배치를 받는') })}</div> : <MutationError error={m.error} />}
      {m.op && <OpPanel op={m.op} onChange={(o: OpView) => m.setOp(o)} />}
    </Dialog>
  );
}

const PRUNE_STATE: Record<string, string> = { queued: tr('정리 대기'), running: tr('정리 중'), done: tr('정리 끝'), failed: tr('정리 실패') };
const PART_STATE: Record<string, [string, 'ok' | 'er' | 'un']> = { removed: [tr('지움'), 'ok'], 'already-absent': [tr('이미 없음'), 'ok'], failed: [tr('실패'), 'er'], skipped: [tr('건너뜀'), 'un'] };
function prunePart(p?: { state: string; code?: string; error?: string }) {
  if (!p) return <span className="muted">{tr('대기')}</span>;
  const [t, tone] = PART_STATE[p.state] ?? [p.state, 'un'];
  return (
    <span title={p.error}>
      <Badge tone={tone}>{t}</Badge>
      {p.code ? <span className="small muted"> {p.code}</span> : null}
    </span>
  );
}
/** 노드 이미지 캐시 정리. 그 노드의 Task·단독 컨테이너가 안 쓰는 이미지만. 목록이 그새 바뀌면 409 plan-changed */
function PruneDialog({ node, onClose }: { node: string; onClose: () => void }) {
  const q = usePoll((s) => nodeImagePrunePlan(node, s), [node], 0, serverLive(node));
  const m = useMutation();
  // 보여 준 계획 그대로 보낸다
  const [plan, setPlan] = useState<string>();
  const shown = q.data;
  const changed = m.error instanceof ApiError && m.error.code === 'plan-changed';
  const accepted = m.op?.state === 'applied';
  // 접수 뒤 진행은 /image-prunes/op-<opId>에서 읽는다. 끝나면 더 읽지 않는다
  const opId = accepted ? m.op!.id : undefined;
  const [finished, setFinished] = useState(false);
  const pr = usePoll((s) => (opId ? imagePrune(opId, s) : Promise.resolve(undefined)), [opId], 0, opsLive);
  const prState = pr.data?.state;
  const { setInterval: setPrInterval } = pr;
  useEffect(() => {
    if (prState === 'done' || prState === 'failed') setFinished(true);
  }, [prState]);
  // 접수된 뒤 끝날 때까지 2초마다 읽는다
  useEffect(() => setPrInterval(opId && !finished ? 2000 : 0), [opId, finished, setPrInterval]);
  const done = accepted;
  const send = () => {
    // 결과를 모르면 같은 계획으로 다시, 아니면 지금 보이는 계획으로 새 작업
    if (!uncertain(m.error) && !(m.op && ['unknown', 'pending', 'running'].includes(m.op.state))) setPlan(shown!.plan);
    return sendOp(m, nodeImagePrunePath(node), { plan: shown!.plan });
  };
  return (
    <Dialog
      title={tr('{node} 이미지 캐시 정리', { node: nodeName(node) })}
      width={720}
      onClose={onClose}
      footer={
        done ? (
          <button type="button" className="btn primary" onClick={onClose}>
            {tr('닫기')}</button>
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              {tr('취소')}</button>
            <button type="button" className="btn danger solid" disabled={m.busy || !shown || !shown.images.length || (changed && plan === shown.plan)} onClick={() => void send()}>
              {m.busy ? tr('보내는 중…') : shown ? tr('{length}개 지우기 · {p1}', { length: shown.images.length, p1: fmtBytes(shown.bytes) }) : tr('지우기')}
            </button>
          </>
        )
      }
    >
      <p style={{ margin: 0 }}>{tr('이 노드에 받아 둔 이미지 중 어느 컨테이너도 쓰지 않는 것입니다. 지워도 다음 배포 때 다시 받습니다.')}</p>
      {q.error ? (
        <ErrorBand error={q.error} what={tr('정리 계획을 읽지 못했습니다')} onRetry={q.refresh} />
      ) : !shown ? (
        <span className="muted">{tr('읽는 중…')}</span>
      ) : shown.images.length === 0 ? (
        <div className="note ok small">{tr('지울 이미지가 없습니다.')}</div>
      ) : (
        <div className="table-wrap">
          <table className="tbl">
            <thead>
              <tr>
                <th>{tr('이미지')}</th>
                <th>digest</th>
                <th>{tr('크기')}</th>
                {pr.data && <th>{tr('결과')}</th>}
              </tr>
            </thead>
            <tbody>
              {shown.images.map((x) => (
                <tr key={x.digest + x.ref}>
                  <td className="mono small break-any">
                    {x.ref || <span className="muted">{tr('(이름 없음)')}</span>}
                    {(x.aliases?.length ?? 0) > 1 && <span className="muted"> {' '}{tr('외 {a}개 이름', { a: x.aliases!.length - 1 })}</span>}
                  </td>
                  <td className="mono small">{x.digest.replace(/^sha256:/, '').slice(0, 12)}</td>
                  <td>{fmtBytes(x.bytes)}</td>
                  {pr.data && <td>{prunePart(pr.data.parts.find((p) => p.digest === x.digest))}</td>}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {shown && (shown.remaining !== undefined || shown.inUse !== undefined) && (
        <span className="small muted">
          {shown.total !== undefined ? tr('받아 둔 이미지 {total}개 · ', { total: shown.total }) : ''}{tr('쓰는 중이라 남김 {a}개{b}. 크기는 Docker가 알린 값의 합이며 실제로 비는 공간과 다를 수 있습니다.', { a: shown.inUse ?? '—', b: shown.remaining ? tr(' · 한 번에 8개까지라 {remaining}개는 다음 정리로 넘어갑니다', { remaining: shown.remaining }) : '' })}</span>
      )}
      {pr.data && (
        <div className={`note small ${pr.data.state === 'failed' ? 'er' : pr.data.state === 'done' ? 'ok' : 'info'}`}>
          {PRUNE_STATE[pr.data.state] ?? pr.data.state} {' '}{tr('· 지움')}{' '}{pr.data.parts.filter((p) => p.state === 'removed' || p.state === 'already-absent').length}/{pr.data.images.length || shown?.images.length || 0}
          {pr.data.state === 'done' && shown?.remaining ? tr(' · 남은 {remaining}개는 계획을 새로 읽어 다시 정리하세요', { remaining: shown.remaining }) : ''}
        </div>
      )}
      {!!pr.error && !pr.data && <ErrorBand error={pr.error} what={tr('정리 진행을 읽지 못했습니다')} onRetry={pr.refresh} />}
      {changed && (
        <div className="note wa small row between">
          <span>{tr('그사이 이 노드의 이미지가 바뀌었습니다. 새 계획을 읽은 뒤 다시 지우세요.')}</span>
          <button type="button" className="btn sm" onClick={() => void q.refresh()}>
            {tr('새로 읽기')}</button>
        </div>
      )}
      {!changed && <MutationError error={m.error} />}
      {m.op && <OpPanel op={m.op} onChange={(o: OpView) => m.setOp(o)} />}
    </Dialog>
  );
}

/** 휴대폰 노드 개요 (UI-M4 ④): 보기만. 노드를 바꾸는 작업은 넓은 화면에서 */
/** 허브가 한 번 읽은 이 노드의 작업. 개요·컨테이너 탭과 '관련' 줄이 같은 읽기를 쓴다(앱 이벤트마다 두 번 읽지 않도록) */
/** 읽지 않을 때 쓰는 빈 읽기(usePoll은 항상 읽기 함수를 받는다). 값은 쓰는 쪽이 그 경우를 안 쓴다 */
const skipRead = <T,>() => Promise.resolve(undefined as unknown as T);
const HubGateway = createContext<Loaded<Awaited<ReturnType<typeof ingress>>> | undefined>(undefined);
const HubTasks = createContext<Loaded<Awaited<ReturnType<typeof nodeTasks>>> | undefined>(undefined);
function useHubTasks() {
  const q = useContext(HubTasks);
  if (!q) throw new Error('HubTasks provider missing');
  return q;
}

function MServerOverview({ node }: { node: NodeView }) {
  const tasks = useHubTasks();
  const list = tasks.data?.items ?? [];
  const bad = list.filter((t) => t.stale || t.observed !== 'running');
  const byTenant = Object.entries(list.reduce<Record<string, number>>((m, t) => ((m[t.tenant] = (m[t.tenant] ?? 0) + 1), m), {}));
  const gib = (b?: number) => (b === undefined ? '—' : (b / 1024 ** 3).toFixed(1).replace(/\.0$/, ''));
  return (
    <>
      <div className="mc">
        <div className="hd">
          <b>{PHASE_KO[node.phase] ?? node.phase}</b>
          <Badge tone="pr">{node.leader ? tr('리더') : node.voter ? tr('투표 노드') : tr('투표권 없음')}</Badge>
        </div>
        <div className="ln">{tr('마지막 보고')}{' '}{node.observedAt ? ago(node.observedAt) : '—'}</div>
      </div>
      <ForwardBlocksNotice blocks={node.forwardBlocks} />
      <div className="mtiles">
        <div className="mtile">
          <small>CPU</small>
          <b>{node.cpuPercent === undefined ? '—' : `${Math.round(node.cpuPercent)}%`}</b>
          {cpuStealText(node.cpuStealPercent) && <small title={CPU_STEAL_TIP}>{cpuStealText(node.cpuStealPercent)}</small>}
        </div>
        <div className="mtile">
          <small>{tr('메모리')}</small>
          <b>{gib(node.memory?.used)}</b>
          <span>/ {gib(node.memory?.total)} GiB</span>
        </div>
        <div className="mtile">
          <small>{tr('디스크')}</small>
          <b>{gib(node.disk?.used)}</b>
          <span>/ {gib(node.disk?.total)} GiB</span>
        </div>
        <div className="mtile">
          <small>{tr('컨테이너')}</small>
          <b>{node.containers ?? list.length}</b>
          <span>{bad.length ? tr('문제 {length}', { length: bad.length }) : tr('문제 없음')}</span>
        </div>
      </div>
      {bad.length > 0 && (
        <>
          <div className="m-sec">
            <span>{tr('문제 있는 컨테이너')}</span>
          </div>
          <div className="li">
            {bad.map((t) => (
              <Link key={t.id} to={containerPath(t.tenant, t.app, t.service, t.instance)}>
                <Badge tone={t.observed === 'exited' ? 'er' : 'un'}>{t.stale || t.observed === 'unknown' ? tr('확인 불가') : t.observed === 'exited' ? tr('문제') : tr('진행 중')}</Badge>
                <span className="el">
                  {t.app}/{t.service}
                  {t.exitCode !== undefined ? tr(' · 종료 코드 {exitCode}', { exitCode: t.exitCode }) : ''}
                </span>
                <span className="r">›</span>
              </Link>
            ))}
          </div>
        </>
      )}
      {byTenant.length > 0 && (
        <>
          <div className="m-sec">
            <span>{tr('테넌트')}</span>
          </div>
          <div className="li">
            {byTenant.map(([t, c]) => (
              <div key={t}>
                {t}
                <span className="r">{c}</span>
              </div>
            ))}
          </div>
        </>
      )}
      <div className="muted small">{tr('비우기 · 내보내기 · 역할 바꾸기는 넓은 화면에서')}</div>
    </>
  );
}
/** 끝나지 않은 노드 작업의 종류: 수명 주기 단계로 안다 */
const PENDING_KIND: Record<string, string> = { joining: tr('가입 '), isolating: tr('격리 '), restoring: tr('복귀 '), removing: tr('제거 ') };
const PHASE_KO: Record<string, string> = { ready: tr('준비됨'), joining: tr('가입 대기'), isolating: tr('격리 중'), isolated: tr('격리됨'), restoring: tr('복귀 중'), removing: tr('제거 중'), problem: tr('오류'), unknown: tr('확인 불가') };

export function ServerDetailPage() {
  const admin = !!useSession().user.systemAdmin;
  const phone = usePhone();
  return admin || phone ? <FullServerDetail /> : <ShellOnlyDetail />;
}

/** 노드 읽기 권한 없이 노드 셸 권한만 받은 사람: 셸 탭만 (캔버스 NodeShellIx v156) */
function ShellOnlyDetail() {
  const { id = '' } = useParams();
  const base = `/c/nodes/${id}`;
  const onShell = useV1Path().startsWith(`${base}/shell`);
  if (!onShell) return <Navigate to={`${base}/shell`} replace />;
  return (
    <>
      <PageHeader
        crumbs={
          <>
            <Link to="/c/nodes">{tr('노드')}</Link> / <NodeName id={id} />
          </>
        }
        title={nodeName(id)}
        after={<ShellBadges node={id} />}
        ids="UI-1A"
      />
      <Tabs label={tr('노드 상세 탭')} items={[{ to: `${base}/shell`, label: tr('셸') }]} />
      <NodeShellTab node={id} />
    </>
  );
}

function FullServerDetail() {
  const { id = '' } = useParams();
  const n = usePoll((s) => fetchNode(id, s), [id], DEFAULT_POLL_MS, serverMeasured(id));
  const drain = useLatestDrain(n.data?.id, n.data?.drain?.operation, n.data?.drain?.state);
  const base = `/c/nodes/${id}`;
  const phone = usePhone();
  const admin = !!useSession().user.systemAdmin;
  const v1 = useV1Path();
  const onShell = !phone && v1.startsWith(`${base}/shell`);
  const onGatewayTab = v1.startsWith(`${base}/gateway`);
  const onStorage = v1.startsWith(`${base}/storage`) || v1.startsWith(`${base}/disks`);
  // 셸 탭은 '관련' 줄도 작업 목록도 쓰지 않으므로 읽지 않는다. 인그레스는 관리자·휴대폰·게이트웨이 탭이 열렸을 때만 읽는다
  const hubTasks = usePoll((sig) => (onShell ? skipRead<Awaited<ReturnType<typeof nodeTasks>>>() : nodeTasks(id, undefined, sig)), [id, onShell], DEFAULT_POLL_MS, serverLive(id));
  const hubGateway = usePoll((sig) => (onShell || (!admin && !phone && !onGatewayTab) ? skipRead<Awaited<ReturnType<typeof ingress>>>() : ingress({ node: id }, sig)), [id, onShell, admin, phone, onGatewayTab], DEFAULT_POLL_MS, ingressLive());
  const relations = useMemo(() => nodeRelations(id, hubTasks.data?.items, hubGateway.data), [id, hubTasks.data, hubGateway.data]);
  const navigate = useNavigate();
  useMobileTop(
    phone
      ? {
          title: id,
          sub: n.data ? `${n.data.leader ? tr('리더') : n.data.voter ? tr('투표 노드') : tr('투표권 없음')}${n.data.endpoint ? ` · ${n.data.endpoint}` : ''}` : tr('노드'),
          menu: [
            { label: tr('✦ 코디네이터에게 물어보기'), onSelect: () => navigate('/coordinator', { state: { from: base } }) },
            { label: tr('비우기'), wide: true },
            { label: tr('내보내기'), wide: true, danger: true },
          ],
        }
      : undefined,
    [phone, id, n.data?.leader, n.data?.voter, n.data?.endpoint],
  );
  return (
    <>
      <PageHeader
        crumbs={
          <>
            <Link to="/c/nodes">{tr('노드')}</Link> / <NodeName id={id} />
          </>
        }
        title={nodeName(id)}
        after={
          n.data?.cordoned || onShell ? (
            <>
              {n.data?.cordoned && <Badge tone="wa" title={cordonNote(n.data)}>{tr('새 배치 막음')}</Badge>}
              {onShell && <ShellBadges node={id} />}
            </>
          ) : undefined
        }
        ids={onShell ? 'UI-1A' : v1.startsWith(`${base}/firewall`) ? 'UI-1G' : 'UI-12 · UI-14 · UI-15'}
        actions={
          phone ? undefined : <>
            <Refresh q={n} />
            {n.data && <NodeActions node={n.data} drain={drain} onDone={n.refresh} />}
          </>
        }
      />
      {!phone && !onShell && <RelatedStrip relations={relations} />}
      <Tabs
        label={tr('노드 상세 탭')}
        items={[
          { to: base, label: tr('개요') },
          { to: `${base}/containers`, label: tr('컨테이너') },
          { to: `${base}/storage`, label: admin ? tr('디스크 · 저장 경로') : tr('저장 경로'), current: onStorage },
          { to: `${base}/engine`, label: tr('엔진') },
          ...(admin ? [{ to: `${base}/firewall`, label: tr('방화벽') }] : []),
          ...(phone ? [] : [{ to: `${base}/shell`, label: tr('셸') }]),
          { to: `${base}/ops`, label: tr('기록') },
        ]}
      />
      {/* 캔버스 v2 ClusterNodeDetail: 저장 경로와 디스크를 한 탭으로. 안에서 둘을 고른다 */}
      {onStorage && admin && (
        <Tabs
          sub
          label={tr('디스크 · 저장 경로')}
          items={[
            { to: `${base}/storage`, label: tr('저장 경로') },
            { to: `${base}/disks`, label: tr('디스크') },
          ]}
        />
      )}
      {/* 제목 → 탭 → 내용 순서는 모든 화면이 같다. 요약 타일은 탭 아래 */}
      {n.data && !phone && <ServerTiles node={n.data} drain={drain} />}
      {/* 셸은 노드 읽기 권한과 따로다(노드 셸 권한만 있는 사람도 연다) */}
      {onShell ? (
        <NodeShellTab node={id} />
      ) : (
      <HubTasks.Provider value={hubTasks}>
      <HubGateway.Provider value={hubGateway}>
      <Load q={n} what={tr('노드를 불러오지 못했습니다')}>
        {(node) => (
          <Routes>
            <Route index element={phone ? <MServerOverview node={node} /> : <Overview node={node} />} />
            <Route path="containers" element={phone ? <MContainers /> : <Containers node={node} />} />
            <Route path="storage" element={phone ? <MStorage id={id} /> : <Storage id={id} />} />
            <Route path="gateway" element={phone ? <MGateway id={id} /> : <Gateway id={id} />} />
            <Route path="engine" element={<EngineTab node={node} />} />
            {admin && <Route path="disks" element={<DiskTab id={id} />} />}
            {admin && <Route path="firewall" element={<FirewallTab node={id} />} />}
            <Route path="ops" element={phone ? <MServerOps id={id} /> : <NodeOps id={id} />} />
          </Routes>
        )}
      </Load>
      </HubGateway.Provider>
      </HubTasks.Provider>
      )}
    </>
  );
}

const OBSERVE_LIMIT_SEC = 300;

/** 가장 최근 비우기 타일. 기록이 없으면 그리지 않는다 */
function DrainTile({ drain }: { drain: LatestDrain }) {
  const d = drain.data;
  if (!d) return null;
  return <Tile label={tr('비우기')} value={`${drainStateText(d.state)} ${d.moved}/${d.total}`} sub={d.blocked ? tr('그대로 둠 {blocked}', { blocked: d.blocked }) : undefined} />;
}

/** 위쪽 요약 타일 (캔버스 NodeDetail v114): 역할 · 접속 주소 · CPU/메모리 · 마지막 보고, 있으면 비우기 · 노드 신원 교체 */
function ServerTiles({ node, drain }: { node: NodeView; drain: LatestDrain }) {
  const gib = (b: number) => (b / 1024 ** 3).toFixed(1).replace(/\.0$/, '');
  // 응답 없음은 sfcd status(unreachable)를 따르고, 근접만 관측 한도(REQ-53, 오기 전에는 5분)의 절반으로 계산한다
  const limit = node.observeLimitSeconds || OBSERVE_LIMIT_SEC;
  const age = node.observedAt ? (Date.now() - new Date(node.observedAt).getTime()) / 1000 : undefined;
  const late = node.phase === 'unknown' ? 'over' : age !== undefined && age > limit / 2 ? 'near' : undefined;
  return (
    <div className="grid tiles sm">
      <Tile label={tr('역할')} value={node.leader ? tr('투표 노드 · 리더') : node.voter ? tr('투표 노드') : tr('투표권 없음')} />
      <Tile
        label={tr('접속 주소')}
        value={node.endpoint ? <span className="mono">{node.endpoint}</span> : '—'}
        sub={
          node.systemAddress ? (
            <>
              {tr('고정 주소')}{' '}<span className="mono">{node.systemAddress}</span> {' '}{tr('· sfcd가 정함, 망 터널 주소로 씀')}</>
          ) : undefined
        }
      />
      <Tile
        label={tr('CPU / 메모리')}
        value={`${node.cpuPercent === undefined ? '—' : `${Math.round(node.cpuPercent)}%`} · ${node.memory ? `${gib(node.memory.used)}/${gib(node.memory.total)} GiB` : '—'}`}
        sub={cpuStealText(node.cpuStealPercent)}
      />
      <Tile
        label={tr('마지막 보고')}
        value={node.observedAt ? ago(node.observedAt) : '—'}
        tone={late === 'over' ? 'er' : undefined}
        sub={late === 'over' ? tr('응답 없음') : late === 'near' ? <span className="wa-text">{tr('관측 한도 근접')}</span> : undefined}
      />
      <DrainTile drain={drain} />
      {node.identity && <Tile label={tr('노드 신원 교체')} value={identityText(node.identity.phase)} tone={node.identity.failure ? 'er' : undefined} sub={node.identity.failure ?? `${node.identityRotatedAt ? `${fmtTime(node.identityRotatedAt)} · ` : ''}${node.identity.operation}`} />}
    </div>
  );
}

function Overview({ node }: { node: NodeView }) {
  const { tenant, isAdmin } = useTenantRole();
  const scope = isAdmin ? undefined : tenant;
  const disks = usePoll((s) => nodeDisks(node.id, s, scope), [node.id, scope], DEFAULT_POLL_MS, serverUsage(node.id));
  const grants = usePoll((s) => (isAdmin ? rootGrants(s) : Promise.resolve(undefined)), [isAdmin], 0, bookLive(BOOK.rootGrants));
  const granted = grantedOn(grants.data, node.id);
  return (
    <>
      <ForwardBlocksNotice blocks={node.forwardBlocks} />
      <div className="grid-2">
        <Card title={tr('노드 정보')}>
          {/* 역할·접속 주소·마지막 보고는 위 요약 타일에 있어 여기서는 되풀이하지 않는다 */}
          <KV
            items={[
              [
                tr('상태'),
                node.phaseReason ? (
                  <span>
                    <PhaseBadge phase={node.phase} /> <span className="small">{node.phaseReason}</span>
                    {node.failingSince && <span className="small muted"> · {tr('{at}부터 ({ago})', { at: fmtTime(node.failingSince), ago: ago(node.failingSince) })}</span>}
                    {node.failureCauses && (
                      <>
                        <br />
                        <FailureCauses causes={node.failureCauses} max={16} />
                      </>
                    )}
                  </span>
                ) : (
                  <PhaseBadge phase={node.phase} />
                ),
              ],
              [tr('작업 받기'), node.admitsWork === undefined ? '—' : node.admitsWork ? tr('받음') : tr('받지 않음')],
              ...(node.build ? ([[tr('이미지 빌드'), node.build.enabled ? tr('빌드함') : <span><Badge tone={node.build.reason === 'UNKNOWN' ? 'un' : 'wa'}>{node.build.reason === 'UNKNOWN' ? tr('모름') : tr('빌드 안 함')}</Badge> · {buildText(node)}</span>]] as [string, React.ReactNode][]) : []),
              ...(isAdmin
                ? ([
                    [
                      tr('root 컨테이너'),
                      tr('node.yaml {p0} / 관리자 {p1}', { p0: node.rootTenants?.length ? (node.rootTenants[0] === '*' ? tr('모든 테넌트 허용') : tr('허용 {p0}', { p0: node.rootTenants.join(', ') })) : tr('허용 안 함'), p1: granted.length ? tr('허가 {p0}', { p0: granted.join(', ') }) : tr('허가 없음') }),
                    ],
                  ] as [string, React.ReactNode][])
                : node.root
                  ? ([[tr('root 컨테이너'), tr('node.yaml {p0} · 관리자 {p1}{p2}', { p0: node.root.allowed ? tr('허용') : tr('허용 안 함'), p1: node.root.granted ? tr('허가') : tr('허가 없음'), p2: node.root.allowed && node.root.granted ? '' : tr(' (둘 다 있어야 씀)') })]] as [string, React.ReactNode][])
                  : []),
              ...(node.cordoned ? ([[tr('새 배치'), <span><Badge tone="wa">{tr('막음')}</Badge> {' '}{tr('· 사유')}{' '}{node.cordonReason ?? '—'}{cordonWho(node) ? ` · ${cordonWho(node)}` : ''}</span>]] as [string, React.ReactNode][]) : []),
              [tr('노드 키'), node.key ? <Hash value={node.key} /> : '—'],
              [tr('버전'), node.revision ?? '—'],
              ...(node.identity ? ([[tr('노드 신원 교체'), `${identityText(node.identity.phase)} · ${node.identityRotatedAt ? fmtTime(node.identityRotatedAt) : '—'} · ${node.identity.operation}${node.identity.failure ? ` · ${node.identity.failure}` : ''}`]] as [string, React.ReactNode][]) : []),
            ]}
          />
          {node.pendingOperation && (
            <div className="note un small">
              {tr('진행 중인 {a}작업', { a: PENDING_KIND[node.phase] ?? '' })}{' '}<code>{node.pendingOperation}</code>
            </div>
          )}
        </Card>
        <Card title={tr('자원 사용')}>
          <UsageBar label="CPU" used={node.cpuPercent} total={node.cpuPercent === undefined ? undefined : 100} text={node.cpuPercent === undefined ? '—' : `${Math.round(node.cpuPercent)}%`} sub={cpuStealText(node.cpuStealPercent)} subTitle={CPU_STEAL_TIP} />
          <UsageBar label={tr('메모리')} used={node.memory?.used} total={node.memory?.total} text={node.memory ? `${fmtBytes(node.memory.used)} / ${fmtBytes(node.memory.total)}` : '—'} />
          <UsageBar label={tr('디스크')} used={node.disk?.used} total={node.disk?.total} text={node.disk ? `${pct(node.disk.used, node.disk.total)}%` : '—'} />
          {node.containers !== undefined && <span className="small">{tr('컨테이너 {a}개', { a: node.containers })}</span>}
        </Card>
      </div>
      <Card title={tr('디스크')} actions={<Refresh q={disks} />}>
        <Load q={disks}>{(d) => <DisksTable disks={d} />}</Load>
      </Card>
      {isAdmin && <Gateway id={node.id} summary />}
      {isAdmin && (
        <div className="grid-2">
          <ClusterAppsSummary node={node} />
          <FirewallSummary id={node.id} />
        </div>
      )}
    </>
  );
}

/** 개요 › 클러스터 앱 (요약) (캔버스 v2 ClusterNodeDetail). 자세한 표는 컨테이너 탭과 노드 › 클러스터 앱 */
function ClusterAppsSummary({ node }: { node: NodeView }) {
  const apps = node.clusterApps ?? [];
  return (
    <Card title={tr('클러스터 앱 (요약)')}>
      {apps.length === 0 ? (
        <span className="small muted">{tr('이 노드에서 켠 클러스터 앱이 없습니다.')}</span>
      ) : (
        apps.map((a) => {
          const [tone, label] = node.stale ? (['un', tr('확인 불가 (보고 늦음)')] as [Tone, string]) : (CLUSTER_APP_STATE[a.state] ?? (['un', a.state] as [Tone, string]));
          return (
            <span key={a.name} className="row" style={{ gap: 8, flexWrap: 'wrap' }}>
              <b>{a.name}</b>
              <Badge tone={tone}>{label}</Badge>
              <ClusterAppAddress a={a} />
            </span>
          );
        })
      )}
      <div className="else">
        <span className="muted">{tr('켜는 노드는 node.yaml로 정하고 상태는 노드 › 클러스터 앱에서 봅니다')}</span>
        <Link to="/c/nodes/cluster-apps">{tr('노드 › 클러스터 앱 →')}</Link>
      </div>
    </Card>
  );
}

/** 개요 › 방화벽 (요약) (캔버스 v2 ClusterNodeDetail): 클러스터 단계와 이 노드 단계를 한 줄씩 */
function FirewallSummary({ id }: { id: string }) {
  const q = usePoll((s) => nodeFirewall(id, s), [id], DEFAULT_POLL_MS);
  const fw = q.data?.firewall;
  const pol = (p?: string) => (p === 'drop' ? tr('막기') : p === 'return' ? tr('원래 규칙으로 넘김') : p === 'inherit' ? tr('클러스터 값 따름') : '—');
  return (
    <Card title={tr('방화벽 (요약)')}>
      <Load q={q} what={tr('방화벽을 불러오지 못했습니다')}>
        {() =>
          !fw?.managed ? (
            <span className="small muted">{tr('이 노드는 방화벽 제어가 꺼져 있습니다(node.yaml). 켜면 클러스터 기본값과 이 노드 규칙이 걸립니다.')}</span>
          ) : (
            <LevelStrip
              cells={[
                { title: tr('클러스터'), text: tr('기본 정책 {p} · 필수 규칙 {n}', { p: pol(fw.cluster?.policy), n: (fw.cluster?.rules ?? []).filter((r) => r.required).length }) },
                { title: tr('{node} · 여기', { node: nodeName(id) }), text: tr('기본 정책 {p} · 이 노드 규칙 {n} · 원래 규칙 {o}', { p: pol(fw.policy), n: fw.rules.length, o: fw.operator.length }), here: true },
              ]}
            />
          )
        }
      </Load>
      <span className="small muted">
        {tr('방화벽 탭에서 이 노드 단계만 바꿉니다. 클러스터 단계는')} <Link to="/c/settings/policy/firewall">{tr('정책 › 방화벽 기본값')}</Link>.
      </span>
    </Card>
  );
}

function Containers({ node }: { node: NodeView }) {
  const t = useHubTasks();
  const { isAdmin } = useTenantRole();
  return (
    <>
      <HelpBox terms={tr('컨테이너 (Task) · 목표 (Desired) · 실제 상태 (Observed) · 세대 (generation) · 클러스터 앱 (cluster app)')}>
        <b>{tr('이 탭은')}</b> {' '}{tr('이 노드에서 도는 컨테이너를 봅니다. 컨테이너를 직접 시작·정지하지 않습니다. 앱 단위로 바꾸려면 앱 이름을 눌러 배포 화면으로 가세요.')}</HelpBox>
      <Card title={tr('컨테이너')} actions={<Refresh q={t} />}>
        <Load q={t}>{(p) => <TaskTable tasks={p.items} />}</Load>
        <span className="small muted">{tr('컨테이너 목록은 이 노드가 보낸 마지막 관측입니다.')}</span>
      </Card>
      {isAdmin && <ClusterAppsCard node={node} />}
    </>
  );
}

/** 클러스터 앱 (캔버스 NodeDetail v202 #builtin). 보기만: 켜고 끄기는 node.yaml의 cluster_apps가 정한다 */
function ClusterAppsCard({ node }: { node: NodeView }) {
  const apps = node.clusterApps ?? [];
  return (
    <Card
      title={tr('클러스터 앱 (cluster apps)')}
      actions={
        <span className="muted" style={{ fontSize: 12 }}>
          {tr('보기만 · 노드 설정 node.yaml의')}{' '}<span className="mono">cluster_apps</span>{tr('가 정함')}</span>
      }
    >
      {apps.length === 0 ? (
        <span className="small muted">{tr('이 노드에서 켠 클러스터 앱이 없습니다.')}</span>
      ) : (
        <div style={{ overflowX: 'auto' }}>
          <table className="tbl">
            <thead>
              <tr>
                <th>{tr('앱')}</th>
                <th>{tr('클러스터 앱 이미지 (cluster app image)')}</th>
                <th>{tr('상태')}</th>
                <th>{tr('주소')}</th>
                <th>{tr('올리기 · 내리기')}</th>
              </tr>
            </thead>
            <tbody>
              {apps.map((a) => {
                const [tone, label] = node.stale ? (['un', tr('확인 불가 (보고 늦음)')] as [Tone, string]) : CLUSTER_APP_STATE[a.state] ?? (['un', a.state] as [Tone, string]);
                const note = clusterAppNote(a.name);
                return (
                  <tr key={a.name}>
                    <td>
                      <span className="col" style={{ gap: 2 }}>
                        <b>{a.name}</b>
                        {note && <span className="muted" style={{ fontSize: 11 }}>{note}</span>}
                      </span>
                    </td>
                    <td>
                      <ClusterAppImage a={a} />
                    </td>
                    <td>
                      <span className="col" style={{ gap: 2 }}>
                        <Badge tone={tone}>{label}</Badge>
                        {a.restarts > 0 && <span className="muted" style={{ fontSize: 11 }}>{tr('재시작')}{' '}{a.restarts}</span>}
                        {a.reason && a.state !== 'refused' && <span className="wa-text" style={{ fontSize: 11 }}>{CLUSTER_APP_REASON[a.reason] ?? a.reason}</span>}
                      </span>
                    </td>
                    <td style={{ fontSize: 12 }}>
                      {a.state === 'refused' ? (
                        <>
                          {tr('이미')}{' '}{a.runningOn ? <Link to={`/c/nodes/${encodeURIComponent(a.runningOn)}/containers`}>{a.runningOn}</Link> : tr('다른 노드')}{tr('에서 실행 중')}</>
                      ) : a.address || a.ports?.length ? (
                        <ClusterAppAddress a={a} />
                      ) : (
                        '—'
                      )}
                    </td>
                    <td>
                      {a.control === 'node-config' ? (
                        <span className="col" style={{ gap: 2 }}>
                          <span>{tr('node.yaml로만')}</span>
                          <span className="muted" style={{ fontSize: 11 }}>{tr('웹·CLI에서 내리기 · 지우기 · 다시 시작 없음')}</span>
                        </span>
                      ) : (
                        <span className="mono small">{a.control}</span>
                      )}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
      <span className="small muted">
        {tr('클러스터 앱은 sfcd에 들어 있는 클러스터 앱 이미지로 띄우는 클러스터 공용 앱입니다. 같은 앱은 클러스터 전체에서 한 노드에서만 돕니다. 노드의 node.yaml에서 켜도 다른 노드에서 이미 돌고 있으면 거부됩니다. 테넌트에 속하지 않아 배포된 앱 목록, 이미지 목록, 위 컨테이너 표에는 나오지 않습니다. 클러스터 전체는')}{' '}<Link to="/c/nodes/cluster-apps">{tr('노드 › 클러스터 앱')}</Link>{tr('에서 봅니다. 할 수 있는 조작은 앱마다 정한 정책을 따르고, 정책이 허용하지 않는 조작 버튼은 두지 않습니다. 이미지는 sfcd를 새 버전으로 바꿀 때 함께 바뀝니다.')}</span>
    </Card>
  );
}

/** 디스크 탭 (#689): 시스템 관리자만. 포맷·마운트·마운트 풀기·기록 지우기(3단계), 마운트에 '여기에 저장 경로 만들기' → 저장 경로 추가 창(경로 채움) */
function DiskTab({ id }: { id: string }) {
  const dev = usePoll((s) => nodeDevices(id, s), [id], 0, serverLive(id));
  const r = usePoll((s) => nodeStorage(id, s), [id], 0, serverUsage(id));
  const [path, setPath] = useState<string>();
  const [dlg, setDlg] = useState<DiskDlg>();
  const changed = () => {
    r.refresh();
    dev.refresh();
  };
  return (
    <>
      <Load q={dev} what={tr('디스크 목록을 읽지 못했습니다')}>
        {(d) => <DiskGroups dev={d} live={dev.live} refresh={<Refresh q={dev} />} roots={r.data?.items ?? []} onMakeRoot={setPath} onAction={setDlg} />}
      </Load>
      {path !== undefined && <AddRootDialog node={id} dev={dev.data} taken={r.data?.items ?? []} initialMount={path} onClose={() => setPath(undefined)} onDone={changed} onReload={() => dev.refresh()} />}
      {dlg && dev.data && <DiskActionDialog node={id} dlg={dlg} dev={dev.data} roots={r.data?.items ?? []} onClose={() => setDlg(undefined)} onChanged={changed} />}
    </>
  );
}

const STORAGE_PROBLEM: Record<StorageProblemCode, () => string> = {
  'path-missing': () => tr('노드에 그 경로가 없습니다. 디렉터리를 만들거나 디스크가 마운트돼 있는지 확인하세요.'),
  'not-directory': () => tr('그 경로는 디렉터리가 아니라 파일입니다.'),
  symlink: () => tr('경로가 심볼릭 링크를 지납니다. 링크가 아닌 실제 경로로 다시 추가하세요.'),
  'permission-denied': () => tr('sfcd가 그 경로를 읽거나 쓸 권한이 없습니다.'),
  'unsupported-filesystem': () => tr('이 파일 시스템은 디렉터리를 안정되게 알아볼 수 없습니다. ext4 같은 파일 시스템에 두세요.'),
  'identity-changed': () => tr('등록한 디렉터리가 아닙니다. 바뀌었거나 다른 디스크가 다시 마운트됐습니다.'),
  'check-failed': () => tr('노드가 그 경로를 검사하지 못했습니다.'),
};

/** 노드 확인을 기다리는 줄에 노드가 그 경로를 쓰지 못한 이유를 붙인다. 이유는 노드 메모리에만 있어 노드가 다시 켜지면 다음 검사까지 비어 있다 */
function RootProblem({ node, root }: { node: string; root: string }) {
  const q = usePoll((s) => nodeStorageSpace(node, root, s), [node, root], 5_000);
  const p = q.data?.problem;
  if (!p) return <span className="small muted">{tr('오래 이 상태면 노드에 그 경로가 있는지, 마운트돼 있는지 확인하세요.')}</span>;
  const text = STORAGE_PROBLEM[p.code as StorageProblemCode]?.();
  return (
    <span className="small" style={{ color: 'var(--er)' }}>
      {text ?? tr('노드가 그 경로를 쓰지 못합니다 ({code}).', { code: p.code })} <span className="muted">{tr('{t} 검사', { t: fmtTime(new Date(p.at * 1000).toISOString()) })}</span>
    </span>
  );
}

function Storage({ id }: { id: string }) {
  const nav = useNavigate();
  const r = usePoll((s) => nodeStorage(id, s), [id], 0, serverUsage(id));
  const disks = usePoll((s) => nodeDisks(id, s), [id], 0, serverUsage(id));
  const dev = usePoll((s) => nodeDevices(id, s), [id], 0, serverLive(id));
  const [dlg, setDlg] = useState<{ kind: 'add' } | { kind: 'policy' | 'drain' | 'remove'; root: StorageRoot }>();
  const close = () => setDlg(undefined);
  const used = (x: StorageRoot) => disks.data?.find((d) => d.roots.includes(x.name));
  // 비우기·노드 확인은 끝나도 알림이 안 올 수 있다. 기다리는 줄이 있는 동안만 5초마다 다시 읽는다(검수 5회차 #5).
  const waiting = !!r.data?.items.some((x) => (x.draining && !x.closed) || x.attested === false);
  const { setInterval: setRootPoll } = r;
  useEffect(() => setRootPoll(waiting ? 5_000 : 0), [waiting, setRootPoll]);
  const state = (x: StorageRoot) =>
    x.closed ? <Badge tone="un">{tr('비움 · 등록 해제 가능')}</Badge> : x.draining ? <Badge tone="wa">{tr('비우기 중')}</Badge> : x.attested === false ? <Badge tone="wa">{tr('노드 확인 대기')}</Badge> : <Badge tone="ok">{tr('사용 중')}</Badge>;
  return (
    <>
      <HelpBox terms={tr('저장 경로 (node storage root) · 비우기 (drain)')}>
        <b>{tr('이 탭은')}</b> {' '}{tr('이 노드에서 데이터 저장소를 둘 수 있는 경로와 허용 테넌트를 관리합니다. 경로를 더할 때 디스크를 고르면 그 마운트 위치 아래에 하위 경로를 만들고, 미사용 디스크는 포맷·마운트까지 합니다.')}</HelpBox>
      <Card
        title={tr('저장 경로')}
        actions={
          <>
            <Refresh q={r} />
            <button type="button" className="btn primary" onClick={() => setDlg({ kind: 'add' })}>
              {tr('경로 추가')}</button>
          </>
        }
      >
        <Load q={r}>
          {(p) => (
            <DataTable
              rows={p.items}
              rowKey={(x) => x.name}
              pageInfo={p}
              emptyTitle={tr('등록한 저장 경로가 없습니다')}
              columns={[
                {
                  key: 'name',
                  header: 'ID',
                  value: (x) => x.name,
                  render: (x) => (
                    <span className="row" style={{ gap: 6 }}>
                      <b>{x.name}</b>
                      {x.isDefault && <Badge tone="tag">{tr('기본')}</Badge>}
                    </span>
                  ),
                },
                { key: 'path', header: tr('경로'), value: (x) => x.path, render: (x) => <code>{x.path}</code> },
                { key: 'tenants', header: tr('허용 테넌트'), value: (x) => (x.allTenants ? '*' : x.tenants.join(',')), render: (x) => (x.allTenants ? tr('모든 테넌트') : x.tenants.join(', ') || '—') },
                {
                  key: 'use',
                  header: tr('사용'),
                  value: (x) => used(x)?.used ?? 0,
                  render: (x) => {
                    const d = used(x);
                    if (x.draining || x.closed || x.attested === false)
                      return (
                        <span className="col" style={{ gap: 2 }}>
                          <span>{state(x)}</span>
                          <span className="small muted">{capText(x.capacityBytes)}</span>
                          {x.attested === false && !x.draining && !x.closed && <RootProblem node={id} root={x.name} />}
                        </span>
                      );
                    return (
                      <span className="col" style={{ gap: 2 }}>
                        <span>{d ? `${fmtBytes(d.used)} / ${fmtBytes(d.total)}` : '—'}</span>
                        <span className="small muted">
                          {tr('데이터 저장소 {a}개 ·', { a: x.volumes ?? '—' })}{' '}{capText(x.capacityBytes)}
                        </span>
                      </span>
                    );
                  },
                },
                {
                  key: 'menu',
                  header: '',
                  render: (x) => (
                    <Menu
                      label={tr('{name} 작업', { name: x.name })}
                      items={[
                        { label: tr('허용 테넌트·용량 한도 바꾸기'), onSelect: () => setDlg({ kind: 'policy', root: x }), disabledReason: x.draining ? tr('비우는 중인 경로는 바꿀 수 없습니다') : undefined },
                        { label: tr('이 경로의 데이터 저장소 보기'), onSelect: () => nav(`/shared/volumes?q=${encodeURIComponent(`${x.node}/${x.name}`)}`) },
                        { label: '', sep: true },
                        { label: tr('비우기…'), onSelect: () => setDlg({ kind: 'drain', root: x }), disabledReason: x.draining ? tr('이미 비우는 중') : undefined },
                        {
                          label: tr('등록 해제…'),
                          danger: true,
                          hint: tr('비어 있을 때만'),
                          onSelect: () => setDlg({ kind: 'remove', root: x }),
                          disabledReason: !x.draining ? tr('먼저 비우기를 하세요') : !x.closed ? tr('노드가 아직 비움을 확인하지 않았습니다') : x.volumes ? tr('등록된 데이터 저장소 {volumes}개가 남아 있습니다', { volumes: x.volumes }) : undefined,
                        },
                      ]}
                    />
                  ),
                },
              ]}
            />
          )}
        </Load>
        <span className="small muted">{tr('디스크를 고르면 하위 경로를 sfcd가 만듭니다. 직접 마운트한 곳은 ‘경로 직접 적기’로 이미 있는 경로를 적습니다.')}</span>
      </Card>
      {dlg?.kind === 'add' && <AddRootDialog node={id} dev={dev.data} taken={r.data?.items ?? []} onClose={close} onDone={() => (r.refresh(), dev.refresh())} onReload={() => dev.refresh()} />}
      {dlg?.kind === 'policy' && <RootDialog node={id} root={dlg.root} taken={[]} onClose={close} onDone={() => r.refresh()} />}
      {(dlg?.kind === 'drain' || dlg?.kind === 'remove') && <RootStepDialog kind={dlg.kind} root={dlg.root} onClose={close} onDone={() => r.refresh()} />}
    </>
  );
}

const GiB = 1024 ** 3;
/** 저장 경로 용량 한도 글: 0·없음 = 한도 없음 */
export const capText = (b?: number) => (b === undefined ? tr('한도 모름') : b === 0 ? tr('한도 없음') : tr('한도 {p0}', { p0: fmtBytes(b) }));

/**
 * 바뀐 것만 보낸다(#684). 모든 테넌트로 바꾸면 allTenants만, 목록으로 돌아오면 allTenants:false와 새 목록을 addTenants로,
 * 그대로면 더하거나 뺀 테넌트. 용량 한도는 칸을 고쳤을 때만(undefined = 손대지 않음, 0 = 한도 없음).
 * GiB로 반올림해 보여 주므로, 고치지 않은 한도를 다시 보내면 CLI로 정한 바이트 값이 바뀔 수 있다.
 */
export function storagePolicyDelta(root: StorageRoot, next: { tenants: string[]; all: boolean; capacityBytes?: number }) {
  const wasAll = !!root.allTenants;
  const before = new Set(wasAll ? [] : root.tenants);
  const after = new Set(next.all ? [] : next.tenants);
  const add = [...after].filter((t) => !before.has(t)).sort();
  const remove = wasAll ? [] : [...before].filter((t) => !after.has(t)).sort();
  return {
    ...(next.all !== wasAll ? { allTenants: next.all } : {}),
    ...(next.all ? {} : { ...(add.length ? { addTenants: add } : {}), ...(remove.length ? { removeTenants: remove } : {}) }),
    ...(next.capacityBytes !== undefined && next.capacityBytes !== (root.capacityBytes ?? 0) ? { capacityBytes: next.capacityBytes } : {}),
    expected: root.revision,
  };
}

function RootDialog({ node, root, taken, initialPath, onClose, onDone }: { node: string; root?: StorageRoot; taken: StorageRoot[]; initialPath?: string; onClose: () => void; onDone: () => void }) {
  const ts = usePoll((s) => tenantList(s), [], 0, tenantsLive);
  const [rid, setRid] = useState('');
  const [path, setPath] = useState(initialPath ?? '');
  const [all, setAll] = useState(!!root?.allTenants);
  const [tenants, setTenants] = useState<string[]>(root?.allTenants ? [] : (root?.tenants ?? []));
  const [cap, setCap] = useState(root?.capacityBytes ? String(Math.round((root.capacityBytes / GiB) * 100) / 100) : '');
  const [capTouched, setCapTouched] = useState(false);
  const m = useMutation();
  const idErr = !root && !m.op && rid && (!/^[a-z][a-z0-9-]{0,62}$/.test(rid) ? tr('영문 소문자로 시작하고 영문 소문자·숫자·-만 씁니다(63자까지)') : taken.some((x) => x.name === rid) ? tr('이 노드에 같은 ID가 있습니다') : undefined);
  const pathErr = !root && !m.op && path && (!path.startsWith('/') || path === '/' || /(^|\/)\.\.?(\/|$)/.test(path) || path.includes('//') ? tr('/로 시작하는 정리된 절대 경로여야 합니다(/ 자체, .., // 안 됨)') : taken.some((x) => x.path === path.replace(/\/$/, '')) ? tr('이미 등록한 경로입니다') : undefined);
  const capBytes = cap.trim() ? Math.round(Number(cap) * GiB) : 0;
  const capErr = (!root || capTouched) && cap.trim() && !(Number(cap) > 0 && capBytes <= 2 ** 60) ? tr('0보다 큰 GiB 값(비우면 한도 없음)') : undefined;
  const next = { tenants, all, capacityBytes: root && !capTouched ? undefined : capBytes };
  const delta = root ? storagePolicyDelta(root, next) : undefined;
  const changed = !!delta && Object.keys(delta).some((k) => k !== 'expected');
  const ready = !capErr && (root ? changed : rid && path && !idErr && !pathErr);
  const send = () =>
    root
      ? m.run(`/nodes/${encodeURIComponent(node)}/storage/${encodeURIComponent(root.name)}`, storagePolicyDelta(root, next), 'PATCH')
      : m.run(`/nodes/${encodeURIComponent(node)}/storage`, { id: rid, path: path.replace(/\/$/, ''), tenants: all ? [] : [...tenants].sort(), ...(all ? { allTenants: true } : {}), ...(capBytes ? { capacityBytes: capBytes } : {}) });
  return (
    <Dialog
      title={root ? tr('{name} 허용 테넌트·용량 한도', { name: root.name }) : tr('저장 경로 추가 ({node})', { node: nodeName(node) })}
      onClose={onClose}
      width={560}
      footer={
        m.op ? (
          <button type="button" className="btn primary" onClick={onClose}>
            {tr('닫기')}</button>
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              {tr('취소')}</button>
            <button type="button" className="btn primary" disabled={!ready || m.busy} onClick={() => void send().then((op) => op?.state === 'applied' && onDone())}>
              {root ? tr('저장') : tr('추가')}
            </button>
          </>
        )
      }
    >
      {!root && (
        <>
          <Field label="ID" error={idErr}>
            <input className="mono" value={rid} onChange={(e) => setRid(e.target.value.trim())} placeholder="ssd-2" disabled={!!m.op} />
          </Field>
          <Field label={tr('경로 (절대 경로)')} error={pathErr} hint={tr('없는 폴더는 노드가 만듭니다. 폴더 찾아보기로 고르거나 직접 적습니다')} group>
            <HostPathInput node={node} value={path} onChange={setPath} placeholder="/srv/sfc/ssd2" disabled={!!m.op} />
          </Field>
        </>
      )}
      <Field label={tr('허용 테넌트')} group hint={all ? tr('새로 생기는 테넌트도 씁니다') : undefined}>
        <label className="check">
          <input type="checkbox" checked={all} disabled={!!m.op} onChange={(e) => setAll(e.target.checked)} /> {' '}{tr('모든 테넌트')}</label>
        {!all && (
          <span className="row" style={{ gap: 6, flexWrap: 'wrap' }}>
            {(ts.data ?? []).map((t) => (
              <label key={t.id} className={`choice ${tenants.includes(t.id) ? 'on' : ''}`}>
                <input type="checkbox" checked={tenants.includes(t.id)} disabled={!!m.op} onChange={(e) => setTenants(e.target.checked ? [...tenants, t.id] : tenants.filter((x) => x !== t.id))} /> {t.id}
              </label>
            ))}
          </span>
        )}
      </Field>
      <Field label={tr('용량 한도 (GiB, 비우면 제한 없음)')} error={capErr} hint={tr('이 경로에 등록하는 고정 데이터 저장소 용량의 합 상한입니다. 한도가 있으면 용량을 적은 등록만 받습니다.{p0}', { p0: root?.volumes !== undefined ? tr(' 지금 데이터 저장소 {volumes}개', { volumes: root.volumes }) : '' })}>
        <input inputMode="decimal" value={cap} onChange={(e) => (setCap(e.target.value.replace(/[^\d.]/g, '')), setCapTouched(true))} disabled={!!m.op} placeholder={tr('제한 없음')} style={{ width: 160 }} />
      </Field>
      {root?.isDefault && <div className="note info small">{tr('노드가 스스로 등록한 기본 저장 경로입니다. 처음에는 모든 테넌트가 한도 없이 씁니다.')}</div>}
      {!root && <div className="note">{tr('추가하면 노드가 경로(있는지·파일 시스템·남은 공간·다른 경로와 겹침)를 확인합니다. 확인이 끝날 때까지 목록에 ‘노드 확인 대기’로 보입니다.')}</div>}
      {m.op?.state === 'failed' && <div className="note wa small">{tr('클러스터가 받지 않았습니다. 그사이 경로가 바뀌었거나, 용량 한도가 이미 등록된 용량 합보다 작습니다. 목록을 다시 읽은 뒤 해 주세요.')}</div>}
      <MutationError error={m.error} />
      {m.op && <OpPanel op={m.op} onChange={(o: OpView) => (m.setOp(o), o.state === 'applied' && onDone())} />}
    </Dialog>
  );
}

function RootStepDialog({ kind, root, onClose, onDone }: { kind: 'drain' | 'remove'; root: StorageRoot; onClose: () => void; onDone: () => void }) {
  const m = useMutation();
  const [confirm, setConfirm] = useState('');
  const path = `/nodes/${encodeURIComponent(root.node)}/storage/${encodeURIComponent(root.name)}`;
  // 비우기 뒤 노드가 닫힘을 알리면 revision이 한 번 더 오르므로, 지우기 직전에 행을 다시 읽어 그 값을 쓴다.
  const send = async () => {
    if (kind === 'drain') return m.run(`${path}/drain`, { expected: root.revision });
    const fresh = (await nodeStorage(root.node).catch(() => undefined))?.items.find((x) => x.name === root.name);
    return m.run(path, { expected: fresh?.revision ?? root.revision }, 'DELETE');
  };
  return (
    <Dialog
      title={kind === 'drain' ? tr('{name} 비우기', { name: root.name }) : tr('{name} 등록을 해제할까요?', { name: root.name })}
      danger={kind === 'remove'}
      onClose={onClose}
      width={560}
      footer={
        m.op ? (
          <button type="button" className="btn primary" onClick={onClose}>
            {tr('닫기')}</button>
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              {tr('취소')}</button>
            <button type="button" className={`btn ${kind === 'drain' ? 'primary' : 'danger solid'}`} disabled={confirm !== root.name || m.busy} onClick={() => void send().then((op) => op?.state === 'applied' && onDone())}>
              {kind === 'drain' ? tr('비우기 시작') : tr('등록 해제')}
            </button>
          </>
        )
      }
    >
      <p>
        {kind === 'drain'
          ? tr('이 경로에 새 데이터 저장소를 두지 않습니다. 이미 있는 데이터 저장소는 그대로 남으니, 옮기거나 지운 뒤 등록을 해제하세요. 비우기는 되돌릴 수 없습니다.')
          : tr('노드가 비움을 확인한 경로를 목록에서 지웁니다. 디스크의 파일은 지우지 않습니다.')}
      </p>
      <Field label={<>{tr('확인하려면')}{' '}<b className="mono">{root.name}</b>{tr('을(를) 입력하세요')}</>}>
        <input className="mono" value={confirm} onChange={(e) => setConfirm(e.target.value)} disabled={!!m.op} />
      </Field>
      <MutationError error={m.error} />
      {m.op && <OpPanel op={m.op} onChange={(o: OpView) => (m.setOp(o), o.state === 'applied' && onDone())} />}
    </Dialog>
  );
}

/** 인그레스 게이트웨이 (캔버스 NodeDetail 'UI-5A') */
/** summary: 노드 상세 › 개요의 요약 카드(캔버스 v2: 게이트웨이 탭 대신 요약 + 인그레스 링크). 바꾸기는 인그레스에서 */
function Gateway({ id, summary = false }: { id: string; summary?: boolean }) {
  const admin = !!useSession().user.systemAdmin;
  const q = useContext(HubGateway)!;
  const [edit, setEdit] = useState<IngressNode>();
  const x = q.data?.nodes.find((n) => n.node === id);
  const cols = { gridTemplateColumns: '90px minmax(0,1.3fr) minmax(0,1fr) minmax(0,1.2fr) 70px' };
  const row = (kind: GatewayKind, g?: GatewayConf) => (
    <div key={kind} className="gr" style={cols}>
      <span>{GW_NAME[kind]}</span>
      <span className={g ? 'mono' : 'muted'}>{g ? `${g.address} ${g.ports.map((p) => `:${p}`).join(' ')}` : tr('꺼짐')}</span>
      <span>{!g ? <Badge tone="un">{tr('꺼짐')}</Badge> : g.state === 'listening' ? <Badge tone="ok">{tr('정상')}</Badge> : g.state === 'error' ? <Badge tone="er">{tr('오류')}</Badge> : <Badge tone="un">{tr('꺼짐')}</Badge>}</span>
      <span className={g?.listeners.length ? 'mono small' : 'muted'} title={g ? gwCounters(g) || undefined : undefined}>{g ? listenerList(g) || '—' : '—'}</span>
      <span>{g?.rules ?? '—'}</span>
    </div>
  );
  return (
    <Card
      title={summary ? tr('게이트웨이 (요약)') : tr('인그레스 게이트웨이')}
      actions={
        summary ? (
          <Link className="btn sm" to={`/shared/ingress?view=node&pick=${encodeURIComponent(id)}`}>
            {tr('인그레스 › 게이트웨이 →')}
          </Link>
        ) : (
          <button type="button" className="btn" disabled={!admin || !x} title={admin ? undefined : tr('시스템 관리자만 바꿉니다')} onClick={() => x && setEdit(x)}>
            {tr('게이트웨이 설정')}</button>
        )
      }
    >
      {q.error !== undefined && ingressMissing(q.error) ? (
        <p className="small muted">{tr('이 노드의 외부망·로컬망 받는 주소, 수신 주소, 규칙 수를 보여 줍니다. 서버 기능 대기.')}</p>
      ) : (
        <Load q={q} rows={2} what={tr('게이트웨이를 읽지 못했습니다')}>
          {() =>
            !x || !x.module ? (
              <div className="note un small">{tr('이 노드는 인그레스가 꺼져 있습니다(노드 설정 modules.ingress)')}{x?.isolated ? tr(' · 격리됨') : ''}.</div>
            ) : (
              <>
                <div className="gtbl">
                  <div className="gr th" style={cols}>
                    <span>{tr('종류')}</span>
                    <span>{tr('받는 주소')}</span>
                    <span>{tr('상태')}</span>
                    <span>{tr('수신 주소')}</span>
                    <span>{tr('규칙')}</span>
                  </div>
                  {row('external', x.external)}
                  {row('local', x.local)}
                </div>
                <span className="small muted">
                  {tr('주소는 이 노드에 실제로 있는 주소만 고를 수 있고, 함께 쓰는 :443/:80에는 0.0.0.0을 쓸 수 없습니다. 지금 요청 {a}/s · 연결', { a: x.rps.toLocaleString('ko-KR') })}{' '}{x.connections.toLocaleString('ko-KR')} / {x.connectionLimit.toLocaleString('ko-KR')} · <Link to={`/shared/ingress?view=node&pick=${id}`}>{tr('인그레스 화면에서 보기')}</Link>
                </span>
              </>
            )
          }
        </Load>
      )}
      {edit && <GatewayDialog x={edit} onClose={() => setEdit(undefined)} onDone={q.refresh} />}
    </Card>
  );
}

// ── 휴대폰 노드 탭 (UI-M10 ③ ④) ─────────────────────

const M_STATE: Record<string, string> = { all: tr('실제 상태'), running: tr('실행 중'), starting: tr('시작 중'), restarting: tr('재시작 중'), exited: tr('종료됨'), unknown: tr('확인 불가') };
const taskState = (t: TaskView): ['ok' | 'er' | 'wa' | 'pr' | 'un', string] =>
  t.stale || t.observed === 'unknown' ? ['un', tr('확인 불가')] : t.observed === 'running' ? ['ok', tr('실행 중')] : t.observed === 'restarting' ? ['wa', tr('재시작 중')] : t.observed === 'exited' ? ['er', tr('종료됨')] : ['pr', tr('시작 중')];
const checkText = (t: TaskView) =>
  t.health === 'pass' ? tr('통과{p0}', { p0: t.lastCheck ? ` ${isNaN(Date.parse(t.lastCheck)) ? t.lastCheck : ago(t.lastCheck)}` : '' }) : t.health === 'fail' ? tr('실패{p0}', { p0: t.exitCode ? tr(' · 종료 코드 {exitCode}', { exitCode: t.exitCode }) : '' }) : t.health === 'starting' ? tr('검사 시작 중') : tr('검사 없음');

/** 컨테이너 탭: 테넌트 칩 + 실제 상태 시트, 카드를 누르면 컨테이너 상세 */
function MContainers() {
  const t = useHubTasks();
  const nav = useNavigate();
  const [tenant, setTenant] = useState('');
  const [state, setState] = useState('all');
  const [sheet, setSheet] = useState(false);
  const all = t.data?.items ?? [];
  const tenants = [...new Set(all.map((x) => x.tenant))].sort();
  const stateOf = (x: TaskView) => (x.stale ? 'unknown' : x.observed);
  const rows = all.filter((x) => (!tenant || x.tenant === tenant) && (state === 'all' || stateOf(x) === state));
  return (
    <>
      <div className="mchips">
        <button type="button" className={`mchip${tenant === '' ? ' on' : ''}`} onClick={() => setTenant('')}>
          {tr('전체')}</button>
        {tenants.map((x) => (
          <button key={x} type="button" className={`mchip${tenant === x ? ' on' : ''}`} onClick={() => setTenant(tenant === x ? '' : x)}>
            {x}
          </button>
        ))}
        <button type="button" className={`mchip${state !== 'all' ? ' on' : ''}`} onClick={() => setSheet(true)}>
          {M_STATE[state]} ▾
        </button>
      </div>
      <Load q={t} what={tr('컨테이너를 불러오지 못했습니다')}>
        {() =>
          rows.length === 0 ? (
            <span className="muted small">{all.length ? tr('조건에 맞는 컨테이너가 없습니다.') : tr('이 노드에 컨테이너가 없습니다.')}</span>
          ) : (
            <>
              {rows.map((x) => {
                const [tone, label] = taskState(x);
                const bad = x.health === 'fail' || (x.observed === 'restarting' && !x.stale);
                const name = x.standalone ?? `${x.app}-${x.service}-${x.instance}`;
                return (
                  <button
                    key={x.id}
                    type="button"
                    className={`mc${bad ? ' xer' : tone === 'un' ? ' xwa' : ''}`}
                    style={{ textAlign: 'left', font: 'inherit' }}
                    onClick={() => nav(x.standalone ? '/standalone' : containerPath(x.tenant, x.app, x.service, x.instance))}
                  >
                    <div className="hd">
                      <b>{name}</b>
                      <Badge tone={tone}>{label}</Badge>
                    </div>
                    <div className="ln">
                      {x.standalone ? tr('단독 컨테이너') : `${x.app} / ${x.service}`} · {x.tenant}
                      {x.restarts ? tr(' · 재시작 {restarts}', { restarts: x.restarts }) : ''} · {checkText(x)}
                    </div>
                  </button>
                );
              })}
            </>
          )
        }
      </Load>
      {sheet && (
        <Sheet title={tr('실제 상태')} onClose={() => setSheet(false)}>
          <div className="li">
            {Object.entries(M_STATE).map(([k, l]) => (
              <button key={k} type="button" onClick={() => (setState(k), setSheet(false))}>
                {k === 'all' ? tr('전체') : l}
                <span className="r">{state === k ? '✓' : ''}</span>
              </button>
            ))}
          </div>
        </Sheet>
      )}
    </>
  );
}

/** 저장 경로 탭: 경로마다 카드 (ID + 경로, 허용 테넌트 · 사용) */
function MStorage({ id }: { id: string }) {
  const r = usePoll((s) => nodeStorage(id, s), [id], 0, serverUsage(id));
  const disks = usePoll((s) => nodeDisks(id, s), [id], 0, serverUsage(id));
  return (
    <>
      <Load q={r} what={tr('저장 경로를 불러오지 못했습니다')}>
        {(p) =>
          p.items.length === 0 ? (
            <span className="muted small">{tr('등록한 저장 경로가 없습니다.')}</span>
          ) : (
            <>
              {p.items.map((x) => {
                const d = disks.data?.find((k) => k.roots.includes(x.name));
                return (
                  <div key={x.name} className="mc">
                    <div className="hd">
                      <b>{x.name}</b>
                      <span className="muted mono" style={{ fontSize: 12 }}>
                        {x.path}
                      </span>
                    </div>
                    <div className="ln">
                      {x.tenants.join(', ') || tr('허용 테넌트 없음')} · {d ? `${fmtBytes(d.used)} / ${fmtBytes(d.total)}` : tr('사용량 모름')}
                    </div>
                    {(x.draining || x.closed || x.attested === false) && (
                      <div className="ln">
                        {x.closed ? <Badge tone="un">{tr('비움 · 등록 해제 가능')}</Badge> : x.draining ? <Badge tone="wa">{tr('비우기 중')}</Badge> : <Badge tone="wa">{tr('노드 확인 대기')}</Badge>}
                      </div>
                    )}
                    {x.attested === false && !x.draining && !x.closed && (
                      <div className="ln">
                        <RootProblem node={id} root={x.name} />
                      </div>
                    )}
                  </div>
                );
              })}
            </>
          )
        }
      </Load>
      <span className="muted small" style={{ textAlign: 'center' }}>
        {tr('‘경로 추가’ · 허용 테넌트 바꾸기 · 비우기는 넓은 화면에서')}</span>
    </>
  );
}

/** 게이트웨이 탭: 종류별 카드 */
function MGateway({ id }: { id: string }) {
  const q = useContext(HubGateway)!;
  const x = q.data?.nodes.find((n) => n.node === id);
  const card = (kind: GatewayKind, g?: GatewayConf) => (
    <div key={kind} className={`mc${g?.state === 'error' ? ' xer' : ''}`}>
      <div className="hd">
        <b>{GW_NAME[kind]}</b>
        {!g ? <Badge tone="un">{tr('꺼짐')}</Badge> : g.state === 'listening' ? <Badge tone="ok">{tr('정상')}</Badge> : g.state === 'error' ? <Badge tone="er">{tr('오류')}</Badge> : <Badge tone="un">{tr('꺼짐')}</Badge>}
      </div>
      {g && (
        <dl className="mkv">
          <dt>{tr('받는 주소')}</dt>
          <dd>
            <span className="mono">{g.address}</span> {g.ports.map((p) => `:${p}`).join(' ')}
          </dd>
          <dt>{tr('수신 주소')}</dt>
          <dd className="mono">{listenerList(g) || '—'}</dd>
          <dt>{tr('규칙')}</dt>
          <dd>{g.rules}</dd>
        </dl>
      )}
    </div>
  );
  if (q.error !== undefined && ingressMissing(q.error)) return <div className="bn info">{tr('이 노드의 게이트웨이는 서버 기능 대기')}</div>;
  return (
    <Load q={q} what={tr('게이트웨이를 읽지 못했습니다')}>
      {() =>
        !x || !x.module ? (
          <div className="bn info">{tr('이 노드는 인그레스가 꺼져 있습니다(노드 설정 modules.ingress)')}{x?.isolated ? tr(' · 격리됨') : ''}.</div>
        ) : (
          <>
            {card('external', x.external)}
            {card('local', x.local)}
            <span className="muted" style={{ fontSize: 12 }}>
              {tr('지금 요청 {a}/s · 연결', { a: x.rps.toLocaleString('ko-KR') })}{' '}{x.connections.toLocaleString('ko-KR')} / {x.connectionLimit.toLocaleString('ko-KR')}
            </span>
            <div className="li">
              <Link to={`/shared/ingress?view=node&pick=${encodeURIComponent(id)}`}>
                {tr('인그레스 화면에서 보기')}<span className="r">›</span>
              </Link>
            </div>
            <span className="muted small" style={{ textAlign: 'center' }}>
              {tr('‘게이트웨이 설정’은 넓은 화면에서')}</span>
          </>
        )
      }
    </Load>
  );
}

/** 작업 탭: 작업 기록 카드 (UI-M1 ①)와 같은 모양, 이 노드를 대상으로 한 작업만 */
/** 노드 상세 › 기록 (넓은 화면): 이 노드를 대상으로 내가 보낸 작업 */
function NodeOps({ id }: { id: string }) {
  const list = usePoll((s) => opsList(undefined, s), [], DEFAULT_POLL_MS, opsLive);
  const hit = (o: OpView) => o.target === id || o.target.split(/[/ ·:]/).includes(id);
  return (
    <Card title={tr('이 노드 작업 기록')} actions={<Refresh q={list} />}>
      <Load q={list} what={tr('작업 기록을 불러오지 못했습니다')}>
        {(all) => (
          <DataTable
            rows={all.filter(hit)}
            rowKey={(o) => o.id}
            emptyTitle={tr('이 노드를 대상으로 내가 보낸 작업이 없습니다.')}
            columns={[
              { key: 'a', header: tr('작업'), value: (o) => opTitle(o), render: (o) => <span className="mono">{opTitle(o)}</span>, m: 'title' },
              { key: 's', header: tr('상태'), value: (o) => o.state, render: (o) => <OpBadge state={o.state} rollout={o.rollout} /> },
              { key: 't', header: tr('보낸 시각'), value: (o) => o.submittedAt ?? '', render: (o) => fmtTime(o.submittedAt) },
              { key: 'go', header: '', render: (o) => <Link className="btn sm" to={`/system/ops?focus=${encodeURIComponent(o.id)}`}>{tr('보기')}</Link> },
            ]}
          />
        )}
      </Load>
      <span className="small muted">{tr('전체 작업 기록은 기록 메뉴에서 봅니다.')}</span>
    </Card>
  );
}

function MServerOps({ id }: { id: string }) {
  const list = usePoll((s) => opsList(undefined, s), [], DEFAULT_POLL_MS, opsLive);
  const nav = useNavigate();
  const hit = (o: OpView) => o.target === id || o.target.split(/[/ ·:]/).includes(id);
  const rows = (list.data ?? []).filter(hit);
  return (
    <Load q={list} what={tr('작업 기록을 불러오지 못했습니다')}>
      {() =>
        rows.length === 0 ? (
          <span className="muted small">{tr('이 노드를 대상으로 내가 보낸 작업이 없습니다.')}</span>
        ) : (
          <>
            {rows.map((o) => {
              const [tone, label] = M_BADGE[o.state] ?? M_BADGE.unknown;
              return (
                <button key={o.id} type="button" className={`mc${o.state === 'unknown' ? ' xwa' : ''}`} style={{ textAlign: 'left', font: 'inherit' }} onClick={() => nav(`/system/ops?focus=${encodeURIComponent(o.id)}`)}>
                  <div className="hd">
                    <b>{opTitle(o)}</b>
                    <Badge tone={tone}>{label}</Badge>
                  </div>
                  {(o.state === 'failed' || o.state === 'rejected') && o.errorCode && <div className="ln">{o.errorCode}</div>}
                  <div className="ln mono">{opLine(o)}</div>
                </button>
              );
            })}
          </>
        )
      }
    </Load>
  );
}
