// SPDX-License-Identifier: Apache-2.0

import { FailureCauses } from '../components/FailureCauses';
import { useEffect, useRef, useState } from 'react';
import { drainRunning } from '../lib/drain';
import { Link, useNavigate } from 'react-router-dom';
import { nodeTunnelReconnectPath, ledger, mesh as fetchMesh, nodeDisks, nodesOverview, raft, raftCompact, raftCompactPlan, raftCompaction, clusterFeatures, type RaftCompactRun, type RaftCompactView } from '../api/endpoints';
import { Drawer } from '../components/Drawer';
import { useReconnectAction } from './Tunnels';
import { ApiError } from '../api/client';
import type { DiskView, MeshLink, NodeView, RaftView } from '../api/types';
import { Badge, Card, Field, HelpBox, KV, PageHeader, PhaseBadge, Tile, UsageBar , cpuStealText, CPU_STEAL_TIP} from '../components/ui';
import { MutationError, OpPanel, uncertain, useMutation } from '../components/OpPanel';
import type { OpView } from '../api/types';
import { ErrorBand, Load } from '../components/states';
import { Refresh } from '../components/Refresh';
import { Tabs } from '../components/Tabs';
import { useV1Path } from '../layout/Scope';
import { Dialog } from '../components/Dialog';
import { Popover } from '../components/Popover';
import { useToast } from '../components/Toast';
import { useTenantRole } from '../auth/session';
import { AddServerWizard, joinInProgress } from './NodeAdd';
import { usePoll, DEFAULT_POLL_MS } from '../lib/usePoll';
import { cordonNote } from './ServerDetail';
import { ContextMenu, type MenuItem } from '../components/Menu';
import { ShellSettingsDialog, shellBlocked, useShellPolicy } from './NodeShell';
import { ago, fmtBytes, fmtTime, pct } from '../lib/format';
import { NODE_R, meshLayout } from '../lib/meshLayout';
import { raftCompactLive, raftLive, serversLive, serversMeasured, serversUsage, serverUsage } from '../lib/liveTopics';
import { tr } from '../i18n';
import { NodeName, nodeName } from '../lib/nodeNames';

/** 노드 탭 (캔버스 v2 ClusterNodes): 노드 · 합의 상태 · 클러스터 앱 · VPS. VPS는 공급자별 하위 탭(iwinv 관리 · 보유 VPS) */
export function ServerTabs() {
  const v1 = useV1Path();
  const vps = /^\/servers\/(vps|owned-vps)(\/|$)/.test(v1);
  return (
    <>
      <Tabs
        label={tr('노드 탭')}
        items={[
          { to: '/c/nodes', label: tr('노드') },
          { to: '/c/nodes/consensus', label: tr('합의 상태') },
          { to: '/c/nodes/cluster-apps', label: tr('클러스터 앱') },
          { to: '/c/nodes/vps', label: 'VPS', current: vps },
        ]}
      />
      {vps && (
        <Tabs
          sub
          label={tr('VPS 공급자')}
          items={[
            { to: '/c/nodes/vps', label: tr('iwinv 관리') },
            { to: '/c/nodes/owned-vps', label: tr('보유 VPS') },
          ]}
        />
      )}
    </>
  );
}

const meshRole = (n: NodeView) => (n.leader ? tr('★ 리더') : n.phase === 'joining' ? tr('가입 대기') : n.roleUnknown ? '' : n.voter ? tr('투표') : tr('투표권 없음'));
/** 연 쪽을 알면 'jay2 → vps1', 모르면 'a ↔ b' */
const linkName = (l: MeshLink) => (l.dialer ? `${nodeName(l.dialer)} → ${nodeName(l.dialer === l.a ? l.b : l.a)}` : `${nodeName(l.a)} ↔ ${nodeName(l.b)}`);
const meshText = (l: MeshLink) => (l.rttMs !== undefined ? `${l.rttMs} ms${l.lossPct ? tr(' · 손실 {lossPct}%', { lossPct: l.lossPct }) : ''}` : undefined);

function MeshGraph({ nodes, links, selected, onSelect, onLink }: { nodes: NodeView[]; links: MeshLink[]; selected?: string; onSelect: (id: string) => void; onLink: (l: MeshLink) => void }) {
  const W = 520;
  const H = 320;
  const byId = new Map(nodes.map((n) => [n.id, n]));
  const lay = meshLayout(
    nodes.map((n) => n.id),
    (id) => (byId.get(id) ? meshRole(byId.get(id)!) : ''),
    links.map((l) => ({ a: l.a, b: l.b, text: meshText(l), dialer: l.dialer })),
    W,
    H,
  );
  const pos = new Map(lay.nodes.map((n) => [n.id, n]));
  const at = new Map(lay.links.map((x) => [`${x.a}/${x.b}`, x]));
  const stroke: Record<MeshLink['state'], string> = { up: 'var(--ok-strong)', slow: 'var(--wa-strong)', down: 'var(--danger)', pending: 'var(--faint)' };
  // 선 위 글자가 읽히도록 바탕색 테두리
  const halo = { paintOrder: 'stroke', stroke: 'var(--surface)', strokeWidth: 4, strokeLinejoin: 'round' } as const;
  return (
    <svg viewBox={`0 0 ${W} ${H}`} role="img" aria-label={tr('노드 간 연결 그래프')} style={{ width: '100%', height: 'auto', maxHeight: 360 }}>
      {links.map((l) => {
        const a = pos.get(l.a);
        const b = pos.get(l.b);
        const x = at.get(`${l.a}/${l.b}`);
        if (!a || !b || !x) return null;
        const text = meshText(l);
                return (
          <g key={`${l.a}-${l.b}`} onClick={() => onLink(l)} style={{ cursor: 'pointer' }} role="button" aria-label={tr('{p0} 링크', { p0: linkName(l) })}>
            <line x1={a.x} y1={a.y} x2={b.x} y2={b.y} stroke="transparent" strokeWidth={14} />
            <line x1={a.x} y1={a.y} x2={b.x} y2={b.y} stroke={stroke[l.state]} strokeWidth={l.state === 'up' ? 2.5 : 2} strokeDasharray={l.state === 'pending' ? '6 5' : l.state === 'slow' ? '2 3' : undefined} />
            {x.arrow && <polygon points={x.arrow.map((p) => `${p.x},${p.y}`).join(' ')} fill={stroke[l.state]} />}
            {l.state === 'down' && (
              // 끊김은 색 말고도 가운데 ✕로 구분한다
              <text x={(a.x + b.x) / 2} y={(a.y + b.y) / 2 + 5} fontSize="15" fontWeight="700" textAnchor="middle" fill="var(--danger)" style={halo} aria-hidden="true">
                ✕
              </text>
            )}
            {text && x.label && (
              <text x={x.label.x} y={x.label.y} fontSize="11" textAnchor="middle" fill="var(--text-2)" style={halo}>
                {text}
              </text>
            )}
          </g>
        );
      })}
      {nodes.map((n) => {
        const p = pos.get(n.id)!;
        const sel = selected === n.id;
        return (
          <g key={n.id} onClick={() => onSelect(n.id)} style={{ cursor: 'pointer' }} role="button" aria-label={tr('{id} 선택', { id: nodeName(n.id) })}>
            <circle cx={p.x} cy={p.y} r={NODE_R} fill={sel ? 'var(--hover)' : 'var(--surface)'} stroke={sel ? 'var(--accent)' : n.phase === 'ready' ? 'var(--ok-strong)' : 'var(--faint)'} strokeWidth={sel ? 3 : 2} strokeDasharray={n.phase === 'joining' ? '4 3' : undefined} />
            <text x={p.x} y={p.y + 4} fontSize="12" textAnchor="middle" fontWeight="600" fill="var(--text)">
              <NodeName id={n.id} />
            </text>
            <text x={p.label.x} y={p.label.y} fontSize="11" textAnchor={p.label.anchor} fill="var(--muted)" style={halo}>
              {meshRole(n)}
            </text>
          </g>
        );
      })}
    </svg>
  );
}

const LINK_STATE: Record<MeshLink['state'], [string, 'ok' | 'wa' | 'er' | 'un']> = { up: [tr('연결됨'), 'ok'], slow: [tr('느림'), 'wa'], down: [tr('끊김'), 'er'], pending: [tr('가입 대기'), 'un'] };
/** 그래프·표에서 링크를 누르면 여는 드로어(캔버스 NodesIx '그래프 · 링크 누름'). 다시 연결은 터널 연결 창과 같다 */
function LinkDrawer({ l, onClose, onDone }: { l: MeshLink; onClose: () => void; onDone: () => void }) {
  const act = useReconnectAction(
    [
      { path: nodeTunnelReconnectPath(l.a, l.b), body: {} },
      { path: nodeTunnelReconnectPath(l.b, l.a), body: {} },
    ],
    onDone,
  );
  const [text, tone] = LINK_STATE[l.state];
  return (
    <Drawer title={tr('{p0} 링크', { p0: linkName(l) })} onClose={onClose}>
      <dl className="kv">
        <dt>{tr('상태')}</dt>
        <dd>
          <Badge tone={tone}>{text}</Badge>
          {l.stale && (
            <>
              {' '}
              <Badge tone="wa">{tr('오래된 관측')}</Badge>
            </>
          )}
        </dd>
        <dt>{tr('연결 방향')}</dt>
        <dd>{l.dialer ? tr('{dialer} → {p1} (연 쪽 → 받은 쪽)', { dialer: nodeName(l.dialer), p1: nodeName(l.dialer === l.a ? l.b : l.a) }) : tr('알 수 없음')}</dd>
        <dt>{tr('왕복 지연')}</dt>
        <dd>{l.rttMs !== undefined ? `${l.rttMs} ms` : '—'}</dd>
        <dt>{tr('손실')}</dt>
        <dd>{l.lossPct !== undefined ? `${l.lossPct}%` : '—'}</dd>
        <dt>{tr('마지막 관측')}</dt>
        <dd>{l.observedAt ? ago(l.observedAt) : '—'}</dd>
      </dl>
      <span className="small muted">{tr('노드 사이 연결의 지연·손실은 각 노드가 잰 값입니다. 망 화면의 ‘터널 연결 보기’에서 경로를 바꿀 수 있습니다.')}</span>
      {act.view}
      <div className="row" style={{ justifyContent: 'flex-end', alignItems: 'center' }}>
        <span className="small muted">{tr('시스템 관리자만 · 진행은 터널 연결 창과 같음')}</span>
        <button type="button" className="btn" disabled={act.working} onClick={act.send}>
          {tr('다시 연결')}</button>
      </div>
    </Drawer>
  );
}

export function DisksTable({ disks }: { disks: DiskView[] }) {
  if (!disks.length) return <span className="muted small">{tr('보고된 디스크가 없습니다.')}</span>;
  return (
    <div className="table-wrap">
      <table className="tbl">
        <thead>
          <tr>
            <th>{tr('마운트 위치')}</th>
            <th>{tr('장치')}</th>
            <th>{tr('형식')}</th>
            <th>{tr('용도')}</th>
            <th>{tr('전체')}</th>
            <th>{tr('사용')}</th>
            <th>{tr('남음')}</th>
            <th style={{ width: 160 }}>{tr('사용률')}</th>
          </tr>
        </thead>
        <tbody>
          {disks.map((d) => {
            const p = pct(d.used, d.total);
            return (
              <tr key={d.mount}>
                <td>
                  <code>{d.mount}</code>
                  {d.stale && (
                    <>
                      {' '}
                      <Badge tone="wa">{tr('오래된 관측')}</Badge>
                    </>
                  )}
                </td>
                <td>{d.device ?? '—'}</td>
                <td>{d.fs}</td>
                <td>{d.purpose}</td>
                <td>{fmtBytes(d.total)}</td>
                <td>{fmtBytes(d.used)}</td>
                <td>{fmtBytes(d.free ?? (d.total !== undefined && d.used !== undefined ? d.total - d.used : undefined))}</td>
                <td>
                  {d.used === undefined || !d.total ? (
                    <span className="muted">—</span>
                  ) : (
                    <span className="row" style={{ flexWrap: 'nowrap' }}>
                      <span className="bar" style={{ flex: 1 }}>
                        <i className={p >= 90 ? 'crit' : p >= 80 ? 'hi' : ''} style={{ width: `${p}%` }} />
                      </span>
                      <span style={{ color: p >= 90 ? 'var(--er)' : p >= 80 ? 'var(--wa)' : undefined }}>{p}%</span>
                    </span>
                  )}
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}

export function ServersPage() {
  const navigate = useNavigate();
  const { isAdmin, tenant } = useTenantRole();
  // 관리자가 아니면 테넌트 보기로 읽는다(tenant 없이는 시스템 관리자만, 데몬 #373)
  const scope = isAdmin ? undefined : tenant || undefined;
  const nodes = usePoll((s) => nodesOverview(s, scope), [scope], DEFAULT_POLL_MS, serversUsage);
  const mesh = usePoll((s) => fetchMesh(s, scope), [scope], DEFAULT_POLL_MS, serversMeasured);
  const [filter, setFilter] = useState<'all' | 'ready' | 'problem' | 'joining'>('all');
  const [sel, setSel] = useState<string>();
  const [adding, setAdding] = useState<{ node?: string }>();
  const [link, setLink] = useState<string>();
  const openLink = link ? mesh.data?.find((l) => `${l.a}/${l.b}` === link) : undefined;
  const shell = useShellPolicy(0);
  const [shellSettings, setShellSettings] = useState(false);
  const [rowMenu, setRowMenu] = useState<{ node: string; at: { x: number; y: number } }>();
  const selected = sel ?? nodes.data?.nodes[0]?.id;
  // 노드 줄 ⋯ (캔버스 NodesIx v156). 가입 대기 노드는 가입 이어 하기만
  const rowMenuItems = (id: string): MenuItem[] => {
    const n = nodes.data?.nodes.find((x) => x.id === id);
    if (n && joinInProgress(n)) return [{ label: tr('가입 이어 하기'), onSelect: () => setAdding({ node: id }), disabledReason: isAdmin ? undefined : tr('시스템 관리자만 할 수 있습니다') }];
    const go = (act: string) => () => navigate(`/c/nodes/${id}?act=${act}`);
    return [
      { label: tr('노드 상세'), onSelect: () => navigate(`/c/nodes/${id}`) },
      { label: tr('셸 열기'), hint: tr('SSH · 켜진 노드만'), disabledReason: shellBlocked(id, shell.q.data, shell.forbidden), onSelect: () => navigate(`/c/nodes/${id}/shell?new=1`) },
      { label: tr('이 노드의 컨테이너'), onSelect: () => navigate(`/c/nodes/${id}/containers`) },
      { label: tr('디스크 보기'), onSelect: () => setSel(id) },
      { label: '', sep: true },
      { label: tr('격리…'), onSelect: go('isolate'), disabledReason: n?.phase === 'isolated' ? tr('이미 격리됨') : n?.phase === 'isolating' ? tr('격리하는 중') : n?.phase === 'restoring' ? tr('복귀하는 중') : undefined },
      { label: tr('비우기…'), hint: tr('컨테이너 옮기기'), onSelect: go('drain'), disabledReason: n?.drain && drainRunning(n.drain.state) ? tr('비우는 중입니다') : undefined },
      { label: tr('노드 제거…'), danger: true, onSelect: go('remove') },
    ];
  };
  const disks = usePoll((s) => (selected ? nodeDisks(selected, s, scope) : Promise.resolve([] as DiskView[])), [selected, scope], DEFAULT_POLL_MS, serverUsage(selected));

  return (
    <>
      <PageHeader
        title={tr('노드')}
        ids="UI-11 · UI-13 · UI-18 · UI-19"
        actions={
          <>
            <Refresh q={nodes} />
            {isAdmin && (
              <button type="button" className="btn" onClick={() => setShellSettings(true)}>
                {tr('노드 셸 설정…')}</button>
            )}
            <button type="button" className="btn primary" disabled={!isAdmin} title={isAdmin ? undefined : tr('시스템 관리자만 노드를 추가할 수 있습니다')} onClick={() => setAdding({})}>
              {tr('노드 추가')}</button>
          </>
        }
      />
      <ServerTabs />
      <HelpBox terms={tr('노드 (node) · 노드 간 연결 (mesh link, TUN tunnel) · 투표 노드 (voter) · 투표권 없음 (non-voter) · 저장 경로 (node storage root)')}>
        <b>{tr('이 화면은')}</b> {' '}{tr('클러스터에 참여한 노드 목록과 노드끼리 이어진 노드 간 연결 그래프를 함께 봅니다. 노드를 고르면 그래프에서 강조되고 아래에 그 노드의 디스크 목록이 나옵니다. 새 노드는 \'노드 추가\'에서 가입을 승인하고, 새 노드에서 안내된 명령을 실행해 가입시킵니다.')}</HelpBox>
      <Load q={nodes} what={tr('노드 목록을 불러오지 못했습니다')}>
        {(p) => {
          // 제거된 노드(retired·removed)는 남은 자원을 보이려 계속 오지만 목록·거르기에서 빼고 아래에 따로 접는다
          const gone = p.nodes.filter((n) => n.retired);
          const list = p.nodes.filter((n) => !n.retired).filter((n) => filter === 'all' || (filter === 'ready' ? n.phase === 'ready' : filter === 'joining' ? n.phase === 'joining' : n.phase !== 'ready' && n.phase !== 'joining'));
          return (
            <div className="side-main">
              <Card className="aside" title={tr('노드 목록')}>
                <div className="segmented" role="radiogroup" aria-label={tr('상태 거르기')}>
                  {(
                    [
                      ['all', tr('전체')],
                      ['ready', tr('준비됨')],
                      ['problem', tr('오류')],
                      ['joining', tr('가입 대기')],
                    ] as const
                  ).map(([v, l]) => (
                    <button key={v} type="button" className={filter === v ? 'on' : ''} aria-checked={filter === v} role="radio" onClick={() => setFilter(v)}>
                      {l}
                    </button>
                  ))}
                </div>
                <div className="col" style={{ gap: 8 }}>
                  {list.map((n) => (
                    <button
                      key={n.id}
                      type="button"
                      className={`tnode ${selected === n.id ? 'selected' : ''}`}
                      style={{ flexDirection: 'column', alignItems: 'stretch', gap: 6 }}
                      onClick={() => setSel(n.id)}
                      onDoubleClick={() => navigate(`/c/nodes/${n.id}`)}
                    >
                      <span className="row between">
                        <b><NodeName id={n.id} /></b>
                        <span className="row">
                          <PhaseBadge phase={n.phase} reason={n.phaseReason} />
                          {n.cordoned && (
                            <Badge tone="wa" title={cordonNote(n)}>
                              {tr('새 배치 막음')}</Badge>
                          )}
                          {n.admitsWork === false && (
                            <Badge tone="un" title={tr('작업(컨테이너)을 받지 않는 노드입니다. 오류가 아닙니다')}>
                              {tr('작업 안 받음')}</Badge>
                          )}
                          {!n.roleUnknown && <span className="small muted">{n.leader ? tr('투표 노드 · 리더') : n.voter ? tr('투표 노드') : tr('투표권 없음')}</span>}
                        </span>
                      </span>
                      {n.phaseReason && (
                        <span className="small" style={{ color: 'var(--er)', textAlign: 'left', whiteSpace: 'normal' }}>
                          {n.phaseReason}
                        </span>
                      )}
                      {n.phase === 'problem' && <FailureCauses causes={n.failureCauses} stop />}
                      {n.appStepFailed && (
                        <span className="small" style={{ textAlign: 'left' }}>
                          <Badge tone="un">{tr('앱 단계 실패 {n}개', { n: n.failureCauses?.length ?? 0 })}</Badge> <FailureCauses causes={n.failureCauses} stop />
                        </span>
                      )}
                      <UsageBar label="CPU" used={n.cpuPercent} total={n.cpuPercent === undefined ? undefined : 100} text={n.cpuPercent === undefined ? '—' : `${Math.round(n.cpuPercent)}%`} sub={cpuStealText(n.cpuStealPercent)} subTitle={CPU_STEAL_TIP} />
                      <UsageBar label={tr('메모리')} used={n.memory?.used} total={n.memory?.total} text={n.memory ? `${fmtBytes(n.memory.used)}/${fmtBytes(n.memory.total)}` : n.memUsed !== undefined ? tr('{p0} 사용', { p0: fmtBytes(n.memUsed) }) : '—'} />
                      <UsageBar label={tr('디스크')} used={n.disk?.used} total={n.disk?.total} text={n.disk ? `${pct(n.disk.used, n.disk.total)}%` : '—'} />
                      <span className="row between">
                        <Link to={`/c/nodes/${n.id}`} className="small" onClick={(e) => e.stopPropagation()}>
                          {tr('자세히 →')}</Link>
                        <span className="row" style={{ gap: 4 }}>
                        {isAdmin && joinInProgress(n) && (
                          <span
                            role="link"
                            tabIndex={0}
                            className="small"
                            style={{ color: 'var(--accent)', cursor: 'pointer' }}
                            onClick={(e) => (e.stopPropagation(), setAdding({ node: n.id }))}
                            onKeyDown={(e) => e.key === 'Enter' && (e.stopPropagation(), setAdding({ node: n.id }))}
                          >
                            {tr('가입 이어 하기')}</span>
                        )}
                        <span
                          role="button"
                          tabIndex={0}
                          aria-label={tr('{id} 메뉴', { id: nodeName(n.id) })}
                          className="small muted"
                          style={{ cursor: 'pointer', padding: '0 6px' }}
                          onClick={(e) => {
                            e.stopPropagation();
                            const r = e.currentTarget.getBoundingClientRect();
                            setRowMenu({ node: n.id, at: { x: r.left, y: r.bottom + 4 } });
                          }}
                          onKeyDown={(e) => {
                            if (e.key !== 'Enter') return;
                            e.stopPropagation();
                            const r = e.currentTarget.getBoundingClientRect();
                            setRowMenu({ node: n.id, at: { x: r.left, y: r.bottom + 4 } });
                          }}
                        >
                          ⋯
                        </span>
                        </span>
                      </span>
                    </button>
                  ))}
                </div>
                {gone.length > 0 && (
                  <details>
                    <summary className="small muted">{tr('제거됨 {n}대', { n: gone.length })}</summary>
                    <div className="col" style={{ gap: 6, marginTop: 6 }}>
                      {gone.map((n) => (
                        <div key={n.id} className="col" style={{ gap: 4 }}>
                          <span className="row between">
                            <b className="muted"><NodeName id={n.id} /></b>
                            <span className="row" style={{ gap: 6 }}>
                              <Badge tone="un" title={tr('클러스터에서 제거된 노드입니다. 남은 자원을 보이려 목록에 남습니다')}>
                                {tr('제거됨')}</Badge>
                              <Link to={`/c/nodes/${n.id}`} className="small">
                                {tr('자세히 →')}</Link>
                            </span>
                          </span>
                          {n.memory && <UsageBar label={tr('메모리')} used={n.memory.used} total={n.memory.total} text={`${fmtBytes(n.memory.used)}/${fmtBytes(n.memory.total)}`} />}
                          {n.disk && <UsageBar label={tr('디스크')} used={n.disk.used} total={n.disk.total} text={`${pct(n.disk.used, n.disk.total)}%`} />}
                        </div>
                      ))}
                    </div>
                  </details>
                )}
                <span className="small muted">
                  {p.nodes.length - gone.length}{tr('대')}{p.voters ? tr(' · 투표 노드 {voters} · 과반 {quorum}', { voters: p.voters ?? 0, quorum: p.quorum ?? 0 }) : ''}{p.revision ? tr(' · 기준 버전 {revision}', { revision: p.revision }) : ''}
                </span>
              </Card>
              <div className="primary col" style={{ gap: 20 }}>
                <Card title={tr('노드 간 연결')} actions={<Refresh q={mesh} />}>
                  <Load q={mesh}>
                    {(m) => (
                      <>
                        <MeshGraph nodes={p.nodes} links={m} selected={selected} onSelect={setSel} onLink={(l) => setLink(`${l.a}/${l.b}`)} />
                        <div className="row small muted">
                          <span>
                            <span style={{ color: 'var(--ok-strong)' }}>━</span> {' '}{tr('연결됨')}</span>
                          <span>
                            <span style={{ color: 'var(--wa-strong)' }}>┅</span> {' '}{tr('느림·손실')}</span>
                          <span>
                            <span style={{ color: 'var(--danger)' }}>━✕━</span> {' '}{tr('끊김')}</span>
                          <span>
                            <span style={{ color: 'var(--faint)' }}>╌</span> {' '}{tr('가입 대기')}</span>
                          <span>{tr('▶ 연결을 연 쪽 → 받은 쪽 (모르면 화살표 없음)')}</span>
                        </div>
                        <div className="table-wrap">
                          <table className="tbl">
                            <thead>
                              <tr>
                                <th>{tr('링크')}</th>
                                <th>{tr('상태')}</th>
                                <th>{tr('지연 · 손실')}</th>
                                <th>{tr('마지막 관측')}</th>
                              </tr>
                            </thead>
                            <tbody>
                              {m.map((l) => (
                                <tr key={`${l.a}-${l.b}`} className={selected && (l.a === selected || l.b === selected) ? 'selected' : ''} style={{ cursor: 'pointer' }} onClick={() => setLink(`${l.a}/${l.b}`)}>
                                  <td>{linkName(l)}</td>
                                  <td>
                                    <Badge tone={l.state === 'up' ? 'ok' : l.state === 'slow' ? 'wa' : l.state === 'down' ? 'er' : 'un'}>{{ up: tr('연결됨'), slow: tr('느림'), down: tr('끊김'), pending: tr('가입 대기') }[l.state]}</Badge>
                                    {l.stale && (
                                      <>
                                        {' '}
                                        <Badge tone="wa">{tr('오래된 관측')}</Badge>
                                      </>
                                    )}
                                  </td>
                                  <td>{l.rttMs !== undefined ? `${l.rttMs} ms${l.lossPct ? tr(' · 손실 {lossPct}%', { lossPct: l.lossPct }) : ''}` : '—'}</td>
                                  <td className="muted">{l.observedAt ? ago(l.observedAt) : '—'}</td>
                                </tr>
                              ))}
                            </tbody>
                          </table>
                        </div>
                        <span className="small muted">{tr('지연·손실은 노드가 아직 재지 않으면 비어 있습니다.')}</span>
                      </>
                    )}
                  </Load>
                </Card>
                {selected && (
                  <Card title={tr('{selected} 디스크', { selected })} actions={<Refresh q={disks} />}>
                    <Load q={disks}>{(d) => <DisksTable disks={d} />}</Load>
                    <span className="small muted">
                      {tr('사용량은 관측값이며 사용 한도 보장이 아닙니다. 같은 파일 시스템을 공유하는 경로는 남은 공간을 한 번만 셉니다. 시스템·컨테이너 디스크 사용량은 아직 보여 주지 않습니다.')}</span>
                  </Card>
                )}
              </div>
            </div>
          );
        }}
      </Load>
      {openLink && <LinkDrawer l={openLink} onClose={() => setLink(undefined)} onDone={() => void mesh.refresh()} />}
      {shellSettings && <ShellSettingsDialog onClose={() => (setShellSettings(false), void shell.q.refresh())} />}
      {rowMenu && (
        <ContextMenu
          at={rowMenu.at}
          onClose={() => setRowMenu(undefined)}
          items={rowMenuItems(rowMenu.node)}
        />
      )}
      {adding && <AddServerWizard initial={adding.node} onClose={() => (setAdding(undefined), void nodes.refresh())} />}
    </>
  );
}

export function ConsensusPage() {
  const r = usePoll((s) => raft(s), [], DEFAULT_POLL_MS, raftLive);
  const led = usePoll((s) => ledger(s), [], DEFAULT_POLL_MS, raftLive);
  const cq = usePoll((s) => raftCompact(s), [], DEFAULT_POLL_MS, raftCompactLive);
  const [rotating, setRotating] = useState(false);
  const [compacting, setCompacting] = useState(false);
  const [lastOpen, setLastOpen] = useState(false);
  const cMissing = cq.error instanceof ApiError && (cq.error.status === 404 || cq.error.status === 405);
  const cRun = cq.data?.last;
  const cBusy = cRun?.state === 'running';
  const toast = useToast();
  // 압축 진행은 raft-compact 변경 알림으로 다시 읽고(묶어서), 끝나면 알림을 띄운다.
  const wasBusy = useRef<string | undefined>(undefined);
  useEffect(() => {
    if (cBusy) wasBusy.current = cRun?.id ?? cRun?.at;
    else if (cRun && wasBusy.current === (cRun.id ?? cRun.at)) {
      wasBusy.current = undefined;
      toast(compactDoneText(cRun), cRun.state === 'failed' ? 'er' : 'info');
    }
  }, [cBusy, cRun, toast]);
  return (
    <>
      <PageHeader title={tr('노드')} ids="UI-17" actions={<Refresh q={r} />} />
      <ServerTabs />
      <HelpBox terms={tr('합의 (quorum) · 리더 (leader) · 임기 (term) · 커밋 위치 (commit index) · 스냅샷 (snapshot) · 합의 로그 압축 (Raft log compaction)')}>
        <b>{tr('이 탭은')}</b> {' '}{tr('클러스터가 결정을 내릴 수 있는 상태인지, 몇 대까지 멈춰도 되는지, 투표 노드마다 얼마나 따라왔는지 보여 줍니다.')}</HelpBox>
      <Load q={r} what={tr('합의 상태를 불러오지 못했습니다')}>
        {(v) => (
          <>
            <div className="grid tiles">
              <Tile label={tr('합의')} value={v.quorum ? tr('확보') : tr('없음')} tone={v.quorum ? 'ok' : 'er'} sub={tr('리더 {p0} · 임기 {term}', { p0: v.leader ? nodeName(v.leader) : tr('없음'), term: v.term })} />
              <Tile label={tr('커밋 위치')} value={v.commitIndex.toLocaleString()} sub={tr('구성 버전 {p0}', { p0: v.configIndex.toLocaleString() })} />
              <Tile label={tr('멈춰도 되는 노드')} value={tr('{tolerate}대', { tolerate: v.tolerate })} sub={tr('투표 노드 {voters}{p1} · 과반 {quorumSize}', { voters: v.voters, p1: v.responding !== undefined ? tr(' · 응답 {responding}', { responding: v.responding }) : '', quorumSize: v.quorumSize })} />
              <Tile label={tr('스냅샷')} value={v.snapshotIndex?.toLocaleString() ?? '—'} sub={v.snapshotAt ? tr('{p0} 찍음{p1}', { p0: fmtTime(v.snapshotAt), p1: v.observedBy ? tr(' · {observedBy} 관측', { observedBy: v.observedBy }) : '' }) : tr('아직 없음')} />
            </div>
            {compacting && cq.data && <CompactDialog v={v} c={cq.data} onClose={() => setCompacting(false)} onDone={() => cq.refresh()} />}
            {lastOpen && cRun && (
              <Drawer title={tr('수동 압축 {p0}', { p0: fmtTime(cRun.at) })} onClose={() => setLastOpen(false)}>
                <KV
                  items={[
                    [tr('상태'), `${cRun.state === 'running' ? tr('진행 중') : cRun.state === 'done' ? tr('완료') : tr('일부 실패')} · ${cRun.nodes.filter((x) => x.state === 'done').length}/${cRun.nodes.length}`],
                    [tr('요청'), `${cRun.by} · ${cRun.mode === 'minimal' ? tr('보관 로그까지 줄이기') : tr('보관 로그 유지')}`],
                    ...cRun.nodes.map((x): [string, string] => [x.node, compactNodeText(x)]),
                    ...(cRun.id ? ([[tr('작업 기록'), cRun.id]] as [string, string][]) : []),
                  ]}
                />
              </Drawer>
            )}
            {rotating && led.data?.epoch !== undefined && (
              <LedgerDialog
                epoch={led.data.epoch}
                quorum={tr('{p0} · 투표 노드 {voters}', { p0: v.quorum ? tr('확보') : tr('없음'), voters: v.voters })}
                onClose={() => setRotating(false)}
                onDone={() => led.refresh()}
              />
            )}
            {v.tolerate === 0 && <div className="note wa">{tr('투표 노드가 한 대라도 멈추면 합의를 잃습니다. 투표 노드를 3대 이상으로 두면 1대까지 견딥니다.')}</div>}
            <Card title={tr('투표 노드별 복제')}>
              <div className="table-wrap">
                <table className="tbl">
                  <thead>
                    <tr>
                      <th>{tr('노드')}</th>
                      <th>{tr('역할')}</th>
                      <th>{tr('복제 위치')}</th>
                      <th>{tr('뒤처짐')}</th>
                      <th>{tr('적용 위치')}</th>
                      <th>{tr('마지막 연락')}</th>
                      <th>{tr('로그 크기')}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {v.members.map((m) => (
                      <tr key={m.node}>
                        <td>
                          <Link to={`/c/nodes/${m.node}`}><NodeName id={m.node} /></Link> {m.node === v.leader && <Badge tone="tag">{tr('리더')}</Badge>}
                        </td>
                        <td>
                          {roleText(m)}
                          {m.stale && (
                            <>
                              {' '}
                              <Badge tone="wa">{tr('오래된 관측')}</Badge>
                            </>
                          )}
                        </td>
                        <td>{m.match?.toLocaleString() ?? '—'}</td>
                        <td style={{ color: (m.lag ?? 0) > 100 ? 'var(--er)' : undefined }}>{m.lag ?? '—'}</td>
                        <td>{m.applied?.toLocaleString() ?? '—'}</td>
                        <td className="muted">{m.lastContactAt ? ago(m.lastContactAt) : '—'}</td>
                        <td>{fmtBytes(m.logBytes)}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </Card>
            <FeaturesCard />
            <div className="grid-2">
              <Card title={tr('리더 선거 · 구성 변경 기록')}>
                <KV items={v.events.map((e) => [fmtTime(e.at), e.text])} />
              </Card>
              <Card title={tr('스냅샷 · 원장 유지보수')} actions={<span className="small muted">{tr('고급 · 시스템 관리자')}</span>}>
                <KV
                  items={[
                    [tr('마지막 스냅샷'), v.snapshotAt ? tr('위치 {p0} · {p1}{p2}', { p0: v.snapshotIndex?.toLocaleString() ?? '—', p1: fmtTime(v.snapshotAt), p2: v.observedBy ? tr(' · {observedBy} 관측', { observedBy: v.observedBy }) : '' }) : tr('아직 없음')],
                    [tr('원장(ledger) 세대'), led.data?.epoch !== undefined ? `epoch ${led.data.epoch}` : led.error ? tr('읽지 못함') : tr('웹 서버가 아직 알려 주지 않음')],
                    ...(cq.data ? ([[tr('로그 보관'), tr('스냅샷 뒤 {p0}건 유지 · 노드마다 {p1}', { p0: cq.data.retain.toLocaleString(), p1: compactRange(v.members.map((x) => x.logBytes)) })]] as [string, React.ReactNode][]) : []),
                    [
                      tr('마지막 수동 압축'),
                      cMissing ? (
                        <span className="muted" key="c">{tr('서버 기능 대기')}</span>
                      ) : cBusy && cRun ? (
                        <CompactProgress key="c" run={cRun} />
                      ) : cRun ? (
                        <button type="button" key="c" className="linkish" onClick={() => setLastOpen(true)}>
                          {compactSummary(cRun)}
                        </button>
                      ) : (
                        tr('아직 없음')
                      ),
                    ],
                  ]}
                />
                {cRun?.state === 'failed' &&
                  cRun.nodes
                    .filter((x) => x.state === 'failed')
                    .map((x) => (
                      <div key={x.node} className="note er small">
                        <b><NodeName id={x.node} /> {' '}{tr('압축 실패')}</b> · {x.error ?? tr('원인 모름')}{tr('. 기존 스냅샷과 로그는 그대로입니다. 다른 노드는 계속했습니다.')}</div>
                    ))}
                <span className="small muted">
                  <b>{tr('지금 압축 (compact)')}</b>{tr('은 고른 노드가 바로 스냅샷을 찍고 그 앞의 로그를 지웁니다. 결정 저장은 멈추지 않으며 노드마다 따로 합니다. 원장 교체는 확인 다이얼로그(이름 재입력)를 거칩니다. 둘 다 작업 기록에 남습니다.')}</span>
                <div className="row">
                  <button type="button"
                    className="btn"
                    disabled={cMissing || !cq.data || cBusy}
                    title={cMissing ? tr('서버 기능 대기') : cBusy ? tr('이미 압축 중입니다. 끝난 뒤 다시 누를 수 있습니다.') : undefined}
                    onClick={() => setCompacting(true)}
                  >
                    {tr('지금 압축…')}</button>
                  <button type="button"
                    className="btn danger"
                    disabled={led.data?.epoch === undefined || !v.quorum}
                    title={led.data?.epoch === undefined ? tr('웹 서버가 원장 세대를 아직 알려 주지 않습니다') : !v.quorum ? tr('합의가 없어 지금은 바꿀 수 없습니다') : undefined}
                    onClick={() => setRotating(true)}
                  >
                    {tr('원장 교체…')}</button>
                </div>
              </Card>
            </div>
          </>
        )}
      </Load>
    </>
  );
}

/** 기능 집합 (canvas v268 'SFCP 기능'을 group › set › version으로 나눔): 집합마다 클러스터가 쓰는 버전, 노드마다 알린 기능 */
function FeaturesCard() {
  const q = usePoll((s) => clusterFeatures(s), [], 0, serversLive);
  const missing = q.error instanceof ApiError && (q.error.status === 404 || q.error.status === 405);
  if (missing) return null;
  const f = q.data;
  return (
    <Card title={tr('기능 집합')} actions={f && <span className="small muted">{tr('프로토콜 major {a} · 노드마다 보고한 기능으로 계산', { a: f.major })}</span>}>
      <Load q={q} what={tr('기능 집합을 불러오지 못했습니다')} rows={3}>
        {(f) => (
          <>
            {f.groups.length === 0 ? (
              <span className="muted">{tr('이 판에는 아직 추가 기능이 없습니다.')}</span>
            ) : (
              <div className="table-wrap">
                <table className="tbl">
                  <thead>
                    <tr>
                      <th>{tr('그룹')}</th>
                      <th>{tr('기능 집합')}</th>
                      <th>{tr('버전')}</th>
                      <th>{tr('클러스터가 쓰는 버전')}</th>
                      <th>{tr('최신을 막는 노드')}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {f.groups.flatMap((g) =>
                      g.sets.map((set) => (
                        <tr key={set.name}>
                          <td className="mono">{g.name}</td>
                          <td className="mono">{set.name.startsWith(`${g.name}-`) ? set.name.slice(g.name.length + 1) : set.name}</td>
                          <td>
                            {set.versions.map((v) => (
                              <div key={v.name}>
                                <b className="mono">v{v.version}</b> {v.postfix && v.postfix !== 'mainline' && <Badge tone="wa">{v.postfix.toLowerCase()}</Badge>}
                                {v.desc && ` · ${v.desc}`}
                              </div>
                            ))}
                          </td>
                          <td>{set.cluster > 0 ? <Badge tone="ok">v{set.cluster}</Badge> : <Badge tone="un">{tr('쓰지 않음')}</Badge>}</td>
                          <td className={set.behind.length ? undefined : 'muted'}>{set.behind.length ? set.behind.join(', ') : '—'}</td>
                        </tr>
                      )),
                    )}
                  </tbody>
                </table>
              </div>
            )}
            {f.nodes.length > 0 && (
              <div className="table-wrap">
                <table className="tbl">
                  <thead>
                    <tr>
                      <th>{tr('노드')}</th>
                      <th>{tr('빌드')}</th>
                      <th>{tr('지금 연결')}</th>
                      <th>{tr('알린 기능')}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {f.nodes.map((n) => (
                      <tr key={n.node}>
                        <td>
                          <Link to={`/c/nodes/${n.node}`}><NodeName id={n.node} /></Link>
                        </td>
                        <td className="mono small">{n.build ?? '—'}</td>
                        <td>{n.seen ? <Badge tone="ok">{tr('연결됨')}</Badge> : <Badge tone="wa">{n.build ? tr('끊김 · 마지막 보고{p0}', { p0: n.reportedAt ? ` ${ago(new Date(n.reportedAt * 1000).toISOString())}` : '' }) : tr('보고 없음')}</Badge>}</td>
                        <td className="mono small">{n.features.length ? n.features.join(', ') : <span className="muted">{n.build ? tr('없음 ({build} 기본 기능)', { build: n.build }) : tr('없음')}</span>}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
            <span className="small muted">
              {tr('클러스터는 모든 노드가 가진 가장 높은 mainline 버전을 씁니다. 접미사가 붙은 버전(예: preview)은 두 노드가 똑같이 알릴 때만 그 둘 사이에서 쓰고, 기록(Raft)에는 쓰지 않습니다. 끊긴 노드는 마지막 보고로 세고, 보고가 없는 노드가 하나라도 있으면 아무 기능도 쓰지 않습니다.')}</span>
          </>
        )}
      </Load>
    </Card>
  );
}

/** 원장 교체(rotate-ledger). expected = 지금 세대, payload = 다음 세대. 되돌릴 수 없어 다음 세대를 입력해 확인한다. */
function LedgerDialog({ epoch: now, quorum, onClose, onDone }: { epoch: number; quorum: string; onClose: () => void; onDone: () => void }) {
  // 열 때의 세대로 고정한다(적용 뒤 목록이 새로 읽혀도 다이얼로그 내용은 그대로).
  const [epoch] = useState(now);
  const m = useMutation();
  const [confirm, setConfirm] = useState('');
  const [why, setWhy] = useState<'busy' | 'moved'>();
  const want = `epoch ${epoch + 1}`;
  // sfcd는 진행 중 작업과 세대가 이미 바뀐 경우를 같은 condition-failed로 준다. 세대를 다시 읽어 나눈다.
  const done = (o?: OpView) => {
    if (o?.state === 'applied') onDone();
    if (o?.state === 'failed' && o.resultCode === 1)
      void ledger().then(
        (l) => (setWhy(l.epoch === epoch ? 'busy' : 'moved'), onDone()),
        () => undefined,
      );
  };
  return (
    <Dialog
      title={tr('원장을 교체할까요?')}
      danger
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
            <button type="button" className="btn danger solid" disabled={confirm.trim() !== want || m.busy} onClick={() => void m.run('/ledger/rotate', { expected: epoch }).then(done)}>
              {tr('원장 교체')}</button>
          </>
        )
      }
    >
      <p>{tr('합의 원장(ledger)을 새 세대(epoch {a})로 교체합니다. 교체하는 동안 잠깐 결정 저장이 멈춥니다. 되돌릴 수 없고 작업 기록에 남습니다.', { a: epoch + 1 })}</p>
      <KV
        items={[
          [tr('현재 세대'), `epoch ${epoch}`],
          [tr('합의'), quorum],
        ]}
      />
      <Field label={<>{tr('확인하려면')}{' '}<b className="mono">{want}</b>{tr('을(를) 입력하세요')}</>}>
        <input className="mono" value={confirm} onChange={(e) => setConfirm(e.target.value)} disabled={!!m.op} />
      </Field>
      <MutationError error={m.error} />
      {m.op && (
        <>
          {why === 'busy' && <div className="note wa">{tr('끝나지 않은 작업(데이터 저장소·앱·보관함·저장 경로 등)이 있어 지금은 교체할 수 없습니다. 진행 중인 작업이 끝난 뒤 다시 하세요.')}</div>}
          {why === 'moved' && <div className="note wa">{tr('다른 사람이 먼저 원장을 교체했습니다. 창을 닫고 지금 세대를 확인하세요.')}</div>}
          <OpPanel op={m.op} onChange={(o: OpView) => (m.setOp(o), done(o))} />
        </>
      )}
    </Dialog>
  );
}

const ROLE_KO: Record<string, string> = { leader: tr('투표 노드 · 리더'), follower: tr('투표 노드'), candidate: tr('투표 노드 · 선거 중'), 'non-voter': tr('투표권 없음'), pending: tr('가입 대기') };
/** 데몬 #367의 role이 있으면 그걸, 없으면 suffrage로 */
const roleText = (m: RaftView['members'][number]) => (m.role ? ROLE_KO[m.role.toLowerCase()] ?? m.role : m.voter ? tr('투표 노드') : tr('투표권 없음'));
const compactRange = (bs: (number | undefined)[]) => {
  const xs = bs.filter((b): b is number => !!b && b > 0);
  if (!xs.length) return '—';
  const lo = Math.min(...xs);
  const hi = Math.max(...xs);
  return fmtBytes(lo) === fmtBytes(hi) ? fmtBytes(lo) : `${fmtBytes(lo)}~${fmtBytes(hi)}`;
};
function compactNodeText(x: RaftCompactRun['nodes'][number]): string {
  if (x.state === 'queued') return tr('기다리는 중');
  if (x.state === 'running') return tr('스냅샷 쓰는 중{p0}', { p0: x.snapshotBytes ? ` · ${fmtBytes(x.snapshotBytes)}` : '' });
  if (x.state === 'skipped') return tr('건너뜀 · {p0}', { p0: x.error ?? tr('응답하지 않음') });
  if (x.state === 'failed') return tr('실패 · {p0}', { p0: x.error ?? tr('원인 모름') });
  return tr('스냅샷 {p0} · {p1} → {p2}{p3}', { p0: x.snapshotIndex?.toLocaleString() ?? '—', p1: fmtBytes(x.logBytesBefore), p2: fmtBytes(x.logBytesAfter), p3: x.durationMs ? tr(' · {p0}초', { p0: (x.durationMs / 1000).toFixed(1) }) : '' });
}
function compactSummary(r: RaftCompactRun): string {
  const done = r.nodes.filter((x) => x.state === 'done');
  const before = done.reduce((a, x) => a + (x.logBytesBefore ?? 0), 0);
  const after = done.reduce((a, x) => a + (x.logBytesAfter ?? 0), 0);
  if (r.state === 'running') return tr('{p0} · {by} · 진행 중 {length}/{length2}', { p0: fmtTime(r.at), by: r.by, length: done.length, length2: r.nodes.length });
  return `${fmtTime(r.at)} · ${r.nodes.map((x) => nodeName(x.node)).join('·')} · ${r.by}${done.length ? tr(' · 로그 {p0} → {p1}', { p0: fmtBytes(before), p1: fmtBytes(after) }) : ''}`;
}

function compactDoneText(r: RaftCompactRun): string {
  const done = r.nodes.filter((x) => x.state === 'done');
  const before = done.reduce((a, x) => a + (x.logBytesBefore ?? 0), 0);
  const after = done.reduce((a, x) => a + (x.logBytesAfter ?? 0), 0);
  const sizes = done.length ? tr(' · 로그 합계 {p0} → {p1}', { p0: fmtBytes(before), p1: fmtBytes(after) }) : '';
  if (r.state === 'failed') return tr('압축을 마쳤지만 {p0}대가 실패했습니다. {length}/{length2}대 완료{sizes}.', { p0: r.nodes.length - done.length, length: done.length, length2: r.nodes.length, sizes });
  return tr('압축을 마쳤습니다. {length}대 모두 새 스냅샷{sizes}.', { length: done.length, sizes });
}

/** 압축 진행: 다른 진행 표시(배포 후 확인 등)와 같은 팝오버 */
function CompactProgress({ run }: { run: RaftCompactRun }) {
  const done = run.nodes.filter((x) => x.state === 'done' || x.state === 'failed' || x.state === 'skipped').length;
  const running = run.nodes.some((x) => x.state === 'running') ? 0.5 : 0;
  const w = Math.round(((done + running) / Math.max(1, run.nodes.length)) * 100);
  return (
    <Popover
      button={
        <span className="small">
          {tr('진행 보기 ·')}{' '}<Badge tone="pr">{tr('압축 중')}{' '}{done}/{run.nodes.length}</Badge>
        </span>
      }
      className="linkish"
      width={360}
      align="left"
    >
      {() => (
        <div style={{ display: 'grid', gap: 8 }}>
          <b>
            {tr('합의 로그 압축 · {a}대 중 {b}대 완료', { a: run.nodes.length, b: done })}</b>
          <div className="steps-list">
            {run.nodes.map((x) => (
              <div key={x.node}>
                <i className={x.state === 'done' ? 'ok' : x.state === 'running' ? 'pr' : x.state === 'failed' ? 'er' : ''} />
                <span>
                  <NodeName id={x.node} /> <span className="muted">{x.state === 'queued' ? '' : compactNodeText(x)}</span>
                </span>
              </div>
            ))}
          </div>
          <span className="bar">
            <i style={{ width: `${w}%` }} />
          </span>
        </div>
      )}
    </Popover>
  );
}

const COMPACT_STATE: Record<string, string> = { queued: tr('대기'), running: tr('진행 중'), done: tr('끝'), failed: tr('실패'), skipped: tr('건너뜀') };
function CompactDialog({ v, c, onClose, onDone }: { v: RaftView; c: RaftCompactView; onClose: () => void; onDone: () => void }) {
  const voters = v.members.filter((x) => x.voter);
  // 5초 넘게 응답이 없으면 고를 수 없다.
  const alive = (x: RaftView['members'][number]) => !!x.lastContactAt && Date.now() - Date.parse(x.lastContactAt) < 5000;
  const [pick, setPick] = useState(() => new Set(voters.filter((x) => x.node === v.leader || alive(x)).map((x) => x.node)));
  const [mode, setMode] = useState<'keep' | 'minimal'>('keep');
  const [serial, setSerial] = useState(true);
  const m = useMutation();
  const cols = { gridTemplateColumns: '28px 0.8fr 1.2fr 1fr 0.8fr' };
  const picked = [...pick].sort();
  // 미리보기는 고른 노드·방식이 바뀔 때마다 다시 읽는다(데몬 #387)
  const plan = usePoll((s) => (picked.length ? raftCompactPlan(picked, mode, serial, s) : Promise.resolve(undefined)), [picked.join(','), mode, serial], 0, raftLive);
  const changed = m.error instanceof ApiError && m.error.code === 'plan-changed';
  // 접수 뒤 진행은 /raft/compactions/op-<opId>에서 끝날 때까지 읽는다
  const operation = m.op?.state === 'applied' ? `op-${m.op.id}` : undefined;
  const prog = usePoll((s) => (operation ? raftCompaction(operation, s) : Promise.resolve(undefined)), [operation], 0, raftCompactLive);
  const complete = !!prog.data?.complete;
  const { setInterval: setProgInterval } = prog;
  useEffect(() => setProgInterval(operation && !complete ? 2000 : 0), [operation, complete, setProgInterval]);
  const send = () => {
    // 거절(구성 바뀜 등) 뒤에는 새 작업으로
    if (m.error && !uncertain(m.error)) m.reset();
    return m.run('/raft/compact', { nodes: picked, mode, serial, plan: plan.data!.plan }).then((o) => o?.state === 'applied' && onDone());
  };
  return (
    <Dialog
      title={tr('합의 로그 지금 압축 (compact)')}
      width={560}
      onClose={onClose}
      footer={
        m.op ? (
          <button type="button" className="btn primary" onClick={onClose}>
            {tr('닫기')}</button>
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              {tr('취소')}</button>
            <button type="button" className="btn primary" disabled={!pick.size || m.busy || !plan.data?.plan} onClick={() => void send()}>
              {tr('압축 시작')}</button>
          </>
        )
      }
    >
      {prog.data && (
        <div className={`note small ${prog.data.failed ? 'er' : prog.data.complete ? 'ok' : 'info'}`}>
          {prog.data.complete ? tr('압축 끝') : tr('압축 중')} {' '}{tr('· 완료')}{' '}{prog.data.done}/{prog.data.total}
          {prog.data.running ? tr(' · 진행 {running}', { running: prog.data.running }) : ''}
          {prog.data.queued ? tr(' · 대기 {queued}', { queued: prog.data.queued }) : ''}
          {prog.data.failed ? tr(' · 실패 {failed}', { failed: prog.data.failed }) : ''}
          {prog.data.skipped ? tr(' · 건너뜀 {skipped}', { skipped: prog.data.skipped }) : ''}
          {prog.data.nodes.length > 0 && <div>{prog.data.nodes.map((x) => `${nodeName(x.node)} ${COMPACT_STATE[x.state] ?? x.state}${x.code ? ` (${x.code})` : ''}`).join(' · ')}</div>}
        </div>
      )}
      <div className="gtbl">
        <div className="gr th" style={cols}>
          <span />
          <span>{tr('노드')}</span>
          <span>{tr('역할')}</span>
          <span>{tr('스냅샷 뒤 로그')}</span>
          <span>{tr('로그 크기')}</span>
        </div>
        {voters.map((x) => {
          const ok = x.node === v.leader || alive(x);
          return (
            <div key={x.node} className="gr" style={cols} title={ok ? undefined : tr('{node}가 응답하지 않아 고를 수 없습니다. 응답하는 노드만 압축할 수 있습니다.', { node: nodeName(x.node) })}>
              <input type="checkbox" aria-label={tr('{node} 압축', { node: nodeName(x.node) })} disabled={!ok || !!m.op} checked={pick.has(x.node)} onChange={(e) => setPick((p) => (e.target.checked ? new Set([...p, x.node]) : new Set([...p].filter((n) => n !== x.node))))} />
              <span><NodeName id={x.node} /></span>
              <span>{x.node === v.leader ? tr('리더') : tr('팔로워{p0}', { p0: x.lag ? tr(' · {p0} 뒤처짐', { p0: x.lag.toLocaleString() }) : '' })}{ok ? '' : tr(' · 응답 없음')}</span>
              <span>{c.entries[x.node] !== undefined ? tr('{p0}건', { p0: c.entries[x.node].toLocaleString() }) : '—'}</span>
              <span>{fmtBytes(x.logBytes)}</span>
            </div>
          );
        })}
      </div>
      <label className="check">
        <input type="radio" name="compact-mode" checked={mode === 'keep'} disabled={!!m.op} onChange={() => setMode('keep')} />
        <span>
          {tr('보관 로그 유지 (스냅샷 뒤 {a}건)', { a: c.retain.toLocaleString() })}<br />
          <span className="small muted">{tr('뒤처진 팔로워가 로그로 따라잡을 수 있습니다. 보통 이것으로 충분합니다.')}</span>
        </span>
      </label>
      <label className="check">
        <input type="radio" name="compact-mode" checked={mode === 'minimal'} disabled={!!m.op} onChange={() => setMode('minimal')} />
        <span>
          {tr('보관 로그까지 줄이기 ({a}건만 남김)', { a: c.minimal.toLocaleString() })}<br />
          <span className="small muted">{tr('디스크를 가장 많이 비웁니다. {a}건 넘게 뒤처진 노드는 스냅샷 전체를 다시 받습니다.', { a: c.minimal.toLocaleString() })}</span>
        </span>
      </label>
      <label className="check">
        <input type="checkbox" checked={serial} disabled={!!m.op} onChange={(e) => setSerial(e.target.checked)} />
        <span>
          {tr('한 대씩 차례로 (리더는 마지막)')}<br />
          <span className="small muted">{tr('동시에 하면 디스크 쓰기가 몰립니다.')}</span>
        </span>
      </label>
      {plan.data && !m.op && (
        <span className="small">
          {tr('실행 순서')}{plan.data.parallel ? tr(' (동시에)') : ''}: <b>{plan.data.nodes.map(nodeName).join(plan.data.parallel ? ' · ' : ' → ')}</b> · {plan.data.total}{tr('대')}{plan.data.retain !== undefined ? tr(' · 스냅샷 뒤 {p0}건 남김', { p0: plan.data.retain.toLocaleString() }) : ''}
        </span>
      )}
      {!!plan.error && !m.op && <ErrorBand error={plan.error} what={tr('압축 미리보기를 읽지 못했습니다')} onRetry={plan.refresh} />}
      <div className="note info small">{tr('결정 저장은 멈추지 않습니다. 노드마다 스냅샷을 쓰는 동안(보통 1~3초) 그 노드의 디스크 쓰기가 늘어납니다. 원장 세대(epoch)는 바뀌지 않습니다.')}</div>
      {changed && (
        <div className="note wa small row between">
          <span>{tr('읽는 사이 노드 구성이 바뀌었습니다. 미리보기를 새로 읽은 뒤 다시 시작하세요.')}</span>
          <button type="button" className="btn sm" onClick={() => (m.reset(), plan.refresh())}>
            {tr('새로 읽기')}</button>
        </div>
      )}
      {!changed && <MutationError error={m.error} />}
      {m.op && <OpPanel op={m.op} onChange={(o: OpView) => (m.setOp(o), o.state === 'applied' && onDone())} />}
    </Dialog>
  );
}
