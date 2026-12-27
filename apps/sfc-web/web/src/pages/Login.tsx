// SPDX-License-Identifier: Apache-2.0

import { useEffect, useRef, useState, type FormEvent } from 'react';
import { Link, Navigate, useLocation, useNavigate } from 'react-router-dom';
import { useAuth } from '../auth/session';
import { ed25519Supported, importKey, isLockedPem, listKeys, shortKey, type StoredKey } from '../auth/keystore';
import { errorText } from '../components/states';
import { Dialog } from '../components/Dialog';
import { Field } from '../components/ui';
import { API_MODE, api, ApiError } from '../api/client';
import { usePhone } from '../lib/viewport';
import { MLogin, offerKey } from '../mobile/MLogin';
import { BrandMark } from '../components/BrandMark';
import { tr } from '../i18n';
import { LangPicker } from '../components/LangPicker';

export type Method = 'key' | 'password' | 'token';

const IMPORT_OPTION = '__import__';

export function LoginForm({ fixedUser, initialUser, onDone, onRejected, extend = false, phone = false }: { fixedUser?: string; initialUser?: string; onDone: (info: { method: Method; username: string }) => void; onRejected?: (code: string, method: Method) => boolean; extend?: boolean; phone?: boolean }) {
  const { loginCredential, loginKey } = useAuth();
  const [supported, setSupported] = useState<boolean>();
  const [keys, setKeys] = useState<StoredKey[]>(() => listKeys());
  const [importing, setImporting] = useState(false);
  // 같은 개인키를 여러 사용자가 쓸 수 있으므로 키는 사용자와 따로 고른다. 키에 적힌 이름은 기본값일 뿐이다.
  const usable = keys.filter((k) => k.registered);
  const [method, setMethod] = useState<Method>(usable.length ? 'key' : 'password');
  const [username, setUsername] = useState(fixedUser ?? initialUser ?? '');
  // 계정을 명시적으로 고른다. 최근 키로 자동 선택하지 않는다.
  const [keyId, setKeyId] = useState(() => (fixedUser ? (usable.find((k) => k.username === fixedUser)?.id ?? '') : ''));
  const pickKey = (id: string) => {
    setKeyId(id);
    const k = usable.find((x) => x.id === id);
    // 사용자 이름이 비어 있을 때만 키의 기본 이름을 채운다. 적어 둔 이름은 바꾸지 않는다.
    if (k && !fixedUser) setUsername((u) => u || k.username);
  };
  const [secret, setSecret] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();

  // 키 로그인을 웹 앱 설정에서 껐는지 (세션 없이 읽는다). 못 읽으면 막지 않는다 — 꺼져 있으면 웹 서버가 403으로 거절한다.
  const [keyAllowed, setKeyAllowed] = useState(true);
  useEffect(() => {
    void ed25519Supported().then(setSupported);
    const ac = new AbortController();
    api
      .get<{ credential: boolean; key: boolean }>('/auth/methods', ac.signal)
      .then((m) => {
        if (m.key === false) {
          setKeyAllowed(false);
          setMethod((x) => (x === 'key' ? 'password' : x));
        }
      })
      .catch(() => undefined);
    return () => ac.abort();
  }, []);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError(undefined);
    setBusy(true);
    try {
      if (method === 'key') {
        const key = usable.find((k) => k.id === keyId);
        if (!key) throw new Error(tr('이 브라우저의 키를 골라 주세요.'));
        if (!username.trim()) throw new Error(tr('사용자 이름을 넣어 주세요.'));
        await loginKey(key, secret, username.trim(), extend);
      } else {
        await loginCredential(username, method, secret, extend);
      }
      setSecret('');
      onDone({ method, username: username.trim() });
    } catch (err) {
      // 다시 로그인(연장) 중 자격이 거절됐으면 부른 쪽이 로그인 화면으로 보낸다
      if (err instanceof ApiError && onRejected?.(err.code, method)) return;
      const t = errorText(err);
      setError(t.message || t.title);
    } finally {
      setBusy(false);
    }
  };

  return (
    <>
    <form className="col" style={{ gap: 16 }} onSubmit={submit}>
      <div className="segmented" role="radiogroup" aria-label={tr('로그인 방식')}>
        {(
          [
            ['key', tr('브라우저 개인키')],
            ['password', tr('비밀번호')],
            ['token', tr('토큰')],
          ] as [Method, string][]
        ).map(([m, l]) => (
          <button key={m} type="button" role="radio" aria-checked={method === m} className={method === m ? 'on' : ''} disabled={m === 'key' && !keyAllowed} title={m === 'key' && !keyAllowed ? tr('관리자가 개인 키 로그인을 꺼 두었습니다') : undefined} onClick={() => (setMethod(m), setError(undefined), setSecret(''))}>
            {l}
          </button>
        ))}
      </div>
      {method === 'key' ? (
        supported === false ? (
          <div className="note wa">{tr('이 페이지에서 안전한 난수를 만들 수 없어 개인키 로그인을 쓸 수 없습니다. 비밀번호나 토큰으로 로그인하세요.')}</div>
        ) : usable.length === 0 ? (
          <div className="note un">
            {tr('이 브라우저에 등록된 키가 없습니다. 이미 계정에 등록한 개인키(PEM)가 있으면')}{' '}<button type="button" className="linkish" onClick={() => setImporting(true)}>{tr('키 가져오기')}</button>{tr('로 넣으세요. 없으면 비밀번호나 토큰으로 로그인한 뒤 \'내 계정\'에서 이 브라우저의 키를 만들고 등록하세요.')}</div>
        ) : (
          <>
            <label className="field">
              {tr('사용자 이름')}<input value={username} onChange={(e) => setUsername(e.target.value)} readOnly={!!fixedUser} autoComplete="username" required />
            </label>
            <label className="field">
              {tr('이 브라우저의 키')}<select value={keyId} onChange={(e) => (e.target.value === IMPORT_OPTION ? setImporting(true) : pickKey(e.target.value))} required>
                <option value="" disabled>
                  {tr('키를 고르세요')}</option>
                {usable.map((k) => (
                  <option key={k.id} value={k.id}>
                    {k.label} · {k.username}
                    {phone ? '' : ` (ed25519 ${shortKey(k.publicKey)})`}
                  </option>
                ))}
                <option value={IMPORT_OPTION}>{tr('다른 키 가져오기…')}</option>
              </select>
            </label>
            <label className="field">
              {tr('키 암호 문구')}<input type="password" value={secret} onChange={(e) => setSecret(e.target.value)} autoComplete="current-password" required />
            </label>
          </>
        )
      ) : (
        <>
          <label className="field">
            {tr('사용자 이름')}<input value={username} onChange={(e) => setUsername(e.target.value)} readOnly={!!fixedUser} autoComplete="username" required />
          </label>
          <label className="field">
            {method === 'password' ? tr('비밀번호') : tr('토큰')}
            <input type="password" value={secret} onChange={(e) => setSecret(e.target.value)} autoComplete={method === 'password' ? 'current-password' : 'off'} required />
          </label>
        </>
      )}
      {error && (
        <span className="note er" role="alert">
          {error}
        </span>
      )}
      <button type="submit" className="btn primary" disabled={busy || (method === 'key' && (supported === false || usable.length === 0))}>
        {busy ? tr('확인 중…') : tr('로그인')}
      </button>
      {method === 'key' && (
        <p className="small muted" style={{ lineHeight: '18px' }}>
          {tr('개인키는 이 브라우저 밖으로 나가지 않습니다. 클러스터가 보낸 확인 문구에 브라우저가 서명하고, 이후 변경은 이번 세션 키로 서명됩니다.')}{usable.length > 0 && supported !== false && (
            <>
              {' '}
              <button type="button" className="linkish" onClick={() => setImporting(true)}>
                {tr('다른 키 가져오기')}</button>
            </>
          )}
        </p>
      )}
      {phone && method === 'key' && keyAllowed && supported !== false && (
        <button type="button" className="m-link" onClick={() => (setMethod('password'), setError(undefined), setSecret(''))}>
          {tr('키가 없나요? 비밀번호로 로그인 후 등록')}</button>
      )}
    </form>
    {importing && (
      <ImportKeyDialog
        fixedUser={fixedUser}
        onClose={() => setImporting(false)}
        onDone={(k) => {
          setKeys(listKeys());
          setKeyId(k.id);
          if (!fixedUser) setUsername(k.username);
          setMethod('key');
          setImporting(false);
        }}
      />
    )}
    </>
  );
}

/** 이미 계정에 등록된 Ed25519 개인키(PKCS#8 PEM)를 이 브라우저로 가져온다. 원문은 저장하지 않고 암호 문구로 암호화해 둔다. */
export function ImportKeyDialog({ fixedUser, onClose, onDone }: { fixedUser?: string; onClose: () => void; onDone: (k: StoredKey) => void }) {
  const [username, setUsername] = useState(fixedUser ?? '');
  const [label, setLabel] = useState('');
  const [pem, setPem] = useState('');
  const [pemPass, setPemPass] = useState('');
  const [p1, setP1] = useState('');
  const [p2, setP2] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();
  const fileRef = useRef<HTMLInputElement>(null);
  const valid = username.trim() !== '' && pem.trim() !== '' && p1.length >= 8 && p1 === p2 && (!isLockedPem(pem) || pemPass !== '');
  const close = () => (setPem(''), setPemPass(''), onClose());
  const run = async () => {
    setError(undefined);
    setBusy(true);
    try {
      const k = await importKey(username.trim(), label.trim() || 'imported', pem, p1, undefined, pemPass);
      setPem('');
      setPemPass('');
      onDone(k);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };
  const readFile = async (f: File | undefined) => {
    if (!f) return;
    if (f.size > 16 * 1024) return setError(tr('PEM 파일이 너무 큽니다.'));
    setPem(await f.text());
  };
  return (
    <Dialog
      title={tr('개인키 가져오기')}
      onClose={close}
      footer={
        <>
          <button type="button" className="btn" onClick={close} disabled={busy}>
            {tr('취소')}</button>
          <button type="button" className="btn primary" disabled={!valid || busy} onClick={() => void run()}>
            {busy ? tr('암호화하는 중…') : tr('가져오기')}
          </button>
        </>
      }
    >
      <p className="small">
        {tr('계정에 이미 등록된 Ed25519 개인키를 이 브라우저에서 쓰게 합니다.')}{' '}<code>sfcli key import</code>{tr('가 받는 것과 같은 PKCS#8 PEM(')}<code>-----BEGIN PRIVATE KEY-----</code>{tr('). 암호로 잠근 PEM(ENCRYPTED PRIVATE KEY)도 됩니다.')}{' '}{tr('키는 웹 서버로 보내지 않고, 입력한 암호 문구로 암호화해 이 브라우저에만 저장합니다.')}</p>
      {!window.isSecureContext && (
        <div className="note er small" role="alert">
          {tr('이 연결은 암호화되지 않았습니다(평문 HTTP). 중간에서 페이지를 바꾸면 붙여 넣은 개인키를 가로챌 수 있습니다. 믿을 수 있는 네트워크에서만 가져오고, 가능하면 HTTPS로 접속하세요.')}</div>
      )}
      <div className="row2">
        <Field label={tr('사용자 이름')} hint={tr('로그인할 때 기본으로 넣을 이름. 같은 키를 다른 사용자로도 쓸 수 있습니다')}>
          <input value={username} onChange={(e) => setUsername(e.target.value)} readOnly={!!fixedUser} autoComplete="username" />
        </Field>
        <Field label={tr('키 이름')} hint={tr('예: admin-pem')}>
          <input value={label} onChange={(e) => setLabel(e.target.value)} />
        </Field>
      </div>
      <Field
        label={tr('개인키 PEM')}
        hint={
          <>
            {tr('파일을 고르거나 내용을 붙여 넣으세요 ·')}{' '}
            <button type="button" className="linkish" onClick={() => fileRef.current?.click()}>
              {tr('파일 고르기…')}</button>
          </>
        }
      >
        <textarea value={pem} onChange={(e) => setPem(e.target.value)} rows={4} spellCheck={false} autoComplete="off" placeholder="-----BEGIN PRIVATE KEY-----" style={{ fontFamily: 'var(--mono, monospace)', fontSize: 12 }} />
      </Field>
      <input ref={fileRef} type="file" accept=".pem,.key,text/plain" hidden onChange={(e) => (void readFile(e.target.files?.[0]), (e.target.value = ''))} />
      {isLockedPem(pem) && (
        <Field label={tr('PEM 암호 문구')} hint={tr('파일을 잠글 때 쓴 암호 문구')}>
          <input type="password" value={pemPass} onChange={(e) => setPemPass(e.target.value)} autoComplete="off" />
        </Field>
      )}
      <div className="row2">
        <Field label={tr('이 브라우저에서 쓸 암호 문구')} hint={tr('8자 이상')}>
          <input type="password" value={p1} onChange={(e) => setP1(e.target.value)} autoComplete="new-password" />
        </Field>
        <Field label={tr('암호 문구 확인')} error={p2 && p1 !== p2 ? tr('두 암호 문구가 다릅니다') : undefined}>
          <input type="password" value={p2} onChange={(e) => setP2(e.target.value)} autoComplete="new-password" />
        </Field>
      </div>
      <div className="note wa small">{tr('계정에 등록되지 않은 키는 로그인할 때 클러스터가 거절합니다. 원본 PEM 파일은 안전하게 따로 보관하세요.')}</div>
      {error && (
        <span className="note er" role="alert">
          {error}
        </span>
      )}
    </Dialog>
  );
}

export function LoginPage() {
  const { session, loading } = useAuth();
  const navigate = useNavigate();
  const loc = useLocation();
  const phone = usePhone();
  if (loading) return null;
  const st = loc.state as { from?: string; reason?: string; username?: string } | null;
  const from = st?.from ?? '/';
  const reason = rejectReason(st?.reason);
  if (session?.method === 'recovery') return <Navigate to="/login/recover" replace />;
  if (session) {
    // 휴대폰에서 비밀번호·토큰으로 들어왔고 이 브라우저에 키가 없으면 이 브라우저용 키를 권한다 (UI-M2 ②)
    if (phone && session.method !== 'key' && offerKey(session.user.username)) return <Navigate to="/login/key" state={{ from }} replace />;
    return <Navigate to={from} replace />;
  }
  if (phone) return <MLogin onDone={() => undefined} reason={reason} username={st?.username} />;
  return (
    <div className="login-wrap">
      <section className="login-card" aria-labelledby="login-title">
        <div className="row" style={{ gap: 14, alignItems: 'center' }}>
          <BrandMark size={48} />
          <div className="col" style={{ gap: 6 }}>
            <span id="login-title" style={{ fontSize: 22, fontWeight: 700 }}>
              Seafield Cluster
            </span>
            <span className="muted">{tr('관리 웹 · 로그인')}</span>
          </div>
        </div>
        {reason && (
          <div className="note wa small" role="alert">
            {reason}
          </div>
        )}
        <LoginForm initialUser={st?.username} onDone={() => navigate(from, { replace: true })} />
        <div className="row between small" style={{ borderTop: '1px solid var(--line-2)', paddingTop: 14 }}>
          <span className="muted">{tr('최초 관리자 등록은 CLI에서:')}{' '}<code>sfcli enroll-admin</code></span>
          <Link to="/login/recover" style={{ marginLeft: 'auto' }}>{tr('로그인 수단을 잃었어요')}</Link>
        </div>
        {API_MODE === 'mock' && (
          <div className="note wa small">
            {tr('목업 계층:')}{' '}<code>alice/alice</code>{tr('(시스템 관리자),')}{' '}<code>bob/bob</code>{tr('(shop 읽기)로 로그인할 수 있습니다.')}</div>
        )}
      </section>
      <div className="login-lang">
        <LangPicker />
      </div>
    </div>
  );
}

/** 다시 로그인 중 이 코드가 오면 이 자리에서 다시 시도하지 않고 로그인 화면으로 보낸다 */
export function relogRejected(code: string, method: string): boolean {
  if (code === 'user-disabled' || code === 'credential-suspended' || code === 'credential-expired') return true;
  // 비밀번호·토큰의 denied는 잘못 친 것일 수 있다. 키는 서명이 맞으니 denied면 키가 지워졌다는 뜻이다
  return code === 'denied' && method === 'key';
}

/** 로그인 화면으로 보낸 까닭 */
export function rejectReason(code: string | undefined): string | undefined {
  switch (code) {
    case 'user-disabled':
      return tr('계정이 정지돼 로그인이 끝났습니다. 시스템 관리자에게 문의하세요.');
    case 'credential-suspended':
      return tr('이 로그인 수단이 정지돼 로그인이 끝났습니다. 다른 수단으로 로그인하세요.');
    case 'credential-expired':
      return tr('이 로그인 수단의 기한이 지나 로그인이 끝났습니다. 다른 수단으로 로그인하세요.');
    case 'denied':
      return tr('이 브라우저 키가 계정에서 지워져 로그인이 끝났습니다. 다른 수단으로 로그인하세요.');
    default:
      return undefined;
  }
}

/** ㉜ 세션 만료: 그 자리에서 다시 로그인하고 하던 입력을 잇는다. */
export function ReloginDialog({ onLoggedOut, title = tr('세션이 만료됐습니다'), note, extend = false, onClose, onDone }: { onLoggedOut: () => void; title?: string; note?: string; extend?: boolean; onClose?: () => void; onDone?: () => void }) {
  const { session, logout } = useAuth();
  const navigate = useNavigate();
  const loc = useLocation();
  // 자격이 거절되면(사용자 정지·자격 정지·만료, 키 로그인의 denied = 키가 지워짐) 쓰던 입력을 버리고 로그인 화면으로 보낸다.
  // 세션 만료·unavailable·틀린 비밀번호는 이 창에서 다시 시도한다 (사용자 계정 계약 세션 절).
  const rejected = (code: string, method: string) => {
    if (!relogRejected(code, method)) return false;
    const from = loc.pathname + loc.search;
    void logout()
      .catch(() => undefined)
      .then(() => navigate('/login', { replace: true, state: { from, reason: code } }));
    return true;
  };
  return (
    <Dialog
      title={title}
      width={420}
      onClose={onClose ?? (() => undefined)}
      footer={
        <button type="button" className="btn" onClick={() => void logout().then(onLoggedOut)}>
          {tr('로그아웃')}</button>
      }
    >
      <p className="small">{note ?? tr('로그인은 정해진 시간이 지나면 끝납니다. 다시 로그인하면 보던 화면과 입력이 그대로 이어집니다(비밀값 칸 제외). 진행 중이던 작업은 작업 기록에서 결과를 조회할 수 있습니다.')}</p>
      <LoginForm fixedUser={session?.user.username} onDone={() => (onDone ?? onClose)?.()} onRejected={rejected} extend={extend} />
    </Dialog>
  );
}
