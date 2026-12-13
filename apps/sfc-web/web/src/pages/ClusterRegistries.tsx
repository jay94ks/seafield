// SPDX-License-Identifier: Apache-2.0

// 클러스터 › 이미지 (캔버스 v13 ClusterRegistries): '클러스터 저장소' 탭과 '공유 이미지' 탭.
// 계약: docs/reference/web-api/08-ui-80.md 클러스터 내장 저장소(#1146/#1148). 시스템 관리자만.
// 만들기는 두 단계: 전용 클러스터 Volume(노드·용량) → Ready 뒤 저장소(authority·주소). 테넌트는 자기 저장소 목록에서 켜고 끄기만 한다.
import { nodeName } from '../lib/nodeNames';
import { useEffect, useMemo, useState } from 'react';
import { ApiError, noEndpoint } from '../api/client';
import { clusterImages, clusterRegistries, clusterRegistryPath, clusterRegistryVolume, dashboard, discardClusterImages, imageMerge, imageMergePath, type ClusterImageBlob } from '../api/endpoints';
import type { DClusterRegistryVolume } from '../api/dto';
import type { RegistryView } from '../api/types';
import { Badge, Card, Field, HelpBox, PageHeader } from '../components/ui';
import { Empty, Load } from '../components/states';
import { Refresh } from '../components/Refresh';
import { ConfirmDialog, Dialog } from '../components/Dialog';
import { Menu, type MenuItem } from '../components/Menu';
import { Tabs } from '../components/Tabs';
import { MutationError, OpPanel, useMutation } from '../components/OpPanel';
import { fmtBytes, fmtTime } from '../lib/format';
import { usePoll } from '../lib/usePoll';
import { BOOK, bookLive, dashboardLive, kindsLive } from '../lib/liveTopics';
import { ActDialog, CredentialCard, SettingsCard, STATUS } from './Registry';
import { ExternalRegistriesView } from './ExternalRegistries';
import { useNavigate } from 'react-router-dom';
import { Pick } from '../components/Selector';
import { NODE_KIND, nodeItems } from '../lib/pickSources';
import { tr } from '../i18n';

const GiB = 1 << 30;
const ID_RE = /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/;
const AUTH_RE = /^[a-z0-9.-]+(:\d{1,5})?$/;
const WAIT = tr('서버 기능 대기');

// 만들기 1단계만 끝낸 저장소 ID. 창을 닫아도 목록에 '저장 공간 준비 중' 줄로 남긴다(이 브라우저에만, 비밀값 아님)
const PENDING_KEY = 'sfc.cluster-registry.pending';
const readPending = (): string[] => {
  try {
    const v = JSON.parse(localStorage.getItem(PENDING_KEY) ?? '[]');
    return Array.isArray(v) ? v.filter((x): x is string => typeof x === 'string') : [];
  } catch {
    return [];
  }
};
const writePending = (ids: string[]) => {
  try {
    localStorage.setItem(PENDING_KEY, JSON.stringify(ids));
  } catch {
    /* 저장 못 해도 화면은 돈다 */
  }
};

export function ClusterImagesTabs() {
  return (
    <Tabs
      label={tr('이미지 탭')}
      items={[
        { to: '/c/images', label: tr('클러스터 저장소'), end: true },
        { to: '/c/images/external', label: tr('외부 저장소') },
        { to: '/c/images/shared', label: tr('공유 이미지') },
      ]}
    />
  );
}

function ImagesHeader({ onCreate }: { onCreate?: () => void }) {
  const nav = useNavigate();
  return (
    <>
      <PageHeader
        title={tr('이미지')}
        actions={
          <>
            <button type="button" className="btn primary" disabled={!onCreate} onClick={onCreate}>
              {tr('＋ 내장 저장소 만들기…')}</button>
            <button type="button" className="btn" onClick={() => nav('/c/images/external?new=1')}>
              {tr('＋ 외부 저장소 연결…')}</button>
          </>
        }
      />
      <HelpBox terms={tr('클러스터 저장소 (테넌트 없는 내장 저장소) · 전용 Volume (클러스터 Volume) · authority (이미지 이름 앞 주소)')}>
        {tr('클러스터 전체가 함께 쓰는 이미지 저장소입니다. 시스템 관리자가 만들고, 각 테넌트는 자기 이미지 › 저장소 목록에서 켜고 끄기만 합니다.')}
      </HelpBox>
      <ClusterImagesTabs />
    </>
  );
}

/** 클러스터 외부 저장소(#1198): 테넌트 외부 저장소 화면을 클러스터 범위(tenant '')로 쓴다 */
export function ClusterExternalRegistriesPage() {
  return (
    <>
      <ImagesHeader />
      <ExternalRegistriesView tenant="" canDeploy />
    </>
  );
}

export function ClusterSharedImagesPage() {
  return (
    <>
      <ImagesHeader />
      <ImageMergeCard />
      <SharedImagesCard />
    </>
  );
}

export function ClusterRegistriesPage() {
  const q = usePoll((s) => clusterRegistries(s), [], 0, kindsLive('registry'));
  const [pending, setPending] = useState(readPending);
  const [create, setCreate] = useState<{ resume?: string }>();
  const [act, setAct] = useState<{ kind: 'stop' | 'start' | 'delete'; r: RegistryView }>();
  const [sel, setSel] = useState<{ id: string; card: 'edit' | 'cred' }>();
  // 저장소를 지운 뒤 "전용 Volume도 지울까요?"를 묻는다(08-ui-80 DELETE …/volume)
  const [deleted, setDeleted] = useState<string>();
  const [volDel, setVolDel] = useState<string>();
  const refresh = () => void q.refresh();
  const rows = q.data?.items ?? [];
  // 저장소가 생긴 ID는 준비 중 목록에서 뺀다
  useEffect(() => {
    if (!q.data) return;
    const left = pending.filter((id) => !rows.some((r) => r.id === id));
    if (left.length !== pending.length) (setPending(left), writePending(left));
  }, [q.data]); // eslint-disable-line react-hooks/exhaustive-deps
  const addPending = (id: string) => {
    const next = [...new Set([...readPending(), id])];
    setPending(next);
    writePending(next);
  };
  const dropPending = (id: string) => {
    const next = readPending().filter((x) => x !== id);
    setPending(next);
    writePending(next);
  };
  if (q.error && noEndpoint(q.error))
    return (
      <>
        <ImagesHeader />
        <Empty title={WAIT}>{tr('웹 서버에 클러스터 저장소 끝점이 아직 없습니다.')}</Empty>
      </>
    );
  const cur = sel && rows.find((r) => r.id === sel.id && !r.deleted);
  const menu = (r: RegistryView): MenuItem[] => {
    const stopped = r.status === 'stopped';
    return [
      r.enabled ? { label: tr('중지…'), onSelect: () => setAct({ kind: 'stop', r }) } : { label: tr('시작…'), onSelect: () => setAct({ kind: 'start', r }) },
      { label: tr('접속 정보'), onSelect: () => setSel({ id: r.id, card: 'cred' }), disabledReason: r.enabled ? undefined : tr('켜진 저장소에서만 발급합니다') },
      { label: tr('고치기'), onSelect: () => setSel({ id: r.id, card: 'edit' }), disabledReason: r.limits ? undefined : tr('설정을 아직 읽지 못했습니다') },
      { sep: true, label: '' },
      { label: tr('삭제…'), danger: true, onSelect: () => setAct({ kind: 'delete', r }), disabledReason: r.enabled || !stopped ? tr('완전히 멈춘 뒤에 지울 수 있습니다') : undefined },
    ];
  };
  return (
    <>
      <ImagesHeader onCreate={() => setCreate({})} />
      <Card title={tr('클러스터 저장소 ({n})', { n: rows.filter((r) => !r.deleted).length })} actions={<Refresh q={q} />}>
        <Load q={q} what={tr('클러스터 저장소를 읽지 못했습니다')}>
          {() => (
            <div className="table-wrap">
              <table className="tbl">
                <thead>
                  <tr>
                    <th>{tr('이름')}</th>
                    <th>{tr('종류')}</th>
                    <th>{tr('어디')}</th>
                    <th>{tr('주소')}</th>
                    <th>{tr('상태')}</th>
                    <th>{tr('쓰는 테넌트')}</th>
                    <th aria-label={tr('작업')} />
                  </tr>
                </thead>
                <tbody>
                  {rows
                    .filter((r) => !r.deleted)
                    .map((r) => {
                      const st = r.status ? STATUS[r.status] : undefined;
                      return (
                        <tr key={r.id} className={cur?.id === r.id ? 'sel' : undefined}>
                          <td>
                            <b>{r.id}</b>
                            {r.name && r.name !== r.id && <div className="small muted">{r.name}</div>}
                          </td>
                          <td>{tr('내장')}</td>
                          <td className="small">
                            {r.node ?? '—'}
                            {r.volume ? ` · Volume ${r.volume}` : ''}
                            {r.limits ? ` ${fmtBytes(r.limits.blobs.totalBytes)}` : ''}
                          </td>
                          <td className="mono small">{r.endpoint}</td>
                          <td>{st ? <Badge tone={st[1]}>{st[0]}</Badge> : <Badge tone={r.active ? 'ok' : 'un'}>{r.active ? tr('사용 중') : tr('꺼짐')}</Badge>}</td>
                          <td className="small">{r.tenants ? tr('{m}/{n} 테넌트', { m: r.tenants.enabled, n: r.tenants.total }) : <span className="muted">—</span>}</td>
                          <td style={{ textAlign: 'right' }}>
                            <Menu items={menu(r)} />
                          </td>
                        </tr>
                      );
                    })}
                  {pending.map((id) => (
                    <PendingRow key={`p/${id}`} id={id} onResume={() => setCreate({ resume: id })} onGone={() => dropPending(id)} />
                  ))}
                  {!rows.some((r) => !r.deleted) && !pending.length && (
                    <tr>
                      <td colSpan={7} className="muted">
                        {tr('클러스터 저장소가 없습니다. ‘＋ 내장 저장소 만들기…’로 만듭니다.')}</td>
                    </tr>
                  )}
                </tbody>
              </table>
            </div>
          )}
        </Load>
        <span className="small muted">{tr('‘⋯’: 시작 · 중지 · 접속 정보 · 고치기 · 삭제. 삭제는 멈춘 뒤에 되고, 전용 Volume은 남습니다. 쓰는 테넌트는 이 저장소를 끄지 않은 테넌트 수 / 모든 테넌트 수입니다. 인그레스로 밖에 열려면 클러스터 › 인그레스 › 경로 전체에서 registry/forward 자리를 만듭니다.')}</span>
      </Card>
      {cur && (
        <div className="grid-2">
          {sel?.card === 'edit' && cur.limits && <SettingsCard key={`e/${cur.id}`} tenant="" r={cur} canDeploy onDone={refresh} />}
          {sel?.card === 'cred' && <CredentialCard key={`c/${cur.id}`} tenant="" r={cur} focus />}
        </div>
      )}
      {rows.some((r) => r.deleted) && <LeftVolumes ids={rows.filter((r) => r.deleted).map((r) => r.id)} onDelete={setVolDel} />}
      {act && (
        <ActDialog
          tenant=""
          r={act.r}
          act={act.kind}
          onClose={() => {
            setAct(undefined);
            if (deleted) (setVolDel(deleted), setDeleted(undefined));
          }}
          onDone={() => {
            refresh();
            if (act.kind === 'delete') setDeleted(act.r.id);
          }}
        />
      )}
      {volDel && <VolumeDeleteDialog id={volDel} onClose={() => setVolDel(undefined)} onDone={refresh} />}
      {create && <CreateWizard taken={rows.map((r) => r.id)} resume={create.resume} onVolume={addPending} onClose={() => setCreate(undefined)} onDone={(id) => (dropPending(id), refresh())} />}
    </>
  );
}

const READY = 'Ready';

/** 지운 저장소 중 전용 Volume이 남은 것. 없으면(404) 줄을 감춘다 */
function LeftVolumes({ ids, onDelete }: { ids: string[]; onDelete: (id: string) => void }) {
  return (
    <Card title={tr('지운 저장소의 전용 Volume')}>
      <div className="table-wrap">
        <table className="tbl">
          <thead>
            <tr>
              <th>{tr('저장소 ID')}</th>
              <th>{tr('Volume')}</th>
              <th aria-label={tr('작업')} />
            </tr>
          </thead>
          <tbody>
            {ids.map((id) => (
              <LeftVolumeRow key={id} id={id} onDelete={() => onDelete(id)} />
            ))}
          </tbody>
        </table>
      </div>
      <span className="small muted">{tr('저장소를 지워도 전용 Volume과 그 안의 이미지 데이터는 남습니다. 필요 없으면 여기서 지웁니다.')}</span>
    </Card>
  );
}

function LeftVolumeRow({ id, onDelete }: { id: string; onDelete: () => void }) {
  const v = usePoll((s) => clusterRegistryVolume(id, s), [id]);
  if (v.error instanceof ApiError && v.error.status === 404) return null;
  return (
    <tr>
      <td>
        <b>{id}</b>
      </td>
      <td className="small">{v.data ? `${v.data.name} · ${v.data.node}${v.data.capacityBytes ? ` · ${fmtBytes(v.data.capacityBytes)}` : ''}` : v.error ? tr('읽지 못했습니다') : tr('읽는 중')}</td>
      <td style={{ textAlign: 'right' }}>
        <button type="button" className="btn sm danger" disabled={!v.data} onClick={onDelete}>
          {tr('Volume 지우기…')}
        </button>
      </td>
    </tr>
  );
}

/** 저장소 전용 Volume 지우기(delete-volume). 저장소가 닫혀 아무도 쓰지 않게 된 뒤에만 된다(그 전이면 op conflict) */
function VolumeDeleteDialog({ id, onClose, onDone }: { id: string; onClose: () => void; onDone: () => void }) {
  const v = usePoll((s) => clusterRegistryVolume(id, s), [id]);
  const m = useMutation();
  const gone = v.error instanceof ApiError && v.error.status === 404;
  const send = async () => {
    if (!v.data) return;
    if (m.error) m.reset();
    const o = await m.run(`${clusterRegistryPath(id)}/volume`, { expected: v.data.revision }, 'DELETE');
    if (o?.state === 'applied') onDone();
  };
  if (m.op?.state === 'applied' || gone)
    return (
      <Dialog title={tr('{id} 전용 Volume', { id })} onClose={onClose} footer={<button type="button" className="btn primary" onClick={onClose}>{tr('닫기')}</button>}>
        <p>{gone && !m.op ? tr('전용 Volume이 이미 없습니다.') : tr('전용 Volume을 지웠습니다.')}</p>
      </Dialog>
    );
  return (
    <ConfirmDialog title={tr('{id} 전용 Volume도 지울까요?', { id })} target={id} actionLabel={tr('Volume 지우기')} onConfirm={() => void send()} onClose={onClose} busy={m.busy || !!m.op} blocked={!v.data}>
      <p>
        {v.data
          ? tr('{name} ({node}{cap})과 그 안의 이미지 데이터를 지웁니다. 되돌릴 수 없습니다.', { name: v.data.name, node: v.data.node, cap: v.data.capacityBytes ? ` · ${fmtBytes(v.data.capacityBytes)}` : '' })
          : v.error
            ? tr('전용 Volume을 읽지 못했습니다.')
            : tr('전용 Volume을 읽는 중')}
      </p>
      <p className="small muted">{tr('저장소가 완전히 닫힌 뒤에 지울 수 있습니다. 아직 닫히는 중이면 작업이 충돌로 끝나니 잠시 뒤 다시 하세요. 남겨 두려면 취소하세요.')}</p>
      <MutationError error={m.error} />
      {m.op && <OpPanel op={m.op} onChange={(o) => (m.setOp(o), o.state === 'applied' && onDone())} />}
    </ConfirmDialog>
  );
}

/** 노드별 이미지 합치기(set-image-merge): 같은 노드의 내장 저장소들이 가진 같은 blob을 그 노드의 클러스터 이미지 저장소 한 벌로 합친다 */
function ImageMergeCard() {
  const q = usePoll((s) => imageMerge(s), [], 0, bookLive(BOOK.imageMerge));
  const nodes = usePoll((s) => dashboard(undefined, s), [], 0, dashboardLive);
  const m = useMutation();
  const [busyNode, setBusyNode] = useState<string>();
  const ids = useMemo(() => [...new Set([...(nodes.data?.nodes ?? []).map((n) => n.id), ...(q.data?.on ?? [])])].sort(), [nodes.data, q.data]);
  const toggle = async (node: string, enabled: boolean) => {
    if (!q.data) return;
    m.reset();
    setBusyNode(node);
    const o = await m.run(imageMergePath(node), { revision: q.data.revision, enabled });
    if (o && o.state !== 'pending' && o.state !== 'running') setBusyNode(undefined);
    void q.refresh();
  };
  if (q.error && noEndpoint(q.error)) return null;
  return (
    <Card title={tr('노드별 이미지 합치기')} actions={<Refresh q={q} />}>
      <span className="small muted">{tr('켠 노드는 그 노드의 내장 저장소들이 가진 같은 이미지 층(blob)을 클러스터 이미지 저장소 한 벌로 합쳐 디스크를 아낍니다. 처음에는 모든 노드가 꺼져 있습니다. 끄면 새로 합치지 않을 뿐 이미 합친 층은 그대로 씁니다.')}</span>
      <Load q={q} what={tr('이미지 합치기 설정을 읽지 못했습니다')}>
        {(d) => (
          <div className="table-wrap">
            <table className="tbl">
              <thead>
                <tr>
                  <th>{tr('노드')}</th>
                  <th>{tr('합치기')}</th>
                  <th aria-label={tr('작업')} />
                </tr>
              </thead>
              <tbody>
                {ids.map((n) => {
                  const on = d.on.includes(n);
                  return (
                    <tr key={n}>
                      <td>{n}</td>
                      <td>
                        <Badge tone={on ? 'ok' : 'un'}>{on ? tr('켜짐') : tr('꺼짐')}</Badge>
                      </td>
                      <td style={{ textAlign: 'right' }}>
                        <button type="button" className="btn sm" disabled={m.busy || (busyNode !== undefined && !!m.op && ['pending', 'running'].includes(m.op.state))} onClick={() => void toggle(n, !on)}>
                          {on ? tr('끄기') : tr('켜기')}
                        </button>
                      </td>
                    </tr>
                  );
                })}
                {!ids.length && (
                  <tr>
                    <td colSpan={3} className="muted">
                      {tr('노드 목록을 읽는 중')}
                    </td>
                  </tr>
                )}
              </tbody>
            </table>
          </div>
        )}
      </Load>
      <MutationError error={m.error} />
      {m.op && <OpPanel op={m.op} onChange={(o) => (m.setOp(o), o.state !== 'pending' && o.state !== 'running' && (setBusyNode(undefined), void q.refresh()))} />}
    </Card>
  );
}
const phaseText = (v?: DClusterRegistryVolume) => (v ? (v.phase === READY ? tr('준비됨') : tr('저장 공간 준비 중 ({phase})', { phase: v.phase })) : tr('읽는 중'));

function PendingRow({ id, onResume, onGone }: { id: string; onResume: () => void; onGone: () => void }) {
  const v = usePoll((s) => clusterRegistryVolume(id, s), [id], 5000);
  const gone = v.error instanceof ApiError && v.error.status === 404;
  useEffect(() => {
    if (gone) onGone();
  }, [gone]); // eslint-disable-line react-hooks/exhaustive-deps
  return (
    <tr>
      <td>
        <b>{id}</b>
      </td>
      <td>{tr('내장')}</td>
      <td className="small">
        {v.data ? `${v.data.node} · Volume ${v.data.name}${v.data.capacityBytes ? ` ${fmtBytes(v.data.capacityBytes)}` : ''}` : '—'}
      </td>
      <td className="muted">—</td>
      <td>
        <Badge tone={v.data?.phase === READY ? 'ok' : 'pr'}>{phaseText(v.data)}</Badge>
      </td>
      <td className="muted">—</td>
      <td style={{ textAlign: 'right' }}>
        <button type="button" className="btn sm" onClick={onResume}>
          {tr('이어서 만들기')}</button>
      </td>
    </tr>
  );
}

// ── 내장 저장소 만들기 (2단계) ──────────────────────────────

function CreateWizard({ taken, resume, onVolume, onClose, onDone }: { taken: string[]; resume?: string; onVolume: (id: string) => void; onClose: () => void; onDone: (id: string) => void }) {
  const [step, setStep] = useState<1 | 2>(resume ? 2 : 1);
  const [id, setId] = useState(resume ?? '');
  const [node, setNode] = useState('');
  const [gib, setGib] = useState('50');
  const [authority, setAuthority] = useState('');
  const [address, setAddress] = useState('');
  const nodes = usePoll((s) => (step === 1 ? dashboard(undefined, s) : Promise.resolve(undefined)), [step], 0, dashboardLive);
  // 주기는 처음 값으로 정해지므로 늘 3초로 두고, 1단계·준비된 뒤에는 읽지 않는다
  const vol = usePoll((s) => (step === 2 ? clusterRegistryVolume(id, s) : Promise.resolve(undefined)), [step, id], 3000);
  const mv = useMutation();
  const mr = useMutation();
  const nodeIds = useMemo(() => (nodes.data?.nodes ?? []).map((n) => n.id), [nodes.data]);
  useEffect(() => {
    if (!node && nodeIds.length) setNode(nodeIds[0]);
  }, [nodeIds]); // eslint-disable-line react-hooks/exhaustive-deps
  const idBad = id !== '' && (!ID_RE.test(id) || (!resume && taken.includes(id)));
  const gibBad = !(Number(gib) > 0);
  const ready = vol.data?.phase === READY;
  const authBad = authority !== '' && !AUTH_RE.test(authority.trim());
  const sendVolume = async () => {
    if (mv.op || mv.error) mv.reset();
    const o = await mv.run(`${clusterRegistryPath(id)}/volume`, { node, capacityBytes: Math.round(Number(gib) * GiB) });
    if (o?.state === 'applied') (onVolume(id), setStep(2));
  };
  const sendRegistry = async () => {
    if (mr.op || mr.error) mr.reset();
    const body: Record<string, unknown> = { authority: authority.trim() };
    if (address.trim()) body.address = address.trim();
    const o = await mr.run(clusterRegistryPath(id), body, 'PUT');
    if (o?.state === 'applied') onDone(id);
  };
  const finished = mr.op?.state === 'applied';
  const volErr = (e: unknown) =>
    e instanceof ApiError && e.code === 'has-volume' ? <div className="note wa small">{tr('이 ID의 전용 Volume이 이미 있습니다. 목록의 ‘이어서 만들기’로 2단계를 하세요.')}</div> : <MutationError error={e} />;
  const regErr = (e: unknown) =>
    e instanceof ApiError && e.code === 'volume-not-ready' ? (
      <div className="note wa small">{tr('저장 공간이 아직 준비되지 않았습니다. Ready가 되면 다시 만드세요.')}</div>
    ) : e instanceof ApiError && e.code === 'no-volume' ? (
      <div className="note wa small">{tr('이 ID의 전용 Volume이 없습니다. 1단계부터 하세요.')}</div>
    ) : (
      <MutationError error={e} />
    );
  return (
    <Dialog
      title={step === 1 ? tr('내장 저장소 만들기 · 1/2 저장 공간') : tr('내장 저장소 만들기 · 2/2 저장소')}
      onClose={onClose}
      footer={
        finished ? (
          <button type="button" className="btn primary" onClick={onClose}>
            {tr('닫기')}</button>
        ) : step === 1 ? (
          <>
            <button type="button" className="btn" onClick={onClose}>
              {tr('취소')}</button>
            <button type="button" className="btn primary" disabled={mv.busy || !ID_RE.test(id) || idBad || gibBad || !node} onClick={() => void sendVolume()}>
              {mv.busy ? tr('보내는 중…') : tr('만들고 다음')}
            </button>
          </>
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              {tr('닫기')}</button>
            <button type="button" className="btn primary" disabled={mr.busy || !ready || !authority.trim() || authBad} title={ready ? undefined : tr('저장 공간이 준비되면 만들 수 있습니다')} onClick={() => void sendRegistry()}>
              {mr.busy ? tr('보내는 중…') : tr('만들기')}
            </button>
          </>
        )
      }
    >
      <div className="col" style={{ gap: 12 }}>
        <div className="row small" style={{ gap: 12 }}>
          <span className={step === 1 ? '' : 'muted'}>{tr('① 저장 공간 (클러스터 Volume)')}</span>
          <span className={step === 2 ? '' : 'muted'}>{tr('② 저장소')}</span>
        </div>
        {step === 1 ? (
          <>
            <Field label={tr('저장소 ID')} hint={tr('소문자·숫자·- (63자까지). 전용 Volume과 저장소가 이 ID를 함께 씁니다. 지운 ID는 다시 쓸 수 없습니다.')} error={idBad ? (taken.includes(id) ? tr('이미 있는 ID입니다') : tr('소문자·숫자·-만 씁니다')) : undefined}>
              <input className="mono" value={id} onChange={(e) => setId(e.target.value.trim())} autoComplete="off" spellCheck={false} />
            </Field>
            <div className="grid" style={{ gridTemplateColumns: 'repeat(2, minmax(0,1fr))', gap: 12 }}>
              <Field label={tr('노드')} hint={tr('옮길 수 없습니다')}>
                <Pick kind={NODE_KIND} items={nodes.data ? nodeItems(nodes.data.nodes, { needReady: true, keep: node }) : undefined} loading={nodes.loading} value={node} onChange={setNode} where={tr('클러스터 공유 저장소 › 노드')} />
              </Field>
              <Field label={tr('용량 (GiB)')} hint={tr('그 노드 저장 경로의 남은 공간 안에서')} error={gib && gibBad ? tr('0보다 커야 합니다') : undefined}>
                <input inputMode="decimal" value={gib} onChange={(e) => setGib(e.target.value.trim())} />
              </Field>
            </div>
            <span className="small muted">{tr('이 저장소 전용 클러스터 Volume을 먼저 만듭니다. 앱과 함께 지워지지 않고, 노드의 클러스터 한도만 봅니다.')}</span>
            {mv.error !== undefined && volErr(mv.error)}
            {mv.op && <OpPanel op={mv.op} onChange={(o) => (mv.setOp(o), o.state === 'applied' && (onVolume(id), setStep(2)))} />}
          </>
        ) : (
          <>
            <div className={`note small ${ready ? 'ok' : 'info'}`}>
              {vol.data
                ? ready
                  ? tr('① {name} ({node}) · 준비됨', { name: vol.data.name, node: nodeName(vol.data.node) })
                  : tr('저장 공간 준비 중 · {name} ({node}) · Ready가 되면 만들 수 있습니다. 창을 닫아도 목록에 ‘저장 공간 준비 중’ 줄로 남고, 이어서 할 수 있습니다.', { name: vol.data.name, node: nodeName(vol.data.node) })
                : vol.error
                  ? tr('전용 Volume을 읽지 못했습니다.')
                  : tr('전용 Volume을 읽는 중')}
            </div>
            <Field label={tr('저장소 ID')}>
              <input className="mono" value={id} disabled />
            </Field>
            <Field label="authority" hint={tr('클러스터 안에서 이미지 이름 앞에 붙는 주소 (host[:port])')} error={authBad ? tr('host[:port] 모양이어야 합니다') : undefined}>
              <input className="mono" value={authority} placeholder="registry.sfc:5000" onChange={(e) => setAuthority(e.target.value)} autoComplete="off" spellCheck={false} disabled={finished} />
            </Field>
            <Field label={tr('주소')} hint={tr('비우면 sfcd 기본값')}>
              <input className="mono" value={address} onChange={(e) => setAddress(e.target.value)} autoComplete="off" spellCheck={false} disabled={finished} />
            </Field>
            <span className="small muted">{tr('노드는 전용 Volume의 노드, blob 총량은 Volume 용량입니다. 다른 한도는 기본값이고, 만든 뒤 ‘고치기’에서 바꿉니다.')}</span>
            {mr.error !== undefined && regErr(mr.error)}
            {mr.op && <OpPanel op={mr.op} onChange={(o) => (mr.setOp(o), o.state === 'applied' && onDone(id))} />}
          </>
        )}
      </div>
    </Dialog>
  );
}

/** 공유 이미지(05-section cluster-images, #1231): 노드의 클러스터 이미지 저장소 blob. 어느 테넌트가 참조하는지는 보이지 않는다 */
function SharedImagesCard() {
  const nodes = usePoll((s) => dashboard(undefined, s), [], 0, dashboardLive);
  const ids = useMemo(() => (nodes.data?.nodes ?? []).map((n) => n.id).sort(), [nodes.data]);
  const [node, setNode] = useState('');
  useEffect(() => {
    if (!node && ids.length) setNode(ids[0]);
  }, [ids, node]);
  const q = usePoll((s) => (node ? clusterImages(node, undefined, s) : Promise.resolve(undefined)), [node]);
  const [more, setMore] = useState<{ items: ClusterImageBlob[]; next?: string }>();
  const [loading, setLoading] = useState(false);
  const [moreErr, setMoreErr] = useState<unknown>();
  const [discard, setDiscard] = useState<{ digests?: string[] }>();
  useEffect(() => setMore(undefined), [q.data]);
  const items = [...(q.data?.items ?? []), ...(more?.items ?? [])];
  const next = more ? more.next : q.data?.next;
  const loadMore = async () => {
    if (!next) return;
    setLoading(true);
    setMoreErr(undefined);
    try {
      const r = await clusterImages(node, next);
      setMore((m) => ({ items: [...(m?.items ?? []), ...r.items], next: r.next }));
    } catch (e) {
      setMoreErr(e);
    } finally {
      setLoading(false);
    }
  };
  return (
    <Card
      title={tr('공유 이미지')}
      actions={
        <>
          <select aria-label={tr('노드')} value={node} onChange={(e) => setNode(e.target.value)}>
            {ids.map((n) => (
              <option key={n} value={n}>
                {n}
              </option>
            ))}
          </select>
          <Refresh q={q} />
          <button type="button" className="btn danger" disabled={!q.data || q.data.code !== 'ok' || !q.data.unreferenced} title={q.data && !q.data.unreferenced ? tr('폐기 대기 중인 층이 없습니다') : undefined} onClick={() => setDiscard({})}>
            {tr('폐기 대기 전부 지금 지우기…')}
          </button>
        </>
      }
    >
      <span className="small muted">{tr('이 노드의 클러스터 이미지 저장소에 합쳐 둔 이미지 층(blob)입니다. 참조가 0이 된 층은 유예 기간이 지나면 지워집니다. 어느 테넌트가 쓰는지는 보이지 않습니다.')}</span>
      <Load q={q} what={tr('공유 이미지를 읽지 못했습니다')}>
        {(d) =>
          !d ? null : d.code === 'no-store' ? (
            <Empty title={tr('이 노드에는 클러스터 이미지 저장소가 없습니다')}>{tr('이미지 합치기를 켜면 만들어집니다.')}</Empty>
          ) : (
            <div className="col" style={{ gap: 8 }}>
              <div className="row small" style={{ gap: 12, flexWrap: 'wrap' }}>
                <Badge tone={d.merging ? 'ok' : 'un'}>{d.merging ? tr('합치기 켜짐') : tr('합치기 꺼짐')}</Badge>
                <span>{tr('층 {n}개', { n: d.count })}</span>
                <span>{tr('폐기 대기 {n}개', { n: d.unreferenced })}</span>
                <span>{tr('저장 {b}', { b: fmtBytes(d.storedBytes) })}</span>
                <span>{tr('합쳐서 아낀 {b}', { b: fmtBytes(d.savedBytes) })}</span>
                <span>{tr('예약 {b}', { b: fmtBytes(d.reservedBytes) })}</span>
              </div>
              <div className="table-wrap">
                <table className="tbl">
                  <thead>
                    <tr>
                      <th>digest</th>
                      <th>{tr('크기')}</th>
                      <th>{tr('참조')}</th>
                      <th>{tr('폐기 예정')}</th>
                      <th aria-label={tr('작업')} />
                    </tr>
                  </thead>
                  <tbody>
                    {items.map((b) => (
                      <tr key={b.digest}>
                        <td className="mono small" title={b.digest}>
                          {b.digest.replace(/^sha256:(.{12}).*/, 'sha256:$1…')}
                        </td>
                        <td className="small">{fmtBytes(b.size)}</td>
                        <td className="small">{b.refs}</td>
                        <td className="small">{b.discardAt ? fmtTime(new Date(b.discardAt).toISOString()) : <span className="muted">—</span>}</td>
                        <td style={{ textAlign: 'right' }}>
                          {b.refs === 0 && (
                            <button type="button" className="btn sm danger" onClick={() => setDiscard({ digests: [b.digest] })}>
                              {tr('지금 지우기…')}
                            </button>
                          )}
                        </td>
                      </tr>
                    ))}
                    {!items.length && (
                      <tr>
                        <td colSpan={5} className="muted">
                          {tr('합쳐 둔 층이 없습니다.')}
                        </td>
                      </tr>
                    )}
                  </tbody>
                </table>
              </div>
              {next && (
                <button type="button" className="btn sm" disabled={loading} onClick={() => void loadMore()} style={{ alignSelf: 'flex-start' }}>
                  {loading ? tr('읽는 중…') : tr('500개 더 보기')}
                </button>
              )}
              <MutationError error={moreErr} />
            </div>
          )
        }
      </Load>
      {discard && node && <DiscardDialog node={node} digests={discard.digests} pending={q.data?.unreferenced ?? 0} onClose={() => setDiscard(undefined)} onDone={() => void q.refresh()} />}
    </Card>
  );
}

/** 즉시 폐기(cluster-images-discard): op가 아니라 바로 답한다. 참조가 남은 층은 건드리지 않아 0개일 수 있다 */
function DiscardDialog({ node, digests, pending, onClose, onDone }: { node: string; digests?: string[]; pending: number; onClose: () => void; onDone: () => void }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>();
  const [res, setRes] = useState<{ blobs: number; bytes: number }>();
  const send = async () => {
    setBusy(true);
    setError(undefined);
    try {
      setRes(await discardClusterImages(node, digests));
      onDone();
    } catch (e) {
      setError(e);
    } finally {
      setBusy(false);
    }
  };
  if (res)
    return (
      <Dialog title={tr('{node} 층 지우기', { node: nodeName(node) })} onClose={onClose} footer={<button type="button" className="btn primary" onClick={onClose}>{tr('닫기')}</button>}>
        <p>{res.blobs ? tr('층 {n}개 ({b})를 지웠습니다.', { n: res.blobs, b: fmtBytes(res.bytes) }) : tr('지운 층이 없습니다. 그사이 다시 참조됐거나 이미 지워졌습니다.')}</p>
      </Dialog>
    );
  return (
    <ConfirmDialog title={tr('{node} 폐기 대기 층을 지금 지울까요?', { node: nodeName(node) })} target={node} actionLabel={tr('지금 지우기')} onConfirm={() => void send()} onClose={onClose} busy={busy}>
      <p>{digests?.length ? tr('층 {d} 하나를 유예 없이 지웁니다.', { d: digests[0].replace(/^sha256:(.{12}).*/, 'sha256:$1…') }) : tr('참조가 0인 층 {n}개를 유예 없이 지웁니다.', { n: pending })}</p>
      <p className="small muted">{tr('참조가 남은 층은 건드리지 않습니다. 지운 층은 되돌릴 수 없고, 다시 필요하면 저장소에서 새로 받습니다.')}</p>
      <MutationError error={error} />
    </ConfirmDialog>
  );
}
