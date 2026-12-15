// SPDX-License-Identifier: Apache-2.0

import { useMemo, useState } from 'react';
import { Link, Navigate, Route, Routes, useNavigate, useParams } from 'react-router-dom';
import { useTenantRole } from '../auth/session';
import { bridges, networks } from '../api/endpoints';
import { Badge, Card, KV, PageHeader } from '../components/ui';
import { Load } from '../components/states';
import { Refresh } from '../components/Refresh';
import { Tabs } from '../components/Tabs';
import { hubNavItems } from '../lib/actions';
import { Menu } from '../components/Menu';
import { RelatedStrip } from '../components/RelatedStrip';
import { paths } from '../lib/paths';
import { networkRelations } from '../lib/relations';
import { useNodeName } from '../lib/nodeNames';
import { usePoll } from '../lib/usePoll';
import { usePhone } from '../lib/viewport';
import { networksLive } from '../lib/liveTopics';
import { tr } from '../i18n';
import { NoTenant } from './Deploy';
import { bridgesOf } from './Bridges';
import { DeleteNetworkDialog } from './NetworkChange';
import { PacketQueueDialog, packetQueueText } from './NetworkPacketQueue';
import { ResourceUsersDialog } from './ResourceUsers';
import { TunnelsDialog } from './Tunnels';
import { deleting, isLocal, scopeText } from './Shared';

const NEED = tr('테넌트 관리자 권한 필요');

/** 망 하나의 허브 (UI 개편 P3, devel/notes/ui-p3-hubs.md): 머리 · 관련 줄 · 개요 / 도메인 이름 */
export function NetworkDetailPage() {
  const { tenant = '', name = '' } = useParams();
  const { canDeploy } = useTenantRole();
  const phone = usePhone();
  const nav = useNavigate();
  const nodeLabelOf = useNodeName();
  const list = usePoll((s) => networks(tenant, s), [tenant], 0, networksLive(tenant));
  const n = list.data?.items.find((x) => x.name === name);
  // 지우기 대화상자가 이 망에 걸린 브릿지를 보여 주려면 필요하다. 허브 머리가 한 번만 읽는다
  const brs = usePoll((s) => bridges(tenant, s), [tenant], 0, networksLive(tenant));
  const relations = useMemo(() => (n ? networkRelations(tenant, n, nodeLabelOf) : []), [tenant, n, nodeLabelOf]);
  const [dlg, setDlg] = useState<'users' | 'tunnels' | 'queue' | 'del'>();
  const base = paths.network(tenant, name);
  if (!tenant) return <NoTenant />;
  const changing = !!n?.members.some((x) => x.phase);
  const draining = !!n?.members.some((x) => x.draining);
  return (
    <>
      <PageHeader
        crumbs={
          <>
            <Link to={paths.networks(tenant)}>{tr('망')}</Link> › {name}
          </>
        }
        title={
          <span className="row">
            {name}{' '}
            {n && (deleting(n) ? <Badge tone="wa">{tr('지우는 중')}</Badge> : draining ? <Badge tone="wa">{tr('비우는 중')}</Badge> : changing ? <Badge tone="pr">{tr('변경 계획')}</Badge> : <Badge tone="ok">{tr('활성')}</Badge>)}
          </span>
        }
        sub={n ? `${n.kind} · ${scopeText(n)}` : undefined}
        ids="UI-50"
        actions={
          <>
            <Refresh q={list} />
            {n && (
              <>
                <Link className="btn" to={paths.networkChange(tenant, name)}>
                  {changing ? tr('변경 이어 하기') : tr('변경')}
                </Link>
                <Menu
                  label={tr('{name} 작업', { name })}
                  items={[
                    { label: tr('쓰는 앱 보기'), onSelect: () => setDlg('users') },
                    ...(!isLocal(n) ? [{ label: tr('터널 연결 보기…'), onSelect: () => setDlg('tunnels') }] : []),
                    ...hubNavItems('network', { tenant, name }, nav),
                    { label: tr('패킷 큐…'), hint: packetQueueText(n), onSelect: () => setDlg('queue') },
                    { label: '', sep: true },
                    { label: tr('지우기…'), danger: true, onSelect: () => setDlg('del'), disabledReason: !canDeploy ? NEED : undefined },
                  ]}
                />
              </>
            )}
          </>
        }
      />
      {!phone && <RelatedStrip relations={relations} />}
      <Tabs label={tr('망 탭')} items={[{ to: base, label: tr('개요') }, { to: `${base}/dns`, label: tr('도메인 이름') }]} />
      <Load q={list} what={tr('망을 불러오지 못했습니다')}>
        {() =>
          !n ? (
            <Navigate to={paths.networks(tenant)} replace />
          ) : (
            <Routes>
              <Route
                index
                element={
                  <>
                    <Card title={tr('개요')}>
                      <KV
                        items={[
                          [tr('종류'), n.kind],
                          [tr('주소 범위'), <span className="mono">{n.cidr || '—'}</span>],
                          [tr('쓰는 범위'), scopeText(n)],
                          [tr('앱'), n.apps === undefined ? '—' : `${n.apps}${n.standalones ? ` ${tr('· 단독')} ${n.standalones}` : ''}`],
                          [tr('패킷 큐'), packetQueueText(n)],
                          [tr('켜진 옵션'), n.toggles.length ? n.toggles.join(', ') : tr('없음')],
                        ]}
                      />
                    </Card>
                    <Card title={tr('참여 노드')}>
                      {n.members.length === 0 ? (
                        <span className="small muted">{[n.nodes.join(', '), n.cidr].filter(Boolean).join(' ') || '—'}</span>
                      ) : (
                        <div className="table-wrap">
                          <table className="tbl">
                            <thead>
                              <tr>
                                <th>{tr('노드')}</th>
                                <th>CIDR</th>
                                <th>{tr('상태')}</th>
                                <th>{tr('패킷 큐')}</th>
                              </tr>
                            </thead>
                            <tbody>
                              {n.members.map((m) => (
                                <tr key={m.node}>
                                  <td>
                                    <Link to={paths.node(m.node)}>{nodeLabelOf(m.node)}</Link>
                                  </td>
                                  <td className="mono">{m.cidr}</td>
                                  <td>{m.draining ? <Badge tone="wa">{tr('비우는 중')}</Badge> : m.phase ? <Badge tone="pr">{m.phase}</Badge> : <Badge tone="ok">{tr('활성')}</Badge>}</td>
                                  <td>{m.packetQueue ? `${m.packetQueue.queuePackets} / ${m.packetQueue.queueBytes}` : '—'}</td>
                                </tr>
                              ))}
                            </tbody>
                          </table>
                        </div>
                      )}
                    </Card>
                  </>
                }
              />
              <Route
                path="dns"
                element={
                  <Card title={tr('도메인 이름')}>
                    {n.dns ? (
                      <KV
                        items={[
                          [tr('도메인 영역'), <span className="mono">{n.dns.zone}</span>],
                          [tr('상태'), n.dns.enabled ? tr('켜짐') : tr('꺼짐')],
                          [tr('자세히'), <Link to={paths.networkDns(tenant, name)}>{tr('도메인 이름 화면에서 보기')}</Link>],
                        ]}
                      />
                    ) : (
                      <span className="small muted">
                        {tr('이 망에는 도메인 영역이 없습니다.')} <Link to={paths.networkDns(tenant, name)}>{tr('도메인 이름 설정')}</Link>
                      </span>
                    )}
                  </Card>
                }
              />
            </Routes>
          )
        }
      </Load>
      {n && dlg === 'users' && <ResourceUsersDialog tenant={tenant} kind="network" name={n.name} onClose={() => setDlg(undefined)} />}
      {n && dlg === 'tunnels' && <TunnelsDialog tenant={tenant} name={n.name} onClose={() => setDlg(undefined)} />}
      {n && dlg === 'queue' && <PacketQueueDialog tenant={tenant} net={n} canEdit={canDeploy} onClose={() => setDlg(undefined)} onDone={() => void list.refresh()} />}
      {n && dlg === 'del' && <DeleteNetworkDialog tenant={tenant} net={n} bridges={bridgesOf(brs.data?.items ?? [], tenant, n.name)} onClose={() => setDlg(undefined)} onDone={() => void list.refresh()} />}
    </>
  );
}
