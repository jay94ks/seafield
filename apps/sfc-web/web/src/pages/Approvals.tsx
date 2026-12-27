// SPDX-License-Identifier: Apache-2.0

// 승인 대기 (A4 · TenantApprovals · ClusterApprovals, 휴대폰 UI-M5). 계약: docs/reference/web-api/62-approvals.md.
// 한 건씩 결정하고 일괄 결정은 없다. 비밀값 묶음은 거절 대신 배포 취소. 결과 확인 중인 항목은 결정 단추를 두지 않는다.
// 비밀번호는 결정 본문으로만 보내고 어디에도 남기지 않는다.
import { useMemo, useRef, useState } from 'react';
import { Link, useParams } from 'react-router-dom';
import { ApiError, newOpId } from '../api/client';
import { approvalsList, approveApproval, denyApproval } from '../api/endpoints';
import { Badge, HelpBox, PageHeader } from '../components/ui';
import { Dialog } from '../components/Dialog';
import { Empty, Load } from '../components/states';
import { useToast } from '../components/Toast';
import { ago } from '../lib/format';
import { usePhone } from '../lib/viewport';
import { DEFAULT_POLL_MS, usePoll } from '../lib/usePoll';
import { approvalsLive } from '../lib/liveTopics';
import {
  approvalKey,
  approvalKind,
  approvalLeft,
  approvalState,
  canDeny,
  checking,
  decidable,
  decideBody,
  decidersText,
  denyBody,
  inScope,
  REASON_MAX,
  type Approval,
} from '../lib/approvals';
import { useSession } from '../auth/session';
import { useOffline } from '../mobile/MobileShell';
import { tr } from '../i18n';

const DONE = ['approved', 'denied', 'expired', 'withdrawn', 'revoked', 'superseded'];
const iso = (ms: number) => new Date(ms).toISOString();

/** 앱 항목의 자동 배포 화면 (비밀값 묶음의 배포 취소는 거기서 한다) */
const cdPath = (a: Approval) => (a.scope.tenant && a.scope.app ? `/t/${encodeURIComponent(a.scope.tenant)}/apps/${encodeURIComponent(a.scope.app)}/cd` : undefined);

export function ApprovalsPage() {
  const { tenant } = useParams();
  const phone = usePhone();
  const scope = tenant ? ({ kind: 'tenant', tenant } as const) : ({ kind: 'cluster' } as const);
  const [view, setView] = useState<'all' | 'mine' | 'asked' | 'done'>('all');
  const [kind, setKind] = useState('');
  const [open, setOpen] = useState<{ a: Approval; mode: 'approve' | 'deny' }>();
  // 결과를 받지 못한 결정: 같은 opId로만 다시 보낸다 (이 화면에 있는 동안만 기억)
  const sent = useRef(new Map<string, string>());
  const q = usePoll((s) => approvalsList(tenant, view === 'done' ? DONE : ['pending'], s), [tenant ?? '', view], DEFAULT_POLL_MS, approvalsLive);
  const now = Date.now();
  const items = useMemo(() => (q.data?.items ?? []).filter((a) => inScope(a, scope)), [q.data, scope.kind, tenant]);
  const mine = items.filter((a) => decidable(a, now) && !checking(a));
  const session = useSession();
  // requestedBy는 항목에 따라 사용자 ID나 이름이다
  const asked = items.filter((a) => a.requestedBy === session.user.id || a.requestedBy === session.user.username);
  // 클러스터 화면: 테넌트마다 기다리는 수 (클러스터 항목이 아닌 것도 센다)
  const perTenant = !tenant && view !== 'done' ? [...(q.data?.items ?? []).reduce((m, a) => (a.scope.tenant ? m.set(a.scope.tenant, (m.get(a.scope.tenant) ?? 0) + 1) : m), new Map<string, number>())].sort() : [];
  const kinds = [...new Set(items.map((a) => a.kind))];
  const shown = (view === 'asked' ? asked : view === 'mine' ? mine : items).filter((a) => !kind || a.kind === kind);
  const where = tenant ? tr('테넌트 {tenant}', { tenant: tenant }) : tr('클러스터');
  return (
    <>
      <PageHeader title={tr('승인 대기')} crumbs={phone ? undefined : <span className="muted">{where}</span>} />
      <HelpBox>
        {view === 'done' ? tr('{where}에서 끝난 승인입니다.', { where: where }) : tr('내가 결정할 수 있는 승인 {length}건. 한 건씩 결정합니다.', { length: mine.length })}  {tr('각 승인의 기록과 규칙은 그 기능의 화면에 그대로 있습니다.')}
      </HelpBox>
      <div className="row" style={{ gap: 6, flexWrap: 'wrap' }}>
        <div className="mchips" role="group" aria-label={tr('보기')}>
          {(
            [
              ['all', tr('전체 {v}', { v: view === 'done' ? '' : items.length }).trim()],
              ['mine', tr('내가 결정 {v}', { v: view === 'done' ? '' : mine.length }).trim()],
              ['asked', tr('내가 요청 {v}', { v: view === 'done' ? '' : asked.length }).trim()],
              ['done', tr('끝난 것')],
            ] as const
          ).map(([v, l]) => (
            <button key={v} type="button" className={`mchip${view === v ? ' on' : ''}`} aria-pressed={view === v} onClick={() => setView(v)}>
              {l}
            </button>
          ))}
        </div>
        <select value={kind} onChange={(e) => setKind(e.target.value)} aria-label={tr('종류')}>
          <option value="">{tr('종류 전체')}</option>
          {kinds.map((k) => (
            <option key={k} value={k}>
              {approvalKind(k)}
            </option>
          ))}
        </select>
      </div>
      {perTenant.length > 0 && (
        <div className="row small" style={{ gap: 8, flexWrap: 'wrap' }}>
          <span className="muted">{tr('테넌트별 대기')}</span>
          {perTenant.map(([t, n]) => (
            <Link key={t} to={`/t/${encodeURIComponent(t)}/approvals`}>
              {t} {n}
            </Link>
          ))}
        </div>
      )}
      <Load q={q} what={tr('승인 대기를 불러오지 못했습니다')} rows={5}>
        {() =>
          shown.length === 0 ? (
            <Empty kind={kind || view !== 'all' ? 'filtered' : 'scope'} title={view === 'done' ? tr('끝난 승인이 없습니다') : tr('기다리는 승인이 없습니다')} />
          ) : phone ? (
            <div className="m-col" style={{ gap: 8 }}>
              {shown.map((a) => (
                <ApprovalCard key={approvalKey(a)} a={a} now={now} onOpen={(mode) => setOpen({ a, mode })} />
              ))}
            </div>
          ) : (
            <div className="table-wrap">
              <table className="tbl">
                <thead>
                  <tr>
                    <th>{tr('종류')}</th>
                    <th>{tr('무엇을')}</th>
                    <th>{tr('승인하면')}</th>
                    <th>{tr('어디서')}</th>
                    <th>{view === 'done' ? tr('결과') : tr('남은 시간')}</th>
                    <th>{tr('누가 결정')}</th>
                    <th />
                  </tr>
                </thead>
                <tbody>
                  {shown.map((a) => (
                    <tr key={approvalKey(a)}>
                      <td>{approvalKind(a.kind)}</td>
                      <td className="wrap">
                        <b>{a.subject}</b>
                        <div className="small muted">
                          {a.requestedBy} · {ago(iso(a.requestedAt))}
                        </div>
                      </td>
                      <td className="wrap small">{a.effect}</td>
                      <td className="small">{a.scope.level === 'cluster' ? tr('클러스터') : a.scope.app ? `${a.scope.tenant} › ${a.scope.app}` : a.scope.tenant}</td>
                      <td>
                        <StateCell a={a} now={now} />
                      </td>
                      <td className="wrap small">{decidersText(a)}</td>
                      <td>
                        <Actions a={a} now={now} onOpen={(mode) => setOpen({ a, mode })} />
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )
        }
      </Load>
      {open && (
        <DecideDialog
          a={open.a}
          mode={open.mode}
          opId={sent.current.get(approvalKey(open.a))}
          onSent={(opId) => (opId ? sent.current.set(approvalKey(open.a), opId) : sent.current.delete(approvalKey(open.a)))}
          onClose={() => setOpen(undefined)}
          onDone={() => {
            setOpen(undefined);
            q.refresh();
          }}
        />
      )}
    </>
  );
}

function StateCell({ a, now }: { a: Approval; now: number }) {
  if (checking(a)) return <Badge tone="pr">{tr('결과 확인 중')}</Badge>;
  if (a.state !== 'pending') {
    const [tone, label] = approvalState(a.state);
    return (
      <span>
        <Badge tone={tone}>{label}</Badge>
        {a.decision && <span className="small muted"> {a.decision.by} · {ago(iso(a.decision.at))}</span>}
      </span>
    );
  }
  return <span>{approvalLeft(a.expiresAt, now) ?? tr('기한 없음')}</span>;
}

/** 결정 단추. 결정할 수 없으면 '결정: 역할'만, 결과 확인 중이면 단추 없음 */
function Actions({ a, now, onOpen, big = false }: { a: Approval; now: number; onOpen: (mode: 'approve' | 'deny') => void; big?: boolean }) {
  const offline = useOffline();
  if (a.state !== 'pending') return null;
  if (checking(a)) return big ? null : <span className="small muted">{tr('같은 작업 번호로 다시 보내는 중')}</span>;
  if (!decidable(a, now)) return <span className="small muted">{tr('결정:')} {decidersText(a)}</span>;
  const cls = big ? 'mbtn sm' : 'btn sm';
  const cd = cdPath(a);
  return (
    <span className="row" style={{ gap: 6, flexWrap: 'nowrap' }}>
      <button type="button" className={`${cls} ${big ? 'pri' : 'primary'}`} disabled={offline} onClick={() => onOpen('approve')}>
        
        {tr('승인…')}
      </button>
      {canDeny(a) ? (
        <button type="button" className={cls} disabled={offline} onClick={() => onOpen('deny')}>
          
          {tr('거절…')}
        </button>
      ) : (
        cd && (
          <Link className={cls} to={cd} title={tr('이 승인은 거절하지 않습니다. 자동 배포 화면에서 배포를 멈춥니다.')}>
            
            {tr('배포 취소…')}
          </Link>
        )
      )}
    </span>
  );
}

function ApprovalCard({ a, now, onOpen }: { a: Approval; now: number; onOpen: (mode: 'approve' | 'deny') => void }) {
  const left = approvalLeft(a.expiresAt, now);
  return (
    <div className={`mc${a.state === 'pending' && decidable(a, now) && !checking(a) ? ' ap' : ''}`}>
      <div className="hd">
        <b>{a.subject}</b>
        {checking(a) ? <Badge tone="pr">{tr('결과 확인 중')}</Badge> : a.state !== 'pending' ? <Badge tone={approvalState(a.state)[0]}>{approvalState(a.state)[1]}</Badge> : left && <span className="small muted">{left}</span>}
      </div>
      <div className="ln">
        {approvalKind(a.kind)}
        {a.scope.app ? ` · ${a.scope.app}` : ''} · {a.requestedBy} · {ago(iso(a.requestedAt))}
      </div>
      {a.decision && (
        <div className="ln">
          
          {tr('결정:')} {a.decision.by} · {ago(iso(a.decision.at))}
          {a.decision.reason ? ` · ${a.decision.reason}` : ''}
        </div>
      )}
      {checking(a) && <div className="ln">{a.waiting?.map((w) => w.op).join(', ')}  {tr('· 같은 작업 번호로 다시 보내는 중')}</div>}
      <div className="ft">
        <Actions a={a} now={now} onOpen={onOpen} big />
      </div>
    </div>
  );
}

const ERR: Record<string, string> = {
  'approval-changed': tr('그사이 승인 내용이 바뀌었습니다. 목록을 다시 읽었습니다. 바뀐 내용을 보고 다시 결정해 주세요.'),
  'approval-no-deny': tr('비밀값 묶음 승인은 거절하지 않습니다. 자동 배포 화면에서 배포를 멈춥니다.'),
  expired: tr('승인 기한이 지났습니다. 아무것도 실행하지 않았습니다.'),
};

/** 결정 창: 내용 · 승인(비밀번호 · 이름 확인) 또는 거절 이유. 휴대폰은 승인 전에 확인을 한 번 더 묻는다 (UI-M5 ④) */
function DecideDialog({
  a,
  mode,
  opId: prevOpId,
  onSent,
  onClose,
  onDone,
}: {
  a: Approval;
  mode: 'approve' | 'deny';
  opId?: string;
  onSent: (opId: string | undefined) => void;
  onClose: () => void;
  onDone: () => void;
}) {
  const phone = usePhone();
  const toast = useToast();
  const opId = useRef(prevOpId ?? newOpId());
  const [reason, setReason] = useState('');
  const [name, setName] = useState('');
  const [pw, setPw] = useState<Record<string, string>>({});
  const [confirm, setConfirm] = useState(false);
  const [busy, setBusy] = useState(false);
  const [unknown, setUnknown] = useState(!!prevOpId);
  const [error, setError] = useState<string>();
  const [groupErr, setGroupErr] = useState<Record<string, string>>({});
  const groups = a.groups ?? [];
  const pwKey = (g: { realm: string; group: string }) => `${g.realm}/${g.group}`;
  const max = a.kind === 'incident-action' ? 256 : REASON_MAX;
  const ready = mode === 'deny' ? [...reason].length <= max : (!a.confirmName || name === a.confirmName) && (a.kind !== 'secret-group' || groups.some((g) => pw[pwKey(g)]));

  const send = async () => {
    setBusy(true);
    setError(undefined);
    try {
      if (mode === 'deny') {
        await denyApproval(a, denyBody(a, reason));
        toast(tr('거절했습니다: {subject}', { subject: a.subject }));
        onDone();
        return;
      }
      onSent(opId.current);
      const passwords = a.kind === 'secret-group' ? Object.fromEntries(Object.entries(pw).filter(([, v]) => v)) : undefined;
      const res = (await approveApproval(a, decideBody(a, opId.current, undefined, passwords, a.confirmName ? name : undefined))) as { groups?: { realm: string; group: string; state: string }[] } | undefined;
      onSent(undefined);
      const bad = (res?.groups ?? []).filter((g) => g.state !== 'approved');
      if (bad.length) {
        setGroupErr(Object.fromEntries(bad.map((g) => [pwKey(g), g.state === 'wrong-password' ? tr('비밀번호가 맞지 않습니다') : g.state])));
        setPw({});
        setConfirm(false);
        return;
      }
      toast(tr('승인했습니다: {subject}', { subject: a.subject }));
      onDone();
    } catch (e) {
      if (e instanceof ApiError && e.status < 500) {
        onSent(undefined);
        if (e.status === 409 || e.status === 404 || e.status === 410) {
          toast(e.status === 404 ? tr('더는 기다리는 승인이 아닙니다. 목록을 다시 읽었습니다.') : (ERR[e.code] ?? e.message), 'er');
          onDone();
          return;
        }
        setError(e.status === 403 ? tr('이 승인을 결정할 권한이 없습니다.') : (ERR[e.code] ?? e.message));
      } else {
        // 답을 받지 못함: 결과 확인 중. 같은 opId로만 다시 보낸다
        setUnknown(mode === 'approve');
        setError(mode === 'approve' ? tr('답을 받지 못했습니다. 결과 확인 중입니다. 같은 작업 번호로 다시 보내 확인합니다.') : tr('답을 받지 못했습니다. 목록을 다시 읽어 결과를 확인해 주세요.'));
      }
      setConfirm(false);
    } finally {
      setBusy(false);
    }
  };

  const title = mode === 'deny' ? tr('거절: {subject}', { subject: a.subject }) : confirm ? tr('승인하고 실행할까요?') : tr('{approvalKind} 승인', { approvalKind: approvalKind(a.kind) });
  const go = mode === 'deny' ? tr('거절') : unknown ? tr('같은 작업 번호로 다시 보내기') : tr('승인하고 실행');
  const close = () => {
    setPw({});
    onClose();
  };
  return (
    <Dialog
      title={title}
      onClose={close}
      danger={mode === 'deny'}
      footer={
        <>
          <button type="button" className="btn" onClick={confirm ? () => setConfirm(false) : close}>
            {confirm ? tr('뒤로') : tr('취소')}
          </button>
          <button
            type="button"
            className={`btn ${mode === 'deny' ? 'danger' : 'primary'}`}
            disabled={busy || !ready}
            onClick={() => (phone && mode === 'approve' && !confirm && !unknown ? setConfirm(true) : void send())}
          >
            {busy ? tr('보내는 중…') : go}
          </button>
        </>
      }
    >
      {confirm ? (
        <div className="col" style={{ gap: 8 }}>
          <dl className="mkv">
            <dt>{tr('무엇을')}</dt>
            <dd>{a.subject}</dd>
            <dt>{tr('결과')}</dt>
            <dd>{a.effect}</dd>
          </dl>
          <span className="small muted">{tr('응답이 없으면 결과 확인 중으로 남고 같은 작업 번호로 다시 보냅니다.')}</span>
        </div>
      ) : (
        <div className="col" style={{ gap: 10 }}>
          <dl className="mkv">
            <dt>{tr('종류')}</dt>
            <dd>{approvalKind(a.kind)}</dd>
            <dt>{tr('무엇을')}</dt>
            <dd>{a.subject}</dd>
            <dt>{tr('범위')}</dt>
            <dd>{a.scope.level === 'cluster' ? tr('클러스터') : tr('테넌트 {tenant}{v}', { tenant: a.scope.tenant, v: a.scope.app ? tr(' · 앱 {app}', { app: a.scope.app }) : '' })}</dd>
            <dt>{tr('요청')}</dt>
            <dd>
              {a.requestedBy} · {ago(iso(a.requestedAt))}
            </dd>
            {a.expiresAt > 0 && (
              <>
                <dt>{tr('남은 시간')}</dt>
                <dd>{approvalLeft(a.expiresAt, Date.now())}</dd>
              </>
            )}
            <dt>{tr('누가 결정')}</dt>
            <dd>{decidersText(a)}</dd>
            {(mode === 'approve' ? a.approve : a.deny) && (
              <>
                <dt>{tr('보낼 명령')}</dt>
                <dd className="mono">{(mode === 'approve' ? a.approve : a.deny)?.action}</dd>
              </>
            )}
          </dl>
          <div className="bn info">
            {mode === 'deny' ? (a.kind === 'network-route' ? tr('거절하면 연결 요청을 거둡니다.') : a.kind === 'virtual-bridge' ? tr('거절하면 브릿지를 닫습니다.') : tr('거절하면 아무것도 실행하지 않습니다.')) : a.effect}
          </div>
          {mode === 'approve' && a.kind === 'secret-group' && (
            <div className="col" style={{ gap: 8 }}>
              <span className="small muted">{tr('묶음마다 비밀번호를 넣습니다. 비밀번호는 이번 결정에만 쓰고 저장하지 않습니다.')}</span>
              {groups.map((g) => (
                <label key={pwKey(g)} className="col" style={{ gap: 4 }}>
                  <span>
                    {g.group} <span className="muted small">({g.realm}{g.services?.length ? ` · ${g.services.join(', ')}` : ''})</span>
                  </span>
                  <input type="password" autoComplete="off" value={pw[pwKey(g)] ?? ''} aria-invalid={!!groupErr[pwKey(g)]} onChange={(e) => setPw((x) => ({ ...x, [pwKey(g)]: e.target.value }))} />
                  {groupErr[pwKey(g)] && <span className="small" style={{ color: 'var(--er)' }}>{groupErr[pwKey(g)]}</span>}
                </label>
              ))}
            </div>
          )}
          {mode === 'approve' && a.confirmName && (
            <label className="col" style={{ gap: 4 }}>
              <span>
                
                {tr('되돌릴 수 없습니다. 확인하려면')} <b className="mono">{a.confirmName}</b>{tr('을(를) 입력하세요.')}
              </span>
              <input value={name} autoComplete="off" onChange={(e) => setName(e.target.value)} aria-label={tr('확인할 이름')} />
            </label>
          )}
          {mode === 'deny' && (
            <label className="col" style={{ gap: 4 }}>
              <span>
                
                {tr('거절 이유')} <span className="muted small">({[...reason].length}/{max}{tr(', 비우면 이유 없이 남깁니다)')}</span>
              </span>
              <textarea rows={3} value={reason} maxLength={max} onChange={(e) => setReason(e.target.value)} />
            </label>
          )}
          {error && <div className={`bn ${unknown ? 'warn' : 'err'}`}>{error}</div>}
        </div>
      )}
    </Dialog>
  );
}
