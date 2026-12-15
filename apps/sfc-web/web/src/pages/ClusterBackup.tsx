// SPDX-License-Identifier: Apache-2.0

// 클러스터 › 백업 (캔버스 v2 ClusterBackupStores · BackupStoresIx · ClusterBackupWeb): 백업 저장소 · 웹 데이터 백업.
// 백업 저장소(UI-C2): GET/POST /backup-stores (Book control/backup-stores, devel/design/backup-stores.md, 시스템 관리자).
// 0.1.0은 종류 '노드 디스크'(node-path)만 있다. 캔버스의 S3 칸(끝점·bucket·접근 시험·받는 키)은 0.1.1이라 종류 선택에 흐리게만 보인다.
// 변경은 읽은 revision + 바꾼 칸만 보내는 서명된 관리 변경(add-/set-/remove-backup-store)이다.
// 웹 데이터 백업(UI-C1의 웹 데이터 카드)은 웹 앱 설정에서 이 탭으로 옮겼다.
import { useState } from 'react';
import type { DBackupStore, DBackupStores } from '../api/dto';
import type { NodeView } from '../api/types';
import { BACKUP_STORES_PATH, backupStores, nodesOverview, tenantList, webSettings } from '../api/endpoints';
import { Dialog } from '../components/Dialog';
import { MutationError, OpPanel, sendOp, useMutation } from '../components/OpPanel';
import { Refresh } from '../components/Refresh';
import { Menu } from '../components/Menu';
import { Load } from '../components/states';
import { Tabs } from '../components/Tabs';
import { SettingsTabs } from './AiSettings';
import { useToast } from '../components/Toast';
import { Badge, Card, Field, HelpBox, PageHeader } from '../components/ui';
import { HostPathInput } from '../components/HostPathInput';
import { fmtBytes, fmtTime } from '../lib/format';
import { kindsLive, serversLive, tenantsLive } from '../lib/liveTopics';
import { usePoll } from '../lib/usePoll';
import { WebDataCard } from './WebBackup';
import { tr } from '../i18n';
import { NodeName } from '../lib/nodeNames';

export function BackupTabs() {
  return (
    <>
      <SettingsTabs />
      <Tabs
        sub
        label={tr('백업 탭')}
        items={[
          { to: '/c/settings/backup', label: tr('백업 저장소') },
          { to: '/c/settings/backup/web', label: tr('웹 데이터 백업') },
        ]}
      />
    </>
  );
}

// ── 백업 저장소 (UI-C2) ──

/** sfcd가 받는 보존 개수 상한 (control.MaxBackupStoreKeep) */
export const MAX_KEEP = 256;
const NAME_RE = /^[a-z][a-z0-9-]{0,62}$/;
/** sfcd가 백업 저장소로 받지 않는 곳 (control 예약 경로). 그 노드의 저장 경로도 안 된다 */
const RESERVED = ['/bin', '/boot', '/dev', '/etc', '/lib', '/lib64', '/proc', '/run', '/sbin', '/sys', '/usr', '/var/lib/sfc', '/var/lib/sfc-storage', '/var/run'];
const within = (parent: string, child: string) => child === parent || child.startsWith(parent.replace(/\/$/, '') + '/');

/** 경로 확인: 절대 경로 · 정리된 모양 · 시스템 디렉터리 밖 */
export function storePathError(p: string): string | undefined {
  if (!p) return undefined;
  if (!p.startsWith('/') || p === '/' || p.endsWith('/') || /\/\.\.?(\/|$)|\/\//.test(p) || p.length > 1024) return tr('/mnt/disk2/backups처럼 정리된 절대 경로를 적으세요');
  const r = RESERVED.find((x) => within(x, p) || within(p, x));
  if (r) return tr('{r} 안이나 위에는 둘 수 없습니다', { r });
  return undefined;
}

export const keepText = (keep: number) => (keep === 0 ? tr('모두 남김') : tr('데이터 저장소마다 최근 {n}개', { n: keep }));
const tenantsText = (s: DBackupStore) => (s.allTenants ? tr('모든 테넌트') : s.tenants.length ? s.tenants.join(', ') : tr('없음'));
const kindText = (kind: string) => (kind === 's3' ? tr('S3 호환 저장소') : tr('노드 디스크'));
const usedText = (s: DBackupStore) => (s.backups ? tr('백업 {n}개 · {size}', { n: s.backups, size: fmtBytes(s.bytes) }) : tr('없음'));
const usersText = (s: DBackupStore) => (s.users.length ? tr('데이터 저장소 {n}개', { n: s.users.length }) : tr('없음'));

/** 상태: 노드 디스크 저장소는 그 노드에 닿는지로 본다 */
function StoreState({ node }: { node?: NodeView }) {
  if (!node) return <span className="muted">…</span>;
  if (node.phase === 'ready' && !node.stale) return <Badge tone="ok">{tr('정상')}</Badge>;
  if (node.phase === 'unknown' || node.stale) return <Badge tone="er">{tr('닿지 않음')}</Badge>;
  return <Badge tone="wa">{tr('노드 확인 필요')}</Badge>;
}

type Dlg = { kind: 'add' } | { kind: 'edit'; store: DBackupStore } | { kind: 'remove'; store: DBackupStore };

/** 백업 저장소 (UI-C2) */
export function BackupStoresPage() {
  const q = usePoll((s) => backupStores(undefined, s), [], 0, kindsLive('backup-stores-changed'));
  const [dlg, setDlg] = useState<Dlg>();
  const [sel, setSel] = useState<string>();
  const nq = usePoll((s) => nodesOverview(s), [], 0, serversLive);
  const s3 = q.data?.kinds.find((k) => k.kind === 's3');
  const close = () => setDlg(undefined);
  const reload = () => void q.refresh();
  return (
    <>
      <PageHeader
        title={tr('백업')}
        ids="UI-C2"
        after={<Badge tone="pr">{tr('시스템 관리자')}</Badge>}
        actions={
          <>
            <Refresh q={q} />
            <button type="button" className="btn primary" disabled={!q.data} onClick={() => setDlg({ kind: 'add' })}>
              {tr('백업 저장소 추가')}
            </button>
          </>
        }
      />
      <BackupTabs />
      <HelpBox terms={tr('백업 저장소 (backup store) · 보관 위치 · 노드 디스크 (node-path) · 보존 개수')}>
        <b>{tr('이 화면은')}</b> {tr('백업을 보관하는 곳을 이름으로 등록합니다. 데이터 저장소 백업이 ‘보관 위치’로 여기서 하나를 고릅니다. 노드마다 ‘기본’ 노드 디스크 저장소가 처음부터 있습니다. 백업은 데이터 저장소가 있는 노드의 저장소에 둡니다.')}
        {s3 && !s3.available && <> {tr('S3 호환 저장소는 {v}부터 쓸 수 있습니다.', { v: s3.since ?? '0.1.1' })}</>}
      </HelpBox>
      <Load q={q} what={tr('백업 저장소를 불러오지 못했습니다')}>
        {(d) => {
          const cur = d.stores.find((x) => x.id === sel) ?? d.stores[0];
          return (
            <>
              <StoresCard d={d} nodes={nq.data?.nodes} sel={cur?.id} onSelect={setSel} onEdit={(store) => setDlg({ kind: 'edit', store })} onRemove={(store) => setDlg({ kind: 'remove', store })} />
              {cur && <StoreCard s={cur} onEdit={() => setDlg({ kind: 'edit', store: cur })} />}
              {dlg?.kind === 'add' && <AddDialog d={d} onClose={close} onDone={reload} />}
              {dlg?.kind === 'edit' && <EditDialog d={d} s={dlg.store} onClose={close} onDone={reload} />}
              {dlg?.kind === 'remove' && <RemoveDialog d={d} s={dlg.store} onClose={close} onDone={() => (setSel(undefined), reload())} />}
            </>
          );
        }}
      </Load>
      <span className="small muted">{tr('클러스터 백업은 여기에 올리지 않습니다. CLI가 파일로 받고, 운영자가 원하는 곳(S3 등)에 직접 올립니다.')}</span>
    </>
  );
}

function StoresCard({ d, nodes, sel, onSelect, onEdit, onRemove }: { d: DBackupStores; nodes?: NodeView[]; sel?: string; onSelect: (id: string) => void; onEdit: (s: DBackupStore) => void; onRemove: (s: DBackupStore) => void }) {
  return (
    <Card title={tr('백업 저장소')} actions={<span className="small muted">{tr('{n}개', { n: d.stores.length })}</span>} flush>
      <div style={{ overflowX: 'auto' }}>
        <table className="tbl">
          <thead>
            <tr>
              <th>{tr('이름')}</th>
              <th>{tr('종류')}</th>
              <th>{tr('위치')}</th>
              <th>{tr('올리는 노드')}</th>
              <th>{tr('상태')}</th>
              <th>{tr('보존')}</th>
              <th>{tr('사용처')}</th>
              <th />
            </tr>
          </thead>
          <tbody>
            {d.stores.map((s) => (
              <tr key={s.id} className={s.id === sel ? 'selected' : undefined}>
                <td>
                  <button type="button" className="linkish mono" onClick={() => onSelect(s.id)} aria-pressed={s.id === sel}>
                    {s.id}
                  </button>
                </td>
                <td>{s.default ? tr('기본 노드 디스크') : kindText(s.kind)}</td>
                <td className="mono small">
                  <NodeName id={s.node} /> · {s.path || tr('기본 백업 디렉터리')}
                </td>
                <td className="mono small"><NodeName id={s.node} /></td>
                <td>
                  <StoreState node={nodes?.find((n) => n.id === s.node)} />
                </td>
                <td className="small">{s.keep ? tr('{n}개', { n: s.keep }) : tr('모두')}</td>
                <td className="small">{usersText(s)}</td>
                <td style={{ textAlign: 'right' }}>
                  <Menu
                    label={tr('{id} 메뉴', { id: s.id })}
                    items={[
                      { label: tr('설정 바꾸기…'), onSelect: () => onEdit(s) },
                      { label: tr('사용처 보기'), onSelect: () => onSelect(s.id) },
                      { sep: true, label: '' },
                      { label: tr('지우기'), danger: true, onSelect: () => onRemove(s), disabledReason: s.default ? tr('노드 기본 저장소는 지울 수 없습니다') : s.users.length ? tr('사용처가 있습니다') : undefined },
                    ]}
                  />
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </Card>
  );
}

function StoreCard({ s, onEdit }: { s: DBackupStore; onEdit: () => void }) {
  return (
    <Card
      title={s.id}
      actions={
        <button type="button" className="btn sm" onClick={onEdit}>
          {tr('설정 바꾸기…')}
        </button>
      }
    >
      <dl className="kv">
        <dt>{tr('종류')}</dt>
        <dd>{kindText(s.kind)}</dd>
        <dt>{tr('노드 · 경로')}</dt>
        <dd className="mono">
          <NodeName id={s.node} /> · {s.path || tr('기본 백업 디렉터리 (sfcd 상태 안)')}
        </dd>
        <dt>{tr('보존')}</dt>
        <dd>
          {keepText(s.keep)}
          {s.keep > 0 && <span className="muted">{tr(' · 넘는 오래된 백업은 저절로 지움 (복원 중인 것은 빼고)')}</span>}
        </dd>
        <dt>{tr('허용 테넌트')}</dt>
        <dd>{tenantsText(s)}</dd>
        <dt>{tr('사용')}</dt>
        <dd>{usedText(s)}</dd>
      </dl>
      <UsersTable s={s} />
      {s.default && !s.recorded && <span className="small muted">{tr('기본 저장소는 설정을 바꾸기 전까지 모든 테넌트가 쓰고 모든 백업을 남깁니다.')}</span>}
      {s.kind === 'node-path' && <span className="small muted">{tr('노드 디스크 저장소는 그 노드를 잃으면 백업도 같이 잃습니다.')}</span>}
    </Card>
  );
}

function UsersTable({ s }: { s: DBackupStore }) {
  if (!s.users.length) return <span className="small muted">{tr('이 저장소를 쓰는 데이터 저장소가 없습니다.')}</span>;
  return (
    <div style={{ overflowX: 'auto' }}>
      <table className="tbl">
        <caption className="small muted" style={{ textAlign: 'left' }}>
          {tr('사용처')}
        </caption>
        <thead>
          <tr>
            <th>{tr('데이터 저장소')}</th>
            <th>{tr('테넌트')}</th>
            <th>{tr('백업')}</th>
            <th>{tr('마지막')}</th>
          </tr>
        </thead>
        <tbody>
          {s.users.map((u) => (
            <tr key={`${u.tenant}/${u.app}/${u.volume}`}>
              <td className="mono" title={tr('앱 {app}', { app: u.app })}>
                {u.volume}
              </td>
              <td>{u.tenant}</td>
              <td className="small">{tr('{n}개 · {size}', { n: u.backups, size: fmtBytes(u.bytes) })}</td>
              <td className="small">{u.last ? fmtTime(new Date(u.last * 1000).toISOString()) : '-'}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

function useSend(onDone: () => void, onClose: () => void, okText: string) {
  const m = useMutation();
  const toast = useToast();
  const send = async (body: Record<string, unknown>) => {
    const o = await sendOp(m, BACKUP_STORES_PATH, body);
    if (o?.state === 'applied') {
      toast(okText);
      onDone();
      onClose();
    }
  };
  return { m, send };
}

/** 허용 테넌트 칸: 모든 테넌트 또는 고른 테넌트 */
function TenantsField({ all, setAll, tenants, setTenants }: { all: boolean; setAll: (v: boolean) => void; tenants: string[]; setTenants: (v: string[]) => void }) {
  const ts = usePoll((s) => tenantList(s), [], 0, tenantsLive);
  const ids = [...new Set([...(ts.data ?? []).map((x) => x.id), ...tenants])].sort();
  return (
    <Field label={tr('허용 테넌트')} group hint={all ? tr('켜면 지금·나중 테넌트 모두 허용') : tr('고른 테넌트의 데이터 저장소만 여기에 백업합니다')}>
      <label className="check">
        <input type="checkbox" checked={all} onChange={(e) => setAll(e.target.checked)} /> {tr('모든 테넌트')}
      </label>
      {!all && (
        <span className="row" style={{ gap: 6, flexWrap: 'wrap' }}>
          {ids.map((id) => (
            <label key={id} className={`choice ${tenants.includes(id) ? 'on' : ''}`}>
              <input type="checkbox" checked={tenants.includes(id)} onChange={(e) => setTenants(e.target.checked ? [...tenants, id] : tenants.filter((y) => y !== id))} /> {id}
            </label>
          ))}
        </span>
      )}
    </Field>
  );
}

function keepError(v: string) {
  const n = Number(v);
  return v === '' || !Number.isInteger(n) || n < 0 || n > MAX_KEEP ? tr('0..{max} (0이면 모두 남김)', { max: MAX_KEEP }) : undefined;
}

function AddDialog({ d, onClose, onDone }: { d: DBackupStores; onClose: () => void; onDone: () => void }) {
  const nq = usePoll((s) => nodesOverview(s), [], 0, serversLive);
  // 기본 저장소가 있는 노드 = 정식 멤버 노드
  const nodes = (nq.data?.nodes ?? []).map((n) => n.id).filter((id) => d.stores.some((s) => s.node === id && s.default));
  const [node, setNode] = useState('');
  const [name, setName] = useState('');
  const [path, setPath] = useState('');
  const [keep, setKeep] = useState('10');
  const [all, setAll] = useState(true);
  const [tenants, setTenants] = useState<string[]>([]);
  const { m, send } = useSend(onDone, onClose, tr('백업 저장소를 더했습니다'));
  const at = node || nodes[0] || '';
  const nameErr =
    name && !NAME_RE.test(name)
      ? tr('영문 소문자로 시작하는 소문자·숫자·- 63자까지')
      : name === 'default'
        ? tr('default는 노드 기본 저장소 이름입니다')
        : d.stores.some((s) => s.node === at && s.name === name)
          ? tr('{node}에 같은 이름이 있습니다', { node: at })
          : undefined;
  const overlap = d.stores.some((s) => s.node === at && !!s.path && (within(s.path, path) || within(path, s.path)));
  const pathErr = storePathError(path) ?? (path && overlap ? tr('같은 노드의 다른 저장소와 겹칩니다') : undefined);
  const kErr = keepError(keep);
  const ok = !!at && !!name && !nameErr && !!path && !pathErr && !kErr && (all || tenants.length > 0);
  const s3 = d.kinds.find((k) => k.kind === 's3');
  const since = s3?.since ?? '0.1.1';
  return (
    <Dialog
      title={tr('백업 저장소 추가')}
      width={560}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose}>
            {tr('취소')}
          </button>
          <button
            type="button"
            className="btn primary"
            disabled={m.busy || !ok}
            onClick={() => void send({ revision: d.revision, add: { kind: 'node-path', node: at, name, path, ...(all ? { allTenants: true } : { tenants: [...tenants].sort() }), keep: Number(keep) } })}
          >
            {m.busy ? tr('보내는 중…') : tr('추가')}
          </button>
        </>
      }
    >
      <Field label={tr('종류')} group>
        <span className="col" style={{ gap: 6 }} role="radiogroup" aria-label={tr('종류')}>
          <label className="row" style={{ gap: 8, alignItems: 'flex-start', opacity: 0.55 }}>
            <input type="radio" name="bs-kind" disabled style={{ marginTop: 3 }} />
            <span>
              {tr('S3 호환 저장소')} <Badge tone="tag">{since}</Badge>
              <span className="small muted" style={{ display: 'block' }}>
                {tr('AWS · MinIO · Ceph · 클라우드 object storage. {v}부터 씁니다', { v: since })}
              </span>
            </span>
          </label>
          <label className="row" style={{ gap: 8, alignItems: 'flex-start' }}>
            <input type="radio" name="bs-kind" checked readOnly style={{ marginTop: 3 }} />
            <span>
              {tr('노드 디스크')}
              <span className="small muted" style={{ display: 'block' }}>
                {tr('한 노드의 경로. 노드를 잃으면 백업도 잃습니다')}
              </span>
            </span>
          </label>
        </span>
      </Field>
      <div className="row" style={{ gap: 10, alignItems: 'flex-start', flexWrap: 'wrap' }}>
        <Field label={tr('노드')}>
          <select value={at} onChange={(e) => setNode(e.target.value)} disabled={!nodes.length}>
            {nodes.map((id) => (
              <option key={id} value={id}>
                {id}
              </option>
            ))}
          </select>
        </Field>
        <Field label={tr('이름')} error={nameErr} hint={at && name ? tr('저장소 ID {id}', { id: `${at}/${name}` }) : undefined}>
          <input className="mono" value={name} placeholder="disk2" onChange={(e) => setName(e.target.value.trim())} />
        </Field>
      </div>
      <Field label={tr('경로')} error={pathErr} hint={tr('없는 폴더는 sfcd가 처음 백업할 때 0700으로 만듭니다. 폴더 찾아보기로 고르거나 직접 적습니다. 나중에 바꿀 수 없습니다')} group>
        <HostPathInput node={at} value={path} onChange={setPath} placeholder="/mnt/disk2/sfc-backups" />
      </Field>
      <Field label={tr('보존 개수')} error={kErr} hint={tr('데이터 저장소마다. 넘으면 오래된 백업부터 지웁니다. 0이면 모두 남김')}>
        <input inputMode="numeric" value={keep} style={{ width: 120 }} onChange={(e) => setKeep(e.target.value.replace(/\D/g, ''))} />
      </Field>
      <TenantsField all={all} setAll={setAll} tenants={tenants} setTenants={setTenants} />
      <div className="bn warn">{tr('노드 디스크 저장소는 그 노드를 잃으면 백업도 같이 잃습니다. 시스템 디렉터리, sfcd 상태, 그 노드의 저장 경로 안이나 위에는 둘 수 없습니다.')}</div>
      {m.op && <OpPanel op={m.op} />}
      <MutationError error={m.error} />
    </Dialog>
  );
}

/** 바꾼 칸만 담은 set 본문 (revision + delta). 바꾼 것이 없으면 undefined */
export function storeDelta(s: DBackupStore, all: boolean, tenants: string[], keep: number): Record<string, unknown> | undefined {
  const body: Record<string, unknown> = { node: s.node, name: s.name };
  const addT = tenants.filter((t) => !s.tenants.includes(t)).sort();
  const delT = s.tenants.filter((t) => !tenants.includes(t)).sort();
  if (all !== s.allTenants) body.allTenants = all;
  if (addT.length) body.addTenants = addT;
  if (delT.length) body.removeTenants = delT;
  if (keep !== s.keep) body.keep = keep;
  return Object.keys(body).length > 2 ? body : undefined;
}

function EditDialog({ d, s, onClose, onDone }: { d: DBackupStores; s: DBackupStore; onClose: () => void; onDone: () => void }) {
  const [all, setAll] = useState(s.allTenants);
  const [tenants, setTenants] = useState<string[]>(s.tenants);
  const [keep, setKeep] = useState(String(s.keep));
  const { m, send } = useSend(onDone, onClose, tr('{id} 설정을 바꿨습니다', { id: s.id }));
  const kErr = keepError(keep);
  const body = kErr ? undefined : storeDelta(s, all, tenants, Number(keep));
  const removed = s.tenants.some((t) => !tenants.includes(t)) || (s.allTenants && !all);
  const fewer = !kErr && Number(keep) > 0 && (s.keep === 0 || Number(keep) < s.keep);
  return (
    <Dialog
      title={tr('{id} 설정 바꾸기', { id: s.id })}
      width={560}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose}>
            {tr('취소')}
          </button>
          <button type="button" className="btn primary" disabled={m.busy || !body} onClick={() => body && void send({ revision: d.revision, set: body })}>
            {m.busy ? tr('보내는 중…') : tr('변경 보내기')}
          </button>
        </>
      }
    >
      <dl className="kv">
        <dt>{tr('노드 · 경로')}</dt>
        <dd className="mono">
          <NodeName id={s.node} /> · {s.path || tr('기본 백업 디렉터리')}
        </dd>
      </dl>
      <Field label={tr('보존 개수')} error={kErr} hint={tr('데이터 저장소마다. 0이면 모두 남김')}>
        <input inputMode="numeric" value={keep} style={{ width: 120 }} onChange={(e) => setKeep(e.target.value.replace(/\D/g, ''))} />
      </Field>
      {fewer && <div className="bn warn">{tr('다음 백업이 끝날 때 데이터 저장소마다 최근 {n}개를 넘는 오래된 백업을 지웁니다. 복원 중인 백업은 지우지 않습니다.', { n: Number(keep) })}</div>}
      <TenantsField all={all} setAll={setAll} tenants={tenants} setTenants={setTenants} />
      {!all && tenants.length === 0 && <span className="small muted">{tr('허용 테넌트가 없으면 새 백업을 받지 않습니다. 이미 있는 백업은 그대로입니다.')}</span>}
      {removed && <span className="small muted">{tr('뺀 테넌트는 새 백업만 막힙니다. 이미 있는 백업은 그대로입니다.')}</span>}
      {m.op && <OpPanel op={m.op} />}
      <MutationError error={m.error} />
    </Dialog>
  );
}

function RemoveDialog({ d, s, onClose, onDone }: { d: DBackupStores; s: DBackupStore; onClose: () => void; onDone: () => void }) {
  const { m, send } = useSend(onDone, onClose, tr('{id}를 지웠습니다', { id: s.id }));
  const used = s.backups > 0 || s.users.length > 0;
  return (
    <Dialog
      title={used ? tr('{id}를 지울 수 없습니다', { id: s.id }) : tr('{id}를 지울까요?', { id: s.id })}
      width={420}
      onClose={onClose}
      footer={
        used ? (
          <button type="button" className="btn" onClick={onClose}>
            {tr('닫기')}
          </button>
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              {tr('취소')}
            </button>
            <button type="button" className="btn danger" disabled={m.busy} onClick={() => void send({ revision: d.revision, remove: { node: s.node, name: s.name } })}>
              {m.busy ? tr('보내는 중…') : tr('지우기')}
            </button>
          </>
        )
      }
    >
      {used ? (
        <>
          <span>{tr('{id}에 백업을 둔 데이터 저장소가 {n}개 있습니다.', { id: s.id, n: s.users.length })}</span>
          <UsersTable s={s} />
          <span className="small muted">{tr('그 데이터 저장소의 보관 위치를 다른 곳으로 바꾸고, 이 저장소에 남은 백업을 지운 뒤 지우세요. 디렉터리의 파일은 노드에 남습니다.')}</span>
        </>
      ) : (
        <span>{tr('클러스터에서 등록만 지웁니다. {path}에 남은 파일은 노드에 그대로 남습니다.', { path: s.path ?? '' })}</span>
      )}
      {m.op && <OpPanel op={m.op} />}
      <MutationError error={m.error} />
    </Dialog>
  );
}

/** 웹 데이터 백업 (UI-C1의 웹 데이터 카드) */
export function WebBackupPage() {
  const q = usePoll((s) => webSettings(s), [], 0, kindsLive('settings'));
  return (
    <>
      <PageHeader title={tr('백업')} ids="UI-C1" actions={<Refresh q={q} />} after={<Badge tone="pr">{tr('시스템 관리자')}</Badge>} />
      <BackupTabs />
      <HelpBox terms={tr('웹 데이터 (bbolt 파일) · 자동 백업 · 되살리기')}>
        <b>{tr('이 화면은')}</b> {tr('웹 앱이 따로 들고 있는 데이터(bbolt)의 백업입니다. 클러스터 백업과는 따로 받습니다.')}
      </HelpBox>
      <Load q={q}>{(d) => <WebDataCard info={d.info} onChanged={q.refresh} />}</Load>
    </>
  );
}
