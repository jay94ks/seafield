// SPDX-License-Identifier: Apache-2.0

// 비밀번호 묶음 승인 (UI-72, 데몬 #64·#66·#67, 캔버스 Vault '묶음 승인' 카드 · VaultIx '승인 · 승인 회수').
// 비밀번호는 입력 칸에만 있다가 보낼 때 꺼내고 바로 비운다. 어디에도 저장하지 않는다.
// 승인 노드로 한 번 지나가는 일은 웹 서버가 한다(SecretInput approve). 권한·비밀번호 판단은 sfcd 몫이다.
import { ErrorBand } from '../components/states';
import { useEffect, useState, type ReactNode } from 'react';
import { ApiError, api, enc } from '../api/client';
import { apps as fetchApps, buildApprovePath, cdApprovals, externalBindApprovePath, cdApprovalsPath, deployApprovePath, grantedApprovals, pendingApprovals, toOp } from '../api/endpoints';
import type { DOp } from '../api/dto';
import type { GrantedApproval, GroupApproval, OpView, SecretView } from '../api/types';
import { Badge } from '../components/ui';
import { Dialog } from '../components/Dialog';
import { MutationError, OpPanel, casFailed, useMutation } from '../components/OpPanel';
import { useToast } from '../components/Toast';
import { usePoll } from '../lib/usePoll';
import { BOOK, bookLive } from '../lib/liveTopics';
import { fmtTime } from '../lib/format';
import { tr } from '../i18n';
import { eulReul } from '../lib/josa';
import { nodeName } from '../lib/nodeNames';

const DAY = 86400;
export const ageText = (s?: number) => (!s ? tr('제한 없음') : s % DAY === 0 ? tr('{v}일', { v: s / DAY }) : s >= 3600 ? tr('{v}시간', { v: Math.round(s / 360) / 10 }) : tr('{s}초', { s: s }));

const ERR: Record<string, string> = {
  'approval-denied': tr('비밀번호가 맞지 않거나 이 묶음을 승인할 권한이 없습니다.'),
  'approval-unknown': tr('승인 노드의 답을 받지 못했습니다. 비밀번호를 다시 넣어 보내 주세요.'),
  'not-required': tr('이 묶음은 더 이상 승인을 기다리지 않습니다.'),
  'already-approved': tr('이미 승인되었습니다.'),
  'no-approver': tr('지금 이 묶음을 승인할 노드가 없습니다. 잠시 뒤 다시 해 주세요.'),
};
function ApprovalErr({ e }: { e: unknown }) {
  if (e === undefined) return null;
  if (e instanceof ApiError && ERR[e.code]) return <div className={`note small ${e.code === 'approval-denied' ? 'er' : 'wa'}`}>{ERR[e.code]}</div>;
  return <MutationError error={e} />;
}
const settled = (e: unknown) => e instanceof ApiError && (e.code === 'not-required' || e.code === 'already-approved');

/** 비밀번호 한 칸과 승인 버튼. send가 끝나면(성공·실패 모두) 칸을 비운다 */
export function PasswordApprove({ children, send, off, onSettled }: { children: ReactNode; send: (password: string) => Promise<unknown>; off?: string; onSettled?: () => void }) {
  const [pw, setPw] = useState('');
  const [busy, setBusy] = useState(false);
  const [e, setE] = useState<unknown>();
  useEffect(() => () => setPw(''), []);
  const go = async () => {
    const p = pw;
    setPw('');
    setBusy(true);
    setE(undefined);
    try {
      await send(p);
    } catch (x) {
      setE(x);
      if (settled(x)) onSettled?.();
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className="col" style={{ gap: 8 }}>
      <span style={{ fontSize: 13, color: 'var(--text-2)' }}>{children}</span>
      <label className="field">
        <span>{tr('묶음 비밀번호')}</span>
        <span className="row" style={{ flexWrap: 'nowrap' }}>
          <input
            type="password"
            autoComplete="off"
            value={pw}
            disabled={!!off || busy}
            style={{ flex: 1, minWidth: 0 }}
            onChange={(x) => setPw(x.target.value)}
            onKeyDown={(x) => x.key === 'Enter' && pw && !busy && void go()}
          />
          <button type="button" className="btn primary" disabled={!pw || busy || !!off} title={off} onClick={() => void go()}>
            {busy ? tr('보내는 중…') : tr('승인')}
          </button>
        </span>
      </label>
      <ApprovalErr e={e} />
    </div>
  );
}

const svcText = (a: GroupApproval) => (a.services.length ? tr(' · 서비스 {v}', { v: a.services.join(', ') }) : '');
const groupName = (a: GroupApproval, tenant: string) => (a.realm && a.realm !== tenant ? `${a.realm}/${a.group}` : a.group);

/**
 * 배포·빌드 작업이 묶음 승인을 기다릴 때(errorCode approval-required) 작업 패널 아래에 붙는다.
 * 승인되면 웹 서버가 같은 원본(begin-app, begin-image-build)을 보내고 갱신된 작업을 돌려준다.
 */
export function ApprovalPrompt({ tenant, op, onOp, kind = 'deploy', source = '' }: { tenant: string; op: OpView; onOp: (op: OpView) => void; kind?: 'deploy' | 'build' | 'registry-bind' | 'standalone'; source?: string }) {
  // 단독 컨테이너 up도 배포 승인 끝점을 쓴다(승인 목록의 kind = standalone)
  const what = kind === 'build' ? tr('빌드') : kind === 'registry-bind' ? tr('노드 연결') : kind === 'standalone' ? tr('실행') : tr('배포');
  const path = (t: string, id: string) => (kind === 'build' ? buildApprovePath(t, id) : kind === 'registry-bind' ? externalBindApprovePath(t, source, id) : deployApprovePath(t, id));
  if (op.errorCode !== 'approval-required' || !op.approvals?.length) return null;
  const reload = async () => {
    const r = await api.get<{ op: DOp }>(`/ops/${enc(op.id)}`);
    onOp(toOp(r.op));
  };
  return (
    <div className="note wa col" style={{ gap: 12 }}>
      <b>{tr('비밀번호 승인이 필요합니다')}</b>
      <span className="small">
        
        {tr('이')} {what}{kind === 'registry-bind' || kind === 'standalone' ? tr('은') : tr('는')}  {tr('비밀번호로 보호된 묶음을 씁니다. 묶음마다 비밀번호를 넣어 승인하면 이어서')} {kind === 'registry-bind' ? tr('연결') : what}{tr('합니다. 비밀번호는 승인 노드로 한 번 지나가고 어디에도 남지 않습니다.')}
      </span>
      {op.approvals.map((a) =>
        a.state === 'approved' ? (
          <span key={`${a.realm}/${a.group}`} className="row small">
            
            {tr('묶음')} <b>{groupName(a, tenant)}</b>
            {svcText(a)} <Badge tone="ok">{tr('승인됨')}</Badge>
          </span>
        ) : (
          <PasswordApprove
            key={`${a.realm}/${a.group}`}
            onSettled={() => void reload()}
            send={async (password) => {
              const r = await api.post<{ op: DOp }>(path(tenant, op.id), { realm: a.realm, group: a.group, password });
              onOp(toOp(r.op));
            }}
          >
            
            {tr('묶음')} <b>{groupName(a, tenant)}</b>
            {svcText(a)} {a.state === 'unknown' && <Badge tone="wa">{tr('답을 받지 못함 · 다시 보내기')}</Badge>}
          </PasswordApprove>
        ),
      )}
    </div>
  );
}

type CdWait = { app: string; candidate: string; digest: string; approvals: GroupApproval[] };

/** 자동 배포 후보가 기다리는 묶음 승인. CD를 등록한 사람만 읽을 수 있어서 403은 '내 일 아님'으로 넘긴다 */
async function cdWaits(tenant: string, signal: AbortSignal): Promise<CdWait[]> {
  const list = (await fetchApps(tenant, signal)).items.filter((a) => a.cd?.candidateDigest);
  const out: CdWait[] = [];
  for (const a of list) {
    try {
      const approvals = await cdApprovals(tenant, a.app, a.cd!.candidateDigest!, signal);
      if (approvals.some((x) => x.state !== 'approved')) out.push({ app: a.app, candidate: a.cd!.candidate || a.cd!.candidateDigest!.slice(0, 7), digest: a.cd!.candidateDigest!, approvals });
    } catch (e) {
      if (!(e instanceof ApiError && (e.status === 403 || e.status === 404 || e.status === 422))) throw e;
    }
  }
  return out;
}

/** 비밀값 보관함의 '묶음 승인 (UI-72)' 카드: 기다리는 승인(내 배포 · 내가 등록한 자동 배포 후보). 승인하면 onApproved로 승인 목록을 새로 읽는다 */
/** app을 주면 그 앱의 배포·자동 배포 승인만 보이고, 기다리는 것이 없으면 아무것도 그리지 않는다(앱 상세 › 비밀값) */
export function ApprovalCard({ tenant, items, canDeploy, onApproved, app }: { tenant: string; items: SecretView[]; canDeploy: boolean; onApproved?: () => void; app?: string }) {
  const toast = useToast();
  const pend = usePoll((s) => pendingApprovals(tenant, s), [tenant], 0, bookLive(BOOK.vault));
  const cd = usePoll((s) => cdWaits(tenant, s), [tenant]);
  const age = (group: string) => ageText(items.find((v) => v.kind === 'group' && v.id === group)?.maxApprovalAge);
  const off = canDeploy ? undefined : tr('이 테넌트의 배포 권한이 필요합니다');
  const refresh = () => {
    void pend.refresh();
    void cd.refresh();
    onApproved?.();
  };
  const waits = (pend.data ?? []).filter((a) => a.state !== 'approved' && (app === undefined || (a.kind === 'deploy' && a.app === app)));
  const cdRows = (cd.data ?? []).filter((c) => app === undefined || c.app === app).flatMap((c) => c.approvals.filter((a) => a.state !== 'approved').map((a) => ({ c, a })));
  const done = (what: string) => {
    toast(what);
    refresh();
  };

  const readError = pend.error ?? cd.error;
  if (app !== undefined && waits.length === 0 && cdRows.length === 0 && !readError) return null;
  return (
    <section className="card">
      <h2>{app !== undefined ? tr('승인 기다림 · 이 앱') : tr('묶음 승인')}</h2>
      {!!readError && <ErrorBand error={readError} what={tr('읽지 못했습니다')} onRetry={refresh} />}
      {waits.length === 0 && cdRows.length === 0 ? (
        <span className="small muted">{readError ? '' : pend.loading || cd.loading ? tr('불러오는 중…') : tr('기다리는 묶음 승인이 없습니다. 비밀번호로 보호된 묶음을 쓰는 앱 배포·빌드·외부 저장소 연결은 여기서 승인합니다.')}</span>
      ) : (
        <>
          {waits.map((a) => (
            <div key={`${a.opId}/${a.realm}/${a.group}`} className="col" style={{ gap: 6 }}>
              <PasswordApprove
                off={off}
                onSettled={refresh}
                send={async (password) => {
                  const path = a.kind === 'build' ? buildApprovePath(tenant, a.opId) : a.kind === 'registry-bind' ? externalBindApprovePath(tenant, a.source ?? '', a.opId) : deployApprovePath(tenant, a.opId);
                  const r = await api.post<{ op: DOp }>(path, { realm: a.realm, group: a.group, password });
                  const op = toOp(r.op);
                  const what = a.kind === 'build' ? tr('{context} 빌드', { context: a.context }) : a.kind === 'registry-bind' ? tr('{source} 노드 연결', { source: a.source }) : a.kind === 'standalone' ? tr('{standalone} 실행', { standalone: a.standalone }) : tr('{app} 배포', { app: a.app });
                  if (op.state === 'failed' && op.errorCode === 'approval-rejected') return done(tr('승인이 늦어 {what}이 거절됐습니다. 다시 시작해 주세요.', { what: what }));
                  done(
                    op.state === 'applied'
                      ? a.kind === 'build'
                        ? tr('{context} 빌드를 대기열에 넣었습니다.', { context: a.context })
                        : a.kind === 'registry-bind'
                          ? tr('외부 저장소 {source}을(를) {node}에 연결했습니다.', { source: a.source, node: nodeName(a.node) })
                          : a.kind === 'standalone'
                            ? tr('단독 컨테이너 {standalone} 실행을 이어서 마쳤습니다.', { standalone: a.standalone })
                            : tr('{app} 배포를 이어서 마쳤습니다.', { app: a.app })
                      : tr('묶음 {group}을 승인했습니다.', { group: a.group }),
                  );
                }}
              >
                {a.kind === 'build' ? (
                  <>
                    
                    {tr('빌드 컨텍스트 {context} 빌드가 비밀값 묶음 {group} 사용 승인을 기다립니다.', { context: a.context, group: groupName(a, tenant) })}
                  </>
                ) : a.kind === 'registry-bind' ? (
                  <>
                    
                    {tr('외부 저장소 {source}{eulReul} 노드 {node}에 연결하려면 로그인 정보가 든 묶음 {group} 승인이 필요합니다.', { source: a.source, eulReul: eulReul(a.source ?? ''), node: nodeName(a.node), group: groupName(a, tenant) })}
                  </>
                ) : a.kind === 'standalone' ? (
                  <>
                    
                    {tr('단독 컨테이너 {standalone} 실행이 묶음 {group} 사용 승인을 기다립니다{svc}.', { standalone: a.standalone, group: groupName(a, tenant), svc: svcText(a) })}
                  </>
                ) : (
                  <>
                    
                    {tr('앱 {app} 배포가 묶음 {group} 사용 승인을 기다립니다{svc}.', { app: a.app, group: groupName(a, tenant), svc: svcText(a) })}
                  </>
                )}
              </PasswordApprove>
              {items.length > 0 && <span className="small muted">{tr('승인 유효')} {age(a.group)}</span>}
            </div>
          ))}
          {cdRows.map(({ c, a }) => (
            <div key={`cd/${c.app}/${a.realm}/${a.group}`} className="col" style={{ gap: 6 }}>
              <PasswordApprove
                off={off}
                onSettled={refresh}
                send={async (password) => {
                  await api.post(cdApprovalsPath(tenant, c.app), { candidate: c.digest, realm: a.realm, group: a.group, password });
                  done(tr('자동 배포 후보 {candidate}의 묶음 {group} 사용을 승인했습니다.', { candidate: c.candidate, group: a.group }));
                }}
              >
                
                {tr('자동 배포 후보')} <span className="mono">{c.candidate}</span>{tr('(앱')} {c.app}{tr(')이 묶음')} <b>{groupName(a, tenant)}</b>  {tr('사용 승인을 요청합니다.')}
              </PasswordApprove>
              {items.length > 0 && <span className="small muted">{tr('승인 유효')} {age(a.group)}</span>}
            </div>
          ))}
        </>
      )}
    </section>
  );
}

/** 이미 승인된 묶음 사용(REQ-42 · 데몬 #67). 철회한 것도 남는다. 회수는 목록의 collection을 expected로 보낸다 */
/** app을 주면 그 앱의 승인만(앱 상세 › 비밀값 ‘이 앱의 묶음 승인’) */
export function GrantedCard({ tenant, reload, app }: { tenant: string; reload: number; app?: string }) {
  const granted = usePoll((s) => grantedApprovals(tenant, s, app ?? ''), [tenant, reload, app], 0, bookLive(BOOK.vault));
  const [revoke, setRevoke] = useState<{ g: GrantedApproval; expected: number }>();
  const grantedForbidden = granted.error instanceof ApiError && granted.error.status === 403;
  return (
    <section className="card">
      <h2>{app !== undefined ? tr('이 앱의 묶음 승인') : tr('승인된 묶음 사용')}</h2>
      {grantedForbidden ? (
        <span className="small muted">{tr('승인 목록을 볼 권한이 없습니다.')}</span>
      ) : !granted.data ? (
        granted.error ? <MutationError error={granted.error} /> : <span className="small muted">{tr('불러오는 중…')}</span>
      ) : granted.data.items.length === 0 ? (
        <span className="small muted">{app !== undefined ? tr('이 앱이 승인받은 묶음 사용이 없습니다. 비밀번호로 보호된 묶음을 쓰면 배포할 때 승인받고 여기에 남습니다.') : tr('아직 승인된 묶음 사용이 없습니다.')}</span>
      ) : (
        <div className="table-wrap">
          <table className="tbl">
            <thead>
              <tr>
                <th>{tr('묶음')}</th>
                <th>{tr('앱 · 서비스')}</th>
                <th>{tr('승인')}</th>
                <th>{tr('끝')}</th>
                <th>{tr('상태')}</th>
                <th aria-label={tr('승인 회수')} />
              </tr>
            </thead>
            <tbody>
              {granted.data.items.map((g) => (
                <tr key={g.id}>
                  <td>{g.realm !== tenant && g.realm ? `${g.realm}/${g.group}` : g.group}</td>
                  <td>
                    {g.standalone ? tr('{standalone} (단독 컨테이너)', { standalone: g.standalone }) : (g.app ?? g.purpose ?? '—')}
                    {g.deployment ? <span className="muted"> ({g.deployment})</span> : null}
                    {g.services.length > 0 && <span className="small muted"> · {g.services.join(', ')}</span>}
                    {g.nodes.length > 0 && <div className="small muted">{tr('노드')} {g.nodes.join(', ')}</div>}
                  </td>
                  <td>
                    <span className="small">{fmtTime(g.approvedAt)}</span>
                    <div className="small muted">{g.user}</div>
                  </td>
                  <td className="small">{g.expiresAt ? fmtTime(g.expiresAt) : tr('제한 없음')}</td>
                  <td>{g.revoking ? <Badge tone="pr">{tr('회수 중')}{g.consumers ? tr(' · 쓰는 곳 {consumers}', { consumers: g.consumers }) : ''}</Badge> : g.expiresAt && Date.parse(g.expiresAt) < Date.now() ? <Badge tone="un">{tr('끝남')}</Badge> : <Badge tone="ok">{tr('유효')}</Badge>}</td>
                  <td>
                    {!g.revoking && (
                      <button type="button" className="btn sm danger" onClick={() => setRevoke({ g, expected: granted.data!.collection })}>
                        
                        {tr('승인 회수')}
                      </button>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {revoke && <RevokeApprovalDialog tenant={tenant} g={revoke.g} expected={revoke.expected} onClose={() => setRevoke(undefined)} onDone={() => void granted.refresh()} />}
    </section>
  );
}

/** 승인 회수. expected는 창을 연 순간 목록의 collection(데몬 #67: 빼면 보낼 때 다시 읽은 값이 쓰여 화면과 어긋나도 막지 못함) */
function RevokeApprovalDialog({ tenant, g, expected, onClose, onDone }: { tenant: string; g: GrantedApproval; expected: number; onClose: () => void; onDone: () => void }) {
  const m = useMutation();
  const finished = m.op?.state === 'applied';
  const send = async () => {
    if (m.op || m.error) m.reset();
    const o = await m.run(`/t/${enc(tenant)}/vault/approvals/granted/${enc(g.id)}/revoke`, { expected });
    if (o?.state === 'applied') onDone();
  };
  return (
    <Dialog
      title={tr('승인을 회수할까요?')}
      danger
      width={420}
      onClose={onClose}
      footer={
        finished ? (
          <button type="button" className="btn primary" onClick={onClose}>
            
            {tr('닫기')}
          </button>
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              
              {tr('취소')}
            </button>
            <button type="button" className="btn danger solid" disabled={m.busy} onClick={() => void send()}>
              {m.busy ? tr('보내는 중…') : tr('승인 회수')}
            </button>
          </>
        )
      }
    >
      <div className="col" style={{ gap: 10 }}>
        <div>
          
          {tr('앱')} {g.app}{tr('의')} {g.group}  {tr('사용 승인을 거둡니다. 그 앱이 이 묶음의 비밀값을 다시 쓰려면 비밀번호로 다시 승인받아야 합니다.')}
        </div>
        {m.op && casFailed(m.op) && <div className="note wa small">{tr('그사이 승인 목록이 바뀌었습니다. 닫고 다시 해 주세요.')}</div>}
        {m.op && <OpPanel op={m.op} onChange={(o) => (m.setOp(o), o.state === 'applied' && onDone())} />}
        <MutationError error={m.error} />
      </div>
    </Dialog>
  );
}
