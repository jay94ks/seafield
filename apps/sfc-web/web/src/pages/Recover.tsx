// SPDX-License-Identifier: Apache-2.0

// 로그인 수단 복구 (캔버스 v2 공통 › RecoveryCards ①–⑤, web-api 65-recovery-cards).
// 1 사용자 이름 → 2 일련번호와 10칸 → 3 새 카드 저장 → 4 새 수단(키·비밀번호) → 5 잃은 수단 끄기.
// 카드 값(새 카드 100칸)과 입력한 일련번호·칸 값은 이 화면의 상태에만 있다. 저장소·로그·URL·초안에 남기지 않는다.
// 복구 로그인(method recovery)은 이 화면 밖으로 가지 않는다: RequireAuth가 이리로 돌려보낸다.
import { useEffect, useRef, useState, type FormEvent, type ReactNode } from 'react';
import { Link, Navigate, useLocation, useNavigate } from 'react-router-dom';
import { ApiError } from '../api/client';
import { myCredentials } from '../api/endpoints';
import { recoveryAnswer, recoveryChallenge, recoveryPassword, type RecoveryChallenge } from '../api/recovery';
import type { OwnCredentials, UserCredential } from '../api/types';
import { useAuth } from '../auth/session';
import { ed25519Supported, shortKey } from '../auth/keystore';
import { BrandMark } from '../components/BrandMark';
import { CardAnswer, CardSave, CardSheet, RecoveryBlocked } from '../components/RecoveryCard';
import { errorText } from '../components/states';
import { Field } from '../components/ui';
import { MutationError, OpPanel, useMutation } from '../components/OpPanel';
import { mmss } from '../components/SessionBand';
import { LangPicker } from '../components/LangPicker';
import { normSerial, parseCell, type RecoveryCardSheet } from '../lib/recoveryCard';
import { usePhone } from '../lib/viewport';
import { fmtTime } from '../lib/format';
import { useKeyRegistration } from './Account';
import { tr } from '../i18n';

type Step = 'user' | 'card' | 'save' | 'new' | 'off' | 'blocked';
const STEP_NO: Partial<Record<Step, [number, string]>> = {
  user: [1, tr('사용자')],
  card: [2, tr('카드 확인')],
  save: [3, tr('새 카드 저장')],
  new: [4, tr('새 수단')],
  off: [5, tr('잃은 수단 끄기')],
};

/** 10칸이 모두 두 글자 16진이고 일련번호가 8자인지 */
export const answerReady = (serial: string, answers: string[]) => normSerial(serial).length === 8 && answers.length === 10 && answers.every((a) => parseCell(a ?? '') !== undefined);

/** 끄기 목록에서 마지막으로 켜진 키·비밀번호인지 (서버가 거절하므로 스위치 대신 '끌 수 없음') */
export function lastLogin(list: UserCredential[], c: UserCredential): boolean {
  if (!c.enabled || (c.kind !== 'key' && c.kind !== 'password')) return false;
  return list.filter((x) => x.enabled && (x.kind === 'key' || x.kind === 'password')).length <= 1;
}

const MADE_KEY = 'sfc.recover.made';
function readMade(): { key?: string; password?: boolean } {
  try {
    return JSON.parse(sessionStorage.getItem(MADE_KEY) ?? '{}') as { key?: string; password?: boolean };
  } catch {
    return {};
  }
}
function writeMade(v: { key?: string; password?: boolean } | undefined) {
  try {
    if (v) sessionStorage.setItem(MADE_KEY, JSON.stringify({ key: v.key, password: v.password }));
    else sessionStorage.removeItem(MADE_KEY);
  } catch {
    // 저장소를 못 쓰면 새로고침 뒤 다시 정한다
  }
}

function Frame({ step, children }: { step: Step; children: ReactNode }) {
  const phone = usePhone();
  const n = STEP_NO[step];
  return (
    <div className={phone ? 'm-login' : 'login-wrap'}>
      <section className={phone ? 'col' : 'login-card'} style={phone ? { gap: 16 } : undefined} aria-labelledby="rc-title">
        <div className="row" style={{ gap: 10, alignItems: 'center' }}>
          <BrandMark size={32} />
          <b>Seafield</b>
        </div>
        {n && (
          <div className="rc-steps small muted" aria-label={tr('{n}/5 단계', { n: n[0] })}>
            {[1, 2, 3, 4, 5].map((i) => (
              <span key={i} className={i <= n[0] ? 'on' : ''}>
                ●
              </span>
            ))}{' '}
            {n[0]}/5 {n[1]}
          </div>
        )}
        {children}
      </section>
      {!phone && (
        <div className="login-lang">
          <LangPicker />
        </div>
      )}
    </div>
  );
}

/** 복구 세션 남은 시간 (1초마다) */
function useLeft(at: string | undefined) {
  const calc = () => (at ? Math.max(0, Math.ceil((Date.parse(at) - Date.now()) / 1000)) : 0);
  const [left, setLeft] = useState(calc);
  useEffect(() => {
    setLeft(calc());
    if (!at) return;
    const t = setInterval(() => setLeft(calc()), 1000);
    return () => clearInterval(t);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [at]);
  return left;
}

export function RecoverPage() {
  const { session, loading, refresh, logout, expired } = useAuth();
  const navigate = useNavigate();
  const loc = useLocation();
  const recovering = session?.method === 'recovery';
  const [step, setStep] = useState<Step>(() => (recovering ? 'new' : 'user'));
  const [username, setUsername] = useState(() => (loc.state as { username?: string } | null)?.username ?? session?.user.username ?? '');
  const [ticket, setTicket] = useState<RecoveryChallenge>();
  const [serial, setSerial] = useState('');
  const [answers, setAnswers] = useState<string[]>(() => Array(10).fill(''));
  const [wrong, setWrong] = useState<number>();
  const [error, setError] = useState<string>();
  const [busy, setBusy] = useState(false);
  // 새 카드는 이 상태에만. 3단계를 떠나면 버린다
  const [card, setCard] = useState<RecoveryCardSheet>();
  const [saved, setSaved] = useState(false);
  // 새로 정한 수단(이름·여부만, 비밀 아님)은 새로고침해도 남게 sessionStorage에 둔다
  const [made, setMadeState] = useState<{ key?: string; password?: boolean }>(() => (recovering ? readMade() : (writeMade(undefined), {})));
  const setMade = (f: (x: { key?: string; password?: boolean }) => { key?: string; password?: boolean }) =>
    setMadeState((x) => {
      const n = f(x);
      writeMade(n);
      return n;
    });
  const left = useLeft(recovering ? session?.expiresAt : undefined);

  // 새로고침 등으로 복구 로그인이 이미 있으면 4단계부터 (카드는 다시 볼 수 없다)
  useEffect(() => {
    if (recovering && (step === 'user' || step === 'card')) setStep('new');
  }, [recovering, step]);

  if (loading) return null;
  if (session && !recovering) return <Navigate to="/" replace />;

  const failed = (e: unknown) => {
    if (e instanceof ApiError && e.code === 'denied') return setStep('blocked');
    const t = errorText(e);
    setError(t.message || t.title);
  };

  const ask = async (keep = false) => {
    const t = await recoveryChallenge(username.trim());
    setTicket((old) => {
      // 같은 칸이면 넣은 값을 둔다(기한이 지나 다시 받은 경우)
      if (!keep || !old || old.cells.join() !== t.cells.join()) setAnswers(Array(10).fill(''));
      return t;
    });
    return t;
  };

  const start = async (e: FormEvent) => {
    e.preventDefault();
    setError(undefined);
    setBusy(true);
    try {
      await ask();
      setWrong(undefined);
      setStep('card');
    } catch (err) {
      failed(err);
    } finally {
      setBusy(false);
    }
  };

  const check = async (e: FormEvent) => {
    e.preventDefault();
    if (!ticket || !answerReady(serial, answers) || busy) return;
    setError(undefined);
    setBusy(true);
    try {
      // 한 번만 보낸다: 다시 보내면 실패가 또 셀 수 있다
      const r = await recoveryAnswer(ticket.ticketId, normSerial(serial), answers.map((a) => parseCell(a)!));
      setTicket(undefined);
      if (r.matched) {
        setSerial('');
        setAnswers(Array(10).fill(''));
        setCard(r.card);
        setSaved(false);
        setStep('save');
        await refresh();
        return;
      }
      if (r.left <= 0) return setStep('blocked');
      setWrong(r.left);
      setAnswers(Array(10).fill(''));
      // 질문표는 한 번 쓰면 끝난다. 같은 칸으로 다시 받는다
      await ask();
    } catch (err) {
      if (err instanceof ApiError && err.code === 'ticket-expired') {
        try {
          await ask(true);
          setError(tr('확인 시간이 지나 다시 물었습니다. 값을 확인하고 다시 누르세요.'));
        } catch (e2) {
          failed(e2);
        }
      } else failed(err);
    } finally {
      setBusy(false);
    }
  };

  const finish = async () => {
    writeMade(undefined);
    await logout().catch(() => undefined);
    navigate('/login', { replace: true, state: { username } });
  };

  const back = (
    <Link to="/login" className="small">
      {tr('← 로그인으로')}
    </Link>
  );
  const timeLeft = recovering && (
    <span className="small muted">
      {tr('복구 세션 남은 시간')} <span className="mono">{mmss(left)}</span>
    </span>
  );
  const over = recovering && (expired || left <= 0) && (
    <div className="note er small" role="alert">
      {tr('복구 세션이 끝났습니다. 이미 정한 새 수단으로 로그인하세요. 새 수단을 못 정했으면 새 카드로 처음부터 다시 복구합니다.')}{' '}
      <button type="button" className="linkish" onClick={() => void finish()}>
        {tr('로그인으로')}
      </button>
    </div>
  );

  if (step === 'blocked')
    return (
      <Frame step={step}>
        <h2 id="rc-title" style={{ margin: 0 }}>
          {tr('복구할 수 없습니다')}
        </h2>
        <RecoveryBlocked user={username.trim()} />
        {back}
      </Frame>
    );

  if (step === 'user')
    return (
      <Frame step={step}>
        <h2 id="rc-title" style={{ margin: 0 }}>
          {tr('로그인 수단 복구')}
        </h2>
        <span className="small muted">{tr('개인키·비밀번호·토큰을 모두 잃었을 때 복구 카드로 새 수단을 정합니다.')}</span>
        <form className="col" style={{ gap: 14 }} onSubmit={(e) => void start(e)}>
          <label className="field">
            {tr('사용자 이름')}
            <input value={username} onChange={(e) => setUsername(e.target.value)} autoComplete="username" required autoFocus />
          </label>
          {error && (
            <span className="note er small" role="alert">
              {error}
            </span>
          )}
          <button type="submit" className="btn primary" disabled={busy || !username.trim()}>
            {busy ? tr('확인 중…') : tr('다음')}
          </button>
        </form>
        {back}
      </Frame>
    );

  if (step === 'card')
    return (
      <Frame step={step}>
        <h2 id="rc-title" style={{ margin: 0 }}>
          {tr('복구 카드 확인')}
        </h2>
        {wrong !== undefined ? (
          <div className="note er small" role="alert">
            {tr('값이 맞지 않습니다. {n}번 더 틀리면 이 카드는 영구히 잠깁니다.', { n: wrong })}
          </div>
        ) : (
          <span className="small muted">{tr('카드에 적힌 일련번호와, 아래 10칸의 값(00–FF)을 넣으세요.')}</span>
        )}
        <form className="col" style={{ gap: 14 }} onSubmit={(e) => void check(e)}>
          {ticket && <CardAnswer question={ticket.cells} serial={serial} answers={answers} disabled={busy} onSerial={setSerial} onAnswers={setAnswers} />}
          {wrong !== undefined && <span className="small muted">{tr('칸 번호는 그대로입니다. 일련번호와 값을 다시 확인하세요.')}</span>}
          {error && (
            <span className="note er small" role="alert">
              {error}
            </span>
          )}
          <button type="submit" className="btn primary" disabled={busy || !ticket || !answerReady(serial, answers)}>
            {busy ? tr('확인하는 중…') : tr('확인')}
          </button>
        </form>
        {back}
      </Frame>
    );

  if (step === 'save')
    return (
      <Frame step={step}>
        <h2 id="rc-title" style={{ margin: 0 }}>
          {tr('새 복구 카드를 먼저 저장하세요')}
        </h2>
        <span className="small muted">{tr('옛 카드는 방금 없어졌습니다. 이 새 카드는 지금 한 번만 보입니다. 옛 카드 파일이나 인쇄본은 지우세요.')}</span>
        {card ? (
          <>
            <CardSheet s={card} />
            <CardSave s={card} saved={saved} onSaved={setSaved} />
          </>
        ) : (
          <div className="note wa small">{tr('새 카드를 다시 볼 수 없습니다.')}</div>
        )}
        {over}
        <div className="row between" style={{ flexWrap: 'wrap', gap: 8 }}>
          {timeLeft}
          <button type="button" className="btn primary" disabled={!saved && !!card} onClick={() => (setCard(undefined), setStep('new'))}>
            {tr('다음 · 새 로그인 수단')}
          </button>
        </div>
      </Frame>
    );

  return (
    <Frame step={step}>
      {step === 'new' ? <NewMethods user={session?.user} made={made} onMade={(m) => setMade((x) => ({ ...x, ...m }))} onNext={() => setStep('off')} /> : <TurnOff made={made} onFinish={() => void finish()} />}
      {over}
      {timeLeft}
    </Frame>
  );
}

/** ④ 새 수단: 이 브라우저 키 하나, 새 비밀번호 하나까지 */
function NewMethods({ user, made, onMade, onNext }: { user?: { id: string; username: string }; made: { key?: string; password?: boolean }; onMade: (m: { key?: string; password?: boolean }) => void; onNext: () => void }) {
  const [supported, setSupported] = useState<boolean>();
  useEffect(() => void ed25519Supported().then(setSupported), []);
  const [label, setLabel] = useState('');
  const [k1, setK1] = useState('');
  const [k2, setK2] = useState('');
  const reg = useKeyRegistration(user?.username ?? '', user?.id ?? '', 0, () => onMade({ key: reg.key.current?.label ?? label }));
  const [p1, setP1] = useState('');
  const [p2, setP2] = useState('');
  const pw = useRef<string>();
  const [pwBusy, setPwBusy] = useState(false);
  const [pwErr, setPwErr] = useState<unknown>();
  const pwm = useMutation();
  const setPassword = async () => {
    setPwErr(undefined);
    setPwBusy(true);
    try {
      const own = await myCredentials();
      // 같은 opId로 다시 보내면 op만 온다
      pw.current ??= crypto.randomUUID();
      const r = await recoveryPassword(own.accountRevision, p1, pw.current);
      setP1('');
      setP2('');
      pwm.setOp(undefined);
      if (r.op.state === 'applied') onMade({ password: true });
      else onMade({ password: true });
    } catch (e) {
      setPwErr(e);
    } finally {
      setPwBusy(false);
    }
  };
  const keyOk = k1.length >= 8 && k1 === k2;
  const pwOk = p1.length >= 8 && p1 === p2;
  return (
    <>
      <h2 id="rc-title" style={{ margin: 0 }}>
        {tr('새 로그인 수단 정하기')}
      </h2>
      <span className="small muted">{tr('하나 또는 둘 다 정할 수 있습니다(키 하나, 비밀번호 하나까지).')}</span>
      <div className="rc-new">
        <b>{tr('이 브라우저에서 새 개인키 만들기')}</b>
        {made.key ? (
          <span className="note ok small">{tr('새 개인키 {label}를 등록했습니다.', { label: made.key })}</span>
        ) : supported === false ? (
          <span className="note wa small">{tr('이 페이지에서 안전한 난수를 만들 수 없어 키를 만들 수 없습니다. 비밀번호를 정하세요.')}</span>
        ) : (
          <>
            <Field label={tr('키 이름')} hint={tr('이 브라우저에 암호화 저장')}>
              <input value={label} onChange={(e) => setLabel(e.target.value)} placeholder="laptop-chrome-2" />
            </Field>
            <div className="row2">
              <Field label={tr('암호 문구')} hint={tr('8자 이상')}>
                <input type="password" value={k1} onChange={(e) => setK1(e.target.value)} autoComplete="new-password" />
              </Field>
              <Field label={tr('암호 문구 확인')} error={k2 && k1 !== k2 ? tr('두 암호 문구가 다릅니다') : undefined}>
                <input type="password" value={k2} onChange={(e) => setK2(e.target.value)} autoComplete="new-password" />
              </Field>
            </div>
            <button type="button" className="btn" disabled={!keyOk || reg.step === 'working' || !user} onClick={() => void reg.run(label.trim() || 'browser', k1).then(() => (setK1(''), setK2('')))}>
              {reg.step === 'working' ? tr('만드는 중…') : tr('만들기')}
            </button>
            {reg.error ? <span className="note er small">{errorText(reg.error).message || errorText(reg.error).title}</span> : null}
            <MutationError error={reg.m.error} />
            {reg.m.op && reg.m.op.state !== 'applied' && <OpPanel op={reg.m.op} onChange={reg.m.setOp} />}
          </>
        )}
      </div>
      <div className="rc-new">
        <b>{tr('새 비밀번호')}</b>
        {made.password ? (
          <span className="note ok small">{tr('새 비밀번호를 정했습니다. 잃은 비밀번호는 같은 변경에서 꺼졌습니다.')}</span>
        ) : (
          <>
            <div className="row2">
              <Field label={tr('새 비밀번호')} hint={tr('잃은 비밀번호는 같은 변경에서 바뀜')}>
                <input type="password" value={p1} onChange={(e) => setP1(e.target.value)} autoComplete="new-password" />
              </Field>
              <Field label={tr('비밀번호 확인')} error={p2 && p1 !== p2 ? tr('두 비밀번호가 다릅니다') : undefined}>
                <input type="password" value={p2} onChange={(e) => setP2(e.target.value)} autoComplete="new-password" />
              </Field>
            </div>
            <button type="button" className="btn" disabled={!pwOk || pwBusy || !user} onClick={() => void setPassword()}>
              {pwBusy ? tr('정하는 중…') : tr('정하기')}
            </button>
            {pwErr ? <span className="note er small">{errorText(pwErr).message || errorText(pwErr).title}</span> : null}
          </>
        )}
      </div>
      <button type="button" className="btn primary" disabled={!made.key && !made.password} onClick={onNext}>
        {tr('다음 · 잃은 수단 끄기')}
      </button>
    </>
  );
}

const KIND: Record<UserCredential['kind'], string> = { key: tr('개인키'), password: tr('비밀번호'), token: tr('API 토큰'), card: tr('복구 카드'), compat: tr('외부 도구용 비밀번호'), vpn: tr('VPN 접속 키') };

/** ⑤ 잃은 수단 끄기: 스위치마다 바로 disable-credential. 카드 줄은 목록에 없다 */
function TurnOff({ made, onFinish }: { made: { key?: string; password?: boolean }; onFinish: () => void }) {
  const [own, setOwn] = useState<OwnCredentials>();
  const [loadErr, setLoadErr] = useState<unknown>();
  const m = useMutation();
  const [sending, setSending] = useState<string>();
  const load = () =>
    myCredentials()
      .then((o) => (setOwn(o), setLoadErr(undefined)))
      .catch(setLoadErr);
  useEffect(() => void load(), []);
  const off = async (c: UserCredential) => {
    if (!own) return;
    m.reset();
    setSending(c.id);
    const op = await m.submit({ action: 'disable-credential', expected: own.accountRevision, target: c.id, payload: { User: own.userId, Credential: c.id } });
    setSending(undefined);
    if (op) await load();
  };
  const list = own?.credentials.filter((c) => c.kind !== 'card' && c.kind !== 'compat') ?? [];
  const fresh = (c: UserCredential) => (c.kind === 'key' && !!made.key && c.label === made.key) || (c.kind === 'password' && !!made.password && c.enabled);
  return (
    <>
      <h2 id="rc-title" style={{ margin: 0 }}>
        {tr('잃은 수단 끄기')}
      </h2>
      <span className="small muted">{tr('잃어버렸거나 남이 가졌을 수 있는 수단을 끄세요.')}</span>
      {loadErr ? <span className="note er small">{errorText(loadErr).message || errorText(loadErr).title}</span> : null}
      <div className="rc-off">
        {list.map((c) => (
          <div key={c.id} className="row" style={{ gap: 10, alignItems: 'center' }}>
            <span className="col grow" style={{ gap: 2 }}>
              <span>
                {KIND[c.kind]} <b>{c.label ?? (c.kind === 'password' ? '' : c.id)}</b> {fresh(c) && <span className="badge ok">{tr('새것')}</span>}
              </span>
              <span className="small muted">
                {c.kind === 'key' && c.publicKey ? `ed25519 ${shortKey(c.publicKey)}` : c.kind === 'token' && c.tail ? `sfc_tk_…${c.tail}` : ''}
                {c.lastUsedAt ? ` · ${tr('마지막 사용')} ${fmtTime(c.lastUsedAt)}` : ''}
              </span>
            </span>
            {!c.enabled ? (
              <span className="small muted">{tr('꺼짐')}</span>
            ) : lastLogin(list, c) ? (
              <span className="small muted">{tr('끌 수 없음(마지막 수단)')}</span>
            ) : (
              <button type="button" className="swb" role="switch" aria-checked="true" disabled={!!sending} aria-label={tr('{kind} {name} 끄기', { kind: KIND[c.kind], name: c.label ?? c.id })} onClick={() => void off(c)}>
                <span className="sw y" />
              </button>
            )}
          </div>
        ))}
      </div>
      <MutationError error={m.error} />
      {m.op && m.op.state !== 'applied' && <OpPanel op={m.op} onChange={(o) => (m.setOp(o), void load())} />}
      <span className="small muted">{tr('복구 카드는 여기서 끄지 않습니다. 키나 비밀번호 하나는 늘 켜져 있어야 합니다.')}</span>
      <button type="button" className="btn primary" onClick={onFinish}>
        {tr('끝내고 새 수단으로 로그인')}
      </button>
    </>
  );
}
