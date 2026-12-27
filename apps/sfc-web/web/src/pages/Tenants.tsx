// SPDX-License-Identifier: Apache-2.0

import { useRef, useState } from 'react';
import { Link, Route, Routes, useNavigate, useParams, useSearchParams } from 'react-router-dom';
import { useV1Path } from '../layout/Scope';
import { api, ApiError, enc } from '../api/client';
import { appPath, apps, opActionBase, limitPath, networks, nodesOverview, tenantLimits, tenantList, tenantMembers, tenantRetirement, tenantSummaries, users, volumes } from '../api/endpoints';
import { eulReul } from '../lib/josa';
import type { OpView, TenantMember, TenantRetirement } from '../api/types';
import type { DOp } from '../api/dto';
import { useAuth, useSession } from '../auth/session';
import { Badge, Card, Field, HelpBox, PageHeader } from '../components/ui';
import { Empty, Load } from '../components/states';
import { Refresh } from '../components/Refresh';
import { Tabs } from '../components/Tabs';
import { Dialog } from '../components/Dialog';
import { DataTable } from '../components/DataTable';
import { casFailed, MutationError, OpPanel, uncertain, useMutation } from '../components/OpPanel';
import { StepsDialog, type Step } from '../components/StepsDialog';
import { DEFAULT_POLL_MS, usePoll } from '../lib/usePoll';
import { serversLive, tenantLimitsLive, tenantMembersLive, tenantRetireLive, tenantsLive, usersLive } from '../lib/liveTopics';
import { fmtBytes } from '../lib/format';
import { usePhone } from '../lib/viewport';
import { MCards, MDetail, MSec, MTiles, useReadOnlyTop } from '../mobile/ReadOnly';
import { Pick } from '../components/Selector';
import { USER_KIND, userItems } from '../lib/pickSources';
import { tr } from '../i18n';
import { NodeName, nodeName } from '../lib/nodeNames';

function CreateTenantDialog({ onClose, onDone }: { onClose: () => void; onDone: () => void }) {
  const [id, setId] = useState('');
  const m = useMutation();
  const valid = /^[a-z0-9][a-z0-9-]{0,62}$/.test(id);
  return (
    <Dialog
      title={tr('새 테넌트')}
      width={420}
      onClose={onClose}
      footer={
        m.op ? (
          <button type="button" className="btn primary" onClick={() => (onDone(), onClose())}>
            
            {tr('닫기')}
          </button>
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              
              {tr('취소')}
            </button>
            <button type="button" className="btn primary" disabled={!valid || m.busy} onClick={() => void m.submit({ action: 'create-tenant', payload: { ID: id }, tenant: id, target: id })}>
              
              {tr('만들기')}
            </button>
          </>
        )
      }
    >
      <Field label={tr('테넌트 ID')} hint={tr('소문자·숫자·-. 만든 뒤 바꿀 수 없습니다.')} error={id && !valid ? tr('형식이 맞지 않습니다') : undefined}>
        <input value={id} onChange={(e) => setId(e.target.value.trim())} readOnly={!!m.op} />
      </Field>
      <p className="small muted">{tr('만든 뒤 구성원·허용 노드를 따로 설정합니다.')}</p>
      {casFailed(m.op) && <div className="note wa small">{tr('같은 ID의 테넌트가 이미 있습니다.')}</div>}
      <MutationError error={m.error} />
      {m.op && <OpPanel op={m.op} onChange={m.setOp} />}
    </Dialog>
  );
}

export function TenantsPage() {
  return usePhone() ? <MTenants /> : <DesktopTenants />;
}

/** 휴대폰 테넌트 (UI-M11 ④ 모양) */
function MTenants() {
  const session = useSession();
  const { tenant } = useAuth();
  const list = usePoll((s) => tenantList(s), [], 0, tenantsLive);
  const navigate = useNavigate();
  useReadOnlyTop(tr('테넌트'), session.user.systemAdmin ? tr('시스템 관리자') : tr('내 테넌트'), tr('만들기·구성원·허용 노드·종료는 넓은 화면에서'));
  return (
    <Load q={list} what={tr('테넌트를 불러오지 못했습니다')}>
      {(items) => (
        <>
          <MTiles
            items={[
              { label: tr('테넌트'), value: items.length, sub: tr('관리 {length} · 읽기 {length2}', { length: items.filter((t) => t.role === 'manager').length, length2: items.filter((t) => t.role !== 'manager').length }) },
              { label: tr('지금 고른 곳'), value: tenant || '—', sub: tr('위쪽 막대에서 바꿈') },
            ]}
          />
          <MCards
            empty={tr('테넌트가 없습니다.')}
            items={items.map((t) => ({
              key: t.id,
              title: t.id,
              badge: t.role === 'manager' ? ['ok', tr('관리')] : ['un', tr('읽기')],
              lines: [tr('내 권한 {v}', { v: t.role === 'manager' ? tr('읽기 · 배포 · 관리') : tr('읽기') })],
              meta: tr('버전 {revision}', { revision: t.revision }),
              onOpen: () => navigate(`/system/tenants/${t.id}`),
            }))}
          />
        </>
      )}
    </Load>
  );
}

function DesktopTenants() {
  const session = useSession();
  const admin = session.user.systemAdmin;
  const list = usePoll((s) => tenantList(s), [], 0, tenantsLive);
  // 대시보드 시작하기 카드의 '만들기'는 ?new=1로 바로 연다
  const [sp] = useSearchParams();
  const [creating, setCreating] = useState(() => admin && sp.get('new') === '1');
  const sums = usePoll((s) => tenantSummaries(s), [list.data], 0);
  const sum = new Map((sums.data?.items ?? []).map((x) => [x.id, x]));
  const count = (id: string, k: 'members' | 'nodes' | 'apps' | 'networks' | 'volumes') => sum.get(id)?.[k];
  const navigate = useNavigate();
  return (
    <>
      <PageHeader
        title={tr('테넌트')}
        ids="UI-20 · UI-22"
        actions={
          <>
            <Refresh q={list} />
            <button type="button" className="btn primary" disabled={!admin} title={admin ? undefined : tr('시스템 관리자 권한이 필요합니다')} onClick={() => setCreating(true)}>
              
              {tr('테넌트 만들기')}
            </button>
          </>
        }
      />
      <HelpBox terms={tr('테넌트 (tenant) · 구성원 (membership) · 허용 노드 (tenant nodes) · 테넌트 종료 (tenant retirement)')}>
        <b>{tr('이 화면은')}</b>  {tr('팀이나 서비스별로 앱·자원·권한을 나누는 단위인 테넌트를 만들고 구성원과 허용 노드를 정합니다.')}
      </HelpBox>
      {sums.error !== undefined && <div className="note er small">{tr('테넌트별 개수를 불러오지 못했습니다')}</div>}
      <Load q={list}>
        {(items) => (
          <DataTable
            rows={items}
            rowKey={(t) => t.id}
            onRowClick={(t) => navigate(`/system/tenants/${t.id}`)}
            emptyTitle={tr('테넌트가 없습니다')}
            columns={[
              { key: 'id', header: tr('테넌트'), value: (t) => t.id, render: (t) => <Link to={`/system/tenants/${t.id}`}>{t.id}</Link> },
              { key: 'role', header: tr('내 권한'), value: (t) => t.role, render: (t) => (t.role === 'manager' ? tr('관리') : tr('읽기')) },
              {
                key: 'state',
                header: tr('상태'),
                value: (t) => sum.get(t.id)?.phase ?? '',
                render: (t) => {
                  const x = sum.get(t.id);
                  if (!x) return '—';
                  return x.phase === 'retiring' ? <Badge tone="wa">{tr('종료 중')}</Badge> : x.enabled ? <Badge tone="ok">{tr('사용 중')}</Badge> : <Badge tone="un">{tr('꺼짐')}</Badge>;
                },
              },
              ...(
                [
                  ['members', tr('구성원')],
                  ['nodes', tr('허용 노드')],
                  ['apps', tr('앱')],
                  ['networks', tr('망')],
                  ['volumes', tr('저장소')],
                ] as const
              ).map(([k, header]) => ({ key: k, header, value: (t: { id: string }) => count(t.id, k) ?? -1, render: (t: { id: string }) => count(t.id, k) ?? '—' })),
              { key: 'rev', header: tr('버전'), value: (t) => t.revision, render: (t) => t.revision },
            ]}
          />
        )}
      </Load>
      {creating && <CreateTenantDialog onClose={() => setCreating(false)} onDone={list.refresh} />}
    </>
  );
}

/** GET /tenants/{t}(select-tenant). 모양이 아직 정해지지 않아 쓰는 필드만 고른다. */
interface TenantInfo {
  id: string;
  revision?: number;
  /** 그 사람이 읽을 수 있는 허용 노드(select-tenant). 시스템 관리자는 전부 */
  allowedNodes?: string[] | null;
}

export function TenantDetailPage() {
  return usePhone() ? <MTenantDetail /> : <DesktopTenantDetail />;
}

/** 휴대폰 테넌트 상세 (UI-M1 보기만 상세): 구성원 · 허용 노드·사용 한도 */
function MTenantDetail() {
  const p = useParams();
  const id = p.id ?? p.tenant ?? '';
  const session = useSession();
  const admin = session.user.systemAdmin;
  const list = usePoll((s) => tenantList(s), [], 0, tenantsLive);
  const retire = usePoll((s) => (admin ? tenantRetirement(id, s) : Promise.resolve(undefined)), [id, admin], DEFAULT_POLL_MS, tenantRetireLive(id));
  const members = usePoll((s) => tenantMembers(id, s), [id], 0, tenantMembersLive(id));
  const limits = usePoll((s) => tenantLimits(id, s), [id], 0, tenantLimitsLive(id));
  const path = useV1Path().replace(/\/$/, '');
  const nodesTab = path.endsWith('/nodes');
  const base = `/system/tenants/${id}`;
  useReadOnlyTop(id, nodesTab ? tr('허용 노드·사용 한도') : tr('구성원 · 권한'), tr('구성원·허용 노드·한도 바꾸기와 종료는 넓은 화면에서'), [id, nodesTab]);
  const row = list.data?.find((t) => t.id === id);
  const r = retire.data;
  return (
    <>
      <Tabs
        label={tr('테넌트 탭')}
        items={[
          { to: base, label: tr('구성원 · 권한') },
          { to: `${base}/nodes`, label: tr('허용 노드·사용 한도') },
        ]}
      />
      <MDetail
        title={id}
        badge={r?.phase === 'deleted' ? ['un', tr('종료함')] : r?.retiring ? ['wa', tr('종료하는 중')] : row ? (row.role === 'manager' ? ['ok', tr('관리')] : ['un', tr('읽기')]) : undefined}
        rows={[
          [tr('내 권한'), row ? (row.role === 'manager' ? tr('읽기 · 배포 · 관리') : tr('읽기')) : '—'],
          [tr('버전'), <code key="v">{row?.revision ?? '—'}</code>],
          r?.retiring && [tr('종료 진행'), tr('정리 대상 {targetCount} · 닫힘 {closedOwners}/{ownerCount} · 남음 {remainingCount}', { targetCount: r.targetCount, closedOwners: r.closedOwners, ownerCount: r.ownerCount, remainingCount: r.remainingCount })],
        ]}
      />
      {nodesTab ? (
        <Load q={limits} what={tr('사용 한도를 불러오지 못했습니다')}>
          {(ls) => (
            <>
              <MSec>{tr('허용 노드')} {ls.length}</MSec>
              <MCards
                empty={tr('허용 노드가 없습니다.')}
                items={ls.map((l) => ({
                  key: l.node,
                  title: l.node,
                  lines: [tr('CPU {cpus}{v} · 메모리 {fmtBytes}{v2}', { cpus: l.cpus, v: l.nodeCpus ? ` / ${l.nodeCpus}` : '', fmtBytes: fmtBytes(l.memoryBytes), v2: l.nodeMemoryBytes ? ` / ${fmtBytes(l.nodeMemoryBytes)}` : '' }), tr('컨테이너 최대 {maxContainers}', { maxContainers: l.maxContainers })],
                  meta: tr('버전 {revision}', { revision: l.revision }),
                }))}
              />
            </>
          )}
        </Load>
      ) : (
        <Load q={members} what={tr('구성원을 불러오지 못했습니다')}>
          {(ms) => (
            <>
              <MSec>{tr('구성원')} {ms.items.length}</MSec>
              <MCards
                empty={tr('구성원이 없습니다.')}
                items={ms.items.map((m: TenantMember) => ({
                  key: m.user,
                  title: m.username,
                  badge: !m.enabled ? ['un', tr('꺼짐')] : m.role === 'manager' ? ['ok', tr('관리')] : ['un', tr('읽기')],
                  lines: [m.role === 'manager' ? tr('읽기 · 배포 · 관리') : tr('읽기')],
                  meta: tr('버전 {revision}', { revision: m.revision }),
                }))}
              />
            </>
          )}
        </Load>
      )}
    </>
  );
}

function DesktopTenantDetail() {
  const p = useParams();
  const id = p.id ?? p.tenant ?? '';
  const session = useSession();
  const admin = session.user.systemAdmin;
  const info = usePoll(
    async (s) => {
      const [t, list] = await Promise.all([api.get<TenantInfo>(`/tenants/${enc(id)}`, s).catch(() => ({ id }) as TenantInfo), tenantList(s)]);
      const row = list.find((x) => x.id === id);
      return { ...t, revision: row?.revision ?? t.revision ?? 0, role: row?.role };
    },
    [id],
  );
  // 종료를 마친 테넌트는 sfcd가 403·404로 답한다. 그때는 지워진 것으로 본다
  const retire = usePoll((s) => (admin ? tenantRetirement(id, s).catch(goneRetirement) : Promise.resolve(undefined)), [id, admin], DEFAULT_POLL_MS, tenantRetireLive(id));
  const [dlg, setDlg] = useState<'begin' | 'finish'>();
  // 이 화면에서 보낸 종료 시작·마치기가 적용됐는데 아직 종료 상태를 다시 읽지 못한 동안에도 맞게 보인다
  const [sent, setSent] = useState<'begin' | 'finish'>();
  const r = retire.data;
  const gone = r?.phase === 'deleted' || sent === 'finish';
  const retiring = !gone && (r?.retiring || sent === 'begin');
  const done = (kind: 'begin' | 'finish') => {
    setSent(kind);
    retire.refresh();
    if (kind === 'begin') info.refresh();
  };
  const base = `/system/tenants/${id}`;
  return (
    <>
      <PageHeader
        title={tr('테넌트 설정')}
        after={<Badge tone="un">{id}</Badge>}
        ids="UI-21 · UI-16 · UI-22"
        actions={
          <>
            <Refresh q={info} />
            {admin && !gone && !retiring && (
              <button type="button" className="btn danger" disabled={!r} onClick={() => setDlg('begin')}>
                
                {tr('테넌트 종료…')}
              </button>
            )}
          </>
        }
      />
      {!gone && (
        <Tabs
          label={tr('테넌트 탭')}
          items={[
            { to: base, label: tr('구성원 · 권한') },
            { to: `${base}/nodes`, label: tr('한도 · 허용 노드') },
            { to: `${base}/summary`, label: tr('자원 요약') },
          ]}
        />
      )}
      {gone && (
        <div className="note">
          <Badge tone="un">{tr('삭제됨')}</Badge>  {tr('종료를 마쳐 지운 테넌트입니다. 구성원과 허용 노드도 함께 지워졌습니다. 앱 정의는')} <Link to="/deploy/archived">{tr('보관된 앱')}</Link>{tr('에 남아 있습니다.')}
        </div>
      )}
      {retiring && r?.retiring && (
        <Card title={tr('테넌트 종료 진행 · {id}', { id: id })} actions={<Refresh q={retire} />}>
          <div className="table-wrap">
            <table className="tbl">
              <thead>
                <tr>
                  <th>{tr('정리 대상')}</th>
                  <th>{tr('소유')}</th>
                  <th>{tr('닫힘')}</th>
                  <th>{tr('남음')}</th>
                </tr>
              </thead>
              <tbody>
                <tr>
                  <td>{r.targetCount}</td>
                  <td>{r.ownerCount}</td>
                  <td>{r.closedOwners}</td>
                  <td>{r.remainingCount}</td>
                </tr>
              </tbody>
            </table>
          </div>
          <RemainingTable tenant={id} />
          <span className="small muted">{r.remainingCount > 0 ? tr('남음 {remainingCount} · 종료는 아무것도 대신 지우지 않습니다. 위 줄의 할 일로 하나씩 내리거나 지우면 남음이 줄고, 0이 되면 종료 마치기가 켜집니다.', { remainingCount: r.remainingCount }) : r.ready ? tr('남은 것 없음 · 모든 노드가 정리를 마쳤습니다.') : tr('노드들의 정리 보고를 기다립니다.')}</span>
          {r.remaining.length > 0 && (
            <details className="small muted">
              <summary>{tr('자세히 · 정리 대상 ID')}</summary>
              <span className="mono">{r.remaining.join(' · ')}</span>
            </details>
          )}
          {r.operation && (
            <span className="small muted">
              
              {tr('작업')} <span className="mono">{r.operation}</span>
            </span>
          )}
          <div className="row" style={{ justifyContent: 'flex-end' }}>
            <button type="button" className="btn danger sm" disabled={!r.ready} title={r.ready ? undefined : tr('모든 노드가 정리를 마치고 남은 것이 없어야 마칠 수 있습니다')} onClick={() => setDlg('finish')}>
              
              {tr('종료 마치기…')}
            </button>
          </div>
        </Card>
      )}
      {dlg && r && <RetireDialog kind={dlg} tenant={id} status={r} fallbackRevision={info.data?.revision} onClose={() => setDlg(undefined)} onDone={() => done(dlg)} />}
      {!gone && (
        <Load q={info} what={tr('테넌트를 불러오지 못했습니다')}>
          {(d) => (
            <Routes>
              <Route index element={<Members tenant={id} revision={d.revision} canManage={admin || d.role === 'manager'} onDone={info.refresh} />} />
              <Route path="nodes" element={<NodesTab tenant={id} revision={d.revision} allowed={d.allowedNodes ?? undefined} onDone={info.refresh} />} />
              <Route path="summary" element={<SummaryTab tenant={id} />} />
            </Routes>
          )}
        </Load>
      )}
    </>
  );
}

/**
 * 종료 진행 카드의 남은 것 (캔버스 v28 Sync1130Apps ⑤). sfcd 종료는 대신 지우지 않으므로 줄마다 할 일을 둔다.
 * 종료 상태의 remaining은 r… ID라, 줄은 테넌트의 앱·망·데이터 저장소 목록으로 그리고 ID는 자세히 안에 둔다.
 * 할 일은 그 항목 화면의 기존 확인 창을 연다(?down=1 · ?delete=이름).
 */
function RemainingTable({ tenant }: { tenant: string }) {
  const q = usePoll(
    async (s) => {
      const [a, nw, v] = await Promise.all([apps(tenant, s), networks(tenant, s), volumes(tenant, s)]);
      return { a: a.items, nw: nw.items, v: v.items };
    },
    [tenant],
    DEFAULT_POLL_MS,
  );
  const t = `/t/${enc(tenant)}`;
  return (
    <Load q={q} what={tr('남은 앱·망·데이터 저장소를 읽지 못했습니다')}>
      {(d) => {
        const rows = [
          ...d.a.map((a) => ({ key: `a/${a.app}`, kind: tr('앱'), name: a.app, node: '—', state: a.health === 'progressing' ? tr('진행 중') : tr('실행 중'), todo: <Link to={`${appPath(tenant, a.app)}?down=1`}>{tr('앱 내리기…')}</Link> })),
          ...d.nw.map((n) => {
            const used = (n.apps ?? 0) + (n.standalones ?? 0) > 0;
            return { key: `n/${n.name}`, kind: tr('망'), name: n.name, node: n.nodes.join(' · ') || '—', state: used ? tr('앱이 쓰는 중') : tr('쓰는 곳 없음'), todo: used ? <span className="muted">{tr('앱을 먼저 내림')}</span> : <Link to={`${t}/network?delete=${enc(n.name)}`}>{tr('망 지우기…')}</Link> };
          }),
          ...d.v.map((v) => {
            const used = v.consumers > 0;
            return { key: `v/${v.key}`, kind: tr('데이터 저장소'), name: v.name, node: v.node ?? '—', state: used ? tr('앱이 쓰는 중') : tr('쓰는 곳 없음'), todo: used ? <span className="muted">{tr('앱을 먼저 내림')}</span> : <Link to={`${t}/data?delete=${enc(v.name)}`}>{v.kind === 'fixed' ? tr('등록 해제…') : tr('데이터 저장소 지우기…')}</Link> };
          }),
        ];
        if (!rows.length) return <span className="small muted">{tr('이 테넌트에 남은 앱·망·데이터 저장소가 없습니다.')}</span>;
        return (
          <div className="table-wrap">
            <table className="tbl">
              <thead>
                <tr>
                  <th>{tr('종류')}</th>
                  <th>{tr('이름')}</th>
                  <th>{tr('노드')}</th>
                  <th>{tr('상태')}</th>
                  <th>{tr('할 일')}</th>
                </tr>
              </thead>
              <tbody>
                {rows.map((r) => (
                  <tr key={r.key}>
                    <td>{r.kind}</td>
                    <td className="mono">{r.name}</td>
                    <td><NodeName id={r.node} /></td>
                    <td>{r.state}</td>
                    <td>{r.todo}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        );
      }}
    </Load>
  );
}

/** 종료 상태 읽기가 403·404면 테넌트가 지워진 것이다 */
function goneRetirement(e: unknown): TenantRetirement {
  if (e instanceof ApiError && (e.status === 403 || e.status === 404)) return { retiring: false, targetCount: 0, ownerCount: 0, closedOwners: 0, remainingCount: 0, remaining: [], phase: 'deleted', ready: false };
  throw e;
}

function RetireDialog({ kind, tenant, status, fallbackRevision, onClose, onDone }: { kind: 'begin' | 'finish'; tenant: string; status: TenantRetirement; fallbackRevision?: number; onClose: () => void; onDone: () => void }) {
  const m = useMutation();
  const [confirm, setConfirm] = useState('');
  // 대화상자를 연 때의 revision을 expected로 고정한다(다른 사람이 먼저 바꾸면 CAS로 막힌다).
  const [expected] = useState(status.revision ?? fallbackRevision ?? 0);
  const counts = usePoll(
    async (s) => {
      if (kind !== 'begin') return undefined;
      const n = (p: Promise<{ items: unknown[] }>) => p.then((x) => x.items.length).catch(() => undefined);
      const [a, nw, v] = await Promise.all([n(apps(tenant, s)), n(networks(tenant, s)), n(volumes(tenant, s))]);
      return { a, nw, v };
    },
    [tenant, kind],
    0,
  );
  const c = counts.data;
  const path = `/tenants/${enc(tenant)}/retire${kind === 'finish' ? '/finish' : ''}`;
  // 마치기는 시작 뒤 revision이 바뀌므로 처음 보낼 때 상태를 다시 읽어 그 값을 쓴다.
  // 응답을 잃어 같은 opId로 다시 보낼 때는 처음 정한 값을 그대로 써야 op-conflict가 나지 않는다.
  const sent = useRef<number>();
  const send = async () => {
    if (sent.current === undefined) sent.current = kind === 'finish' ? ((await tenantRetirement(tenant).catch(() => undefined))?.revision ?? expected) : expected;
    return m.run(path, { expected: sent.current });
  };
  return (
    <Dialog
      title={kind === 'begin' ? tr('{tenant}{eulReul} 종료할까요?', { tenant: tenant, eulReul: eulReul(tenant) }) : tr('{tenant} 종료를 마칠까요?', { tenant: tenant })}
      danger
      onClose={onClose}
      width={560}
      footer={
        m.op ? (
          <button type="button" className="btn primary" onClick={onClose}>
            
            {tr('닫기')}
          </button>
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              
              {tr('취소')}
            </button>
            <button type="button" className="btn danger solid" disabled={confirm !== tenant || m.busy} onClick={() => void send().then((op) => op?.state === 'applied' && onDone())}>
              {kind === 'begin' ? tr('종료 시작') : tr('종료 마치기')}
            </button>
          </>
        )
      }
    >
      <p>{kind === 'begin' ? tr('새 입장을 막고, 남은 것이 모두 없어질 때까지 기다립니다. 종료는 아무것도 대신 지우지 않습니다. 남은 앱·망·데이터 저장소는 진행 카드에서 하나씩 내리거나 지우세요.') : tr('모든 노드가 정리를 마쳤습니다. 테넌트를 지우고 종료를 끝냅니다. 되돌릴 수 없습니다.')}</p>
      {kind === 'begin' && c && (
        <p className="small muted">
          
          {tr('지금 남은 것:')} {[c.a !== undefined && tr('앱 {a}', { a: c.a }), c.nw !== undefined && tr('망 {nw}', { nw: c.nw }), c.v !== undefined && tr('데이터 저장소 {v}', { v: c.v })].filter(Boolean).join(' · ') || tr('읽지 못함')}
        </p>
      )}
      <Field
        label={
          <>
            
            {tr('확인하려면')} <b className="mono">{tenant}</b>{tr('을(를) 입력하세요')}
          </>
        }
      >
        <input className="mono" value={confirm} onChange={(e) => setConfirm(e.target.value)} disabled={!!m.op} />
      </Field>
      {casFailed(m.op) && <div className="note wa small">{kind === 'begin' ? tr('그 사이 테넌트가 바뀌었거나 이미 종료 중입니다. 닫고 다시 확인하세요.') : tr('그 사이 종료 상태가 바뀌었거나 아직 마칠 수 없습니다. 닫고 다시 확인하세요.')}</div>}
      <MutationError error={m.error} />
      {m.op && <OpPanel op={m.op} onChange={(o: OpView) => (m.setOp(o), o.state === 'applied' && onDone())} />}
    </Dialog>
  );
}

function Members({ tenant, revision, canManage, onDone }: { tenant: string; revision: number; canManage: boolean; onDone: () => void }) {
  const { session } = useAuth();
  const admin = !!session?.user.systemAdmin;
  const list = usePoll((s) => tenantMembers(tenant, s), [tenant], 0, tenantMembersLive(tenant));
  const all = usePoll((s) => (admin ? users(s) : Promise.resolve(undefined)), [admin], 0, usersLive);
  const [user, setUser] = useState('');
  const [role, setRole] = useState<'viewer' | 'manager'>('viewer');
  const [removing, setRemoving] = useState<TenantMember>();
  const m = useMutation();
  // 기대 버전은 테넌트가 아니라 그 구성원 기록의 버전이다(새 구성원은 0). 데몬이 읽어 준다.
  // 실패·거절 뒤에는 새 opId로 보낸다(앞서 실패한 요청을 옛 역할로 다시 보내지 않는다).
  const send = async (target: string, label: string, enabled: boolean, r: 'viewer' | 'manager') => {
    const payload = { Tenant: tenant, User: target, Role: r, Enabled: enabled };
    if (!uncertain(m.error) && (m.op || m.error !== undefined)) m.reset();
    let expected = revision;
    try {
      expected = (await opActionBase('set-membership', payload)).expected;
    } catch {
      // 읽지 못하면 데몬이 거절하게 두고 그대로 보낸다
    }
    const op = await m.submit({ action: 'set-membership', expected, tenant, target: label, payload });
    if (op) {
      list.refresh();
      onDone();
    }
  };
  return (
    <div className="grid-2">
      <Card className="primary" title={tr('구성원 · 권한')} actions={<Refresh q={list} />}>
        <Load q={list}>
          {(p) => (
            <DataTable
              rows={p.items}
              rowKey={(x) => x.user}
              pageInfo={p}
              emptyTitle={tr('구성원이 없습니다')}
              columns={[
                { key: 'user', header: tr('사용자'), value: (x) => x.username, render: (x) => x.username },
                { key: 'role', header: tr('역할'), value: (x) => x.role, render: (x) => (x.role === 'manager' ? tr('관리(읽기 · 배포)') : tr('읽기')) },
                { key: 'en', header: tr('계정'), value: (x) => String(x.enabled), render: (x) => <Badge tone={x.enabled ? 'ok' : 'un'}>{x.enabled ? tr('활성') : tr('비활성')}</Badge> },
                {
                  key: 'act',
                  header: '',
                  render: (x) =>
                    canManage && (
                      <button type="button" className="btn sm danger" onClick={() => (m.reset(), setRemoving(x))}>
                        
                        {tr('빼기')}
                      </button>
                    ),
                },
              ]}
            />
          )}
        </Load>
        
      </Card>
      <Card className="aside" title={tr('구성원 추가 · 바꾸기')}>
        {!canManage ? (
          <Empty kind="scope" title={tr('이 테넌트의 관리자만 구성원을 바꿉니다')} />
        ) : (
          <>
            <Field label={tr('사용자')} hint={admin ? undefined : tr('사용자 ID를 넣습니다(목록은 시스템 관리자만 봅니다)')}>
              {admin && !all.error ? (
                <Pick kind={USER_KIND} items={all.data ? userItems(all.data.items) : undefined} loading={all.loading} value={user} onChange={setUser} where={tr('테넌트 구성원 추가 › 사용자')} />
              ) : (
                <input value={user} onChange={(e) => setUser(e.target.value.trim())} />
              )}
            </Field>
            <Field label={tr('역할')}>
              <select value={role} onChange={(e) => setRole(e.target.value as typeof role)}>
                <option value="viewer">{tr('읽기')}</option>
                <option value="manager">{tr('관리(읽기 · 배포)')}</option>
              </select>
            </Field>
            <button type="button" className="btn primary" disabled={!user || m.busy || !!m.op} onClick={() => void send(user, all.data?.items.find((u) => u.id === user)?.username ?? user, true, role)}>
              
              {tr('적용')}
            </button>
          </>
        )}
        {casFailed(m.op) && <div className="note wa small">{tr('그사이 테넌트가 바뀌었습니다. 새로 읽은 뒤 다시 해 주세요.')}</div>}
        <MutationError error={m.error} />
        {m.op && !removing && (
          <>
            <OpPanel op={m.op} onChange={m.setOp} />
            <button type="button" className="btn sm" onClick={() => (m.reset(), setUser(''))}>
              
              {tr('다른 구성원')}
            </button>
          </>
        )}
      </Card>
      {removing && (
        <Dialog
          title={tr('구성원 빼기')}
          width={420}
          onClose={() => (setRemoving(undefined), m.reset())}
          footer={
            m.op ? (
              <button type="button" className="btn primary" onClick={() => (setRemoving(undefined), m.reset())}>
                
                {tr('닫기')}
              </button>
            ) : (
              <>
                <button type="button" className="btn" onClick={() => setRemoving(undefined)}>
                  
                  {tr('취소')}
                </button>
                <button type="button" className="btn danger solid" disabled={m.busy} onClick={() => void send(removing.user, removing.username, false, removing.role)}>
                  
                  {tr('빼기')}
                </button>
              </>
            )
          }
        >
          <p className="small">
            <b>{removing.username}</b>{tr('은(는) 이 테넌트(')}{tenant}{tr(')을 더 이상 보지 못합니다. 계정은 그대로입니다.')}
          </p>
          <MutationError error={m.error} />
          {m.op && <OpPanel op={m.op} onChange={m.setOp} />}
        </Dialog>
      )}
    </div>
  );
}

const GiB = 1024 ** 3;
const cores = (n: number) => String(Math.round(n * 100) / 100);
const gib = (b: number) => String(Math.round((b / GiB) * 100) / 100);

// set-nodes 변경. sfcd는 빈 목록을 받지 않으므로 빈 Add·Remove는 빼고 보낸다(검수 5회차 #1).
export function nodeChange(tenant: string, have: string[], want: string[]): { Tenant: string; Add?: string[]; Remove?: string[] } {
  const add = want.filter((n) => !have.includes(n));
  const remove = have.filter((n) => !want.includes(n));
  return { Tenant: tenant, ...(add.length ? { Add: add } : {}), ...(remove.length ? { Remove: remove } : {}) };
}

/** 사용 한도를 정하지 않은 허용 노드: 테넌트가 노드 전체 한도 안에서 다른 테넌트와 함께 쓴다 */
const SHARED = <span title={tr('이 노드에 테넌트 사용 한도를 정하지 않았습니다. 노드 전체 한도 안에서 다른 테넌트와 함께 씁니다.')}>{tr('노드 전체 공유')}</span>;

interface LimitEdit {
  on: boolean;
  cpus: string;
  mem: string;
}

function NodesTab({ tenant, revision, allowed, readOnly, onDone }: { tenant: string; revision: number; allowed?: string[]; readOnly?: boolean; onDone: () => void }) {
  const { session } = useAuth();
  // 종료한 테넌트는 읽기만 한다(편집 칸·변경 검토 감춤).
  const admin = !!session?.user.systemAdmin && !readOnly;
  const limits = usePoll((s) => tenantLimits(tenant, s), [tenant], 0, tenantLimitsLive(tenant));
  const cluster = usePoll((s) => (admin ? nodesOverview(s) : Promise.resolve(undefined)), [admin], 0, serversLive);
  const [edit, setEdit] = useState<Record<string, LimitEdit>>({});
  const [review, setReview] = useState(false);
  const lim = (n: string) => limits.data?.find((l) => l.node === n);
  const nodes = admin ? (cluster.data?.nodes.filter((n) => !n.retired).map((n) => n.id) ?? []) : [...new Set([...(allowed ?? []), ...(limits.data ?? []).map((l) => l.node)])];
  const base = (n: string): LimitEdit => {
    const l = lim(n);
    // 허용 목록을 모르면 한도는 모든 노드에서 고칠 수 있게 둔다. 허용 체크는 바꿀 수 없다.
    return { on: allowed === undefined ? true : allowed.includes(n), cpus: l ? cores(l.cpus) : '', mem: l ? gib(l.memoryBytes) : '' };
  };
  const cur = (n: string) => edit[n] ?? base(n);
  const set = (n: string, patch: Partial<LimitEdit>) => setEdit((e) => ({ ...e, [n]: { ...cur(n), ...patch } }));
  const problem = (n: string): string | undefined => {
    const e = cur(n);
    if (!e.on) return undefined;
    const l = lim(n);
    const c = Number(e.cpus);
    const g = Number(e.mem);
    if (!e.cpus && !e.mem && !l) return undefined;
    if (!(c > 0) || !(g > 0)) return tr('CPU와 메모리를 0보다 크게 넣으세요');
    if (l?.nodeCpus !== undefined && c > l.nodeCpus) return tr('노드 전체 한도 {cores}코어를 넘습니다', { cores: cores(l.nodeCpus) });
    if (l?.nodeMemoryBytes !== undefined && g * GiB > l.nodeMemoryBytes) return tr('노드 전체 한도 {fmtBytes}를 넘습니다', { fmtBytes: fmtBytes(l.nodeMemoryBytes) });
    return undefined;
  };
  const nextAllowed = nodes.filter((n) => cur(n).on);
  const allowChanged = admin && allowed !== undefined && (nextAllowed.length !== allowed.length || nextAllowed.some((n) => !allowed.includes(n)));
  const limitChanges = nodes.filter((n) => {
    const e = cur(n);
    const l = lim(n);
    if (!e.on || !e.cpus || !e.mem) return false;
    return !l || Number(e.cpus) !== Number(cores(l.cpus)) || Number(e.mem) !== Number(gib(l.memoryBytes));
  });
  const bad = nodes.some((n) => problem(n));
  const steps = (): Step[] => [
    ...(allowChanged
      ? [
          {
            key: 'nodes',
            label: tr('허용 노드: {v} → {v2}', { v: (allowed ?? []).map(nodeName).join(', ') || tr('없음'), v2: nextAllowed.map(nodeName).join(', ') || tr('없음') }),
            send: (opId: string) => api.post<{ op: DOp }>('/ops', { opId, action: 'set-nodes', principal: session?.user.id ?? '', expected: revision, payload: nodeChange(tenant, allowed ?? [], nextAllowed), rootRevision: 0, tenant, target: tenant }),
          },
        ]
      : []),
    ...limitChanges.map((n) => {
      const l = lim(n);
      const e = cur(n);
      return {
        key: `limit/${n}`,
        label: tr('{n} 사용 한도: {v} → CPU {cpus} · {mem} GiB', { n: nodeName(n), v: l ? `CPU ${cores(l.cpus)} · ${fmtBytes(l.memoryBytes)}` : tr('없음'), cpus: e.cpus, mem: e.mem }),
        send: (opId: string) => api.put<{ op: DOp }>(limitPath(tenant, n), { opId, cpus: Number(e.cpus), memoryBytes: Math.round(Number(e.mem) * GiB), expected: l?.revision ?? 0 }),
      };
    }),
  ];
  return (
    <div className="grid-2">
      <Card title={tr('허용 노드·사용 한도')} actions={<Refresh q={limits} />}>
        {allowed === undefined && <div className="note">{tr('서버 기능 대기 · 허용 노드 목록은 sfcd가 아직 알려 주지 않아 허용 칸을 보여 주거나 바꿀 수 없습니다. 사용 한도는 바꿀 수 있습니다.')}</div>}
        <Load q={limits}>
          {() =>
            nodes.length === 0 ? (
              <span className="small muted">{tr('허용한 노드가 없습니다.')}</span>
            ) : (
              <div className="table-wrap">
                <table className="tbl">
                  <thead>
                    <tr>
                      <th>{tr('노드')}</th>
                      <th>{tr('허용')}</th>
                      <th>{tr('CPU 상한')}</th>
                      <th>{tr('메모리 상한')}</th>
                      <th>{tr('컨테이너 수')}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {nodes.map((n) => {
                      const e = cur(n);
                      const l = lim(n);
                      const err = problem(n);
                      return (
                        <tr key={n}>
                          <td><NodeName id={n} /></td>
                          <td>{allowed === undefined ? <span className="muted" title={tr('노드가 아직 알려 주지 않습니다')}>{tr('모름')}</span> : admin ? <input type="checkbox" aria-label={tr('{n} 허용', { n: nodeName(n) })} checked={e.on} onChange={(x) => set(n, { on: x.target.checked })} /> : e.on ? tr('허용') : '—'}</td>
                          {admin && e.on ? (
                            <>
                              <td>
                                <input aria-label={tr('{n} CPU 상한', { n: nodeName(n) })} inputMode="decimal" value={e.cpus} onChange={(x) => set(n, { cpus: x.target.value.trim() })} style={{ width: 80 }} placeholder={tr('코어')} />
                                {l?.nodeCpus !== undefined && <span className="small muted"> / {cores(l.nodeCpus)}  {tr('코어')}</span>}
                                {!l && !e.cpus && !e.mem && <div className="small muted">{tr('비우면 노드 전체 공유')}</div>}
                              </td>
                              <td>
                                <input aria-label={tr('{n} 메모리 상한', { n: nodeName(n) })} inputMode="decimal" value={e.mem} onChange={(x) => set(n, { mem: x.target.value.trim() })} style={{ width: 80 }} placeholder="GiB" /> <span className="small muted">GiB{l?.nodeMemoryBytes !== undefined ? ` / ${gib(l.nodeMemoryBytes)}` : ''}</span>
                                {err && <div className="small" style={{ color: 'var(--er)' }}>{err}</div>}
                              </td>
                            </>
                          ) : (
                            <>
                              <td className={l ? '' : 'muted'}>{l ? tr('{cores} 코어', { cores: cores(l.cpus) }) : e.on ? SHARED : '—'}</td>
                              <td className={l ? '' : 'muted'}>{l ? fmtBytes(l.memoryBytes) : e.on ? SHARED : '—'}</td>
                            </>
                          )}
                          <td className={l ? '' : 'muted'}>{l ? l.maxContainers : e.on ? SHARED : '—'}</td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            )
          }
        </Load>
        {admin && (
          <div className="row" style={{ justifyContent: 'space-between' }}>
            <span className="small muted">{tr('허용을 끄면 새 배치만 막습니다. 정한 사용 한도는 그대로 남습니다.')}</span>
            <button type="button" className="btn primary" disabled={bad || (!allowChanged && !limitChanges.length)} onClick={() => setReview(true)}>
              
              {tr('변경 검토')}
            </button>
          </div>
        )}
      </Card>
      {review && (
        <StepsDialog
          title={tr('허용 노드·사용 한도 변경')}
          steps={steps()}
          renderError={overNode}
          onClose={() => setReview(false)}
          onDone={() => {
            setEdit({});
            limits.refresh();
            onDone();
          }}
        />
      )}
    </div>
  );
}

/** 422 limit-over-node: 노드 전체 한도(max)를 넘거나, 노드 전체 한도가 아직 없음(max 0, 0). */
function overNode(e: unknown) {
  if (!(e instanceof ApiError) || e.code !== 'limit-over-node') return undefined;
  const max = (e.body?.raw as { error?: { max?: { cpus?: number; memoryBytes?: number } } } | undefined)?.error?.max;
  const none = !max?.cpus && !max?.memoryBytes;
  return <div className="note er">{none ? tr('이 노드에는 노드 전체 한도가 아직 없어 테넌트 한도를 정할 수 없습니다. 먼저 노드 전체 한도를 정하세요(CLI).') : tr('노드 전체 한도(CPU {cores}코어 · {fmtBytes})를 넘습니다. 값을 줄여 다시 검토하세요.', { cores: cores(max!.cpus ?? 0), fmtBytes: fmtBytes(max!.memoryBytes) })}</div>;
}

/** 검토한 변경을 차례로 보낸다. 작업 ID는 단계마다 한 번 만들고, 다시 보내도 같은 ID를 쓴다. */

/** 자원 요약 (캔버스 TenantSettings): 다른 메뉴에서 바꾸는 이 테넌트 설정으로 가는 길. v1 테넌트 상세의 이미지 신뢰·인그레스 탭은 각 메뉴와 같은 것을 두 번 바꾸게 해서 요약만 둔다 */
function SummaryTab({ tenant }: { tenant: string }) {
  const t = `/t/${encodeURIComponent(tenant)}`;
  const rows: [string, string, string, string][] = [
    [tr('이미지 신뢰 출처'), tr('이 테넌트가 받아 쓸 수 있는 이미지 출처'), `${t}/images/trust`, tr('이미지 › 신뢰 출처 →')],
    [tr('인그레스'), tr('이 테넌트의 경로 · 도메인 · 한도'), `${t}/ingress`, tr('인그레스 →')],
    [tr('바깥 연결'), tr('이 테넌트 앱이 인터넷으로 나갈 수 있는 곳'), `${t}/network/egress`, tr('네트워크 › 바깥 연결 →')],
    [tr('외부 이름 확인'), tr('이 테넌트가 물어볼 외부 이름 확인 서버'), `${t}/network/upstreams`, tr('네트워크 › 외부 이름 확인 →')],
  ];
  return (
    <Card title={tr('다른 메뉴에서 바꾸는 이 테넌트 설정')}>
      <div className="table-wrap">
        <table className="tbl">
          <tbody>
            {rows.map(([k, what, to, link]) => (
              <tr key={k}>
                <td>
                  <b>{k}</b>
                </td>
                <td className="wrap muted">{what}</td>
                <td style={{ textAlign: 'right' }}>
                  <Link to={to}>{link}</Link>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </Card>
  );
}
