// SPDX-License-Identifier: Apache-2.0

// 사용자 상세의 키(추가·끄기)와 활성 세션, 그리고 '노드에서 직접 관리 막기' 카드 (캔버스 ClusterUsers·UsersIx, UI-23).
// 판단은 모두 sfcd가 한다. 여기서는 작업을 보내고 거절을 그대로 보여 준다.
import { useState } from 'react';
import { clientText, userSessions, type OwnSession } from '../api/me';
import { nodeCliPolicy } from '../api/endpoints';
import { ApiError } from '../api/client';
import type { UserCredential, UserRecord } from '../api/types';
import { Badge, Card, Field } from '../components/ui';
import { Dialog } from '../components/Dialog';
import { Load } from '../components/states';
import { casFailed, MutationError, OpPanel, useMutation } from '../components/OpPanel';
import { usePoll } from '../lib/usePoll';
import { usersLive } from '../lib/liveTopics';
import { useAuth } from '../auth/session';
import { dayTime } from '../lib/format';
import { eulReul } from '../lib/josa';
import { isInviteCredential } from '../api/invites';
import { tr } from '../i18n';

const accountRev = (u: UserRecord) => u.accountRevision ?? u.revision;
const credName = (c: UserCredential) => c.label || c.id;

/** 'ed25519:' 머리말과 공백·콜론을 뗀 64자리 hex. 아니면 undefined */
export function parsePublicKey(text: string): string | undefined {
  const hex = text.trim().replace(/^ed25519:/i, '').replace(/[\s:]/g, '').toLowerCase();
  return /^[0-9a-f]{64}$/.test(hex) && !/^0+$/.test(hex) ? hex : undefined;
}

/** sfcd access.CredentialAddition: 관리자가 남의 계정에 넣는 키는 증명 없이 보낸다 */
export function addKeyPayload(user: string, label: string, publicKey: string) {
  const bytes = (publicKey.match(/../g) ?? []).map((x) => parseInt(x, 16));
  return { User: user, Credential: { ID: `key-${publicKey.slice(0, 12)}`, Method: 'private-key', PublicKey: bytes }, ...(label ? { Label: label } : {}) };
}

/** 확인 창 하나: 보내기 → 결과 → 닫기 */
function ConfirmOp({ title, body, label, onSend, onClose, onDone }: { title: string; body: string; label: string; onSend: (m: ReturnType<typeof useMutation>) => void; onClose: () => void; onDone: () => void }) {
  const m = useMutation();
  const close = () => (m.op && onDone(), onClose());
  return (
    <Dialog
      title={title}
      width={420}
      onClose={close}
      footer={
        m.op ? (
          <button type="button" className="btn primary" onClick={close}>
            {tr('닫기')}
          </button>
        ) : (
          <>
            <button type="button" className="btn" onClick={close}>
              {tr('취소')}
            </button>
            <button type="button" className="btn danger solid" disabled={m.busy} onClick={() => onSend(m)}>
              {m.busy ? tr('보내는 중…') : label}
            </button>
          </>
        )
      }
    >
      <span className="small">{body}</span>
      {casFailed(m.op) && <div className="note wa small">{tr('그사이 이 사용자가 바뀌었습니다. 새로 읽은 값으로 다시 해 주세요.')}</div>}
      <MutationError error={m.error} />
      {m.op && <OpPanel op={m.op} onChange={m.setOp} />}
    </Dialog>
  );
}

/** 로그인 수단 줄의 '비활성화…'. 초대 링크·복구 카드·외부 도구용은 각자의 줄에서 끈다 */
export function DisableCredentialButton({ u, c, onDone }: { u: UserRecord; c: UserCredential; onDone: () => void }) {
  const [ask, setAsk] = useState(false);
  if (!c.enabled || isInviteCredential(c.id) || c.kind === 'card' || c.kind === 'compat') return null;
  const last = !u.credentials.some((o) => o.id !== c.id && o.enabled && o.kind !== 'card' && o.kind !== 'compat' && !isInviteCredential(o.id));
  return (
    <>
      <button type="button" className="btn sm danger" onClick={() => setAsk(true)}>
        {tr('비활성화…')}
      </button>
      {ask && (
        <ConfirmOp
          title={tr('{username}의 {name}{p} 비활성화할까요?', { username: u.username, name: credName(c), p: eulReul(credName(c)) })}
          body={
            last
              ? tr('{username}{p} 다른 로그인 수단이 없어 로그인할 수 없게 됩니다. 이 수단으로 연 세션도 끝납니다.', { username: u.username, p: eulReul(u.username) })
              : tr('이 수단으로 연 세션도 끝납니다. 줄은 목록에 ‘꺼짐’으로 남고 지워지지 않습니다.')
          }
          label={tr('비활성화')}
          onSend={(m) => void m.submit({ action: 'disable-credential', expected: accountRev(u), target: c.id, payload: { User: u.id, Credential: c.id } })}
          onClose={() => setAsk(false)}
          onDone={onDone}
        />
      )}
    </>
  );
}

export function AddKeyButton({ u, onDone }: { u: UserRecord; onDone: () => void }) {
  const [open, setOpen] = useState(false);
  return (
    <>
      <button type="button" className="btn sm" onClick={() => setOpen(true)}>
        {tr('＋ 공개키 추가')}
      </button>
      {open && <AddKeyDialog u={u} onClose={() => setOpen(false)} onDone={onDone} />}
    </>
  );
}

function AddKeyDialog({ u, onClose, onDone }: { u: UserRecord; onClose: () => void; onDone: () => void }) {
  const m = useMutation();
  const [name, setName] = useState('');
  const [text, setText] = useState('');
  const key = parsePublicKey(text);
  const taken = !!key && u.credentials.some((c) => c.publicKey?.toLowerCase() === key);
  const close = () => (m.op && onDone(), onClose());
  const send = () => {
    if (!key) return;
    void m.submit({ action: 'add-credential', expected: accountRev(u), target: u.username, payload: addKeyPayload(u.id, name.trim(), key) });
  };
  return (
    <Dialog
      title={tr('{username}에게 공개키 추가', { username: u.username })}
      width={560}
      onClose={close}
      footer={
        m.op ? (
          <button type="button" className="btn primary" onClick={close}>
            {tr('닫기')}
          </button>
        ) : (
          <>
            <button type="button" className="btn" onClick={close}>
              {tr('취소')}
            </button>
            <button type="button" className="btn primary" disabled={!key || taken || !name.trim() || m.busy} onClick={send}>
              {m.busy ? tr('보내는 중…') : tr('추가')}
            </button>
          </>
        )
      }
    >
      <Field label={tr('키 이름')}>
        <input value={name} maxLength={64} autoComplete="off" disabled={!!m.op} onChange={(e) => setName(e.target.value)} />
      </Field>
      <Field label={tr('공개키')} hint={tr('Ed25519 공개키 hex 64자리. 개인키는 받지 않습니다. 사용자가 자기 브라우저(내 계정)나 CLI에서 만든 키의 공개키만 붙여 넣습니다.')} error={text && !key ? tr('형식이 맞지 않습니다') : taken ? tr('이미 등록된 공개키입니다') : undefined}>
        <input className="mono" value={text} autoComplete="off" spellCheck={false} disabled={!!m.op} onChange={(e) => setText(e.target.value)} />
      </Field>
      <span className="small muted">{tr('기대 버전 {rev}. 그사이 누가 {username}{p} 바꿨으면 적용하지 않습니다.', { rev: accountRev(u), username: u.username, p: eulReul(u.username) })}</span>
      {casFailed(m.op) && <div className="note wa small">{tr('그사이 이 사용자가 바뀌었습니다. 새로 읽은 값으로 다시 해 주세요.')}</div>}
      <MutationError error={m.error} />
      {m.op && <OpPanel op={m.op} onChange={m.setOp} />}
    </Dialog>
  );
}

/** 활성 세션 (sfcd user-sessions). 화면을 열 때 읽고, 사용자 변경 알림에 다시 읽는다 */
export function SessionsSection({ u }: { u: UserRecord }) {
  const { session } = useAuth();
  const self = session?.user.id === u.id;
  const q = usePoll((s) => userSessions(u.username, s), [u.username], 0, usersLive);
  const [ask, setAsk] = useState<OwnSession>();
  // 이 method를 모르는 옛 sfcd가 답한 경우만 업그레이드 안내. 다른 오류는 그 이유를 그대로 보인다
  const old = q.error instanceof ApiError && q.error.body.code === 'unsupported';
  return (
    <>
      <hr className="sep" />
      <b>{tr('활성 세션')}</b>
      {old ? (
        <span className="small muted">{tr('모든 노드를 올린 뒤 쓸 수 있습니다')}</span>
      ) : (
        <Load q={q} what={tr('세션을 읽지 못했습니다')}>
          {(p) => (
            <>
              {p.missing.length > 0 && <div className="note wa small">{tr('답하지 않은 노드가 있어 목록이 덜 찼습니다: {nodes}', { nodes: p.missing.join(', ') })}</div>}
              {p.items.length === 0 && <span className="small muted">{tr('열린 세션이 없습니다.')}</span>}
              {p.items.map((s) => (
                <div key={s.id} className="row between">
                  <span className="small">
                    <code>{s.id.slice(0, 12)}…</code> · {tr('{at} 발급', { at: dayTime(s.at) })} · {s.client ? clientText(s.client) : s.method}
                    {s.address ? ` · ${s.address}` : ''} {s.current && <Badge tone="pr">{tr('현재 세션')}</Badge>}
                  </span>
                  {!s.current && !self && (
                    <button type="button" className="btn sm" onClick={() => setAsk(s)}>
                      {tr('세션 회수')}
                    </button>
                  )}
                </div>
              ))}
              {self && <span className="small muted">{tr('자기 세션은 내 계정에서 끝냅니다.')}</span>}
            </>
          )}
        </Load>
      )}
      {ask && (
        <ConfirmOp
          title={tr('{id}…를 회수할까요?', { id: ask.id.slice(0, 12) })}
          body={tr('{username}의 그 세션이 바로 끝납니다. 진행 중인 작업은 끝까지 갑니다.', { username: u.username })}
          label={tr('세션 회수')}
          onSend={(m) => void m.submit({ action: 'revoke-session', expected: accountRev(u), target: `session/${ask.id}`, payload: { User: u.id, Session: ask.id } })}
          onClose={() => setAsk(undefined)}
          onDone={() => void q.refresh()}
        />
      )}
    </>
  );
}

/** 노드에서 직접 관리 막기 (node-cli-policy, set-node-cli-policy). 켜고 끄는 것 모두 독립 승인 키가 있는 세션이어야 한다 */
export function NodeCliCard({ users }: { users: UserRecord[] }) {
  const { session } = useAuth();
  const q = usePoll((s) => nodeCliPolicy(s), [], 0, usersLive);
  const [ask, setAsk] = useState(false);
  const approvers = users
    .filter((u) => u.enabled && u.systemAdmin)
    .flatMap((u) => u.credentials.filter((c) => c.enabled && c.kind === 'key').map((c) => `${u.username} (${credName(c)})`));
  return (
    <Card>
      <div className="row between">
        <b>{tr('노드에서 직접 관리 막기')}</b>
        {q.data && <span className="small muted">{tr('정책 rev {rev} · 시스템 관리자', { rev: q.data.revision })}</span>}
      </div>
      <Load q={q} what={tr('노드 CLI 정책을 읽지 못했습니다')}>
        {(p) => (
          <>
            <label className="check">
              <input type="checkbox" checked={p.disableNodeCliOperation} onChange={() => setAsk(true)} />  {tr('노드의 노드 CLI로 하는 관리 작업 막기')}
            </label>
            <span className="small muted">{tr('켜면 노드에 로그인한 사람이 그 노드의 키만으로 클러스터를 바꿀 수 없습니다. 등록된 관리자 개인키로 승인한 작업만 노드가 실행합니다. 켜려면 독립 승인 키가 있는 관리자가 1명 이상 있어야 하고, 켠 뒤에는 마지막 남은 관리자 키를 끌 수 없습니다.')}</span>
            <span className="small muted">
              {approvers.length ? tr('관리자의 개인키: {list}. 켜고 끄는 것도 이 키로 로그인해야 합니다.', { list: approvers.join(' · ') }) : tr('개인키를 가진 관리자가 없어 켤 수 없습니다. 먼저 관리자에게 공개키를 추가하세요.')}
            </span>
            {session?.method !== 'key' && <div className="note info small">{tr('바꾸려면 이 브라우저의 키로 로그인해야 합니다.')}</div>}
            {ask && (
              <ConfirmOp
                title={p.disableNodeCliOperation ? tr('노드 CLI로 하는 관리를 다시 허용할까요?') : tr('노드 CLI로 하는 관리를 막을까요?')}
                body={
                  p.disableNodeCliOperation
                    ? tr('노드에 들어가 그 노드의 키로 하는 관리 작업이 다시 됩니다.')
                    : tr('켜면 노드에 직접 들어가 sfcli로 하는 관리 작업이 막힙니다. 이후 관리 작업은 등록된 키로만 승인됩니다.')
                }
                label={tr('적용')}
                onSend={(m) => void m.submit({ action: 'set-node-cli-policy', expected: p.revision, target: 'node-cli-policy', payload: { disable_node_cli_operation: !p.disableNodeCliOperation } })}
                onClose={() => setAsk(false)}
                onDone={() => void q.refresh()}
              />
            )}
          </>
        )}
      </Load>
    </Card>
  );
}
