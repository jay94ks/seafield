// SPDX-License-Identifier: Apache-2.0

import { NodeName, nodeName } from '../lib/nodeNames';
import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { Link, useNavigate } from 'react-router-dom';
import { enc } from '../api/client';
import { appPath, containerPath, containersAll, networks, standaloneBasePath, standaloneGet, standaloneList, standaloneTask } from '../api/endpoints';
import { Drawer } from '../components/Drawer';
import { HistoryOps } from './HistoryOps';
import type { DContainerRow } from '../api/dto';
import type { StandaloneView } from '../api/types';
import { useAuth, useTenantRole } from '../auth/session';
import { Badge, Card, OpId, HelpBox, PageHeader, Segmented, type Tone } from '../components/ui';
import { Empty, Load } from '../components/states';
import { Dialog, ConfirmDialog } from '../components/Dialog';
import { Menu, type MenuItem } from '../components/Menu';
import { CodeView } from '../components/Code';
import { MutationError, OpPanel, casFailed, useMutation } from '../components/OpPanel';
import { ContainerConsole } from '../components/ContainerConsole';
import { ImageInput, rememberImage } from '../components/ImageField';
import { usePoll } from '../lib/usePoll';
import { fmtTime, hhmmss, middle } from '../lib/format';
import { IMPORT_ITEM_LABEL, RESTART_LABEL, fmtDur, quickShell, standaloneFromYaml, standaloneToYaml, type ImportedFrom, type RestartPolicy } from '../lib/standalone';
import { NoTenant } from './Deploy';
import { usePhone } from '../lib/viewport';
import { ApprovalPrompt } from './VaultApproval';
import { MCards, MWideNote, useReadOnlyTop } from '../mobile/ReadOnly';
import { StandaloneCdCard } from './AppCd';
import { appsLive, networksLive, opsLive, standaloneLive } from '../lib/liveTopics';
import { Pick } from '../components/Selector';
import { NETWORK_KIND, NODE_KIND, idItems, networkItems, useNodeItems } from '../lib/pickSources';
import { tr } from '../i18n';
import { eulReul, iGa } from '../lib/josa';

const NEED = tr('배포 권한 필요');
type Filter = 'all' | 'temp' | 'fixed' | 'ended';

function useTick(ms: number) {
  const [, set] = useState(0);
  useEffect(() => {
    const t = setInterval(() => set((x) => x + 1), ms);
    return () => clearInterval(t);
  }, [ms]);
}
const secLeft = (iso?: string) => (iso ? (Date.parse(iso) - Date.now()) / 1000 : 0);
const graceLeft = (s: StandaloneView) => (s.disconnectedAt && s.graceSeconds !== undefined ? s.graceSeconds - (Date.now() - Date.parse(s.disconnectedAt)) / 1000 : undefined);
const disconnected = (s: StandaloneView) => s.lifetime === 'temp' && s.mode === 'shell' && s.state === 'running' && s.connections === 0 && !!s.disconnectedAt;
const hasIngress = (s: StandaloneView) => /\bingress:/.test(s.yaml);
/** 쉘이 아닌데 TTY도 없는 임시: 터미널로 붙지 않고 출력만 본다 */
const outputOnly = (s: StandaloneView) => s.mode === 'entrypoint' && !/^tty: true$/m.test(s.yaml);

export function LifetimeCell({ s }: { s: StandaloneView }) {
  if (s.lifetime === 'fixed')
    return (
      <span className="row nowrap">
        <Badge tone="ok">{tr('고정')}</Badge> {s.restartPolicy ?? 'on-failure'}
      </span>
    );
  const g = graceLeft(s);
  return (
    <span className="row nowrap">
      <Badge tone="un">{tr('임시')}</Badge> {s.state === 'removed' ? tr('지움') : disconnected(s) && g !== undefined ? tr('유예 {p0}', { p0: fmtDur(Math.max(0, g)) }) : tr('{p0} 남음', { p0: fmtDur(Math.max(0, secLeft(s.expiresAt))) })}
    </span>
  );
}
const modeText = (s: StandaloneView) => (s.mode === 'shell' ? (s.state === 'removed' ? tr('쉘') : s.connections > 0 ? tr('쉘 · 연결 {connections}', { connections: s.connections }) : tr('쉘 · 끊김')) : tr('엔트리포인트'));

export function StateBadge({ s }: { s: StandaloneView }) {
  const [tone, text] = stateOf(s);
  return <Badge tone={tone}>{text}</Badge>;
}
function stateOf(s: StandaloneView): [Tone, string] {
  return (
    s.state === 'removed'
      ? [s.exitCode ? 'er' : 'un', s.exitCode !== undefined ? tr('끝남 · 종료 {exitCode}', { exitCode: s.exitCode }) : tr('끝남')]
      : s.state === 'pending'
        ? ['pr', tr('만드는 중')]
        : s.state === 'starting'
          ? ['pr', tr('시작 중')]
          : s.state === 'restarting'
            ? ['wa', tr('다시 시작 중 · {restarts}회', { restarts: s.restarts })]
            : s.state === 'exited'
              ? [s.exitCode ? 'er' : 'un', tr('멈춤 · 종료 {p0}', { p0: s.exitCode ?? 0 })]
              : s.state === 'unknown'
                ? ['un', s.lifetime === 'fixed' ? tr('노드 없음') : tr('관측 없음')]
                : disconnected(s)
                  ? ['wa', tr('연결 끊김')]
                  : s.lifetime === 'temp' && outputOnly(s)
                    ? ['un', tr('실행 중 · 출력만')]
                    : s.lifetime === 'fixed' && hasIngress(s)
                      ? ['ok', tr('실행 중 · 인그레스')]
                      : s.lifetime === 'fixed'
                        ? ['ok', tr('실행 중 · 재시작 {restarts}', { restarts: s.restarts })]
                        : ['ok', tr('실행 중')]);
}

type Dlg =
  | { kind: 'pin' | 'end' | 'remove' | 'restart' | 'stop' | 'start' | 'yaml' | 'attach'; s: StandaloneView }
  | { kind: 'quick' };

export function StandalonePage() {
  return usePhone() ? <MStandalone /> : <DesktopStandalone />;
}

/** 휴대폰 단독 컨테이너 (UI-M11 ③ 모양): 카드를 누르면 로그만 본다. 만들기·터미널·끝내기는 넓은 화면에서 */
function MStandalone() {
  const { tenant } = useTenantRole();
  const [scope, setScope] = useState<'mine' | 'all'>('mine');
  const [filter, setFilter] = useState<Filter>('all');
  const [logs, setLogs] = useState<StandaloneView>();
  const q = usePoll((sig) => (tenant ? standaloneList(tenant, scope === 'all', sig) : Promise.resolve(undefined)), [tenant, scope], 0, standaloneLive(tenant));
  useTick(15_000);
  useReadOnlyTop(tr('단독 컨테이너'), tenant ? tr('테넌트 {tenant}', { tenant }) : undefined, tr('만들기·터미널·고정·끝내기는 넓은 화면에서'), [tenant]);
  if (!tenant) return <NoTenant />;
  const all = q.data?.items ?? [];
  const live = all.filter((x) => x.state !== 'removed');
  const rows = all.filter((x) => (filter === 'ended' ? x.state === 'removed' : x.state !== 'removed' && (filter === 'all' || x.lifetime === filter)));
  const chips: [Filter, string][] = [
    ['all', tr('전체 {length}', { length: live.length })],
    ['temp', tr('임시')],
    ['fixed', tr('고정')],
    ['ended', tr('끝난 것')],
  ];
  return (
    <>
      <div className="mchips">
        {chips.map(([k, l]) => (
          <button key={k} type="button" className={`mchip${filter === k ? ' on' : ''}`} onClick={() => setFilter(k)}>
            {l}
          </button>
        ))}
        <button type="button" className={`mchip${scope === 'all' ? ' on' : ''}`} onClick={() => setScope(scope === 'all' ? 'mine' : 'all')}>
          {scope === 'all' ? tr('모두의 것') : tr('내 것')}
        </button>
      </div>
      <Load q={q} what={tr('단독 컨테이너를 불러오지 못했습니다')}>
        {() => (
          <MCards
            empty={all.length ? tr('조건에 맞는 컨테이너가 없습니다.') : tr('단독 컨테이너가 없습니다.')}
            items={rows.map((x) => {
              const [tone, text] = stateOf(x);
              const g = graceLeft(x);
              return {
                key: x.name,
                title: x.name,
                badge: [tone, text],
                tone: tone === 'er' ? 'er' : tone === 'wa' ? 'wa' : undefined,
                lines: [
                  <span className="mono" style={{ fontSize: 12 }}>
                    {middle(x.image, 24, 14)}
                  </span>,
                  `${x.node ? nodeName(x.node) : '—'} · ${modeText(x)}`,
                ],
                meta:
                  x.lifetime === 'fixed'
                    ? tr('고정 · {p0}{p1}', { p0: x.restartPolicy ?? 'on-failure', p1: scope === 'all' ? ` · ${x.ownerName}` : '' })
                    : tr('임시 · {p0}{p1}', { p0: x.state === 'removed' ? tr('지움') : disconnected(x) && g !== undefined ? tr('유예 {p0}', { p0: fmtDur(Math.max(0, g)) }) : tr('{p0} 남음', { p0: fmtDur(Math.max(0, secLeft(x.expiresAt))) }), p1: scope === 'all' ? ` · ${x.ownerName}` : '' }),
                onOpen: x.state === 'removed' ? undefined : () => setLogs(x),
              };
            })}
          />
        )}
      </Load>
      <MWideNote>{tr('카드를 누르면 로그를 봅니다')}</MWideNote>
      {logs && <ContainerConsole task={standaloneTask(logs)} canExec={false} initial="logs" onClose={() => setLogs(undefined)} />}
    </>
  );
}

function DesktopStandalone() {
  const { tenant, canDeploy } = useTenantRole();
  const { session } = useAuth();
  const navigate = useNavigate();
  const me = session?.user.id ?? '';
  const isManager = canDeploy;
  const [scope, setScope] = useState<'mine' | 'all'>('mine');
  const [filter, setFilter] = useState<Filter>('all');
  const [find, setFind] = useState('');
  const [selName, setSelName] = useState<string>();
  const [dlg, setDlg] = useState<Dlg>();
  const [console_, setConsole] = useState<{ s: StandaloneView; tab: 'logs' | 'exec' }>();
  const [history, setHistory] = useState<StandaloneView>();
  const q = usePoll((sig) => (tenant ? standaloneList(tenant, scope === 'all', sig) : Promise.resolve(undefined)), [tenant, scope], 0, standaloneLive(tenant));
  const [showAll, setShowAll] = useState(loadShowAll);
  const [reread, setReread] = useState(0);
  const toggleAll = (on: boolean) => (setShowAll(on), saveShowAll(on));
  useTick(15_000);

  const all = q.data?.items ?? [];
  const live = all.filter((s) => s.state !== 'removed');
  const counts = { all: live.length, temp: live.filter((s) => s.lifetime === 'temp').length, fixed: live.filter((s) => s.lifetime === 'fixed').length, ended: all.length - live.length };
  const rows = all.filter((s) => {
    if (filter === 'ended' ? s.state !== 'removed' : s.state === 'removed') return false;
    if (filter === 'temp' && s.lifetime !== 'temp') return false;
    if (filter === 'fixed' && s.lifetime !== 'fixed') return false;
    return !find || `${s.name} ${s.image}`.toLowerCase().includes(find.toLowerCase());
  });
  const sel = all.find((s) => s.name === selName) ?? rows[0];
  const close = () => (setDlg(undefined), q.refresh());

  const openTerminal = (s: StandaloneView) => (s.lifetime === 'temp' && s.owner !== me ? setDlg({ kind: 'attach', s }) : setConsole({ s, tab: 'exec' }));
  const editPath = (s: StandaloneView) => navigate('/standalone/new', { state: { yaml: s.yaml, expected: s.revision, edit: s.name, importedFrom: carryImport(s) } });
  const menuFor = (s: StandaloneView): MenuItem[] => {
    const dis = canDeploy ? undefined : NEED;
    if (s.state === 'removed') return [{ label: tr('정의 YAML 보기'), onSelect: () => setDlg({ kind: 'yaml', s }) }, { label: tr('같은 정의로 다시 실행'), onSelect: () => navigate('/standalone/new', { state: { yaml: s.yaml } }), disabledReason: dis }];
    if (s.lifetime === 'temp')
      return [
        { label: tr('터미널 열기'), onSelect: () => openTerminal(s), disabledReason: dis ?? (outputOnly(s) ? tr('출력만 보는 방식입니다') : undefined) },
        { label: tr('자세히'), onSelect: () => setConsole({ s, tab: 'logs' }) },
        { label: tr('수명 늘리기…'), onSelect: () => setSelName(s.name), disabledReason: dis, hint: tr('요약 카드에서 고릅니다') },
        { label: tr('📌 고정으로 바꾸기…'), onSelect: () => setDlg({ kind: 'pin', s }), disabledReason: dis },
        { label: tr('정의 YAML 보기'), onSelect: () => setDlg({ kind: 'yaml', s }) },
        { label: tr('끝내기…'), danger: true, onSelect: () => setDlg({ kind: 'end', s }), disabledReason: dis },
      ];
    return [
      { label: tr('자세히 (개요·로그·자원·상태 검사·이벤트)'), onSelect: () => setConsole({ s, tab: 'logs' }) },
      { label: tr('터미널 열기 (exec)'), onSelect: () => openTerminal(s), disabledReason: dis ?? (s.state !== 'running' ? tr('실행 중일 때만') : undefined) },
      { label: tr('정의 고치기…'), hint: tr('다시 만듦'), onSelect: () => editPath(s), disabledReason: dis },
      { label: tr('다시 시작'), onSelect: () => setDlg({ kind: 'restart', s }), disabledReason: dis },
      s.state === 'exited' ? { label: tr('시작'), onSelect: () => setDlg({ kind: 'start', s }), disabledReason: dis } : { label: tr('멈추기'), onSelect: () => setDlg({ kind: 'stop', s }), disabledReason: dis },
      { label: tr('지우기…'), danger: true, onSelect: () => setDlg({ kind: 'remove', s }), disabledReason: dis },
    ];
  };

  // 임시 범위는 '모든 컨테이너 보기'에서도 같은 값을 쓴다(all=1)
  const scopeSelect = (
    <select value={scope} onChange={(e) => setScope(e.target.value as 'mine' | 'all')} aria-label={tr('임시 범위')} style={{ width: 'auto' }}>
      <option value="mine">{tr('임시: 내 것만')}</option>
      <option value="all" disabled={!isManager}>
        {tr('테넌트 전체 (관리자)')}</option>
    </select>
  );
  if (!tenant) return <NoTenant />;
  return (
    <>
      <PageHeader
        title={tr('컨테이너')}
        ids="UI-3E"
        actions={
          <>
            <span className="pill">{tr('테넌트')}{' '}{tenant}</span>
            <button type="button" className="btn" title={tr('지금 바로 다시 읽기')} onClick={() => (q.refreshByUser(), setReread((n) => n + 1))}>
              {tr('↻ 새로고침')}</button>
            <button type="button" className="btn" disabled={!canDeploy} title={canDeploy ? undefined : NEED} onClick={() => setDlg({ kind: 'quick' })}>
              {tr('▶ 임시로 바로 쉘')}</button>
            <button type="button" className="btn primary" disabled={!canDeploy} title={canDeploy ? undefined : NEED} onClick={() => navigate('/standalone/new')}>
              {tr('＋ 새로 실행')}</button>
          </>
        }
      />
      <HelpBox terms={tr('단독 컨테이너 (standalone) · 임시 (temp, TTL) · 고정 (fixed) · 고정으로 바꾸기 (pin) · 쉘 (TTY+stdin) · 엔트리포인트 (ENTRYPOINT/CMD)')}>
        <b>{tr('이 화면은')}</b> {' '}{tr('앱으로 묶지 않고 컨테이너 하나를 테넌트에서 바로 띄웁니다. 앱 컨테이너와 똑같이 망·포트·인그레스·데이터 저장소·비밀값·상태 검사·로그·터미널을 쓸 수 있고, 다른 점은 앱 단위가 아니라 컨테이너 하나로 돈다는 것뿐입니다.')}{' '}<b>{tr('임시')}</b>{tr('는 수명이 다하거나 끝내면 지워지고,')}{' '}<b>{tr('고정')}</b>{tr('은 지울 때까지 남아 재시작 정책대로 다시 뜹니다. 임시는 언제든 고정으로 바꿀 수 있습니다.')}</HelpBox>
      <label className="row nowrap" style={{ gap: 6, fontSize: 13 }}>
        <input type="checkbox" checked={showAll} onChange={(e) => toggleAll(e.target.checked)} style={{ width: 'auto', height: 'auto' }} /> {tr('모든 컨테이너 보기')}
        <span className="small muted">{tr('켜면 앱에 속한 컨테이너도 함께 나옵니다')}</span>
      </label>
      {showAll ? (
        <AllContainers tenant={tenant} wide={scope === 'all'} scopeSelect={scopeSelect} reread={reread} standalone={all} menuFor={menuFor} sel={sel?.name} onSelect={setSelName} onOpen={(s) => setConsole({ s, tab: 'logs' })} />
      ) : (
      <Card>
        <div className="row" style={{ gap: 8 }}>
          <Segmented
            label={tr('수명으로 거르기')}
            value={filter}
            onChange={setFilter}
            options={[
              ['all', tr('전체 {all}', { all: counts.all })],
              ['temp', tr('임시 {temp}', { temp: counts.temp })],
              ['fixed', tr('고정 {fixed}', { fixed: counts.fixed })],
              ['ended', counts.ended ? tr('끝남 {ended}', { ended: counts.ended }) : tr('끝남')],
            ]}
          />
          {scopeSelect}
          <input type="search" placeholder={tr('이름·이미지 찾기')} value={find} onChange={(e) => setFind(e.target.value)} style={{ flex: '1 1 200px' }} aria-label={tr('이름·이미지 찾기')} />
          <span className="small muted">{tr('30초마다 ·')}{' '}{q.asOf ? tr('{p0} 기준', { p0: hhmmss(q.asOf) }) : tr('읽는 중')}</span>
        </div>
        <Load q={q}>
          {() =>
            all.length === 0 ? (
              <Empty
                title={tr('이 테넌트에 단독 컨테이너가 없습니다.')}
                action={
                  <span className="row">
                    <button type="button" className="btn" disabled={!canDeploy} title={canDeploy ? undefined : NEED} onClick={() => setDlg({ kind: 'quick' })}>
                      {tr('▶ 임시로 바로 쉘')}</button>
                    <button type="button" className="btn primary" disabled={!canDeploy} title={canDeploy ? undefined : NEED} onClick={() => navigate('/standalone/new')}>
                      {tr('＋ 새로 실행')}</button>
                  </span>
                }
              >
                {tr('임시로 바로 쉘: 망에서 이름 풀기·포트 확인 같은 점검을 바로 합니다. 새로 실행: 앱 없이 작은 서비스를 고정으로 띄웁니다.')}</Empty>
            ) : rows.length === 0 ? (
              <Empty kind="filtered" title={tr('조건에 맞는 단독 컨테이너가 없습니다')} />
            ) : (
              <div className="table-wrap">
                <table className="tbl">
                  <thead>
                    <tr>
                      <th>{tr('이름')}</th>
                      <th>{tr('이미지')}</th>
                      <th>{tr('노드')}</th>
                      <th>{tr('수명')}</th>
                      <th>{tr('방식')}</th>
                      <th>{tr('상태')}</th>
                      <th aria-label={tr('메뉴')} />
                    </tr>
                  </thead>
                  <tbody>
                    {rows.map((s) => (
                      <tr
                        key={s.name + s.state}
                        className={sel?.name === s.name ? 'selected' : undefined}
                        aria-selected={sel?.name === s.name}
                        onClick={() => setSelName(s.name)}
                        onDoubleClick={() => (s.state === 'removed' ? undefined : s.lifetime === 'temp' && canDeploy && !outputOnly(s) ? openTerminal(s) : setConsole({ s, tab: 'logs' }))}
                        style={{ cursor: 'pointer' }}
                      >
                        <td>
                          <button type="button" className="linkish mono" onClick={(e) => (e.stopPropagation(), s.state !== 'removed' && setConsole({ s, tab: 'logs' }))}>
                            <b>{s.name}</b>
                          </button>
                          {s.lifetime === 'temp' && s.owner !== me && <span className="small muted"> · {s.ownerName}</span>}
                        </td>
                        <td className="mono el" style={{ maxWidth: 320 }} title={s.image}>
                          {s.image}
                        </td>
                        <td>{s.node ? <NodeName id={s.node} /> : tr('노드가 고름')}</td>
                        <td>
                          <LifetimeCell s={s} />
                        </td>
                        <td>{modeText(s)}</td>
                        <td>
                          <StateBadge s={s} />
                        </td>
                        <td onClick={(e) => e.stopPropagation()}>
                          <Menu label={tr('{name} 메뉴', { name: s.name })} items={menuFor(s)} />
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )
          }
        </Load>
        <span className="small muted">{tr('어느 앱에도 속하지 않고 테넌트에 속합니다. 앱 목록·앱 내리기와 관계없고, 테넌트 자원 한도에는 잡힙니다. 자동 배포는 고정 컨테이너만 정의 파일의 x-sfc.cd로 켭니다. 끝난 임시는 기록만 1시간 보입니다.')}</span>
      </Card>
      )}
      {sel && (
        <Summary
          s={sel}
          me={me}
          canDeploy={canDeploy}
          onConsole={(tab) => (tab === 'exec' ? openTerminal(sel) : setConsole({ s: sel, tab }))}
          onDialog={(kind) => setDlg({ kind, s: sel })}
          onEdit={() => editPath(sel)}
          onChanged={() => q.refresh()}
          onHistory={() => setHistory(sel)}
        />
      )}
      {sel && sel.lifetime === 'fixed' && sel.cd && sel.state !== 'removed' && <StandaloneCdCard tenant={tenant} name={sel.name} onDone={() => q.refresh()} />}
      {history && (
        <Drawer title={tr('{name} 기록', { name: history.name })} onClose={() => setHistory(undefined)}>
          <HistoryOps base={standaloneBasePath(tenant, history.name)} live={{ match: (r) => standaloneLive(tenant).match(r) || opsLive.match(r) }} />
        </Drawer>
      )}
      {console_ && <ContainerConsole task={standaloneTask(console_.s)} canExec={canDeploy && !outputOnly(console_.s)} initial={console_.tab} onClose={() => (setConsole(undefined), q.refresh())} />}
      {dlg?.kind === 'quick' && <QuickShellDialog tenant={tenant} onClose={close} onOpened={(s) => (close(), setSelName(s.name), setConsole({ s, tab: 'exec' }))} />}
      {dlg && dlg.kind !== 'quick' && dlg.kind === 'pin' && <PinDialog s={dlg.s} onClose={close} onRenamed={setSelName} />}
      {dlg && dlg.kind !== 'quick' && (dlg.kind === 'end' || dlg.kind === 'restart' || dlg.kind === 'stop' || dlg.kind === 'start') && <SimpleOpDialog kind={dlg.kind} s={dlg.s} onClose={close} />}
      {dlg && dlg.kind === 'remove' && <RemoveDialog s={dlg.s} onClose={close} />}
      {dlg && dlg.kind === 'yaml' && <YamlDrawer s={dlg.s} onClose={() => setDlg(undefined)} />}
      {dlg && dlg.kind === 'attach' && (
        <Dialog
          title={tr('{ownerName}의 {name}에 붙을까요?', { ownerName: dlg.s.ownerName, name: dlg.s.name })}
          onClose={() => setDlg(undefined)}
          footer={
            <>
              <button type="button" className="btn" onClick={() => setDlg(undefined)}>
                {tr('취소')}</button>
              <button type="button" className="btn primary" onClick={() => (setConsole({ s: dlg.s, tab: 'exec' }), setDlg(undefined))}>
                {tr('붙기')}</button>
            </>
          }
        >
          <p>
            {tr('테넌트 관리자라 붙을 수 있습니다. 붙으면 {owner}의 화면과 같은 터미널을 봅니다. 작업 기록에 ‘{me}이(가) {owner}의 임시 컨테이너에 붙음’이 남습니다.', { owner: dlg.s.ownerName, me: session?.user.username ?? '' })}</p>
        </Dialog>
      )}
    </>
  );
}

const ALL_KEY = 'sfc.containers.all';
function loadShowAll(): boolean {
  try {
    return localStorage.getItem(ALL_KEY) === '1';
  } catch {
    return false;
  }
}
function saveShowAll(on: boolean) {
  try {
    if (on) localStorage.setItem(ALL_KEY, '1');
    else localStorage.removeItem(ALL_KEY);
  } catch {
    /* 기억하지 못해도 화면은 그대로 */
  }
}

type Kind = '' | 'standalone' | 'app' | 'problem';
const isProblem = (c: DContainerRow) => c.state !== 'running' || c.health === 'unhealthy' || c.restarts > 0;
const minLeft = (sec?: number) => (sec ? Math.max(0, Math.round((sec * 1000 - Date.now()) / 60_000)) : 0);

function RowState({ c }: { c: DContainerRow }) {
  if (c.state === 'running' && c.health === 'unhealthy') return <Badge tone="er">{tr('상태 검사 실패')}</Badge>;
  if (c.state === 'running' && c.restarts > 0) return <Badge tone="wa">{tr('재시작 {n}번', { n: c.restarts })}</Badge>;
  const t: Record<string, [Tone, string]> = {
    running: ['ok', tr('실행 중')],
    starting: ['wa', tr('시작 중')],
    created: ['wa', tr('시작 중')],
    restarting: ['wa', tr('재시작 중')],
    exited: ['er', tr('종료됨')],
    missing: ['er', tr('없음')],
  };
  const [tone, label] = t[c.state] ?? ['un', tr('확인 불가')];
  return <Badge tone={tone}>{label}</Badge>;
}

/** 테넌트 › 컨테이너 · 모든 컨테이너 보기 (캔버스 v2 TenantContainersAll) */
function AllContainers({ tenant, wide, scopeSelect, reread, standalone, menuFor, sel, onSelect, onOpen }: { tenant: string; wide: boolean; scopeSelect: ReactNode; reread: number; standalone: StandaloneView[]; menuFor: (s: StandaloneView) => MenuItem[]; sel?: string; onSelect: (name: string) => void; onOpen: (s: StandaloneView) => void }) {
  const navigate = useNavigate();
  const q = usePoll((sig) => containersAll(tenant, wide, sig), [tenant, wide, reread], 0, { match: (r) => appsLive(tenant).match(r) || standaloneLive(tenant).match(r) });
  const [kind, setKind] = useState<Kind>('');
  const [app, setApp] = useState('');
  const [find, setFind] = useState('');
  const items = q.data?.items ?? [];
  // 앱 작업의 name은 instance라 컨테이너 상세처럼 서비스-instance로 보인다
  const label = (c: DContainerRow) => (c.kind === 'app' ? `${c.service ?? ''}-${c.name}` : c.name);
  const apps = [...new Set(items.filter((c) => c.kind === 'app').map((c) => c.app ?? ''))].filter(Boolean).sort();
  const inApp = items.filter((c) => !app || c.app === app);
  const count = { all: inApp.length, standalone: inApp.filter((c) => c.kind !== 'app').length, app: inApp.filter((c) => c.kind === 'app').length, problem: inApp.filter(isProblem).length };
  const f = find.trim().toLowerCase();
  const rows = inApp.filter((c) => {
    if (kind === 'standalone' && c.kind === 'app') return false;
    if (kind === 'app' && c.kind !== 'app') return false;
    if (kind === 'problem' && !isProblem(c)) return false;
    return !f || `${label(c)} ${c.image} ${c.node} ${nodeName(c.node)} ${c.app ?? ''} ${c.service ?? ''}`.toLowerCase().includes(f);
  });
  const saOf = (c: DContainerRow) => (c.kind === 'app' ? undefined : standalone.find((s) => s.name === c.name && s.state !== 'removed'));
  const detail = (c: DContainerRow) => containerPath(tenant, c.app ?? '', c.service ?? '', c.name);
  const appMenu = (c: DContainerRow): MenuItem[] => [
    { label: tr('자세히 (컨테이너 상세)'), onSelect: () => navigate(detail(c)) },
    { label: tr('로그'), onSelect: () => navigate(`${detail(c)}/logs`) },
    { label: tr('터미널 열기'), onSelect: () => navigate(`${detail(c)}/exec`), disabledReason: c.state !== 'running' ? tr('실행 중일 때만') : undefined },
    { label: tr('다시 시작…'), onSelect: () => navigate(detail(c), { state: { restart: true } }) },
    { label: tr('앱으로 가기'), onSelect: () => navigate(appPath(tenant, c.app ?? '')) },
  ];
  const open = (c: DContainerRow) => {
    if (c.kind === 'app') return navigate(detail(c));
    const s = saOf(c);
    if (s) onSelect(s.name);
  };
  const chip = (k: Kind, label: string) => (
    <button key={k || 'all'} type="button" className={`chip${kind === k ? ' on' : ''}`} aria-pressed={kind === k} onClick={() => setKind(k)}>
      {label}
    </button>
  );
  return (
    <>
      <div className="row" style={{ gap: 8, flexWrap: 'wrap' }}>
        <input type="search" placeholder={tr('찾기 (이름 · 이미지 · 노드 · 앱)')} value={find} onChange={(e) => setFind(e.target.value)} style={{ flex: '1 1 220px', maxWidth: 320 }} aria-label={tr('찾기 (이름 · 이미지 · 노드 · 앱)')} />
        {chip('', tr('전체 {n}', { n: count.all }))}
        {chip('standalone', tr('단독 {n}', { n: count.standalone }))}
        {chip('app', tr('앱 {n}', { n: count.app }))}
        {chip('problem', tr('문제 있음 {n}', { n: count.problem }))}
        <select value={app} onChange={(e) => setApp(e.target.value)} aria-label={tr('앱으로 거르기')} style={{ width: 'auto' }}>
          <option value="">{tr('앱: 전체')}</option>
          {apps.map((a) => (
            <option key={a} value={a}>
              {a}
            </option>
          ))}
        </select>
        {scopeSelect}
        <span className="small muted">{q.asOf ? tr('{p0} 기준', { p0: hhmmss(q.asOf) }) : tr('읽는 중')}</span>
      </div>
      <Card title={tr('컨테이너 ({n})', { n: rows.length })}>
        <Load q={q}>
          {(v) =>
            v.items.length === 0 ? (
              <Empty title={tr('이 테넌트에 컨테이너가 없습니다.')} />
            ) : rows.length === 0 ? (
              <Empty kind="filtered" title={tr('조건에 맞는 컨테이너가 없습니다')} />
            ) : (
              <div className="table-wrap">
                <table className="tbl">
                  <thead>
                    <tr>
                      <th>{tr('이름')}</th>
                      <th>{tr('소속')}</th>
                      <th>{tr('이미지')}</th>
                      <th>{tr('노드')}</th>
                      <th>{tr('상태')}</th>
                      <th>{tr('인그레스')}</th>
                      <th aria-label={tr('메뉴')} />
                    </tr>
                  </thead>
                  <tbody>
                    {rows.map((c) => {
                      const s = saOf(c);
                      const key = `${c.kind}/${c.app ?? ''}/${c.service ?? ''}/${c.name}`;
                      const selected = c.kind !== 'app' && sel === c.name;
                      return (
                        <tr key={key} className={selected ? 'selected' : undefined} aria-selected={selected || undefined} onClick={() => open(c)} onDoubleClick={() => s && onOpen(s)} style={{ cursor: 'pointer' }}>
                          <td>
                            {c.kind === 'app' ? (
                              <Link to={detail(c)} className="mono" onClick={(e) => e.stopPropagation()}>
                                <b>{label(c)}</b>
                              </Link>
                            ) : (
                              <button type="button" className="linkish mono" onClick={(e) => (e.stopPropagation(), s && onOpen(s))}>
                                <b>{c.name}</b>
                              </button>
                            )}
                          </td>
                          <td>
                            {c.kind === 'app' ? (
                              <Link to={appPath(tenant, c.app ?? '')} className="own app" onClick={(e) => e.stopPropagation()}>
                                {tr('앱 {app} · {service}', { app: c.app ?? '', service: c.service ?? '' })}
                              </Link>
                            ) : c.kind === 'standalone-temp' ? (
                              <span className="own temp">{tr('단독 · 임시 {n}분', { n: minLeft(c.expiresAt) })}</span>
                            ) : (
                              <span className="own">{tr('단독 · 고정')}</span>
                            )}
                          </td>
                          <td className="mono el" style={{ maxWidth: 300 }} title={c.image}>
                            {c.image}
                          </td>
                          <td>{c.node ? <NodeName id={c.node} /> : '—'}</td>
                          <td>
                            <RowState c={c} />
                          </td>
                          <td>{c.routes ? (c.kind === 'app' ? tr('앱 경로 {n}', { n: c.routes }) : tr('인그레스 {n}', { n: c.routes })) : '—'}</td>
                          <td onClick={(e) => e.stopPropagation()}>
                            {c.kind === 'app' ? <Menu label={tr('{name} 메뉴', { name: label(c) })} items={appMenu(c)} /> : s ? <Menu label={tr('{name} 메뉴', { name: c.name })} items={menuFor(s)} /> : null}
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            )
          }
        </Load>
        {q.data?.truncated && <span className="small muted">{tr('컨테이너가 많아 앞쪽 일부만 보입니다. 앱이나 찾기로 좁혀 주세요.')}</span>}
        <span className="small muted">{tr('앱 컨테이너 줄을 누르면 컨테이너 상세(앱 안)가 열리고, 소속을 누르면 앱 상세로 갑니다. 앱 컨테이너는 앱 정의가 정하므로 고치거나 지우려면 앱 상세 › 구성에서 바꿉니다. 켬/끔은 이 브라우저에 기억합니다.')}</span>
      </Card>
    </>
  );
}

/** 고른 단독 컨테이너 요약 카드(캔버스 UI-3E 아래 카드) */
function Summary({ s, me, canDeploy, onConsole, onDialog, onEdit, onChanged, onHistory }: { s: StandaloneView; me: string; canDeploy: boolean; onConsole: (tab: 'logs' | 'exec') => void; onDialog: (k: 'pin' | 'end' | 'remove' | 'restart' | 'stop' | 'start' | 'yaml') => void; onEdit: () => void; onChanged: () => void; onHistory: () => void }) {
  const parsed = useMemo(() => standaloneFromYaml(s.yaml), [s.yaml]);
  const f = 'form' in parsed ? parsed.form : undefined;
  const dis = canDeploy ? undefined : NEED;
  const ended = s.state === 'removed';
  const left = secLeft(s.expiresAt);
  const g = graceLeft(s);
  const headBadge = s.lifetime === 'temp' ? <Badge tone="un">{ended ? tr('임시 · 지움') : tr('임시 · {p0} 남음', { p0: fmtDur(Math.max(0, left)) })}</Badge> : <Badge tone="ok">{tr('고정 ·')}{' '}{s.restartPolicy}</Badge>;
  const kv: [string, ReactNode][] = [
    [tr('만든 사람'), `${s.ownerName} · ${s.createdAt ? fmtTime(s.createdAt) : '—'}`],
    [tr('작업 ID'), s.operation ? <OpId id={s.operation} /> : '—'],
    [tr('이미지'), <span className="mono">{s.image.replace(/@sha256:[0-9a-f]{64}$/, '')}{s.digest ? ` · ${middle(s.digest, 11, 4)}` : ''}</span>],
    [tr('노드'), s.node ? nodeName(s.node) : tr('노드가 고름')],
    [tr('방식'), (s.mode === 'shell' ? tr('쉘 · {p0} · TTY', { p0: f?.command || '/bin/sh' }) : tr('엔트리포인트{p0}{p1}', { p0: f?.command ? ` · ${f.command}` : tr(' · 이미지 기본값'), p1: f?.tty ? ' · TTY' : '' })) + (f?.init ? ' · init' : '')],
    [tr('망 · 포트'), f ? `${f.networks.map((n) => tr('{name} · 별칭 {p1}', { name: n.name, p1: n.alias || s.name })).join(', ') || tr('없음')} · ${f.ports.length ? f.ports.map((p) => `${p.port}/${p.proto}`).join(', ') : tr('포트 없음')}` : '—'],
    [tr('인그레스'), f?.routes.length ? f.routes.map((r) => `${r.host}${r.path}`).join(', ') : tr('없음')],
    [tr('데이터 저장소'), f?.volumes.length ? f.volumes.map((v) => `${v.name} · ${v.readOnly ? tr('읽기 전용') : tr('읽기·쓰기')}`).join(', ') : tr('없음')],
    [tr('비밀값'), f?.secrets.length ? f.secrets.map((x) => x.name).join(', ') : tr('없음')],
    [tr('상태 검사'), f?.health === 'cmd' ? tr('명령 {healthCmd} · {healthInterval}', { healthCmd: f.healthCmd, healthInterval: f.healthInterval }) : f?.health === 'http' ? `HTTP ${f.healthUrl} · ${f.healthInterval}` : s.lifetime === 'temp' ? tr('없음 (임시)') : tr('없음')],
    [tr('자원 상한'), f && (f.cpus || f.memory) ? `${f.cpus ? `CPU ${f.cpus}` : ''}${f.cpus && f.memory ? ' · ' : ''}${f.memory ? tr('메모리 {memory}', { memory: f.memory }) : ''}` : tr('테넌트 기본')],
    [tr('수명'), s.lifetime === 'temp' ? tr('{p0} · 끊긴 뒤 유예 {p1}', { p0: f ? (f.ttl === '1h' ? tr('1시간') : f.ttl) : '', p1: fmtDur(s.graceSeconds ?? 600) }) : tr('지울 때까지 · {p0}', { p0: RESTART_LABEL[s.restartPolicy ?? 'on-failure'] })],
    ...(s.cd ? ([[tr('자동 배포'), <span>{s.cd.paused ? tr('일시정지') : tr('켜짐')} · <code className="break-any">{s.cd.repository}</code> · {s.cd.branch}</span>]] as [string, ReactNode][]) : []),
    [tr('가져온 설정'), s.importedFrom ? `${s.importedFrom.app} / ${s.importedFrom.service} · ${s.importedFrom.items.map((k) => IMPORT_ITEM_LABEL[k as keyof typeof IMPORT_ITEM_LABEL] ?? k).join(', ')}${s.importedFrom.at ? ` · ${fmtTime(s.importedFrom.at)}` : ''}` : '—'],
    [
      tr('정의'),
      <span>
        rev {s.revision} ·{' '}
        <button type="button" className="linkish" onClick={() => onDialog('yaml')}>
          {tr('YAML 보기')}</button>
      </span>,
    ],
  ];
  return (
    <Card
      title={
        <span className="row">
          <span className="mono">{s.name}</span> {headBadge}
          {s.lifetime === 'temp' && s.owner !== me && <span className="small muted">{tr('{owner}의 임시', { owner: s.ownerName })}</span>}
        </span>
      }
      actions={
        ended ? (
          <button type="button" className="btn" onClick={() => onDialog('yaml')}>
            {tr('정의 YAML 보기')}</button>
        ) : s.lifetime === 'temp' ? (
          <>
            <button type="button" className="btn" disabled={!!dis || outputOnly(s)} title={dis ?? (outputOnly(s) ? tr('출력만 보는 방식입니다') : undefined)} onClick={() => onConsole('exec')}>
              {tr('터미널 열기')}</button>
            <button type="button" className="btn" onClick={() => onConsole('logs')}>
              {tr('자세히 (개요·로그·자원·상태 검사)')}</button>
            <button type="button" className="btn" onClick={onHistory}>
              {tr('기록')}</button>
            <ExtendMenu s={s} disabled={dis} onDone={onChanged} />
            <button type="button" className="btn primary" disabled={!!dis} title={dis} onClick={() => onDialog('pin')}>
              {tr('📌 고정으로 바꾸기…')}</button>
            <button type="button" className="btn danger" disabled={!!dis} title={dis} onClick={() => onDialog('end')}>
              {tr('끝내기…')}</button>
          </>
        ) : (
          <>
            <button type="button" className="btn" onClick={() => onConsole('logs')}>
              {tr('자세히 (개요·로그·자원·상태 검사·이벤트)')}</button>
            <button type="button" className="btn" disabled={!!dis || s.state !== 'running'} title={dis} onClick={() => onConsole('exec')}>
              {tr('터미널 열기 (exec)')}</button>
            <button type="button" className="btn" onClick={onHistory}>
              {tr('기록')}</button>
            <button type="button" className="btn" disabled={!!dis} title={dis} onClick={onEdit}>
              {tr('정의 고치기…')}</button>
            <button type="button" className="btn" disabled={!!dis} title={dis} onClick={() => onDialog('restart')}>
              {tr('다시 시작')}</button>
            {s.state === 'exited' ? (
              <button type="button" className="btn" disabled={!!dis} title={dis} onClick={() => onDialog('start')}>
                {tr('시작')}</button>
            ) : (
              <button type="button" className="btn" disabled={!!dis} title={dis} onClick={() => onDialog('stop')}>
                {tr('멈추기')}</button>
            )}
            <button type="button" className="btn danger" disabled={!!dis} title={dis} onClick={() => onDialog('remove')}>
              {tr('지우기…')}</button>
          </>
        )
      }
    >
      {disconnected(s) && g !== undefined && (
        <div className="note un small row between">
          <span>
            ⓘ {tr('{name} 연결이 끊겼습니다. {left} 안에 다시 붙지 않으면 지웁니다.', { name: s.name, left: fmtDur(Math.max(0, g)) })}</span>
          <button type="button" className="btn sm" disabled={!!dis} onClick={() => onConsole('exec')}>
            {tr('다시 붙기')}</button>
        </div>
      )}
      {s.lifetime === 'fixed' && (s.state === 'restarting' || s.restarts >= 5) && (
        <div className="note er small row between">
          <span>
            {tr('{name}{p} {n}번 다시 시작됐습니다', { name: s.name, n: s.restarts ?? 0, p: iGa(s.name) })}{s.exitCode !== undefined ? tr('(종료 코드 {exitCode})', { exitCode: s.exitCode }) : ''}{tr('. 로그를 확인하거나 멈추세요.')}</span>
          <span className="row">
            <button type="button" className="btn sm" onClick={() => onConsole('logs')}>
              {tr('로그 보기')}</button>
            <button type="button" className="btn sm" disabled={!!dis} onClick={() => onDialog('stop')}>
              {tr('멈추기')}</button>
          </span>
        </div>
      )}
      {s.lifetime === 'fixed' && s.state === 'unknown' && (
        <div className="note wa small">{tr('{name}이(가) 묶인 노드 {node}의 관측이 없습니다. 고정 단독 컨테이너는 다른 노드로 옮기지 않습니다. 노드가 클러스터에서 빠졌다면 정의를 고쳐 다른 노드로 다시 만들거나 지우세요.', { name: s.name, node: s.node ?? '' })}</div>
      )}
      {ended && <div className="note un small">{s.endedAt ? tr('{p0}에 끝나 컨테이너와 쓰기 계층을 지웠습니다.', { p0: fmtTime(s.endedAt) }) : tr('끝나 컨테이너를 지웠습니다.')} {' '}{tr('기록만 1시간 보입니다.')}</div>}
      <div className="kv4">
        {kv.map(([k, v]) => (
          <span key={k} style={{ display: 'contents' }}>
            <span className="muted">{k}</span>
            <span>{v}</span>
          </span>
        ))}
      </div>
      {s.lifetime === 'temp' && !ended && <span className="small muted">{tr('고정으로 바꾸면 같은 컨테이너가 그대로 남습니다(지금까지 만든 파일 유지). 수명이 사라지고, 노드가 다시 뜨면 재시작 정책대로 다시 뜹니다.')}</span>}
    </Card>
  );
}

/** '수명 늘리기…' 메뉴: 남은 시간에 더하기, 최대 24시간(만든 때부터) */
function ExtendMenu({ s, disabled, onDone }: { s: StandaloneView; disabled?: string; onDone: () => void }) {
  const m = useMutation();
  const maxLeft = s.createdAt ? 24 * 3600 - (Math.max(Date.parse(s.expiresAt ?? ''), Date.now()) - Date.parse(s.createdAt)) / 1000 : 0;
  const add = (_ttl: string, sec: number): MenuItem => ({
    label: `+${fmtDur(sec)}`,
    disabledReason: sec > maxLeft ? tr('24시간을 넘습니다') : undefined,
    onSelect: () => {
      m.reset();
      // 새 만료 = sfcd가 서명 시각 + ttlSeconds로 정한다(지금 만료보다 크고 만든 뒤 24시간 이하)
      void m.run(saPath(s, 'extend'), { expected: s.revision, ttlSeconds: Math.round(secLeft(s.expiresAt) + sec) }).then(onDone);
    },
  });
  if (disabled)
    return (
      <button type="button" className="btn" disabled title={disabled}>
        {tr('수명 늘리기…')}</button>
    );
  return (
    <span className="col" style={{ gap: 4 }}>
      <Menu
        label={tr('수명 늘리기')}
        align="left"
        button={tr('수명 늘리기…')}
        items={[
          { label: tr('남은 {p0}에 더하기', { p0: fmtDur(Math.max(0, secLeft(s.expiresAt))) }), disabledReason: tr('최대 24시간. 그보다 오래 쓰려면 고정으로 바꾸세요.') },
          add('30m', 1800),
          add('1h', 3600),
          add('4h', 4 * 3600),
          { label: tr('최대 24시간까지'), disabledReason: maxLeft < 60 ? tr('이미 24시간입니다') : undefined, onSelect: () => add(`${Math.floor(maxLeft / 60)}m`, Math.floor(maxLeft / 60) * 60).onSelect?.() },
        ]}
      />
      {m.op && m.op.state !== 'applied' && <OpPanel op={m.op} onChange={m.setOp} />}
      <MutationError error={m.error} />
    </span>
  );
}

/** 결과(OpPanel)까지 보여 주는 변경 다이얼로그 틀 */
function OpDialog({ title, children, actionLabel, danger, busy, onRun, onClose, op, onOp, error, disabled }: { title: string; children: ReactNode; actionLabel: string; danger?: boolean; busy: boolean; onRun: () => void; onClose: () => void; op?: ReturnType<typeof useMutation>['op']; onOp: (o: NonNullable<ReturnType<typeof useMutation>['op']>) => void; error: unknown; disabled?: boolean }) {
  return (
    <Dialog
      title={title}
      onClose={onClose}
      danger={danger}
      footer={
        op ? (
          <button type="button" className="btn" onClick={onClose}>
            {tr('닫기')}</button>
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              {tr('취소')}</button>
            <button type="button" className={`btn ${danger ? 'danger solid' : 'primary'}`} disabled={busy || disabled} onClick={onRun}>
              {busy ? tr('보내는 중…') : actionLabel}
            </button>
          </>
        )
      }
    >
      {op ? (
        <>
          {casFailed(op) && <div className="note wa small">{tr('그사이 다른 사람이 바꿨습니다. 새로 읽은 뒤 다시 해 주세요.')}</div>}
          <OpPanel op={op} onChange={onOp} />
          {op.action === 'standalone-up' && op.tenant && <ApprovalPrompt tenant={op.tenant} op={op} onOp={onOp} kind="standalone" />}
        </>
      ) : (
        children
      )}
      <MutationError error={error} />
    </Dialog>
  );
}

function PinDialog({ s, onClose, onRenamed }: { s: StandaloneView; onClose: () => void; onRenamed: (n: string) => void }) {
  const m = useMutation();
  const [name, setName] = useState(s.name);
  const [restart, setRestart] = useState<RestartPolicy>('on-failure');
  const bad = !/^[a-z0-9][a-z0-9-]{0,62}$/.test(name);
  return (
    <OpDialog
      title={tr('{name}를 고정으로 바꾸기 (standalone-pin)', { name: s.name })}
      actionLabel={tr('고정으로 바꾸기')}
      busy={m.busy}
      op={m.op}
      onOp={m.setOp}
      error={m.error}
      disabled={bad}
      onClose={onClose}
      onRun={() =>
        void m.run(saPath(s, 'pin'), { expected: s.revision, ...(name === s.name ? {} : { newName: name }), restart }).then((o) => o?.state === 'applied' && onRenamed(name))
      }
    >
      <div className="col" style={{ gap: 10 }}>
        <label className="field">
          <span>{tr('이름')}</span>
          <input className="mono" value={name} onChange={(e) => setName(e.target.value.trim())} />
          <small className="muted">{tr('테넌트 안에서 유일. 망 안 별칭도 이 이름으로 바뀝니다')}</small>
        </label>
        <label className="field">
          <span>{tr('재시작 정책')}</span>
          <select value={restart} onChange={(e) => setRestart(e.target.value as RestartPolicy)}>
            {(['on-failure', 'always', 'no'] as const).map((r) => (
              <option key={r} value={r}>
                {RESTART_LABEL[r]}
              </option>
            ))}
          </select>
        </label>
        <p className="small">
          {tr('같은 컨테이너를 그대로 둡니다. 지금까지 만든 파일이 남고, 수명({left})과 끊긴 뒤 유예가 사라집니다. 노드가 다시 뜨면 재시작 정책대로 다시 뜹니다.', { left: fmtDur(Math.max(0, secLeft(s.expiresAt))) })}</p>
        {s.mode === 'shell' && <div className="note wa small">{tr('지금 쉘 방식(TTY)으로 떠 있습니다. 고정으로 바꿔도 이 프로세스가 끝나면 재시작 정책대로 같은 명령(/bin/sh)이 다시 뜹니다. 상시 서비스로 쓰려면 바꾼 뒤 정의를 고쳐 엔트리포인트로 다시 만드세요.')}</div>}
        <span className="small muted">
          {tr('작업 ID')}{' '}<OpId id={m.opId} />
        </span>
      </div>
    </OpDialog>
  );
}

/** 단독 컨테이너 동작 끝점(#291): POST /t/{t}/standalone/{name}/{verb} {opId, expected?, …} */
const saPath = (s: StandaloneView, verb: 'pin' | 'remove' | 'extend' | 'stop' | 'start' | 'restart') => `/t/${enc(s.tenant)}/standalone/${enc(s.name)}/${verb}`;

const SIMPLE = {
  end: { action: 'remove', title: (n: string) => tr('{n}를 끝낼까요?', { n: n }), label: tr('끝내기'), danger: true, body: tr('컨테이너를 멈추고 쓰기 계층까지 지웁니다. 안에서 만든 파일은 남지 않습니다. 남기려면 먼저 ‘고정으로 바꾸기’를 하세요.') },
  restart: { action: 'restart', title: (n: string) => tr('{n}{p} 다시 시작할까요?', { n: n, p: eulReul(n) }), label: tr('다시 시작'), danger: false, body: tr('같은 정의로 컨테이너를 멈췄다가 다시 띄웁니다. 쓰기 계층은 남습니다. 연결된 터미널은 끊깁니다.') },
  stop: { action: 'stop', title: (n: string) => tr('{n}를 멈출까요?', { n: n }), label: tr('멈추기'), danger: false, body: tr('컨테이너를 멈추고 남겨 둡니다. 재시작 정책과 상관없이 ‘시작’을 누를 때까지 멈춰 있습니다.') },
  start: { action: 'start', title: (n: string) => tr('{n}{p} 시작할까요?', { n: n, p: eulReul(n) }), label: tr('시작'), danger: false, body: tr('멈춘 컨테이너를 같은 정의로 다시 띄웁니다. 쓰기 계층은 그대로입니다.') },
} as const;

function SimpleOpDialog({ kind, s, onClose }: { kind: keyof typeof SIMPLE; s: StandaloneView; onClose: () => void }) {
  const m = useMutation();
  const d = SIMPLE[kind];
  return (
    <OpDialog
      title={d.title(s.name)}
      actionLabel={d.label}
      danger={d.danger}
      busy={m.busy}
      op={m.op}
      onOp={m.setOp}
      error={m.error}
      onClose={onClose}
      onRun={() => void m.run(saPath(s, d.action), { expected: s.revision })}
    >
      <p>
        {d.body}
        {kind === 'stop' && hasIngress(s) ? tr(' 인그레스 경로는 그동안 503을 돌려줍니다.') : ''}
      </p>
    </OpDialog>
  );
}

function RemoveDialog({ s, onClose }: { s: StandaloneView; onClose: () => void }) {
  const m = useMutation();
  const parsed = useMemo(() => standaloneFromYaml(s.yaml), [s.yaml]);
  const routes = 'form' in parsed ? parsed.form.routes.length : 0;
  if (m.op)
    return (
      <Dialog
        title={tr('{name} 지우기', { name: s.name })}
        onClose={onClose}
        footer={
          <button type="button" className="btn" onClick={onClose}>
            {tr('닫기')}</button>
        }
      >
        {casFailed(m.op) && <div className="note wa small">{tr('그사이 다른 사람이 바꿨습니다. 새로 읽은 뒤 다시 해 주세요.')}</div>}
        <OpPanel op={m.op} onChange={m.setOp} />
      </Dialog>
    );
  return (
    <ConfirmDialog
      title={tr('{name}{p} 지울까요?', { name: s.name, p: eulReul(s.name) })}
      target={s.name}
      actionLabel={tr('지우기')}
      busy={m.busy}
      onClose={onClose}
      onConfirm={() => void m.run(saPath(s, 'remove'), { expected: s.revision })}
    >
      <p>
        {tr('고정 단독 컨테이너를 멈추고 지웁니다.')}{routes ? tr(' 인그레스 경로 {routes}개와', { routes }) : ''} {' '}{tr('망 별칭도 함께 빠집니다. 데이터 저장소의 데이터는 지우지 않습니다.')}</p>
      <MutationError error={m.error} />
    </ConfirmDialog>
  );
}

/** 정의 YAML 보기(드로어): 복사·내려받기. 새 앱의 서비스로 옮겨 붙일 수 있다. */
function YamlDrawer({ s, onClose }: { s: StandaloneView; onClose: () => void }) {
  const [copied, setCopied] = useState(false);
  const download = () => {
    const url = URL.createObjectURL(new Blob([s.yaml], { type: 'text/yaml' }));
    const a = document.createElement('a');
    a.href = url;
    a.download = `${s.name}.standalone.yaml`;
    a.click();
    URL.revokeObjectURL(url);
  };
  return (
    <Dialog
      title={
        <span>
          {s.name} · rev {s.revision} <small className="muted">{tr('app.yaml 서비스와 같은 형식')}</small>
        </span>
      }
      onClose={onClose}
      width={720}
      footer={
        <>
          <button type="button" className="btn" onClick={() => void navigator.clipboard?.writeText(s.yaml).then(() => setCopied(true))}>
            {copied ? tr('복사했습니다') : tr('복사')}
          </button>
          <button type="button" className="btn" onClick={download}>
            {tr('내려받기')}</button>
        </>
      }
    >
      <CodeView text={s.yaml} />
      <span className="small muted">
        {tr('만든 사람')}{' '}{s.ownerName}
        {s.createdAt ? ` · ${fmtTime(s.createdAt)}` : ''}
        {s.operation ? tr(' · 작업 ID {p0}', { p0: s.operation.slice(0, 8) }) : ''}
      </span>
    </Dialog>
  );
}

/** ▶ 임시로 바로 쉘: 이미지·망·노드만 고르고 바로 띄워 터미널을 연다. */
function QuickShellDialog({ tenant, onClose, onOpened }: { tenant: string; onClose: () => void; onOpened: (s: StandaloneView) => void }) {
  const m = useMutation();
  const nets = usePoll((sig) => networks(tenant, sig), [tenant], 0, networksLive(tenant));
  const nodeQ = useNodeItems(tenant);
  const [image, setImage] = useState('docker.io/library/busybox:1.36');
  const [net, setNet] = useState('');
  const [node, setNode] = useState('');
  const [form] = useState(() => quickShell('', '', ''));
  const yaml = standaloneToYaml({ ...form, image, node, networks: net ? [{ name: net, alias: '' }] : [] });
  // 만든 뒤 컨테이너가 뜨면 터미널을 연다.
  const [waiting, setWaiting] = useState(false);
  const opened = useRef(onOpened);
  opened.current = onOpened;
  const applied = m.op?.state === 'applied';
  useEffect(() => {
    if (!applied) return;
    setWaiting(true);
    let stop = false;
    const poll = async () => {
      for (let i = 0; i < 20 && !stop; i++) {
        const s = await standaloneGet(tenant, form.name).catch(() => undefined);
        if (stop) return;
        if (s && s.state === 'running') return opened.current(s);
        await new Promise((res) => setTimeout(res, 1000));
      }
    };
    void poll();
    return () => {
      stop = true;
    };
  }, [applied, tenant, form.name]);
  return (
    <OpDialog
      title={tr('임시 쉘 띄우기')}
      actionLabel={tr('띄우고 터미널 열기')}
      busy={m.busy}
      op={m.op}
      onOp={m.setOp}
      error={m.error}
      disabled={!image}
      onClose={onClose}
      onRun={() => {
        rememberImage(image, tr('임시 쉘'));
        void m.run(`/t/${enc(tenant)}/standalone/up`, { yaml, expected: 0 });
      }}
    >
      <div className="col" style={{ gap: 10 }}>
        <div className="field" role="group" aria-label={tr('이미지')}>
          <span>{tr('이미지')}</span>
          <ImageInput tenant={tenant} value={image} onChange={setImage} />
          <small className="muted">{tr('이미지 고르기 다이얼로그(목록·직접 입력·최근 사용)를 엽니다')}</small>
        </div>
        <div className="field" role="group" aria-label={tr('망')}>
          <span>{tr('망')}</span>
          <Pick kind={NETWORK_KIND} items={nets.data ? networkItems(nets.data.items) : undefined} loading={nets.loading} value={net} onChange={setNet} none={tr('망 없음')} where={tr('임시 쉘 › 망')} />
        </div>
        <div className="field" role="group" aria-label={tr('노드')}>
          <span>{tr('노드')}</span>
          <Pick
            kind={NODE_KIND}
            items={!net ? nodeQ.items : nets.data && idItems(nets.data.items.find((n) => n.name === net)?.nodes ?? [], nodeQ.items)}
            loading={nets.loading || nodeQ.loading}
            value={node}
            onChange={setNode}
            none={tr('노드가 고름')}
            where={tr('임시 쉘 › 노드')}
          />
        </div>
        <p className="small muted">{tr('명령 /bin/sh · 수명 1시간 · 끊긴 뒤 유예 10분 · 데이터 저장소·비밀값 없음. 더 고치려면 ‘새로 실행’을 쓰세요.')}</p>
      </div>
      {waiting && <p className="small muted">{tr('컨테이너가 뜨기를 기다리는 중…')}</p>}
    </OpDialog>
  );
}

/** 고칠 때 출처를 그대로 넘긴다(출처 없이 up하면 노드가 지운다). */
const carryImport = (s: StandaloneView): ImportedFrom | undefined =>
  s.importedFrom && { app: s.importedFrom.app, deployment: s.importedFrom.deployment, service: s.importedFrom.service, items: s.importedFrom.items as ImportedFrom['items'] };
