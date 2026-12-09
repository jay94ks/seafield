// SPDX-License-Identifier: Apache-2.0

// 외부 도구용 비밀번호 카드 (캔버스 AccountDeleteCompat ④⑤⑥, #1356). 정하기·보기는 본인만, 관리자는 회수만.
// 비밀번호는 이 창의 메모리에만 있다: 저장·로그·URL 없음. 생성기 값은 응답에서 한 번만 받아 보여 준다.
import { useState } from 'react';
import { COMPAT_FEATURE, COMPAT_PASSWORDS_PATH, COMPAT_PURPOSES, MAX_COMPAT, compatPasswordError, expiryState, overlapping, type CompatSetResult } from '../api/compatPasswords';
import type { OwnCredentials, UserCredential } from '../api/types';
import { useSession } from '../auth/session';
import { EXPIRY, ExpiryCell, passwordRows, purposeText, RevokeDialog, scopeText, useClusterFeatureSet, useExpiry, type CompatRow } from './compatShared';
import { AdminTokens, MyTokens } from './CompatTokens';
import { AdminFederations } from './CompatFederations';
import { Dialog } from './Dialog';
import { Menu } from './Menu';
import { casFailed, MutationError, OpPanel, useMutation } from './OpPanel';
import { useToast } from './Toast';
import { Card, Field } from './ui';
import { tr } from '../i18n';
import { ApiError } from '../api/client';

type Row = CompatRow;

/** ④ 내 계정 › 외부 도구용 비밀번호 */
export function CompatCard({ own, onChange }: { own: OwnCredentials; onChange: () => void }) {
  const features = useClusterFeatureSet();
  const feature = features ? features.has(COMPAT_FEATURE) : undefined;
  const rows = passwordRows(own.credentials);
  const [dlg, setDlg] = useState<{ kind: 'set'; fixed?: Row } | { kind: 'revoke'; c: Row }>();
  const full = rows.length >= MAX_COMPAT;
  if (feature === false)
    return (
      <Card title={tr('외부 도구용 비밀번호')}>
        <span className="small muted">{tr('모든 노드를 올린 뒤 쓸 수 있습니다 (account-compat-credentials-v1).')}</span>
      </Card>
    );
  return (
    <Card
      title={tr('외부 도구용 비밀번호')}
      actions={
        <button type="button" className="btn" title={full ? tr('한 계정에 {max}개까지입니다. 같은 용도로 정하면 그 자리를 바꿉니다', { max: MAX_COMPAT }) : undefined} onClick={() => setDlg({ kind: 'set' })}>
          {tr('＋ 비밀번호 정하기…')}
        </button>
      }
    >
      {rows.length ? (
        <div className="table-wrap">
          <table className="tbl">
            <thead>
              <tr>
                <th>{tr('용도')}</th>
                <th>{tr('범위')}</th>
                <th>{tr('읽기만')}</th>
                <th>{tr('만료')}</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {rows.map((c) => {
                const expired = expiryState(c.expiresAt) === 'expired';
                return (
                  <tr key={c.id}>
                    <td className="mono">{purposeText(c.compat.purposes)}</td>
                    <td>{scopeText(c.compat)}</td>
                    <td>{c.compat.readOnly ? tr('읽기만') : '—'}</td>
                    <td>
                      <ExpiryCell at={c.expiresAt} />
                    </td>
                    <td>
                      <Menu
                        label={tr('{p} 비밀번호 작업', { p: purposeText(c.compat.purposes) })}
                        items={[
                          { label: tr('바꾸기…'), onSelect: () => setDlg({ kind: 'set', fixed: c }) },
                          ...(expired ? [] : [{ label: tr('회수…'), danger: true, onSelect: () => setDlg({ kind: 'revoke', c }) }]),
                        ]}
                      />
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      ) : (
        <span className="small muted">{tr('아직 없습니다.')}</span>
      )}
      <span className="small muted">
        {tr('docker login · S3 도구처럼 키 로그인을 못 하는 도구에 넣는 비밀번호입니다. 사용자 이름은 {username} 그대로입니다. 값은 정할 때 한 번만 보이고 다시 볼 수 없습니다. 클러스터 로그인에는 쓸 수 없습니다.', { username: own.username })}
      </span>
      <MyTokens own={own} features={features} onChange={onChange} />
      {dlg?.kind === 'set' && <SetDialog own={own} rows={rows} fixed={dlg.fixed} onClose={() => setDlg(undefined)} onDone={onChange} />}
      {dlg?.kind === 'revoke' && <RevokeDialog user={{ id: own.userId, username: own.username, rev: own.accountRevision }} c={dlg.c} mine onClose={() => setDlg(undefined)} onDone={onChange} />}
    </Card>
  );
}

/** ⑥ 관리자 · 사용자 상세: 비밀번호는 회수만, 토큰(⑧)은 만들기·회수, 외부 JWT 교환 규칙(⑨)은 만들기·키 관리·회수 */
export function CompatAdminSection({ user, rev, list, onDone }: { user: { id: string; username: string; enabled: boolean; systemAdmin: boolean }; rev: number; list: UserCredential[]; onDone: () => void }) {
  return (
    <>
      <PasswordsAdmin user={user} rev={rev} list={list} onDone={onDone} />
      <AdminTokens user={user} rev={rev} list={list} onDone={onDone} />
      <AdminFederations user={user} rev={rev} list={list} onDone={onDone} />
    </>
  );
}

function PasswordsAdmin({ user, rev, list, onDone }: { user: { id: string; username: string }; rev: number; list: UserCredential[]; onDone: () => void }) {
  const rows = passwordRows(list);
  const [revoking, setRevoking] = useState<Row>();
  if (!rows.length) return null;
  return (
    <>
      <b>{tr('외부 도구용 비밀번호')}</b>
      <div className="table-wrap">
        <table className="tbl">
          <thead>
            <tr>
              <th>{tr('용도')}</th>
              <th>{tr('범위')}</th>
              <th>{tr('만료')}</th>
              <th />
            </tr>
          </thead>
          <tbody>
            {rows.map((c) => (
              <tr key={c.id}>
                <td className="mono">{purposeText(c.compat.purposes)}</td>
                <td>
                  {scopeText(c.compat)}
                  {c.compat.readOnly ? ` · ${tr('읽기만')}` : ''}
                </td>
                <td>
                  <ExpiryCell at={c.expiresAt} />
                </td>
                <td>
                  <button type="button" className="btn sm danger" onClick={() => setRevoking(c)}>
                    {tr('회수…')}
                  </button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <span className="small muted">{tr('관리자는 회수만 합니다. 값을 정하거나 볼 수 없습니다.')}</span>
      {revoking && <RevokeDialog user={{ ...user, rev }} c={revoking} onClose={() => setRevoking(undefined)} onDone={onDone} />}
    </>
  );
}

/** ⑤ 정하기 · 바꾸기(용도 고정) · 생성기 한 번만 보기 */
function SetDialog({ own, rows, fixed, onClose, onDone }: { own: OwnCredentials; rows: Row[]; fixed?: Row; onClose: () => void; onDone: () => void }) {
  const session = useSession();
  const m = useMutation();
  const myTenants = session.tenants.map((t) => t.id);
  const [purposes, setPurposes] = useState<string[]>(fixed?.compat.purposes ?? ['registry']);
  const [cluster, setCluster] = useState(fixed?.compat.cluster ?? false);
  const [tenants, setTenants] = useState<string[]>(fixed?.compat.tenants ?? []);
  const [readOnly, setReadOnly] = useState(fixed?.compat.readOnly ?? false);
  const { expiry, setExpiry, date, setDate, expiresIn, dateBad } = useExpiry();
  const [mode, setMode] = useState<'type' | 'generate'>('generate');
  const [pw, setPw] = useState('');
  const [result, setResult] = useState<{ password?: string }>();
  const all = purposes.includes('*');
  const toggle = (p: string, on: boolean) => setPurposes(on ? [...purposes.filter((x) => x !== p), p] : purposes.filter((x) => x !== p));
  // 바꾸기도 자기 자리를 세어, 다른 것까지 걸치면(둘 이상) 데몬이 409 compat-overlap
  const over = overlapping(rows.map((r) => ({ id: r.id, purposes: r.compat.purposes })), purposes);
  const pwErr = mode === 'type' ? compatPasswordError(pw) : undefined;
  const pwText = pwErr === '6' ? tr('6자 이상') : pwErr === 'sfr' ? tr('sfr_로 시작할 수 없습니다') : pwErr === 'line' ? tr('한 줄로 적으세요') : undefined;
  const done = m.op?.state === 'applied';
  const blocked = !purposes.length || over.length > 1 || (mode === 'type' && (!pw || !!pwErr)) || dateBad || (!cluster && !myTenants.length);
  const send = async () => {
    let extra: CompatSetResult = {};
    const op = await m.run(
      COMPAT_PASSWORDS_PATH,
      {
        expected: own.accountRevision,
        purposes,
        ...(cluster ? { cluster: true } : tenants.length ? { tenants } : {}),
        ...(readOnly ? { readOnly: true } : {}),
        ...(expiresIn ? { expiresIn } : {}),
        ...(mode === 'generate' ? { generate: true } : { password: pw }),
      },
      'POST',
      (r) => (extra = r as CompatSetResult),
    );
    // 직접 넣은 값은 보낸 뒤 바로 메모리에서 지운다
    setPw('');
    if (op?.state === 'applied') {
      setResult({ password: extra.password });
      onDone();
    }
  };
  const overlap = m.error instanceof ApiError && m.error.code === 'compat-overlap';
  const same = m.error instanceof ApiError && m.error.code === 'compat-same-as-account';
  const stale = m.error instanceof ApiError && m.error.code === 'stale';
  const noTenant = m.error instanceof ApiError && m.error.code === 'no-tenant';
  if (done && result) return <OnceDialog purposes={purposes} username={own.username} password={result.password} onClose={onClose} />;
  return (
    <Dialog
      title={fixed ? tr('{p} 비밀번호 바꾸기', { p: purposeText(fixed.compat.purposes) }) : tr('외부 도구용 비밀번호 정하기')}
      width={560}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose}>
            {tr('취소')}
          </button>
          <button type="button" className="btn primary" disabled={m.busy || blocked} onClick={() => void send()}>
            {m.busy ? tr('보내는 중…') : fixed ? tr('바꾸기') : tr('정하기')}
          </button>
        </>
      }
    >
      <Field label={tr('용도')} group hint={fixed ? tr('바꾸기는 용도를 고정합니다') : undefined}>
        <span className="row" style={{ gap: 14, flexWrap: 'wrap' }}>
          {COMPAT_PURPOSES.map((p) => (
            <label key={p} className="check">
              <input type="checkbox" checked={purposes.includes(p)} disabled={!!fixed || all} onChange={(e) => toggle(p, e.target.checked)} /> <span className="mono">{p}</span>
              {p === 'registry' && <span className="muted small"> (docker login)</span>}
            </label>
          ))}
          <label className="check">
            <input type="checkbox" checked={all} disabled={!!fixed} onChange={(e) => setPurposes(e.target.checked ? ['*'] : ['registry'])} /> {tr('모든 용도')} <span className="mono">*</span>{' '}
            <span className="muted small">{tr('나중에 늘어나는 용도도 따라갑니다')}</span>
          </label>
        </span>
      </Field>
      {over.length === 1 && !fixed && <div className="note small">{tr('같은 용도의 비밀번호가 이미 있어 그것을 바꿉니다.')}</div>}
      {over.length > 1 && <div className="note wa small">{tr('고른 용도가 비밀번호 {n}개에 걸칩니다. 하나에만 걸치게 고르세요.', { n: over.length })}</div>}
      <Field label={tr('범위')} group>
        <span className="col" style={{ gap: 6 }}>
          <label className="check">
            <input type="radio" name="compat-scope" checked={!cluster} onChange={() => setCluster(false)} /> {tr('테넌트')}
          </label>
          {!cluster && (
            <span className="row" style={{ gap: 6, flexWrap: 'wrap', paddingLeft: 22 }}>
              {myTenants.length ? (
                myTenants.map((t) => (
                  <label key={t} className="check small">
                    <input type="checkbox" checked={tenants.includes(t)} onChange={(e) => setTenants(e.target.checked ? [...tenants, t] : tenants.filter((x) => x !== t))} /> <span className="mono">{t}</span>
                  </label>
                ))
              ) : (
                <span className="small muted">{tr('속한 테넌트가 없습니다')}</span>
              )}
              {myTenants.length > 0 && <span className="small muted">{tenants.length ? '' : tr('비우면 지금 속한 테넌트 모두')}</span>}
            </span>
          )}
          <label className="check" title={session.user.systemAdmin ? undefined : tr('시스템 관리자만')}>
            <input type="radio" name="compat-scope" checked={cluster} disabled={!session.user.systemAdmin} onChange={() => setCluster(true)} /> {tr('클러스터 (시스템 관리자만)')}
          </label>
        </span>
      </Field>
      <label className="check">
        <input type="checkbox" checked={readOnly} onChange={(e) => setReadOnly(e.target.checked)} /> {tr('읽기만')} <span className="muted small">{tr('pull · 내려받기만')}</span>
      </label>
      <div className="row" style={{ gap: 10, alignItems: 'flex-start' }}>
        <Field label={tr('만료')}>
          <select value={expiry} onChange={(e) => setExpiry(e.target.value)}>
            {EXPIRY.map((x) => (
              <option key={x.v} value={x.v}>
                {x.label}
              </option>
            ))}
          </select>
        </Field>
        {expiry === 'date' && (
          <Field label={tr('날짜')} error={date && dateBad ? tr('오늘 뒤의 날짜를 고르세요') : undefined}>
            <input type="date" value={date} onChange={(e) => setDate(e.target.value)} />
          </Field>
        )}
      </div>
      <Field label={tr('값')} group>
        <span className="col" style={{ gap: 6 }}>
          <label className="check">
            <input type="radio" name="compat-mode" checked={mode === 'generate'} onChange={() => (setMode('generate'), setPw(''))} /> {tr('생성기')} <span className="muted small">{tr('웹 데몬이 만들고 한 번만 보여 줍니다')}</span>
          </label>
          <label className="check">
            <input type="radio" name="compat-mode" checked={mode === 'type'} onChange={() => setMode('type')} /> {tr('직접 입력')}
          </label>
          {mode === 'type' && (
            <Field label={tr('비밀번호')} error={pwText}>
              <input type="password" value={pw} autoComplete="new-password" onChange={(e) => setPw(e.target.value)} />
            </Field>
          )}
        </span>
      </Field>
      <span className="small muted">{tr('같은 용도에 이미 비밀번호가 있으면 바뀝니다(바꾸기). 직접 입력은 6자 이상이고 계정 비밀번호와 달라야 합니다.')}</span>
      {overlap && <div className="note er small">{tr('고른 용도가 비밀번호 여러 개에 걸쳐 바꿀 곳을 정할 수 없습니다. 용도를 줄이세요.')}</div>}
      {same && <div className="note er small">{tr('계정 비밀번호와 같은 값은 쓸 수 없습니다.')}</div>}
      {noTenant && <div className="note er small">{tr('속한 테넌트가 없어 테넌트 범위로 정할 수 없습니다.')}</div>}
      {(stale || casFailed(m.op)) && <div className="note wa small">{tr('그사이 계정이 바뀌었습니다. 창을 닫고 다시 열어 주세요.')}</div>}
      {!overlap && !same && !stale && !noTenant && <MutationError error={m.error} />}
      {m.op && m.op.state !== 'applied' && <OpPanel op={m.op} onChange={m.setOp} />}
    </Dialog>
  );
}

function OnceDialog({ purposes, username, password, onClose }: { purposes: string[]; username: string; password?: string; onClose: () => void }) {
  const toast = useToast();
  const [shown, setShown] = useState(password);
  const close = () => (setShown(undefined), onClose());
  const copy = (v: string, what: string) => void navigator.clipboard?.writeText(v).then(() => toast(tr('{what}를 복사했습니다.', { what })), () => toast(tr('{what}를 복사하지 못했습니다.', { what }), 'er'));
  const login = `docker login <${tr('레지스트리 주소')}> -u ${username}`;
  return (
    <Dialog
      title={shown ? tr('{p} 비밀번호 · 한 번만 보기', { p: purposeText(purposes) }) : tr('{p} 비밀번호를 정했습니다', { p: purposeText(purposes) })}
      width={560}
      onClose={close}
      footer={
        <button type="button" className="btn primary" onClick={close}>
          {tr('닫기')}
        </button>
      }
    >
      {shown ? (
        <>
          <div className="row" style={{ gap: 8, alignItems: 'center' }}>
            <code className="mono" style={{ fontSize: 16, padding: '6px 10px', background: 'var(--surface-2)', borderRadius: 6, flex: 1, wordBreak: 'break-all' }}>{shown}</code>
            <button type="button" className="btn sm" onClick={() => copy(shown, tr('비밀번호'))}>
              {tr('복사')}
            </button>
          </div>
          <div className="note wa small">{tr('이 창을 닫으면 다시 볼 수 없습니다. 지금 도구에 넣거나 비밀번호 관리자에 저장하세요.')}</div>
        </>
      ) : (
        <span className="small">{tr('방금 넣은 비밀번호가 쓰입니다. 이 화면은 그 값을 저장하지 않습니다.')}</span>
      )}
      {(purposes.includes('registry') || purposes.includes('*')) && (
        <div className="row" style={{ gap: 8, alignItems: 'center' }}>
          <code className="mono small" style={{ flex: 1 }}>{login}</code>
          <button type="button" className="btn sm" onClick={() => copy(login, tr('명령'))}>
            {tr('복사')}
          </button>
        </div>
      )}
    </Dialog>
  );
}
