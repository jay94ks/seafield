// SPDX-License-Identifier: Apache-2.0

import { useEffect, useMemo, useState } from 'react';
import { myCredentials } from '../api/endpoints';
import type { OwnCredentials } from '../api/types';
import { MIN_PASSWORD, newPasswordName, passwordOk } from '../api/password';
import { forgetKey, listKeys, shortKey, unlockKey, type StoredKey } from '../auth/keystore';
import { selfPasswordProof } from '../auth/credentialProof';
import { Field } from './ui';
import { Dialog } from './Dialog';
import { ErrorBand } from './states';
import { MutationError, OpPanel, useMutation } from './OpPanel';
import { tr } from '../i18n';

/** 내 비밀번호 설정·바꾸기. 비밀번호가 있으면 현재 비밀번호로, 없으면 이 브라우저에 등록된 키의 서명으로 확인한다 */
export function PasswordDialog({ onClose, onDone }: { onClose: () => void; onDone: () => void }) {
  const m = useMutation();
  const [own, setOwn] = useState<OwnCredentials>();
  const [loadErr, setLoadErr] = useState<unknown>();
  const [cur, setCur] = useState('');
  const [p1, setP1] = useState('');
  const [p2, setP2] = useState('');
  const [pass, setPass] = useState('');
  const [keyId, setKeyId] = useState('');
  const [err, setErr] = useState<unknown>();
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    myCredentials().then(setOwn, setLoadErr);
  }, []);
  const hasPw = !!own?.credentials.some((c) => c.kind === 'password' && c.enabled);
  // 이 브라우저에 있고 내 계정에 켜져 있는 키
  const usable = useMemo(() => {
    const on = own?.credentials.filter((c) => c.kind === 'key' && c.enabled && c.publicKey) ?? [];
    return listKeys().flatMap((k: StoredKey) => {
      const c = on.find((x) => x.publicKey === k.publicKey);
      return c ? [{ k, id: c.id }] : [];
    });
  }, [own]);
  const chosen = usable.find((x) => x.id === keyId) ?? usable[0];
  const needKey = !!own && !hasPw;
  const valid = !!own && passwordOk(p1) && p1 === p2 && (hasPw ? cur !== '' : !!chosen && pass !== '');
  const done = !!m.op && m.op.state !== 'unknown' && m.op.state !== 'failed' && m.op.state !== 'rejected';
  const send = async () => {
    if (!own) return;
    setErr(undefined);
    setBusy(true);
    try {
      const credential = newPasswordName();
      const body: Record<string, unknown> = { expected: own.accountRevision, password: p1, credential };
      if (hasPw) body.current = cur;
      else if (chosen) {
        if (!own.clusterId) throw new Error(tr('노드가 클러스터 ID를 주지 않아 키로 확인할 수 없습니다.'));
        const unlocked = await unlockKey(chosen.k, pass);
        try {
          Object.assign(body, await selfPasswordProof(unlocked, own.clusterId, own.accountRevision, own.userId, credential, chosen.id));
        } finally {
          forgetKey(unlocked);
        }
      }
      const op = await m.run('/me/password', body);
      if (op?.state === 'applied') onDone();
    } catch (e) {
      setErr(e);
    } finally {
      setBusy(false);
    }
  };
  return (
    <Dialog
      title={hasPw ? tr('비밀번호 바꾸기') : tr('비밀번호 설정')}
      width={560}
      onClose={() => (m.op && onDone(), onClose())}
      footer={
        <>
          <button type="button" className="btn" onClick={() => (m.op && onDone(), onClose())}>
            {done ? tr('닫기') : tr('취소')}
          </button>
          {!done && (
            <button type="button" className="btn primary" disabled={!valid || busy || m.busy} onClick={() => void send()}>
              {busy || m.busy ? tr('보내는 중…') : hasPw ? tr('바꾸기') : tr('설정')}
            </button>
          )}
        </>
      }
    >
      {loadErr ? <ErrorBand error={loadErr} what={tr('내 로그인 수단을 읽지 못했습니다')} /> : null}
      {!own && !loadErr && <span className="small muted">{tr('불러오는 중…')}</span>}
      {own && (
        <>
          <p className="small">{hasPw ? tr('현재 비밀번호를 확인한 뒤 새 비밀번호로 바꿉니다. 이전 비밀번호로 열린 세션은 끝납니다.') : tr('이 계정에는 비밀번호가 없습니다. 이 브라우저에 등록된 키로 본인임을 확인하고 비밀번호를 더합니다.')}</p>
          {hasPw ? (
            <Field label={tr('현재 비밀번호')}>
              <input type="password" value={cur} onChange={(e) => setCur(e.target.value)} autoComplete="current-password" autoFocus />
            </Field>
          ) : usable.length === 0 ? (
            <div className="note wa small">{tr('이 브라우저에는 이 계정에 등록된 키가 없어 확인할 수 없습니다. 키가 있는 브라우저나 sfcli에서 하거나 관리자에게 설정을 부탁하세요.')}</div>
          ) : (
            <>
              {usable.length > 1 && (
                <Field label={tr('확인에 쓸 키')}>
                  <select value={chosen?.id ?? ''} onChange={(e) => setKeyId(e.target.value)}>
                    {usable.map((x) => (
                      <option key={x.id} value={x.id}>
                        {x.k.label} · {shortKey(x.k.publicKey)}
                      </option>
                    ))}
                  </select>
                </Field>
              )}
              <Field label={tr('키 암호 문구')} hint={chosen ? chosen.k.label : undefined}>
                <input type="password" value={pass} onChange={(e) => setPass(e.target.value)} autoComplete="off" autoFocus />
              </Field>
            </>
          )}
          <Field label={tr('새 비밀번호')} hint={tr('{n}자 이상', { n: MIN_PASSWORD })}>
            <input type="password" value={p1} onChange={(e) => setP1(e.target.value)} autoComplete="new-password" />
          </Field>
          <Field label={tr('새 비밀번호 확인')} error={p2 && p1 !== p2 ? tr('두 비밀번호가 다릅니다') : undefined}>
            <input type="password" value={p2} onChange={(e) => setP2(e.target.value)} autoComplete="new-password" />
          </Field>
          {needKey && usable.length > 0 && <span className="small muted">{tr('키 암호 문구와 비밀번호는 이 요청에만 쓰이고 저장되지 않습니다.')}</span>}
        </>
      )}
      {err ? <ErrorBand error={err} what={tr('비밀번호를 설정하지 못했습니다')} /> : null}
      <MutationError error={m.error} />
      {m.op && <OpPanel op={m.op} onChange={m.setOp} />}
    </Dialog>
  );
}

/** 관리자가 다른 사용자의 비밀번호를 정한다(있으면 바꾼다) */
export function AdminPasswordDialog({ username, hasPassword, onClose, onDone }: { username: string; hasPassword: boolean; onClose: () => void; onDone: () => void }) {
  const m = useMutation();
  const [p1, setP1] = useState('');
  const [p2, setP2] = useState('');
  const valid = passwordOk(p1) && p1 === p2;
  const done = !!m.op && m.op.state !== 'unknown' && m.op.state !== 'failed' && m.op.state !== 'rejected';
  const close = () => (m.op && onDone(), onClose());
  const send = async () => {
    const op = await m.run(`/users/${encodeURIComponent(username)}/password`, { password: p1 });
    if (op?.state === 'applied') onDone();
  };
  return (
    <Dialog
      title={tr('{username} 비밀번호 설정', { username })}
      width={420}
      onClose={close}
      footer={
        <>
          <button type="button" className="btn" onClick={close}>
            {done ? tr('닫기') : tr('취소')}
          </button>
          {!done && (
            <button type="button" className="btn primary" disabled={!valid || m.busy} onClick={() => void send()}>
              {m.busy ? tr('보내는 중…') : hasPassword ? tr('바꾸기') : tr('설정')}
            </button>
          )}
        </>
      }
    >
      <p className="small">{hasPassword ? tr('이 사용자의 비밀번호를 새 값으로 바꿉니다. 이전 비밀번호로 열린 세션은 끝납니다.') : tr('이 사용자의 비밀번호를 정합니다. 비밀번호는 안전한 경로로 직접 알려 주세요.')}</p>
      <Field label={tr('새 비밀번호')} hint={tr('{n}자 이상', { n: MIN_PASSWORD })}>
        <input type="password" value={p1} onChange={(e) => setP1(e.target.value)} autoComplete="new-password" autoFocus />
      </Field>
      <Field label={tr('새 비밀번호 확인')} error={p2 && p1 !== p2 ? tr('두 비밀번호가 다릅니다') : undefined}>
        <input type="password" value={p2} onChange={(e) => setP2(e.target.value)} autoComplete="new-password" />
      </Field>
      <MutationError error={m.error} />
      {m.op && <OpPanel op={m.op} onChange={m.setOp} />}
    </Dialog>
  );
}
