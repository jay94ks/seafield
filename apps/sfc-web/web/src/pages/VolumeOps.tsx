// SPDX-License-Identifier: Apache-2.0

// 데이터 저장소 바꾸기·지우기 (UI-60 행 메뉴, UI-62 백업, UI-63 복원). 이관(UI-64)은 VolumeMove.tsx
// 계약: docs/reference/web-api.md "데이터 저장소 백업·복원·용량·삭제". 응답은 모두 {op}.
import { useState } from 'react';
import { ApiError } from '../api/client';
import { backupLimitPath, backupLimits, backupStores, volumeDetail, volumePath } from '../api/endpoints';
import type { DBackupLimit, DVolumeBackup as DBackup, DVolumeRestore } from '../api/dto';

type DVolumeBackup = Omit<DBackup, 'createdAt'> & { createdAt: string };
import type { DiffLine, OpView, VolumeView } from '../api/types';
import { DiffView } from '../components/Code';
import { Badge, Card, Field, type Tone } from '../components/ui';
import { Dialog } from '../components/Dialog';
import { MutationError, OpPanel, useMutation } from '../components/OpPanel';
import { DEFAULT_POLL_MS, usePoll } from '../lib/usePoll';
import { fmtBytes, fmtTime, middle } from '../lib/format';
import { BOOK, bookLive, volumeDetailLive } from '../lib/liveTopics';
import { tr } from '../i18n';
import { NodeName, nodeName } from '../lib/nodeNames';

export const NO_APP = tr('앱에 딸린 데이터 저장소만 백업할 수 있습니다.');

const GiB = 1024 ** 3;
const TiB = 1024 * GiB;

const ERR: Record<string, string> = {
  'no-app': NO_APP,
  ambiguous: tr('같은 이름의 데이터 저장소가 여러 앱에 있습니다. 새로 읽은 뒤 다시 하세요.'),
  'backup-not-ready': tr('완료된 백업만 복원할 수 있습니다.'),
  'restore-new-only': tr('새 데이터 저장소로만 복원할 수 있습니다.'),
  'restore-too-large': tr('복원에 필요한 공간이 1 TiB를 넘습니다.'),
  'capacity-grow-only': tr('용량은 늘리기만 할 수 있습니다.'),
  'not-found': tr('데이터 저장소가 없습니다. 이미 지워졌을 수 있습니다.'),
};
export function volErr(e: unknown) {
  if (!(e instanceof ApiError) || !ERR[e.code]) return undefined;
  return <div className="note wa">{ERR[e.code]}</div>;
}
const Err = ({ e }: { e: unknown }) => (e === undefined ? null : (volErr(e) ?? <MutationError error={e} />));

const appOf = (v: VolumeView) => (v.app ? { app: v.app } : {});

const BACKUP: Record<string, [string, Tone]> = {
  Reserved: [tr('진행 중'), 'pr'],
  Ready: [tr('완료'), 'ok'],
  Failed: [tr('실패'), 'er'],
  Cancelling: [tr('취소 중'), 'wa'],
  Cancelled: [tr('취소됨'), 'un'],
  Deleting: [tr('지우는 중'), 'wa'],
};
const RESTORE: Record<string, [string, Tone]> = {
  Reserved: [tr('복원 중'), 'pr'],
  Cancelling: [tr('취소 중'), 'wa'],
  Restored: [tr('완료'), 'ok'],
  Cancelled: [tr('취소됨'), 'un'],
};
const phaseBadge = (map: Record<string, [string, Tone]>, p: string) => {
  const [label, tone] = map[p] ?? [p, 'un' as Tone];
  return <Badge tone={tone}>{label}</Badge>;
};

/** 선택한 저장소의 백업·복원 행을 읽는다(진행 중이 있으면 기본 주기로 다시 읽음) */
export function useVolumeDetail(tenant: string, v: VolumeView | undefined) {
  return usePoll((s) => (v ? volumeDetail(tenant, v.name, v.app, s) : Promise.resolve(undefined)), [tenant, v?.name, v?.app], DEFAULT_POLL_MS, volumeDetailLive(tenant));
}
type Detail = ReturnType<typeof useVolumeDetail>;

/** UI-62 · {name} 백업 */
export function BackupCard({ tenant, v, q, canDeploy, isAdmin, onChanged }: { tenant: string; v: VolumeView; q: Detail; canDeploy: boolean; isAdmin: boolean; onChanged: () => void }) {
  const m = useMutation();
  const [cancel, setCancel] = useState<DVolumeBackup>();
  const [del, setDel] = useState<DVolumeBackup>();
  const [limitEdit, setLimitEdit] = useState(false);
  const lq = usePoll((s) => (v.node ? backupLimits(tenant, v.node, s) : Promise.resolve([])), [tenant, v.node]);
  const ws = lq.data?.find((x) => x.scope === 'tenant');
  const server = lq.data?.find((x) => x.scope === 'node');
  // 백업·복원은 노드 전체 행과 테넌트 행이 모두 있어야 된다(sfcd)
  const noLimit = lq.data && (!ws || !server) ? tr('{v}에 백업 한도가 정해지지 않아 백업할 수 없습니다. 시스템 관리자에게 한도를 요청하세요.', { v: !ws ? tr('이 테넌트') : tr('노드 {node}', { node: nodeName(v.node) }) }) : undefined;
  const full = ws && ws.used.count >= ws.count ? tr('테넌트 백업 한도({count}개)를 다 썼습니다. 오래된 백업을 지운 뒤 하세요.', { count: ws.count }) : undefined;
  const rows = (q.data?.backups ?? []).filter((b) => b.phase !== 'Deleted').sort((a, b) => b.createdAt.localeCompare(a.createdAt));
  // 보관 위치: 이 테넌트가 쓸 수 있는 이 노드의 백업 저장소 (backup-stores?tenant). 못 읽으면 노드 기본으로 보낸다
  const sq = usePoll((s) => (v.node ? backupStores(tenant, s) : Promise.resolve(undefined)), [tenant, v.node], 0, bookLive(BOOK.backupStores));
  const stores = (sq.data?.stores ?? []).filter((x) => x.node === v.node);
  const [store, setStore] = useState('');
  const chosen = stores.some((x) => x.name === store) ? store : (stores.find((x) => x.default)?.name ?? stores[0]?.name ?? 'default');
  const noStore = sq.data && v.node && stores.length === 0 ? tr('이 테넌트가 쓸 수 있는 {node}의 백업 저장소가 없습니다. 시스템 관리자에게 요청하세요.', { node: nodeName(v.node) }) : undefined;
  const reason = !canDeploy ? tr('테넌트 관리자 권한 필요') : !v.app ? NO_APP : (noLimit ?? full ?? noStore);
  const start = () => {
    // 끝난 작업 뒤의 새 백업은 새 opId로 보낸다(같은 opId는 같은 백업을 다시 돌려준다)
    if (m.op && m.op.state !== 'unknown') m.reset();
    void m.run(`${volumePath(tenant, v.name)}/backups`, { ...appOf(v), ...(chosen !== 'default' ? { store: chosen } : {}) }).then(() => (q.refresh(), onChanged()));
  };
  return (
    <Card title={tr('{name} · 백업', { name: v.name })}>
      {rows.length === 0 ? (
        <span className="small muted">{q.data ? tr('백업이 없습니다.') : tr('불러오는 중…')}</span>
      ) : (
        <div style={{ overflowX: 'auto' }}>
        <table className="tbl">
          <tbody>
            {rows.map((b) => (
              <tr key={b.id}>
                <td title={b.id}>
                  <span className="mono">{middle(b.id, 10, 4)}</span>
                  <div className="small muted">
                    {fmtTime(b.createdAt)}
                    {b.bytes > 0 && ` · ${fmtBytes(b.bytes)}`}
                    {b.store && b.store !== 'default' && ` · ${b.store}`}
                  </div>
                </td>
                <td className="wrap">
                  {phaseBadge(BACKUP, b.phase)}
                  {b.deletedBy === 'retention' && <div className="small muted">{tr('보존 개수를 넘어 지움')}</div>}
                  {b.failure && <div className="small muted">{b.failure}</div>}
                </td>
                <td style={{ textAlign: 'right' }}>
                  {b.phase === 'Reserved' && (
                    <button type="button" className="btn sm" disabled={!canDeploy} onClick={() => setCancel(b)}>
                      
                      {tr('취소')}
                    </button>
                  )}
                  {b.phase === 'Ready' && (
                    <button type="button" className="btn sm danger" disabled={!canDeploy} onClick={() => setDel(b)}>
                      
                      {tr('지우기')}
                    </button>
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
        </div>
      )}
      {v.app && noLimit && <div className="note er">{noLimit}</div>}
      <div className="row between">
        <span className="small muted" title={ws ? tr('테넌트 한도: {count}개 · {fmtBytes} (사용 {count2}개 · {fmtBytes2})', { count: ws.count, fmtBytes: fmtBytes(ws.bytes), count2: ws.used.count, fmtBytes2: fmtBytes(ws.used.bytes) }) : undefined}>
          {ws ? (
            <>
              
              {tr('보존 한도')} {ws.count}{tr('개 ·')} {fmtBytes(ws.bytes)}
              <span>  {tr('(사용')} {ws.used.count}{tr('개)')}</span>
            </>
          ) : lq.data ? (
            tr('보존 한도 없음')
          ) : (
            tr('보존 한도 …')
          )}
          {isAdmin && lq.data && (
            <>
              {' '}
              <button type="button" className="btn sm" onClick={() => setLimitEdit(true)}>
                
                {tr('한도 바꾸기…')}
              </button>
            </>
          )}
        </span>
        <span className="row" style={{ gap: 8, alignItems: 'center' }}>
          {stores.length > 1 && (
            <label className="row small" style={{ gap: 6, alignItems: 'center' }}>
              {tr('보관 위치')}
              <select value={chosen} onChange={(e) => setStore(e.target.value)} disabled={m.busy}>
                {stores.map((x) => (
                  <option key={x.name} value={x.name}>
                    {x.default ? tr('{name} (노드 기본)', { name: x.name }) : x.name}
                  </option>
                ))}
              </select>
            </label>
          )}
          <button type="button" className="btn primary" disabled={!!reason || m.busy} title={reason} onClick={start}>
            {tr('지금 백업')}
          </button>
        </span>
      </div>
      {limitEdit && v.node && <BackupLimitDialog tenant={tenant} node={v.node} rows={lq.data ?? []} onClose={() => setLimitEdit(false)} onDone={() => void lq.refresh()} />}
      <Err e={m.error} />
      {m.op && <OpPanel op={m.op} onChange={(o: OpView) => (m.setOp(o), void q.refresh())} />}
      {cancel && (
        <OpConfirm
          title={tr('{id}를 취소할까요?', { id: cancel.id })}
          danger
          action={tr('백업 취소')}
          path={`${volumePath(tenant, v.name)}/backups/${encodeURIComponent(cancel.id)}/cancel`}
          body={appOf(v)}
          onClose={() => setCancel(undefined)}
          onDone={() => void q.refresh()}
        >
          <p>{tr('지금까지 복사한 부분을 지웁니다. 다른 백업에는 영향이 없습니다.')}</p>
        </OpConfirm>
      )}
      {del && (
        <OpConfirm
          title={tr('{id}를 지울까요?', { id: del.id })}
          danger
          action={tr('백업 지우기')}
          method="DELETE"
          path={`${volumePath(tenant, v.name)}/backups/${encodeURIComponent(del.id)}`}
          body={appOf(v)}
          onClose={() => setDel(undefined)}
          onDone={() => void q.refresh()}
        >
          <p>
            
            {tr('백업')} {del.id}({fmtBytes(del.bytes)}{tr(')를 지웁니다. 되돌릴 수 없습니다. 이 백업에서 진행 중인 복원이 있으면 지울 수 없습니다.')}
          </p>
        </OpConfirm>
      )}
    </Card>
  );
}

/** UI-63 복원. sfcd는 새 데이터 저장소로만 복원한다 */
export function RestoreCard({ tenant, v, q, canDeploy, taken, onChanged }: { tenant: string; v: VolumeView; q: Detail; canDeploy: boolean; taken: string[]; onChanged: () => void }) {
  const ready = (q.data?.backups ?? []).filter((b) => b.phase === 'Ready');
  const [pick, setPick] = useState('');
  const [name, setName] = useState(`${v.name}-restored`);
  const [plan, setPlan] = useState<DVolumeBackup>();
  const [cancel, setCancel] = useState<DVolumeRestore>();
  const b = ready.find((x) => x.id === pick) ?? ready[0];
  const restores = (q.data?.restores ?? []).filter((r) => r.phase !== 'Cancelled');
  const nameErr = !/^[a-z0-9][a-z0-9-]{0,62}$/.test(name) ? tr('소문자·숫자·\'-\'로 씁니다.') : taken.includes(name) ? tr('이미 있는 이름입니다.') : undefined;
  return (
    <Card title={tr('복원')}>
      <Field label={tr('백업')}>
        <select value={b?.id ?? ''} onChange={(e) => setPick(e.target.value)} disabled={ready.length === 0}>
          {ready.length === 0 && <option value="">{tr('완료된 백업이 없습니다')}</option>}
          {ready.map((x) => (
            <option key={x.id} value={x.id}>
              {x.id} · {fmtTime(x.createdAt)}
            </option>
          ))}
        </select>
      </Field>
      <Field label={tr('대상')} hint={tr('새 데이터 저장소로만 복원합니다. 백업이 있는 노드에 만들어집니다.')} error={nameErr}>
        <input className="mono" aria-label={tr('새 데이터 저장소 이름')} value={name} onChange={(e) => setName(e.target.value.trim())} />
      </Field>
      <div className="row" style={{ justifyContent: 'flex-end' }}>
        <button type="button" className="btn primary" disabled={!b || !!nameErr || !canDeploy} title={canDeploy ? undefined : tr('테넌트 관리자 권한 필요')} onClick={() => setPlan(b)}>
          
          {tr('복원 계획')}
        </button>
      </div>
      {restores.length > 0 && (
        <div style={{ overflowX: 'auto' }}>
        <table className="tbl">
          <tbody>
            {restores.map((r) => (
              <tr key={r.id}>
                <td className="small" title={tr('{id} · 백업 {backup}', { id: r.id, backup: r.backup })}>
                  → <span className="mono">{r.target}</span>
                </td>
                <td>{phaseBadge(RESTORE, r.phase)}</td>
                <td style={{ textAlign: 'right' }}>
                  {r.phase === 'Reserved' && (
                    <button type="button" className="btn sm" disabled={!canDeploy} onClick={() => setCancel(r)}>
                      
                      {tr('취소')}
                    </button>
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
        </div>
      )}
      {plan && <RestorePlanDialog tenant={tenant} v={v} b={plan} target={name} onClose={() => setPlan(undefined)} onDone={() => (void q.refresh(), onChanged())} />}
      {cancel && (
        <OpConfirm
          title={tr('{id} 복원을 취소할까요?', { id: cancel.id })}
          danger
          action={tr('복원 취소')}
          path={`${volumePath(tenant, v.name)}/restores/${encodeURIComponent(cancel.id)}/cancel`}
          body={appOf(v)}
          onClose={() => setCancel(undefined)}
          onDone={() => void q.refresh()}
        >
          <p>{tr('복원을 멈추고 새 데이터 저장소')} {cancel.target}{tr('에 쓴 부분을 지웁니다. 백업은 그대로 남습니다.')}</p>
        </OpConfirm>
      )}
    </Card>
  );
}

function RestorePlanDialog({ tenant, v, b, target, onClose, onDone }: { tenant: string; v: VolumeView; b: DVolumeBackup; target: string; onClose: () => void; onDone: () => void }) {
  const m = useMutation();
  // 연 순간의 대상·백업을 고정한다(같은 opId로 다시 보낼 때 본문이 같아야 한다)
  const [body] = useState(() => ({ ...appOf(v), backup: b.id, target: { name: target, ...appOf(v) } }));
  return (
    <Dialog
      title={tr('{id} 복원 계획', { id: b.id })}
      onClose={onClose}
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
            <button type="button" className="btn primary" disabled={m.busy} onClick={() => void m.run(`${volumePath(tenant, v.name)}/restore`, body).then((o) => o?.state === 'applied' && onDone())}>
              
              {tr('복원 시작')}
            </button>
          </>
        )
      }
    >
      <dl className="kv">
        <dt>{tr('대상')}</dt>
        <dd>
          
          {tr('새 데이터 저장소')} <span className="mono">{target}</span>
        </dd>
        <dt>{tr('크기')}</dt>
        <dd>{b.bytes > 0 ? fmtBytes(b.bytes) : '—'}</dd>
        <dt>{tr('노드')}</dt>
        <dd><NodeName id={b.node} /></dd>
      </dl>
      <p className="small muted">{tr('기존')} {v.name}{tr('에는 복원할 수 없습니다. 새 데이터 저장소로만 복원하며, 백업이 있는 노드에 만들어집니다.')}</p>
      <Err e={m.error} />
      {m.op && <OpPanel op={m.op} onChange={(o: OpView) => (m.setOp(o), o.state === 'applied' && onDone())} />}
    </Dialog>
  );
}

/** 용량 늘리기(시스템 관리자만, 늘리기만) */
export function CapacityDialog({ tenant, v, onClose, onDone }: { tenant: string; v: VolumeView; onClose: () => void; onDone: () => void }) {
  const now = v.capacityBytes ?? 0;
  const [gib, setGib] = useState(String(Math.ceil(now / GiB) || 10));
  const [sent, setSent] = useState<number>();
  const m = useMutation();
  const bytes = Math.round(Number(gib) * GiB);
  const bad = !(Number(gib) > 0) ? tr('용량을 GiB로 넣으세요.') : bytes <= now ? tr('지금({fmtBytes})보다 커야 합니다.', { fmtBytes: fmtBytes(now) }) : bytes > TiB ? tr('1 TiB까지입니다.') : undefined;
  const go = () => {
    const b = sent ?? bytes;
    setSent(b);
    void m.run(`${volumePath(tenant, v.name)}/capacity`, { ...appOf(v), bytes: b }, 'PUT').then((o) => o?.state === 'applied' && onDone());
  };
  return (
    <Dialog
      title={tr('{name} 용량 늘리기', { name: v.name })}
      onClose={onClose}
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
            <button type="button" className="btn primary" disabled={(!!bad && sent === undefined) || m.busy} onClick={go}>
              
              {tr('늘리기')}
            </button>
          </>
        )
      }
    >
      <p>
        
        {tr('지금 용량')} {now ? fmtBytes(now) : tr('없음')}
        {v.usedBytes !== undefined && tr(' · 사용 {fmtBytes}', { fmtBytes: fmtBytes(v.usedBytes) })}
      </p>
      <Field label={tr('새 용량 (GiB)')} error={sent === undefined ? bad : undefined} hint={tr('늘리기만 됩니다. 줄일 수 없습니다.')}>
        <input inputMode="decimal" value={gib} onChange={(e) => setGib(e.target.value)} disabled={sent !== undefined} />
      </Field>
      <Err e={m.error} />
      {m.op && <OpPanel op={m.op} onChange={(o: OpView) => (m.setOp(o), o.state === 'applied' && onDone())} />}
    </Dialog>
  );
}

/** 삭제(공유) / 등록 해제(고정). 이름을 넣어야 켜진다 */
export function DeleteVolumeDialog({ tenant, v, onClose, onDone }: { tenant: string; v: VolumeView; onClose: () => void; onDone: () => void }) {
  const fixed = v.kind === 'fixed';
  return (
    <OpConfirm
      title={fixed ? tr('{name} 등록을 해제할까요?', { name: v.name }) : tr('{name}를 삭제할까요?', { name: v.name })}
      danger
      action={fixed ? tr('등록 해제') : tr('삭제')}
      method="DELETE"
      path={volumePath(tenant, v.name)}
      body={appOf(v)}
      confirmName={v.name}
      onClose={onClose}
      onDone={onDone}
    >
      {fixed ? (
        <p>
          
          {tr('등록만 해제합니다. 노드')} <NodeName id={v.node} />
          {v.storage ? ` · ${v.storage}` : ''}{tr('의 데이터는 그대로 남습니다.')}
        </p>
      ) : (
        <p>{v.usedBytes !== undefined ? tr('{fmtBytes} 데이터를 지웁니다.', { fmtBytes: fmtBytes(v.usedBytes) }) : tr('데이터를 지웁니다.')}  {tr('되돌릴 수 없습니다.')}</p>
      )}
      {v.consumers > 0 && <div className="note wa">{tr('쓰는 컨테이너가')} {v.consumers}{tr('개 있어 지금은 지울 수 없습니다. 먼저 앱에서 떼세요.')}</div>}
    </OpConfirm>
  );
}

/** 확인 한 번으로 보내는 작업(취소·지우기). confirmName이 있으면 이름을 넣어야 켜진다 */
function OpConfirm({ title, action, danger, path, body, method = 'POST', confirmName, children, onClose, onDone }: { title: string; action: string; danger?: boolean; path: string; body: Record<string, unknown>; method?: 'POST' | 'DELETE'; confirmName?: string; children: React.ReactNode; onClose: () => void; onDone: () => void }) {
  const m = useMutation();
  const [typed, setTyped] = useState('');
  return (
    <Dialog
      title={title}
      danger={danger}
      width={420}
      onClose={onClose}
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
            <button type="button" className={danger ? 'btn danger solid' : 'btn primary'} disabled={m.busy || (!!confirmName && typed !== confirmName)} onClick={() => void m.run(path, body, method).then((o) => o?.state === 'applied' && onDone())}>
              {action}
            </button>
          </>
        )
      }
    >
      {children}
      {confirmName && (
        <Field label={<>{tr('확인하려면')} <b className="mono">{confirmName}</b>{tr('을(를) 입력하세요')}</>}>
          <input className="mono" value={typed} onChange={(e) => setTyped(e.target.value)} disabled={!!m.op} />
        </Field>
      )}
      <Err e={m.error} />
      {m.op && <OpPanel op={m.op} onChange={(o: OpView) => (m.setOp(o), o.state === 'applied' && onDone())} />}
    </Dialog>
  );
}

/** 백업 한도 바꾸기(시스템 관리자만). 테넌트 행과 노드 전체 행을 따로 정한다. 변경 검토 뒤 적용 */
function BackupLimitDialog({ tenant, node, rows, onClose, onDone }: { tenant: string; node: string; rows: DBackupLimit[]; onClose: () => void; onDone: () => void }) {
  const m = useMutation();
  const [scope, setScope] = useState<'tenant' | 'node'>('tenant');
  const [review, setReview] = useState(false);
  // 연 순간의 행을 고정한다(expected와 지금 값이 보내는 동안 흔들리지 않게)
  const [fixed] = useState(rows);
  const row = fixed.find((x) => x.scope === scope);
  const init = (r?: DBackupLimit) => ({ count: String(r?.count ?? 5), gib: String(r ? Math.round((r.bytes / GiB) * 10) / 10 : 50), sc: String(r?.stagingCount ?? 1), sgib: String(r ? Math.round((r.stagingBytes / GiB) * 10) / 10 : 10) });
  const [f, setF] = useState(() => ({ tenant: init(fixed.find((x) => x.scope === 'tenant')), node: init(fixed.find((x) => x.scope === 'node')) }));
  const cur = f[scope];
  const set = (k: keyof typeof cur) => (e: { target: { value: string } }) => setF((x) => ({ ...x, [scope]: { ...x[scope], [k]: e.target.value } }));
  const int = (x: string) => (/^\d+$/.test(x.trim()) ? Number(x) : NaN);
  const body = { scope, count: int(cur.count), bytes: Math.round(Number(cur.gib) * GiB), stagingCount: int(cur.sc), stagingBytes: Math.round(Number(cur.sgib) * GiB), expected: row?.revision ?? 0 };
  const bad = [body.count, body.stagingCount].some((x) => !Number.isInteger(x) || x < 0) || !(body.bytes >= 0) || !(body.stagingBytes >= 0) ? tr('개수는 0 이상의 정수, 크기는 GiB로 넣으세요.') : undefined;
  const hidden = row?.hidden;
  const toReview = () => {
    // 다른 값으로 다시 보내면 새 작업이다(같은 opId에 다른 본문은 op-conflict)
    if (m.op || m.error !== undefined) m.reset();
    setReview(true);
  };
  const lines: DiffLine[] = [];
  const pair = (k: string, a: string | undefined, b: string) => {
    if (a === b) lines.push({ op: ' ', text: `${k}: ${b}` });
    else {
      if (a !== undefined) lines.push({ op: '-', text: `${k}: ${a}` });
      lines.push({ op: '+', text: `${k}: ${b}` });
    }
  };
  pair(tr('보존 개수'), row && !hidden ? String(row.count) : undefined, String(body.count));
  pair(tr('보존 크기'), row && !hidden ? fmtBytes(row.bytes) : undefined, fmtBytes(body.bytes));
  pair(tr('동시 진행 개수'), row && !hidden ? String(row.stagingCount) : undefined, String(body.stagingCount));
  pair(tr('임시 보관 크기'), row && !hidden ? fmtBytes(row.stagingBytes) : undefined, fmtBytes(body.stagingBytes));
  return (
    <Dialog
      title={review ? tr('{v} 백업 한도 변경', { v: scope === 'node' ? tr('노드 전체 ({node})', { node: nodeName(node) }) : `${tenant} · ${node}` }) : tr('백업 한도 바꾸기')}
      onClose={onClose}
      footer={
        m.op?.state === 'applied' ? (
          <button type="button" className="btn primary" onClick={onClose}>
            
            {tr('닫기')}
          </button>
        ) : review ? (
          <>
            <button type="button" className="btn" disabled={m.busy} onClick={() => setReview(false)}>
              
              {tr('취소')}
            </button>
            <button type="button" className="btn primary" disabled={m.busy} onClick={() => void m.run(backupLimitPath(tenant, node), body, 'PUT').then((o) => o?.state === 'applied' && onDone())}>
              
              {tr('적용')}
            </button>
          </>
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              
              {tr('취소')}
            </button>
            <button type="button" className="btn primary" disabled={!!bad || hidden} onClick={toReview}>
              
              {tr('변경 검토')}
            </button>
          </>
        )
      }
    >
      {review ? (
        <DiffView lines={lines} compact={false} />
      ) : (
        <>
          <div className="row" style={{ gap: 16, flexWrap: 'wrap' }}>
            <label className="check">
              <input type="radio" name="limit-scope" checked={scope === 'tenant'} onChange={() => setScope('tenant')} />  {tr('이 테넌트 (')}{tenant})
            </label>
            <label className="check">
              <input type="radio" name="limit-scope" checked={scope === 'node'} onChange={() => setScope('node')} />  {tr('노드 전체 (')}{node})
            </label>
          </div>
          <div className="g2">
            <Field label={tr('보존 개수')}>
              <input inputMode="numeric" value={cur.count} onChange={set('count')} />
            </Field>
            <Field label={tr('보존 크기 (GiB)')}>
              <input inputMode="decimal" value={cur.gib} onChange={set('gib')} />
            </Field>
            <Field label={tr('동시 진행 개수')}>
              <input inputMode="numeric" value={cur.sc} onChange={set('sc')} />
            </Field>
            <Field label={tr('임시 보관 크기 (GiB)')}>
              <input inputMode="decimal" value={cur.sgib} onChange={set('sgib')} />
            </Field>
          </div>
          {row && !hidden && (
            <span className="small muted">
              
              {tr('지금 사용')} {row.used.count}{tr('개 ·')} {fmtBytes(row.used.bytes)}  {tr('· 진행')} {row.used.stagingCount}{tr('개 ·')} {fmtBytes(row.used.stagingBytes)}{tr('. 이미 잡힌 양보다 작게 하면 거절됩니다.')}
            </span>
          )}
          {!row && <span className="small muted">{tr('아직 한도가 없습니다. 적용하면 새로 만듭니다.')}</span>}
          <span className="small muted">{tr('한도는 넘으면 새 백업을 막는 상한입니다. 오래된 백업을 자동으로 지우지 않습니다.')}</span>
          {bad && <div className="note er small">{bad}</div>}
        </>
      )}
      <Err e={m.error} />
      {m.op && <OpPanel op={m.op} onChange={(o: OpView) => (m.setOp(o), o.state === 'applied' && onDone())} />}
    </Dialog>
  );
}
