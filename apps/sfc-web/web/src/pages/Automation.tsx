// SPDX-License-Identifier: Apache-2.0

// 웹 앱 설정 › 웹 데이터 카드의 자동 작업 계정 (REQ-9, 캔버스 WebSettings · WebSettingsIx v112).
// 키 쌍은 웹 데몬이 만들고 개인키는 봉인 파일에만 있다. 화면에는 공개키 지문만 보인다.
// 키를 그 계정의 로그인 수단으로 등록(put-user)하고 동작 범위를 정하는 일(set-account-scope)은
// 시스템 관리자가 자기 세션으로 서명하는 보통 op다. 무엇을 할 수 있는지는 sfcd가 정한다.
import { useState } from 'react';
import { usersLive } from '../lib/liveTopics';
import { ApiError, noEndpoint } from '../api/client';
import { accountScope, accountScopePath, sameActions, scopeDelta, automation, checkAutomation, putAutomation, rawUser, automationKeyAdds } from '../api/endpoints';
import type { AccountScope, AutomationCheck, AutomationView } from '../api/endpoints';
import { Badge, Field } from '../components/ui';
import { Dialog } from '../components/Dialog';
import { casFailed, MutationError, OpPanel, sendOp, useMutation } from '../components/OpPanel';
import { usePoll } from '../lib/usePoll';
import { newUserId } from './Users';
import type { Loaded } from '../lib/usePoll';
import { tr } from '../i18n';

const DEFAULT_NAME = 'sfc-web-auto';
const BACKUP_ACTIONS = ['volume-file-put', 'volume-file-delete', 'volume-file-list'];
const STEPS = [tr('키 만들기'), tr('로그인 수단 등록'), tr('동작 범위 정하기'), tr('확인')];
/** SHA256:5b2e…a71c 에서 짧은 지문 */
const shortFp = (fp?: string) => (fp ? fp.replace(/^SHA256:/, '') : '');

export function useAutomation() {
  return usePoll((s) => automation(s), [], 0, usersLive);
}

/** 웹 데이터 카드의 '자동 작업 계정' 줄 */
export function AutomationRow({ q }: { q: Loaded<AutomationView> }) {
  const a = q.data;
  const sc = usePoll(async (s) => (a?.userId ? accountScope(a.userId, s) : undefined), [a?.userId], 0, usersLive);
  if (q.error) return <span className="muted">{noEndpoint(q.error) ? tr('서버 기능 대기') : tr('읽지 못했습니다')}</span>;
  if (!a) return <span className="muted">{tr('읽는 중…')}</span>;
  if (!a.configured) return <span className="muted">{tr('없음 · 사람이 없을 때 자동 백업을 쓰려면 켜 주세요')}</span>;
  const c = a.lastCheck;
  return (
    <>
      <span className="mono">{a.username}</span>  {tr('· 키')} {shortFp(a.fingerprint)}
      {sc.data?.keyOnly ? tr(' · 키로만 로그인') : ''}{' '}
      {!c ? <Badge tone="un">{tr('확인 안 함')}</Badge> : c.ok ? <Badge tone="ok">{tr('확인됨')}</Badge> : <Badge tone="er" title={c.error}>{tr('로그인 실패')}</Badge>}
    </>
  );
}

/** '자동 작업 계정 켜기…' 4단계 */
export function AutomationWizard({ cur, onClose }: { cur?: AutomationView; onClose: () => void }) {
  const [step, setStep] = useState(1);
  const [name, setName] = useState(cur?.username ?? DEFAULT_NAME);
  const [view, setView] = useState<AutomationView>();
  const [userId, setUserId] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>();
  // 2단계: put-user
  const reg = useMutation();
  const [plan, setPlan] = useState<{ revision: number; adds: ReturnType<typeof automationKeyAdds> } | 'present'>();
  // 빌리기 키까지 두 번 등록하면 그 사이 계정 revision이 바뀐다. 몇 개를 끝냈는지
  const [done, setDone] = useState(0);
  // 3단계: set-account-scope
  const scopeM = useMutation();
  const [scope, setScope] = useState<AccountScope>();
  const [actionsText, setActionsText] = useState(BACKUP_ACTIONS.join(', '));
  const [keyOnly, setKeyOnly] = useState(true);
  // 1단계: 계정이 없으면(404 user-not-found) 여기서 먼저 만든다(put-user)
  const [missingUser, setMissingUser] = useState(false);
  const [newId] = useState(newUserId);
  const createM = useMutation();
  // 4단계
  const [check, setCheck] = useState<AutomationCheck & { scopeOk?: boolean }>();

  const go = async (fn: () => Promise<void>) => {
    setBusy(true);
    setError(undefined);
    try {
      await fn();
    } catch (e) {
      setError(e);
    } finally {
      setBusy(false);
    }
  };

  // 1 → 2: 웹 데몬이 키 쌍을 만든다(이름이 같으면 있던 키 그대로). 사용자는 먼저 있어야 한다.
  const makeKey = () =>
    go(async () => {
      const u = await rawUser(name).catch((e) => {
        if (e instanceof ApiError && e.status === 404) return undefined;
        throw e;
      });
      if (!u) {
        setMissingUser(true);
        return;
      }
      setMissingUser(false);
      const v = await putAutomation(name);
      setView(v);
      setUserId(u.id);
      const adds = automationKeyAdds(u, v);
      setPlan(adds.length ? { revision: u.revision, adds } : 'present');
      setDone(0);
      if (v.borrowOperations?.length) setActionsText((t) => [...new Set([...t.split(/[\s,·]+/).filter(Boolean), ...(v.borrowOperations ?? [])])].join(', '));
      reg.reset();
      setStep(2);
    });

  // 1: 계정이 없으면 만든 뒤(applied) 곧바로 키를 만든다. 결과를 모르면 OpPanel에서 확인한 뒤 다시 누른다
  const createUser = async () => {
    const op = createM.op?.state === 'applied' ? createM.op : await createM.submit({ action: 'put-user', expected: 0, target: name, payload: { ID: newId, Username: name, Revision: 0, Enabled: true, SystemAdmin: false, Credentials: [] } });
    if (op?.state === 'applied') await makeKey();
  };

  // 2 → 3: 공개키를 로그인 수단으로 등록(관리자 서명). 이미 있으면 건너뛴다.
  const register = async () => {
    if (plan === 'present') return toScope();
    if (!plan) return;
    for (let i = done; i < plan.adds.length; i++) {
      // 두 번째부터는 앞 등록으로 바뀐 계정 revision을 다시 읽는다
      const revision = i === 0 ? plan.revision : (await rawUser(name)).revision;
      if (i > 0) reg.reset();
      const op = await reg.submit({ action: 'add-credential', expected: revision, target: name, payload: plan.adds[i].payload });
      if (op?.state !== 'applied') return;
      setDone(i + 1);
    }
    await toScope();
  };
  const toScope = () =>
    go(async () => {
      const sc = await accountScope(userId);
      setScope(sc);
      // revision은 계정 revision이라 늘 0이 아니다. 범위가 정해졌는지는 내용으로 본다
      if (sc.actions.length || sc.keyOnly) {
        setActionsText(sc.actions.join(', '));
        setKeyOnly(sc.keyOnly);
      }
      scopeM.reset();
      setStep(3);
    });

  const actions = [...new Set(actionsText.split(/[\s,·]+/).filter(Boolean))];
  const badAction = actions.find((a) => a.length > 64 || !/^[a-z0-9][a-z0-9-]*$/.test(a));
  const scopeSame = !!scope && (scope.actions.length > 0 || scope.keyOnly) && scope.keyOnly === keyOnly && sameActions(scope.actions, actions);
  // 3 → 4: 동작 범위 저장 후 그 키로 로그인해 본다
  const saveScope = async () => {
    if (scopeSame || scopeM.op?.state === 'applied') return runCheck();
    const delta = scope && scopeDelta(scope, actions, keyOnly);
    if (!delta) return runCheck();
    const op = await sendOp(scopeM, accountScopePath(userId), delta, 'PATCH');
    if (op?.state === 'applied') await runCheck();
  };
  const runCheck = () =>
    go(async () => {
      const r = await checkAutomation();
      let scopeOk: boolean | undefined;
      if (r.ok) {
        const sc = await accountScope(userId);
        scopeOk = sc.keyOnly === keyOnly && sameActions(sc.actions, actions);
      }
      setCheck({ ...r, scopeOk });
      setStep(4);
    });

  const rotate = () =>
    go(async () => {
      const v = await putAutomation(name, true);
      const u = await rawUser(name);
      setView(v);
      const adds = automationKeyAdds(u, v);
      setPlan(adds.length ? { revision: u.revision, adds } : 'present');
      setDone(0);
      reg.reset();
    });

  const nameBad = name && !/^[a-z0-9][a-z0-9._-]{0,63}$/.test(name) ? tr('소문자·숫자·. _ - 로 64자까지') : undefined;
  const footer =
    step === 1 ? (
      <>
        <button type="button" className="btn" onClick={onClose}>
          
          {tr('취소')}
        </button>
        {missingUser ? (
          <button type="button" className="btn primary" disabled={busy || createM.busy || !name || !!nameBad} onClick={() => void createUser()}>
            {createM.busy ? tr('서명하는 중…') : tr('계정 만들고 키 만들기')}
          </button>
        ) : (
          <button type="button" className="btn primary" disabled={busy || !name || !!nameBad} onClick={() => void makeKey()}>
            {busy ? tr('만드는 중…') : cur?.configured && cur.username === name ? tr('다음') : tr('키 만들기')}
          </button>
        )}
      </>
    ) : step === 2 ? (
      <>
        <button type="button" className="btn" disabled={reg.busy || busy} onClick={() => setStep(1)}>
          
          {tr('이전')}
        </button>
        <button type="button" className="btn primary" disabled={reg.busy || busy || casFailed(reg.op)} onClick={() => void register()}>
          {reg.busy ? tr('서명하는 중…') : plan === 'present' || (plan && done >= plan.adds.length) ? tr('다음') : tr('서명하고 등록')}
        </button>
      </>
    ) : step === 3 ? (
      <>
        <button type="button" className="btn" disabled={scopeM.busy || busy} onClick={() => setStep(2)}>
          
          {tr('이전')}
        </button>
        <button type="button" className="btn primary" disabled={scopeM.busy || busy || !!badAction || actions.length > 64 || casFailed(scopeM.op)} onClick={() => void saveScope()}>
          {scopeM.busy ? tr('보내는 중…') : scopeSame || scopeM.op?.state === 'applied' ? tr('다음') : tr('저장')}
        </button>
      </>
    ) : (
      <>
        {!check?.ok && (
          <button type="button" className="btn" disabled={busy} onClick={() => void runCheck()}>
            
            {tr('다시 확인')}
          </button>
        )}
        <button type="button" className="btn primary" onClick={onClose}>
          
          {tr('닫기')}
        </button>
      </>
    );

  return (
    <Dialog title={tr('자동 작업 계정 켜기 ({step}/4)', { step: step })} width={560} onClose={onClose} footer={footer}>
      <ol className="steps3">
        {STEPS.map((t, i) => (
          <li key={t} className={i + 1 < step ? 'done' : i + 1 === step ? 'on' : ''}>
            {t}
          </li>
        ))}
      </ol>
      {step === 1 && (
        <>
          <Field label={tr('계정')} hint={tr('이미 있는 사용자 · 없으면 여기서 만듭니다')} error={nameBad}>
            <input className="mono" value={name} disabled={busy || createM.busy} onChange={(e) => (setName(e.target.value.trim()), setMissingUser(false), createM.reset())} />
          </Field>
          {missingUser && (
            <div className="note info small">
              <b>{name}</b>  {tr('계정이 아직 없습니다. 시스템 관리자가 아닌 보통 계정으로 만들고(로그인 수단 없음), 이어서 웹이 만든 키를 이 계정의 로그인 수단으로 등록합니다. 사람은 이 계정으로 로그인하지 않습니다.')}
            </div>
          )}
          <MutationError error={createM.error} />
          {createM.op && createM.op.state !== 'applied' && <OpPanel op={createM.op} onChange={createM.setOp} />}
          <span className="small muted">{tr('개인키는 웹 앱 봉인 파일에만 있고 화면에 나오지 않습니다. 공개키 지문만 보입니다.')}</span>
          {cur?.configured && cur.username !== name && <div className="note wa small">{tr('이름을 바꾸면 새 키 쌍을 만듭니다.')} {cur.username}{tr('에 등록된 옛 공개키는 사용자 화면에서 따로 끄세요.')}</div>}
          {view === undefined && cur?.sealReady === false && <div className="note wa small">{tr('봉인 키가 준비되지 않아 키를 만들 수 없습니다. SFC_WEB_SEAL_KEY를 확인하세요.')}</div>}
        </>
      )}
      {step === 2 && view && (
        <>
          <span>
            
            {tr('키')} <span className="mono">ed25519 · {shortFp(view.fingerprint)}</span>
          </span>
          {plan === 'present' ? (
            <div className="note ok small">{tr('이 공개키는 이미')} {name}{tr('의 로그인 수단으로 등록돼 있습니다.')}</div>
          ) : (
            plan && (
              <>
                <pre className="code small">
                  user: {name}
                  {plan.adds.map((a) => (
                    <span key={a.id}>
                      {'\n'}+ credentials: [key {a.id} {shortFp(a.fingerprint)}
                      {a.borrow ? ` · operations ${(view.borrowOperations ?? []).join(', ')}` : ''}]
                    </span>
                  ))}
                </pre>
                {plan.adds.some((a) => a.borrow) && <span className="small muted">{tr('두 번째 키는 빌리기 키입니다. 웹은 이 키로만 DNS·인증 기관 공급자 계정의 키를 빌려 씁니다. 등록하지 않으면 DNS 연결과 인증서 발급이 ‘빌리기 키 없음’으로 실패합니다.')}</span>}
                <span className="small muted">
                  
                  {tr('시스템 관리자 서명이 필요합니다. 내 키로 승인합니다. 다른 로그인 수단은 그대로 둡니다.')}{' '}
                  <button type="button" className="linkish" disabled={busy || reg.busy} onClick={() => void rotate()}>
                    
                    {tr('키 새로 만들기')}
                  </button>
                </span>
              </>
            )
          )}
          {casFailed(reg.op) && <div className="note wa small">{tr('그사이')} {name}  {tr('계정이 바뀌었습니다. 이전으로 돌아가 다시 진행하세요.')}</div>}
          <MutationError error={reg.error} />
          {reg.op && <OpPanel op={reg.op} onChange={reg.setOp} />}
        </>
      )}
      {step === 3 && (
        <>
          {!!scope?.revision && <span className="small muted mono">rev {scope.revision}</span>}
          <Field label={tr('허용 동작')} hint={tr('웹 앱이 쓰는 것만 · 자동 백업용')} error={badAction ? tr('동작 이름은 restart-task처럼 소문자·숫자·-로 씁니다') : undefined}>
            <input className="mono" value={actionsText} disabled={scopeM.busy || scopeM.op?.state === 'applied'} onChange={(e) => setActionsText(e.target.value)} />
          </Field>
          <label className="check">
            <input type="checkbox" checked={keyOnly} disabled={scopeM.busy || scopeM.op?.state === 'applied'} onChange={(e) => setKeyOnly(e.target.checked)} />
            <span>
              
              {tr('키로만 로그인 (keyOnly)')}
              <br />
              <span className="small muted">{tr('비밀번호·토큰으로는 로그인할 수 없습니다')}</span>
            </span>
          </label>
          {casFailed(scopeM.op) && <div className="note wa small">{tr('그사이 동작 범위가 바뀌었습니다. 이전으로 돌아갔다가 다시 진행하세요.')}</div>}
          <MutationError error={scopeM.error} />
          {scopeM.op && <OpPanel op={scopeM.op} onChange={scopeM.setOp} />}
        </>
      )}
      {step === 4 && check && (
        <>
          {check.ok ? (
            <div className={`note ${check.scopeOk ? 'ok' : 'wa'} small`}>
              <b>{check.scopeOk ? tr('로그인 · 범위 일치') : tr('로그인됨 · 범위 다름')}</b>
              <br />
              {check.scopeOk
                ? tr('{v}로 로그인했고 동작 범위가 맞습니다. 이제 자동 백업 폴더 위임을 할 수 있습니다.', { v: check.username ?? name })
                : tr('{v}로 로그인했지만 동작 범위가 정한 값과 다릅니다. 그사이 누가 바꿨는지 사용자 화면에서 확인하세요.', { v: check.username ?? name })}
              {check.systemAdmin && <><br />{tr('이 계정은 시스템 관리자입니다. 자동 작업 계정에는 관리자 권한을 주지 않는 것이 좋습니다.')}</>}
            </div>
          ) : (
            <div className="note er small">
              <b>{tr('로그인하지 못했습니다')}</b> ({check.error ?? tr('이유 없음')})
              <br />
              {check.error === 'automation-account-missing'
                ? tr('{name} 사용자가 없습니다. 사용자 화면에서 만든 뒤 다시 하세요.', { name: name })
                : tr('등록한 키가 꺼졌거나, 계정이 비활성이거나, 키가 아직 반영되지 않았을 수 있습니다. 잠시 뒤 다시 확인하세요.')}
            </div>
          )}
        </>
      )}
      {error !== undefined && (error instanceof ApiError && error.code === 'seal-unavailable' ? <div className="note er small">{tr('봉인 키가 준비되지 않아 키를 만들 수 없습니다. SFC_WEB_SEAL_KEY를 확인하고 웹 앱을 다시 시작하세요.')}</div> : error instanceof Error && !(error instanceof ApiError) ? <div className="note er small">{error.message}</div> : <MutationError error={error} />)}
    </Dialog>
  );
}
