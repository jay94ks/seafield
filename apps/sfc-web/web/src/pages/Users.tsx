// SPDX-License-Identifier: Apache-2.0

import { useState } from 'react';
import { usePhone } from '../lib/viewport';
import { MCards, MTiles, useReadOnlyTop } from '../mobile/ReadOnly';
import { accountScope, accountScopePath, clusterFeatures, deletePlan, sameActions, scopeDelta, putUserPayload, rawUser, users } from '../api/endpoints';
import { eulReul, eunNeun, euro } from '../lib/josa';
import type { AccountScope } from '../api/endpoints';
import { ApiError, noEndpoint } from '../api/client';
import type { UserCredential, UserRecord } from '../api/types';
import { Badge, Card, Field, HelpBox, KV, PageHeader } from '../components/ui';
import { Load } from '../components/states';
import { Refresh } from '../components/Refresh';
import { Dialog } from '../components/Dialog';
import { CardApproveNote, CardStatusBadge } from '../components/RecoveryCard';
import { serialHead } from '../api/recovery';
import { issuedDay } from '../lib/recoveryCard';
import { Menu, type MenuItem } from '../components/Menu';
import { Drawer } from '../components/Drawer';
import { DataTable } from '../components/DataTable';
import { casFailed, ERROR_REASON, MutationError, OpPanel, sendOp, useMutation } from '../components/OpPanel';
import { usePoll } from '../lib/usePoll';
import { shortKey } from '../auth/keystore';
import { UserShellSection } from './NodeShell';
import { AddKeyButton, DisableCredentialButton, NodeCliCard, SessionsSection } from './UserKeys';
import { inviteLeft, isInviteCredential, type InviteExpiry } from '../api/invites';
import { AdminPasswordDialog } from '../components/PasswordDialog';
import { ExpirySelect, InviteDialog, InviteResult, RevokeInviteDialog, revokeBlocked, useCopyLink, useInviteCreate } from './UserInvite';
import { dayTime } from '../lib/format';
import { useAuth } from '../auth/session';
import { CompatAdminSection } from '../components/CompatPasswords';
import { useToast } from '../components/Toast';
import { tr } from '../i18n';
import { serversLive, usersLive } from '../lib/liveTopics';

export function newUserId(): string {
  return 'u-' + Array.from(crypto.getRandomValues(new Uint8Array(8)), (b) => b.toString(16).padStart(2, '0')).join('');
}

function NewUserDialog({ onClose, onDone }: { onClose: () => void; onDone: () => void }) {
  const [username, setUsername] = useState('');
  const [systemAdmin, setSystemAdmin] = useState(false);
  const [first, setFirst] = useState<'invite' | 'cli'>('invite');
  const [expiry, setExpiry] = useState<InviteExpiry>('24h');
  const [id] = useState(newUserId);
  const m = useMutation();
  const inv = useInviteCreate();
  const copy = useCopyLink();
  const valid = /^[a-z][a-z0-9_.-]{1,31}$/.test(username);
  const create = async () => {
    // 사용자를 만든 뒤(applied) 곧바로 초대를 만든다. 사용자 결과를 모르면 초대는 상세에서 따로 만든다
    const op = m.op?.state === 'applied' ? m.op : await m.submit({ action: 'put-user', expected: 0, target: username, payload: { ID: id, Username: username, Revision: 0, Enabled: true, SystemAdmin: systemAdmin, Credentials: [] } });
    if (op?.state === 'applied' && first === 'invite') await inv.send(username, expiry);
  };
  const userDone = m.op?.state === 'applied';
  const finished = inv.result || (m.op && (first === 'cli' || m.op.state !== 'applied'));
  const retryInvite = userDone && first === 'invite' && !inv.result && !inv.busy && (!inv.op || ['unknown', 'rejected', 'failed'].includes(inv.op.state));
  return (
    <Dialog
      title={inv.result ? tr('{username} 초대 링크', { username: username }) : tr('사용자 만들기')}
      width={inv.result ? 560 : 420}
      onClose={() => (m.op && onDone(), onClose())}
      footer={
        inv.result ? (
          <>
            <button type="button" className="btn" onClick={() => void copy(inv.result!.link)}>
              
              {tr('복사')}
            </button>
            <button type="button" className="btn primary" onClick={() => (onDone(), onClose())}>
              
              {tr('닫기')}
            </button>
          </>
        ) : finished && !retryInvite ? (
          <button type="button" className="btn primary" onClick={() => (onDone(), onClose())}>
            
            {tr('닫기')}
          </button>
        ) : (
          <>
            <button type="button" className="btn" onClick={() => (m.op && onDone(), onClose())}>
              {m.op ? tr('닫기') : tr('취소')}
            </button>
            <button type="button" className="btn primary" disabled={!valid || m.busy || inv.busy || (!!m.op && !userDone)} onClick={() => void create()}>
              {m.busy || inv.busy ? tr('보내는 중…') : retryInvite ? tr('초대 링크 다시 만들기') : tr('만들기')}
            </button>
          </>
        )
      }
    >
      {inv.result ? (
        <>
          <div className="note ok small">{tr('사용자 {username}{p} 만들었습니다.', { username, p: eulReul(username) })}</div>
          <InviteResult username={username} link={inv.result.link} expiresAt={inv.result.expiresAt} expiry={expiry} />
        </>
      ) : (
        <>
          <Field label={tr('사용자 이름')} hint={tr('영문 소문자로 시작, 2~32자')} error={username && !valid ? tr('형식이 맞지 않습니다') : undefined}>
            <input value={username} onChange={(e) => setUsername(e.target.value.trim())} autoComplete="off" disabled={!!m.op} />
          </Field>
          <fieldset className="col" style={{ gap: 8, border: 0, padding: 0, margin: 0 }} disabled={!!m.op}>
            <legend className="small" style={{ padding: 0, marginBottom: 6 }}>
              
              {tr('첫 로그인 수단')}
            </legend>
            <label className="check">
              <input type="radio" name="first" checked={first === 'invite'} onChange={() => setFirst('invite')} />  {tr('초대 링크 (권장)')}
            </label>
            <span className="small muted" style={{ marginLeft: 24 }}>
              
              {tr('받은 사람이 자기 브라우저에서 키를 만들어 등록합니다. 개인키는 그 브라우저 밖으로 나가지 않습니다.')}
            </span>
            <label className="check">
              <input type="radio" name="first" checked={first === 'cli'} onChange={() => setFirst('cli')} />  {tr('나중에 CLI로 붙이기')}
            </label>
            <span className="small muted" style={{ marginLeft: 24 }}>
              
              {tr('임시 비밀번호·토큰은 아직 웹에서 발급하지 못합니다. 만든 뒤 CLI로 로그인 수단을 붙여 주세요.')}
            </span>
          </fieldset>
          {first === 'invite' && <ExpirySelect value={expiry} onChange={setExpiry} disabled={!!m.op} />}
          <label className="check">
            <input type="checkbox" checked={systemAdmin} onChange={(e) => setSystemAdmin(e.target.checked)} disabled={!!m.op} />  {tr('시스템 관리자')}
          </label>
        </>
      )}
      <MutationError error={m.error} />
      {m.op && !inv.result && <OpPanel op={m.op} onChange={m.setOp} />}
      {userDone && first === 'invite' && !inv.result && (
        <>
          <MutationError error={inv.error} />
          {inv.op && <OpPanel op={inv.op} onChange={inv.setOp} />}
          {inv.op?.state === 'applied' && <div className="note wa small">{tr('초대는 만들어졌지만 링크를 받지 못했습니다. 닫은 뒤 사용자 상세에서 ‘초대 링크 다시 만들기’로 새 링크를 만드세요.')}</div>}
        </>
      )}
      {m.op && m.op.state === 'unknown' && first === 'invite' && <div className="note info small">{tr('사용자가 만들어진 것을 확인한 뒤 사용자 상세에서 초대 링크를 만드세요.')}</div>}
    </Dialog>
  );
}

function UserDrawer({ u, onClose, onDone }: { u: UserRecord; onClose: () => void; onDone: () => void }) {
  const m = useMutation();
  const [err, setErr] = useState<unknown>();
  const [inv, setInv] = useState<'new' | 'again' | 'recover' | 'revoke'>();
  const [pwDlg, setPwDlg] = useState(false);
  const live = u.credentials.some((c) => c.enabled && c.kind !== 'card' && c.kind !== 'compat' && c.kind !== 'vpn' && !isInviteCredential(c.id));
  // 비활성화·관리자 지정/빼기는 확인 창을 거친다(캔버스, 검수 5회차 #6)
  const [ask, setAsk] = useState<{ Enabled?: boolean; SystemAdmin?: boolean }>();
  const [deleting, setDeleting] = useState(false);
  const { session } = useAuth();
  const feature = useAccountDelete();
  const menu = deleteItem(u, session?.user.id, feature, () => setDeleting(true));
  const [tone, label] = statusOf(u);
  const card = u.credentials.find((c) => c.kind === 'card');
  const noLogin = u.enabled && !live && u.invite?.state !== 'active';
  const toggle = async (patch: { Enabled?: boolean; SystemAdmin?: boolean }) => {
    m.reset(); // 다른 변경이므로 새 작업 ID
    setErr(undefined);
    try {
      // 계정 자체의 칸만 보낸다(로그인 수단은 그대로). 버전은 화면에 보이던 값으로 지킨다.
      const raw = await rawUser(u.username);
      const op = await m.submit({ action: 'put-user', expected: u.revision, target: u.username, payload: putUserPayload(raw, patch) });
      if (op) onDone();
    } catch (e) {
      setErr(e);
    }
  };
  return (
    <Drawer
      title={
        <span className="row" style={{ gap: 8, alignItems: 'center' }}>
          {u.username}
          {menu.length > 0 && <Menu label={tr('{username} 작업', { username: u.username })} items={menu} />}
        </span>
      }
      onClose={onClose}
    >
      <KV
        items={[
          [tr('상태'), <span className="row" style={{ gap: 6 }}><Badge tone={tone}>{label}</Badge>{noLogin && <Badge tone="wa">{tr('로그인 수단 없음')}</Badge>}</span>],
          [tr('시스템 관리자'), u.systemAdmin ? tr('예') : tr('아니요')],
          [tr('사용자 ID'), <code>{u.id}</code>],
          [tr('계정 버전'), u.revision],
          ...(u.invite ? [[tr('초대'), <Badge tone={u.invite.state === 'active' ? 'pr' : 'wa'}>{u.invite.state === 'active' ? tr('초대됨 · {inviteLeft}', { inviteLeft: inviteLeft(u.invite.expiresAt) }) : tr('초대 만료 · {dayTime}', { dayTime: dayTime(u.invite.expiresAt) })}</Badge>] as [string, JSX.Element]] : []),
        ]}
      />
      <div className="row">
        <button type="button" className="btn sm" disabled={m.busy} onClick={() => setAsk({ Enabled: !u.enabled })}>
          {u.enabled ? tr('비활성화…') : tr('활성화…')}
        </button>
        <button type="button" className="btn sm" disabled={m.busy} onClick={() => setAsk({ SystemAdmin: !u.systemAdmin })}>
          {u.systemAdmin ? tr('관리자 권한 빼기…') : tr('관리자로 지정…')}
        </button>
      </div>
      {noLogin && <div className="note wa small">{tr('이 사용자는 쓸 수 있는 로그인 수단이 없어 로그인하지 못합니다. 아래에서 초대 링크를 만들어 주세요.')}</div>}
      {ask && (
        <Dialog
          title={ask.Enabled !== undefined ? (ask.Enabled ? tr('{username}{p} 활성화할까요?', { username: u.username, p: eulReul(u.username) }) : tr('{username}{p} 비활성화할까요?', { username: u.username, p: eulReul(u.username) })) : ask.SystemAdmin ? tr('{username}{p} 시스템 관리자로 지정할까요?', { username: u.username, p: eulReul(u.username) }) : tr('{username}의 관리자 권한을 뺄까요?', { username: u.username })}
          width={420}
          onClose={() => setAsk(undefined)}
          footer={
            <>
              <button type="button" className="btn" onClick={() => setAsk(undefined)}>
                
                {tr('취소')}
              </button>
              <button
                type="button"
                className={`btn ${ask.Enabled === false || ask.SystemAdmin === false ? 'danger solid' : 'primary'}`}
                disabled={m.busy}
                onClick={() => {
                  const p = ask;
                  setAsk(undefined);
                  void toggle(p);
                }}
              >
                {ask.Enabled !== undefined ? (ask.Enabled ? tr('활성화') : tr('비활성화')) : ask.SystemAdmin ? tr('관리자로 지정') : tr('관리자 권한 빼기')}
              </button>
            </>
          }
        >
          <span className="small">
            {ask.Enabled === false
              ? tr('이 사용자는 더 로그인하지 못하고, 열려 있는 세션도 다음 요청부터 막힙니다. 다시 활성화하면 되돌아옵니다.')
              : ask.Enabled
                ? tr('이 사용자가 가진 로그인 수단으로 다시 로그인할 수 있게 됩니다.')
                : ask.SystemAdmin
                  ? tr('클러스터 전체(노드·테넌트·사용자·설정)를 바꿀 수 있게 됩니다. 나중에 권한을 뺄 수 있습니다.')
                  : tr('클러스터 관리 화면을 더 쓰지 못합니다. 테넌트 권한은 그대로 남습니다.')}
          </span>
        </Dialog>
      )}
      <span className="small muted">{tr('기대 버전')} {u.revision}{euro(String(u.revision))}  {tr('보냅니다. 그사이 버전이 바뀌면 적용하지 않습니다(결과 1). 목록을 다시 읽은 뒤 해 주세요.')}</span>
      {casFailed(m.op) && <div className="note wa small">{tr('그사이 이 사용자가 바뀌었습니다. 새로 읽은 값으로 다시 해 주세요.')}</div>}
      <MutationError error={m.error ?? err} />
      {m.op && <OpPanel op={m.op} onChange={m.setOp} />}
      <hr className="sep" />
      <b>{tr('로그인 수단')}</b>
      <div className="row">
        <AddKeyButton u={u} onDone={onDone} />
        {u.invite ? (
          <>
            <button type="button" className="btn sm" onClick={() => setInv('again')}>
              
              {tr('초대 링크 다시 만들기…')}
            </button>
            <button type="button" className="btn sm danger" disabled={revokeBlocked(u)} title={revokeBlocked(u) ? tr('시스템 관리자 계정은 로그인 수단이 하나는 남아야 합니다') : undefined} onClick={() => setInv('revoke')}>
              
              {tr('초대 취소…')}
            </button>
            {revokeBlocked(u) && <span className="small muted">{tr('시스템 관리자는 로그인 수단이 하나는 남아야 해서 초대를 취소할 수 없습니다. 먼저 키를 등록하거나 관리자 권한을 빼 주세요.')}</span>}
          </>
        ) : live ? (
          <button type="button" className="btn sm" onClick={() => setInv('recover')}>
            
            {tr('초대 링크로 키 다시 등록…')}
          </button>
        ) : (
          <button type="button" className="btn sm" onClick={() => setInv('new')}>
            
            {tr('초대 링크 만들기…')}
          </button>
        )}
        {(live || u.invite?.state !== 'active') && u.enabled && (
          <button type="button" className="btn sm" onClick={() => setPwDlg(true)}>
            {u.credentials.some((c) => c.kind === 'password' && c.enabled) ? tr('비밀번호 바꾸기…') : tr('비밀번호 설정…')}
          </button>
        )}
      </div>
      <div className="table-wrap">
        <table className="tbl">
          <tbody>
            {u.credentials.filter((c) => c.kind !== 'card' && c.kind !== 'compat' && c.kind !== 'vpn').map((c, i) => (
              <tr key={c.id || i}>
                <td>{isInviteCredential(c.id) ? tr('초대 링크') : c.kind === 'key' ? tr('개인키') : c.kind === 'password' ? tr('비밀번호') : tr('토큰')}</td>
                <td>
                  <code>{c.id}</code>
                </td>
                <td>{c.publicKey ? <code>{shortKey(c.publicKey)}</code> : '—'}</td>
                <td>
                  <span className="row" style={{ gap: 6 }}>
                    <Badge tone={c.enabled ? 'ok' : 'un'}>{c.enabled ? tr('활성') : tr('꺼짐')}</Badge>
                    <DisableCredentialButton u={u} c={c} onDone={onDone} />
                  </span>
                </td>
              </tr>
            ))}
            {card && <CardRow u={u} c={card} onDone={onDone} />}
          </tbody>
        </table>
      </div>
      {(!card || card.recovery?.locked) && u.enabled && <CardApproveNote user={u.username} locked={!!card} />}
      <CompatAdminSection user={u} rev={u.accountRevision ?? u.revision} list={u.credentials} onDone={onDone} />
      <ScopeSection u={u} />
      <SessionsSection u={u} />
      <UserShellSection u={u} />
      <span className="small muted">{tr('테넌트 권한은 테넌트 화면의 구성원 탭에서 바꿉니다.')}</span>
      {deleting && <DeleteUserDialog u={u} onClose={() => setDeleting(false)} onDeleted={() => (onDone(), onClose())} onDisable={() => (setDeleting(false), setAsk({ Enabled: false }))} />}
      {pwDlg && <AdminPasswordDialog username={u.username} hasPassword={u.credentials.some((c) => c.kind === 'password' && c.enabled)} onClose={() => setPwDlg(false)} onDone={onDone} />}
      {inv === 'revoke' && <RevokeInviteDialog u={u} onClose={() => setInv(undefined)} onDone={onDone} />}
      {inv && inv !== 'revoke' && <InviteDialog u={u} mode={inv} onClose={() => setInv(undefined)} onDone={onDone} />}
    </Drawer>
  );
}

/** 클러스터의 모든 노드가 X10 기능 account-delete-v1을 가졌는지. 읽지 못하면 undefined(막지 않고 sfcd 판정에 맡긴다) */
function useAccountDelete(): boolean | undefined {
  const q = usePoll((s) => clusterFeatures(s).catch(() => undefined), [], 0, serversLive);
  return q.data ? q.data.cluster.includes('account-delete-v1') : undefined;
}

/** 사용자 ⋯ 메뉴의 맨 아래 빨간 ‘계정 지우기…’ (캔버스 AccountDeleteCompat ①). 자기 계정에는 넣지 않는다 */
function deleteItem(u: UserRecord, selfId: string | undefined, feature: boolean | undefined, onSelect: () => void): MenuItem[] {
  if (u.id === selfId) return [];
  return [
    {
      label: tr('계정 지우기…'),
      danger: true,
      hint: tr('잠긴 계정만. 되돌릴 수 없음'),
      onSelect,
      disabledReason: u.enabled ? tr('먼저 사용 중지로 잠그세요') : feature === false ? tr('모든 노드를 올린 뒤 쓸 수 있습니다') : undefined,
    },
  ];
}

/** 계정 지우기 (#1389, delete-user, 캔버스 AccountDeleteCompat ②③). 이름 입력 확인 → 변경 검토 → 지우기 적용 */
function DeleteUserDialog({ u, onClose, onDeleted, onDisable }: { u: UserRecord; onClose: () => void; onDeleted: () => void; onDisable?: () => void }) {
  const m = useMutation();
  const toast = useToast();
  const [typed, setTyped] = useState('');
  const [reason, setReason] = useState('');
  const [review, setReview] = useState(false);
  // 삭제 계획(web 데몬): 남는 것의 수 · 묘비 수 · 지금 못 지우는 까닭. 아직 없는 데몬이면 수 없이 문장만
  const plan = usePoll((s) => deletePlan(u.username, s).catch(() => undefined), [u.username], 0, usersLive).data;
  const done = m.op?.state === 'applied';
  const code = m.op?.state === 'failed' ? m.op.errorCode : undefined;
  const blockedBy = plan?.code && plan.code !== 'USER_ENABLED' ? plan.code : undefined;
  const left = plan ? ([
    [tr('단독 컨테이너 (만든 사람)'), plan.leftovers.standalone],
    [tr('빌드 작업'), plan.leftovers.buildJobs],
  ] as [string, number][]).filter(([, n]) => n > 0) : [];
  const send = async () => {
    const op = await m.submit({ action: 'delete-user', expected: plan?.revision ?? u.accountRevision ?? u.revision, target: u.username, payload: { User: u.id }, reason: reason.trim() || undefined });
    if (op?.state === 'applied') {
      toast(tr('{username}{p} 지웠습니다', { username: u.username, p: eulReul(u.username) }));
      onDeleted();
    }
  };
  const creds = u.credentials.filter((c) => c.kind !== 'card' && c.kind !== 'compat' && c.kind !== 'vpn');
  const compat = u.credentials.filter((c) => c.kind === 'compat').length;
  const card = u.credentials.some((c) => c.kind === 'card');
  return (
    <Dialog
      title={review ? tr('변경 검토 · delete-user') : tr('계정 지우기 · {username}', { username: u.username })}
      width={560}
      danger
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" onClick={review && !m.op ? () => setReview(false) : onClose}>
            {review && !m.op ? tr('뒤로') : tr('취소')}
          </button>
          {review ? (
            <button type="button" className="btn danger solid" disabled={m.busy || done || (!!m.op && !code && !casFailed(m.op))} onClick={() => (m.op ? (m.reset(), void send()) : void send())}>
              {m.busy ? tr('보내는 중…') : tr('지우기 적용')}
            </button>
          ) : (
            <button type="button" className="btn danger" disabled={typed !== u.username || !!blockedBy} title={blockedBy ? ERROR_REASON(blockedBy) : undefined} onClick={() => setReview(true)}>
              {tr('변경 검토 (delete-user)')}
            </button>
          )}
        </>
      }
    >
      {!review ? (
        <>
          <span className="small">
            <b>{tr('{username} 계정을 지웁니다. 되돌릴 수 없습니다.', { username: u.username })}</b>{' '}
            {tr('함께 지워지는 것: 테넌트 소속, 키·비밀번호·토큰, 외부 도구용 비밀번호, 복구 카드와 그 봉인, 세션 회수 기록, 데이터 저장소 파일 권한. 열린 연결은 다음 검사에서 끊깁니다.')}
          </span>
          {left.length > 0 && (
            <div className="table-wrap">
              <table className="tbl">
                <thead>
                  <tr>
                    <th>{tr('계정과 함께 지워지지 않고 남는 것')}</th>
                    <th />
                  </tr>
                </thead>
                <tbody>
                  {left.map(([k, n]) => (
                    <tr key={k}>
                      <td>{k}</td>
                      <td>{n}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
          <span className="small muted">
            {tr('이 계정이 만든 단독 컨테이너 · 빌드 업로드 · 빌드 작업은 지워지지 않지만 새 계정에 붙지 않습니다. 이름 {username}{p} 바로 다시 쓸 수 있습니다. 계정 ID {id}{p2} 다시 쓰지 않습니다.', { username: u.username, id: u.id, p: eunNeun(u.username), p2: eunNeun(String(u.id)) })}
            {plan?.tombstones !== undefined && ` ${tr('(지운 ID {n} / {max})', { n: plan.tombstones.toLocaleString(), max: plan.maxTombstones.toLocaleString() })}`}
          </span>
          {plan?.tombstones !== undefined && plan.tombstones >= 3900 && plan.code !== 'ACCOUNT_TOMBSTONES_FULL' && <div className="note wa small">{tr('지운 계정 ID가 한도에 가깝습니다.')}</div>}
          {blockedBy && <div className="note er small">{ERROR_REASON(blockedBy)}</div>}
          <Field label={tr('사유')} hint={tr('선택. 서명 원본과 변경 기록에 남습니다')}>
            <input value={reason} maxLength={512} placeholder={tr('예: 퇴사, 티켓 OPS-212')} onChange={(e) => setReason(e.target.value)} />
          </Field>
          <Field label={tr('이름을 입력해 확인')} hint={tr('{username}{p} 그대로 적어야 변경 검토 단추가 켜집니다', { username: u.username, p: eulReul(u.username) })}>
            <input className="mono" value={typed} autoComplete="off" spellCheck={false} placeholder={u.username} onChange={(e) => setTyped(e.target.value)} />
          </Field>
        </>
      ) : (
        <>
          <div className="mono small col" style={{ gap: 2 }}>
            <span>
              user {u.username} ({u.id}) · rev {u.accountRevision ?? u.revision} → <b style={{ color: 'var(--danger)' }}>{tr('지움')}</b>
            </span>
            <span>- credentials: {creds.length}{card ? ' · recovery card' : ''}{compat ? ` · compat ${compat}` : ''}</span>
            {reason.trim() && <span>- reason: {reason.trim()}</span>}
          </div>
          <span className="small muted">{tr('관리 변경입니다. 적용하면 이벤트 user-deleted가 남습니다.')}</span>
          {code === 'USER_ENABLED' && (
            <div className="note er small row" style={{ gap: 8, alignItems: 'center' }}>
              <span>{tr('{username}{p} 아직 잠기지 않았습니다. 먼저 사용 중지로 잠근 뒤 지우세요.', { username: u.username, p: eunNeun(u.username) })}</span>
              {onDisable && (
                <button type="button" className="btn sm" onClick={onDisable}>
                  {tr('사용 중지…')}
                </button>
              )}
            </div>
          )}
          {casFailed(m.op) && <div className="note er small">{tr('{username}이(가) 그사이 바뀌었습니다. 다시 읽고 확인하세요.', { username: u.username })}</div>}
          <MutationError error={m.error} />
          {m.op && !casFailed(m.op) && code !== 'USER_ENABLED' && <OpPanel op={m.op} onChange={m.setOp} />}
        </>
      )}
    </Dialog>
  );
}

/** ⑦ 사용자 상세의 복구 카드 줄. 칸 값은 관리자에게도 없다: 일련번호 앞 4자 · 발급일 · 상태(틀린 횟수) */
function CardRow({ u, c, onDone }: { u: UserRecord; c: UserCredential; onDone: () => void }) {
  const m = useMutation();
  const [ask, setAsk] = useState<'off'>();
  const rev = u.accountRevision ?? u.revision;
  const close = () => (setAsk(undefined), m.reset());
  const done = () => (close(), onDone());
  return (
    <tr>
      <td>{tr('복구 카드')}</td>
      <td className="mono">{c.recovery ? serialHead(c.recovery.serialPrefix) : <code>{c.id}</code>}</td>
      <td>{c.recovery ? issuedDay(c.recovery.issuedAt) : '—'}</td>
      <td>
        <span className="row" style={{ gap: 6 }}>
          <CardStatusBadge enabled={c.enabled} r={c.recovery} />
          <Menu
            label={tr('{username}의 복구 카드 작업', { username: u.username })}
            items={[
              { label: tr('카드 정지…'), danger: true, onSelect: () => setAsk('off'), disabledReason: !c.enabled ? tr('이미 정지돼 있습니다') : c.recovery?.locked ? tr('잠긴 카드입니다') : undefined },
            ]}
          />
        </span>
        {ask === 'off' && (
          <Dialog
            title={tr('{username}의 복구 카드를 정지할까요?', { username: u.username })}
            width={420}
            onClose={close}
            footer={
              m.op ? (
                <button type="button" className="btn primary" onClick={done}>
                  {tr('닫기')}
                </button>
              ) : (
                <>
                  <button type="button" className="btn" onClick={close}>
                    {tr('취소')}
                  </button>
                  <button type="button" className="btn danger solid" disabled={m.busy} onClick={() => void m.submit({ action: 'disable-credential', expected: rev, target: c.id, payload: { User: u.id, Credential: c.id } })}>
                    {tr('정지')}
                  </button>
                </>
              )
            }
          >
            <span className="small">{tr('정지하면 복구에 쓸 수 없습니다. 카드 값은 그대로 두며, 새 카드를 만들지 않습니다.')}</span>
            <MutationError error={m.error} />
            {m.op && <OpPanel op={m.op} onChange={m.setOp} />}
          </Dialog>
        )}
      </td>
    </tr>
  );
}

/** 허용 동작 · 로그인 방식 요약. 본인 화면(내 계정)과 함께 쓴다 */
export function ScopeSummary({ sc }: { sc: AccountScope }) {
  return (
    <KV
      items={[
        [tr('허용 동작'), sc.actions.length ? <span className="mono">{sc.actions.join(' · ')}</span> : tr('제한 없음')],
        [tr('로그인'), sc.keyOnly ? tr('키로만 (비밀번호·토큰 막음)') : tr('모든 로그인 수단')],
      ]}
    />
  );
}

/** 동작 범위 (REQ-9 set-account-scope). 시스템 관리자만 바꾼다 */
function ScopeSection({ u }: { u: UserRecord }) {
  const q = usePoll((sig) => accountScope(u.id, sig), [u.id], 0, usersLive);
  const [edit, setEdit] = useState<AccountScope>();
  const wait = !!q.error && noEndpoint(q.error);
  return (
    <>
      <hr className="sep" />
      <div className="row between">
        <b>{tr('동작 범위')}</b>
        <button type="button" className="btn sm" disabled={!q.data} onClick={() => setEdit(q.data)}>
          
          {tr('바꾸기…')}
        </button>
      </div>
      {wait ? (
        <span className="small muted">{tr('동작 범위: 서버 기능 대기')}</span>
      ) : (
        <Load q={q} what={tr('동작 범위를 읽지 못했습니다')}>
          {(sc) => <ScopeSummary sc={sc} />}
        </Load>
      )}
      <span className="small muted">{tr('비우면 제한 없음. 가진 권한을 넓히지 않고 쓸 수 있는 동작만 줄입니다. 시스템 관리자만 바꾸고, 본인은 내 계정에서 읽기만 합니다.')}</span>
      {edit && <ScopeDialog u={u} cur={edit} onClose={() => (setEdit(undefined), void q.refresh())} />}
    </>
  );
}

const parseActions = (s: string) => [...new Set(s.split(/[\s,·]+/).map((a) => a.trim()).filter(Boolean))];

function ScopeDialog({ u, cur, onClose }: { u: UserRecord; cur: AccountScope; onClose: () => void }) {
  const m = useMutation();
  const [text, setText] = useState(cur.actions.join(', '));
  const [keyOnly, setKeyOnly] = useState(cur.keyOnly);
  const actions = parseActions(text);
  const hasKey = u.credentials.some((c) => c.kind === 'key' && c.enabled);
  const bad = actions.length > 64 ? tr('64개까지입니다') : actions.find((a) => a.length > 64 || !/^[a-z0-9][a-z0-9-]*$/.test(a)) ? tr('동작 이름은 restart-task처럼 소문자·숫자·-로 씁니다') : undefined;
  const same = sameActions(actions, cur.actions) && keyOnly === cur.keyOnly;
  const done = m.op?.state === 'applied';
  const locked = m.busy || done;
  const send = () => {
    const delta = scopeDelta(cur, actions, keyOnly);
    return delta ? sendOp(m, accountScopePath(u.id), delta, 'PATCH') : Promise.resolve(undefined);
  };
  const noKey = m.error instanceof ApiError && m.error.code === 'no-key';
  return (
    <Dialog
      title={tr('{username} 동작 범위', { username: u.username })}
      width={560}
      onClose={onClose}
      footer={
        done ? (
          <button type="button" className="btn primary" onClick={onClose}>
            
            {tr('닫기')}
          </button>
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              
              {tr('취소')}
            </button>
            <button type="button" className="btn primary" disabled={locked || !!bad || same || (keyOnly && !hasKey)} onClick={() => void send()}>
              {m.busy ? tr('보내는 중…') : tr('변경 검토')}
            </button>
          </>
        )
      }
    >
      <Field label={tr('허용 동작')} hint={tr('비우면 제한 없음 (그 사람의 권한 안에서 모두)')} error={bad}>
        <input className="mono" value={text} disabled={locked} placeholder={tr('예: deploy, cd-approve, observe')} onChange={(e) => setText(e.target.value)} />
      </Field>
      <label className="check">
        <input type="checkbox" checked={keyOnly} disabled={locked || (!hasKey && !keyOnly)} onChange={(e) => setKeyOnly(e.target.checked)} />
        <span>
          
          {tr('키로만 로그인 (keyOnly)')}
          <br />
          <span className="small muted">{tr('비밀번호·토큰 로그인을 막습니다. 공개키가 하나 이상 있어야 켤 수 있습니다')}{!hasKey && tr(' · 지금 켜진 공개키가 없습니다')}</span>
        </span>
      </label>
      <span className="small muted">{tr('시스템 관리자만 바꿉니다. 권한을 넓히지는 않고, 이미 가진 권한 중 쓸 수 있는 동작만 줄입니다.')}</span>
      {casFailed(m.op) && <div className="note wa small">{tr('그사이 동작 범위가 바뀌었습니다. 창을 닫고 다시 열어 주세요.')}</div>}
      {noKey ? <div className="note wa small">{tr('켜진 공개키가 없어 키로만 로그인을 켤 수 없습니다.')}</div> : <MutationError error={m.error} />}
      {m.op && <OpPanel op={m.op} onChange={m.setOp} />}
    </Dialog>
  );
}

export function UsersPage() {
  return usePhone() ? <MUsers /> : <DesktopUsers />;
}

const CRED_KO = { key: tr('키'), password: tr('비밀번호'), token: tr('토큰'), card: tr('복구 카드'), compat: tr('외부 도구용 비밀번호'), vpn: tr('VPN 접속 키') } as const;
/** 상태 칸: 초대됨 · 초대 만료 · 시스템 관리자 · 활성 · 비활성 */
const statusOf = (u: UserRecord): ['ok' | 'pr' | 'wa' | 'un', string] =>
  !u.enabled ? ['un', tr('비활성')] : u.invite?.state === 'active' ? ['pr', tr('초대됨')] : u.invite?.state === 'expired' ? ['wa', tr('초대 만료')] : ['ok', tr('활성')];
/** 로그인 수단 칸. 초대 자격 증명은 ‘초대 링크 · n시간 남음’ */
function credText(u: UserRecord): string {
  const rest: string[] = u.credentials.filter((c) => c.enabled && c.kind !== 'card' && c.kind !== 'compat' && c.kind !== 'vpn' && !isInviteCredential(c.id)).map((c) => CRED_KO[c.kind]);
  if (u.invite?.state === 'active') rest.unshift(tr('초대 링크 · {inviteLeft}', { inviteLeft: inviteLeft(u.invite.expiresAt) }));
  if (!rest.length) return u.invite?.state === 'expired' ? tr('없음 · {dayTime} 만료', { dayTime: dayTime(u.invite.expiresAt) }) : tr('없음');
  return rest.join(' · ');
}

/** 휴대폰 사용자 (UI-M11 ④ 모양) */
function MUsers() {
  const list = usePoll((s) => users(s), [], 0, usersLive);
  useReadOnlyTop(tr('사용자'), tr('시스템 관리자'), tr('만들기·비활성화·로그인 수단·권한 바꾸기는 넓은 화면에서'));
  return (
    <Load q={list} what={tr('사용자를 불러오지 못했습니다')}>
      {(p) => (
        <>
          <MTiles
            items={[
              { label: tr('사용자'), value: p.items.length, sub: tr('활성 {length} · 비활성 {length2}', { length: p.items.filter((u) => u.enabled).length, length2: p.items.filter((u) => !u.enabled).length }) },
              { label: tr('시스템 관리자'), value: p.items.filter((u) => u.systemAdmin).length, sub: tr('클러스터 전체 권한') },
            ]}
          />
          <MCards
            empty={tr('사용자가 없습니다.')}
            items={p.items.map((u) => ({
              key: u.username,
              title: u.username,
              badge: u.invite && u.enabled ? statusOf(u) : u.enabled ? (u.systemAdmin ? ['pr', tr('시스템 관리자')] : ['ok', tr('활성')]) : ['un', tr('비활성')],
              lines: [tr('로그인 수단 {credText}', { credText: credText(u) })],
              meta: tr('버전 {revision}', { revision: u.revision }),
            }))}
          />
        </>
      )}
    </Load>
  );
}

function DesktopUsers() {
  const list = usePoll((s) => users(s), [], 0, usersLive);
  const [creating, setCreating] = useState(false);
  const [sel, setSel] = useState<string>();
  const selected = list.data?.items.find((u) => u.username === sel);
  const { session } = useAuth();
  const feature = useAccountDelete();
  const [del, setDel] = useState<UserRecord>();
  return (
    <>
      <PageHeader
        title={tr('사용자')}
        ids="UI-23"
        actions={
          <>
            <Refresh q={list} />
            <button type="button" className="btn primary" onClick={() => setCreating(true)}>
              
              {tr('사용자 만들기')}
            </button>
          </>
        }
      />
      <HelpBox terms={tr('로그인 수단 (credential) · 버전 (revision) · 시스템 관리자 (system admin)')}>
        <b>{tr('이 화면은')}</b>  {tr('클러스터 사용자와 로그인 수단을 관리합니다. 먼저 비활성화한 계정만 지울 수 있고, 지운 계정의 ID는 다시 쓰지 않습니다.')}
      </HelpBox>
      <Card>
        <Load q={list}>
          {(p) => (
            <DataTable
              rows={p.items}
              rowKey={(u) => u.username}
              pageInfo={p}
              selectedKey={sel}
              onRowClick={(u) => setSel(u.username)}
              columns={[
                { key: 'u', header: tr('사용자'), value: (u) => u.username, render: (u) => (u.credentials.some((c) => c.kind === 'card' && c.recovery?.locked) ? <span className="row" style={{ gap: 6 }}><b>{u.username}</b><Badge tone="wa">{tr('카드 잠김')}</Badge></span> : <b>{u.username}</b>) },
                { key: 's', header: tr('상태'), value: (u) => (u.enabled ? 1 : 0), render: (u) => <Badge tone={statusOf(u)[0]}>{statusOf(u)[1]}</Badge> },
                { key: 'a', header: tr('권한'), value: (u) => (u.systemAdmin ? 1 : 0), render: (u) => (u.systemAdmin ? tr('시스템 관리자') : tr('일반')) },
                { key: 'c', header: tr('로그인 수단'), value: (u) => u.credentials.length, render: (u) => credText(u) },
                { key: 'r', header: tr('버전'), value: (u) => u.revision, render: (u) => u.revision },
                {
                  key: 'm',
                  header: '',
                  render: (u) => {
                    const items = deleteItem(u, session?.user.id, feature, () => setDel(u));
                    return items.length ? (
                      <span onClick={(e) => e.stopPropagation()}>
                        <Menu label={tr('{username} 작업', { username: u.username })} items={items} />
                      </span>
                    ) : null;
                  },
                },
              ]}
            />
          )}
        </Load>
      </Card>
      {list.data && <NodeCliCard users={list.data.items} />}
      {creating && <NewUserDialog onClose={() => setCreating(false)} onDone={list.refresh} />}
      {selected && <UserDrawer key={selected.username} u={selected} onClose={() => setSel(undefined)} onDone={list.refresh} />}
      {del && <DeleteUserDialog u={del} onClose={() => setDel(undefined)} onDeleted={() => (setDel(undefined), list.refresh())} onDisable={() => (setDel(undefined), setSel(del.username))} />}
    </>
  );
}
