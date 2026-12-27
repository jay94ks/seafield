// SPDX-License-Identifier: Apache-2.0

import { RemoteModeDialog, remoteModeText } from './VolumeRemote';
import { VolumeNodes } from './VolumeNodes';
import { useMemo, useState } from 'react';
import { Link, Navigate, Route, Routes, useNavigate, useParams } from 'react-router-dom';
import { useTenantRole } from '../auth/session';
import { volumes } from '../api/endpoints';
import { Badge, Card, KV, PageHeader } from '../components/ui';
import { Load } from '../components/states';
import { Refresh } from '../components/Refresh';
import { Tabs } from '../components/Tabs';
import { hubNavItems } from '../lib/actions';
import { Menu } from '../components/Menu';
import { RelatedStrip } from '../components/RelatedStrip';
import { ago, fmtBytes } from '../lib/format';
import { paths } from '../lib/paths';
import { volumeRelations } from '../lib/relations';
import { useNodeName } from '../lib/nodeNames';
import { usePoll } from '../lib/usePoll';
import { usePhone } from '../lib/viewport';
import { volumesLive } from '../lib/liveTopics';
import { tr } from '../i18n';
import { BackupCard, CapacityDialog, DeleteVolumeDialog, NO_APP, RestoreCard, useVolumeDetail } from './VolumeOps';
import { MoveCard, MoveDialog, moveBlocked } from './VolumeMove';
import { ResourceUsersDialog } from './ResourceUsers';
import { volKind } from './Shared';
import { NoTenant } from './Deploy';

const NEED = tr('테넌트 관리자 권한 필요');

/** 데이터 저장소 하나의 허브 (UI 개편 P3, devel/notes/ui-p3-hubs.md): 머리 · 관련 줄 · 개요 / 백업·복원·이관 */
export function VolumeDetailPage() {
  const { tenant = '', name = '' } = useParams();
  const { isAdmin, canDeploy } = useTenantRole();
  const phone = usePhone();
  const nodeLabelOf = useNodeName();
  const list = usePoll((s) => volumes(tenant, s, name), [tenant, name], 0, volumesLive(tenant));
  const v = list.data?.items.find((x) => x.name === name);
  const detail = useVolumeDetail(tenant, v);
  const relations = useMemo(() => (v ? volumeRelations(tenant, v, nodeLabelOf) : []), [tenant, v, nodeLabelOf]);
  const [dlg, setDlg] = useState<'users' | 'move' | 'cap' | 'del' | 'remote'>();
  const nav = useNavigate();
  const base = paths.volume(tenant, name);
  const taken = (list.data?.items ?? []).map((x) => x.name);
  if (!tenant) return <NoTenant />;
  return (
    <>
      <PageHeader
        crumbs={
          <>
            <Link to={paths.volumes(tenant)}>{tr('데이터 저장소')}</Link> › {name}
          </>
        }
        title={
          <span className="row">
            {name} {v && (v.movePhase ? <Badge tone="pr">{tr('이관 중')}</Badge> : v.consumers > 0 ? <Badge tone="ok">{tr('사용 중')}</Badge> : <Badge tone="un">{tr('미사용')}</Badge>)}
          </span>
        }
        sub={v ? volKind(v) : undefined}
        ids="UI-60 ~ UI-64"
        actions={
          <>
            <Refresh q={list} />
            {v && (
              <Menu
                label={tr('{name} 작업', { name })}
                items={[
                  { label: tr('쓰는 앱 보기'), onSelect: () => setDlg('users') },
                  ...hubNavItems('volume', { tenant, name }, nav),
                  { label: tr('용량 늘리기…'), onSelect: () => setDlg('cap'), disabledReason: !isAdmin ? tr('시스템 관리자만 바꿀 수 있습니다') : undefined },
                  { label: tr('다른 노드에서 쓰기…'), onSelect: () => setDlg('remote'), disabledReason: !canDeploy ? NEED : v.shareRevision === undefined ? tr('이 서버의 sfcd는 이 설정을 알려 주지 않습니다') : undefined },
                  { label: tr('이관…'), onSelect: () => setDlg('move'), disabledReason: moveBlocked(v, canDeploy) },
                  { label: '', sep: true },
                  { label: v.kind === 'fixed' ? tr('등록 해제…') : tr('삭제…'), danger: true, onSelect: () => setDlg('del'), disabledReason: !canDeploy ? NEED : undefined },
                ]}
              />
            )}
          </>
        }
      />
      {!phone && <RelatedStrip relations={relations} />}
      <Tabs label={tr('데이터 저장소 탭')} items={[{ to: base, label: tr('개요') }, { to: `${base}/ops`, label: tr('백업 · 복원 · 이관') }]} />
      <Load q={list} what={tr('데이터 저장소를 불러오지 못했습니다')}>
        {(p) =>
          !v ? (
            <Navigate to={paths.volumes(tenant)} replace state={{ missing: name, total: p.items.length }} />
          ) : (
            <Routes>
              <Route
                index
                element={
                  <>
                  <Card title={tr('개요')}>
                    <KV
                      items={[
                        [tr('종류'), volKind(v)],
                        [tr('노드'), v.node ? <Link to={paths.node(v.node)}>{nodeLabelOf(v.node)}</Link> : '—'],
                        ...(v.kind === 'fixed' && v.storage ? ([[tr('저장 경로'), v.storage]] as [string, string][]) : []),
                        [tr('쓰는 앱'), v.writer ? `${v.writer} ${tr('(쓰기 앱)')}` : v.consumers > 0 ? `${v.app ? `${v.app} · ` : ''}${tr('컨테이너')} ${v.consumers}${tr('개')}` : tr('없음')],
                        [
                          tr('용량'),
                          <span title={v.usageObservedAt ? tr('{p0} 측정', { p0: ago(v.usageObservedAt) }) : tr('최근 30분 안 측정 없음 (모름)')}>
                            {v.kind === 'fixed' || !v.capacityBytes ? (v.usedBytes !== undefined ? tr('관측 {p0}', { p0: fmtBytes(v.usedBytes) }) : '—') : `${v.usedBytes !== undefined ? fmtBytes(v.usedBytes) : '—'} / ${fmtBytes(v.capacityBytes)}`}
                          </span>,
                        ],
                        [tr('앱을 내려도 보관'), v.retain ? tr('예') : tr('아니오')],
                        [tr('다른 노드'), remoteModeText(v)],
                      ]}
                    />
                    <span className="small muted">{tr('사용량은 소유 노드가 주기적으로 잰 값이고, 최근 30분 안에 잰 값이 없으면 —입니다. 강제 사용 한도나 일관 백업의 증거가 아닙니다.')}</span>
                  </Card>
                  <VolumeNodes tenant={tenant} name={v.name} app={v.app} />
                  </>
                }
              />
              <Route
                path="ops"
                element={
                  <div className="grid-3">
                    <BackupCard tenant={tenant} v={v} q={detail} canDeploy={canDeploy} isAdmin={isAdmin} onChanged={() => void list.refresh()} />
                    <RestoreCard tenant={tenant} v={v} q={detail} canDeploy={canDeploy} taken={taken} onChanged={() => void list.refresh()} />
                    <MoveCard tenant={tenant} v={v} canDeploy={canDeploy} onRefresh={() => void list.refresh()} onStart={() => setDlg('move')} />
                  </div>
                }
              />
            </Routes>
          )
        }
      </Load>
      {v && dlg === 'users' && <ResourceUsersDialog tenant={tenant} kind="volume" name={v.name} app={v.app} onClose={() => setDlg(undefined)} />}
      {v && dlg === 'move' && <MoveDialog tenant={tenant} v={v} onClose={() => setDlg(undefined)} onDone={() => void list.refresh()} />}
      {v && dlg === 'remote' && <RemoteModeDialog tenant={tenant} v={v} onClose={() => setDlg(undefined)} onDone={() => void list.refresh()} />}
      {v && dlg === 'cap' && <CapacityDialog tenant={tenant} v={v} onClose={() => setDlg(undefined)} onDone={() => void list.refresh()} />}
      {v && dlg === 'del' && <DeleteVolumeDialog tenant={tenant} v={v} onClose={() => setDlg(undefined)} onDone={() => void list.refresh()} />}
      {v && !v.app && <span className="small muted">{NO_APP}</span>}
    </>
  );
}
