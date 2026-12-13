// SPDX-License-Identifier: Apache-2.0

// 외부 도구용 토큰 (캔버스 AccountDeleteCompat ⑧, 호환 토큰 T1 bearer · T2 pair).
// 내 계정: ④ 카드 안 비밀번호 표 아래. 사용자 상세(관리자): 켜진 계정에 만들기 · 회수.
// 토큰 원문(sfr_…)은 만들기 응답에서 한 번만 받아 이 창의 메모리에만 둔다: 저장·로그·URL 없음.
import { useState } from 'react';
import { COMPAT_PURPOSES } from '../api/compatPasswords';
import { COMPAT_PAIR_FEATURE, COMPAT_TOKEN_FEATURE, PAIR_FORMAT, MY_COMPAT_TOKENS_PATH, compatTokenBody, tokenLabelError, userCompatTokensPath, type CompatTokenResult, type TokenFormat } from '../api/compatTokens';
import { ApiError } from '../api/client';
import { tenantList } from '../api/endpoints';
import type { OwnCredentials, UserCredential } from '../api/types';
import { useSession } from '../auth/session';
import { usePoll } from '../lib/usePoll';
import { EXPIRY, ExpiryCell, compatName, purposeText, RevokeDialog, scopeText, tokenRows, useClusterFeatureSet, useExpiry, type CompatRow } from './compatShared';
import { Dialog } from './Dialog';
import { Menu } from './Menu';
import { casFailed, MutationError, OpPanel, useMutation } from './OpPanel';
import { useToast } from './Toast';
import { Badge, Field } from './ui';
import { tr } from '../i18n';
import { kindsLive } from '../lib/liveTopics';

const NOT_READY = tr('모든 노드를 올린 뒤 쓸 수 있습니다');
const FORMAT_TEXT: Record<TokenFormat, string> = { bearer: 'bearer', pair: 'pair' };

/** 만들 대상: 본인이면 forOther false */
interface Target {
  id: string;
  username: string;
  rev: number;
  forOther: boolean;
  /** 대상이 시스템 관리자인지(클러스터 범위는 이때만) */
  systemAdmin: boolean;
}

/** 꺼진 까닭. refresh-reused는 도난 의심이라 빨갛게 */
function DisabledCell({ t }: { t: NonNullable<CompatRow['compat']['token']> }) {
  const at = t.disabledAt ? new Date(t.disabledAt).toLocaleString('sv-SE').slice(0, 16) : undefined;
  if (t.disabledReason === 'refresh-reused')
    return (
      <Badge tone="er" title={tr('이미 쓴 refresh 토큰이 다시 쓰여 도난이 의심되어 꺼졌습니다. 회수한 뒤 새로 만드세요.')}>
        {tr('도난 의심으로 꺼짐')}
        {at ? ` · ${at}` : ''}
      </Badge>
    );
  return (
    <Badge tone="wa" title={t.disabledReason}>
      {tr('사용 중지')}
      {at ? ` · ${at}` : ''}
    </Badge>
  );
}

function TokenTable({ rows, admin, onRevoke }: { rows: CompatRow[]; admin?: boolean; onRevoke: (c: CompatRow) => void }) {
  const pair = rows.some((c) => c.compat.token?.format === 'pair');
  return (
    <div className="table-wrap">
      <table className="tbl">
        <thead>
          <tr>
            <th>{tr('이름표')}</th>
            <th>{tr('형식')}</th>
            <th>{tr('용도')}</th>
            <th>{tr('범위')}</th>
            {!admin && <th>{tr('읽기만')}</th>}
            <th>{tr('만료')}</th>
            {pair && <th>{tr('refresh 만료')}</th>}
            <th>{tr('사용 중지')}</th>
            <th />
          </tr>
        </thead>
        <tbody>
          {rows.map((c) => (
            <tr key={c.id}>
              <td>{c.label || <span className="muted mono">{c.id}</span>}</td>
              <td className="mono">{FORMAT_TEXT[c.compat.token!.format]}</td>
              <td className="mono">{purposeText(c.compat.purposes)}</td>
              <td>
                {scopeText(c.compat)}
                {admin && c.compat.readOnly ? ` · ${tr('읽기만')}` : ''}
              </td>
              {!admin && <td>{c.compat.readOnly ? tr('읽기만') : '—'}</td>}
              <td>
                <ExpiryCell at={c.expiresAt} />
              </td>
              {pair && <td>{c.compat.token!.format === 'pair' ? <ExpiryCell at={c.compat.token!.refreshExpiresAt} /> : '—'}</td>}
              <td>{c.enabled ? '—' : <DisabledCell t={c.compat.token!} />}</td>
              <td>
                {admin ? (
                  <button type="button" className="btn sm danger" onClick={() => onRevoke(c)}>
                    {tr('회수…')}
                  </button>
                ) : (
                  <Menu label={tr('{p} 토큰 작업', { p: compatName(c) })} items={[{ label: tr('회수…'), danger: true, onSelect: () => onRevoke(c) }]} />
                )}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

/** ④ 카드 안: 내 외부 도구용 토큰 */
export function MyTokens({ own, features, onChange }: { own: OwnCredentials; features?: Set<string>; onChange: () => void }) {
  const session = useSession();
  const rows = tokenRows(own.credentials);
  const [dlg, setDlg] = useState<{ kind: 'new' } | { kind: 'revoke'; c: CompatRow }>();
  const ready = features ? features.has(COMPAT_TOKEN_FEATURE) : true;
  const pairReady = features ? features.has(COMPAT_PAIR_FEATURE) : true;
  if (!ready && !rows.length) return null;
  const target: Target = { id: own.userId, username: own.username, rev: own.accountRevision, forOther: false, systemAdmin: session.user.systemAdmin };
  return (
    <>
      <div className="row between" style={{ marginTop: 8 }}>
        <b>{tr('외부 도구용 토큰')}</b>
        <button type="button" className="btn sm" disabled={!ready} title={ready ? undefined : NOT_READY} onClick={() => setDlg({ kind: 'new' })}>
          {tr('＋ 토큰 만들기…')}
        </button>
      </div>
      {rows.length ? <TokenTable rows={rows} onRevoke={(c) => setDlg({ kind: 'revoke', c })} /> : <span className="small muted">{tr('아직 없습니다.')}</span>}
      <span className="small muted">{tr('CI · 동기화 도구처럼 비밀번호 대신 토큰을 넣는 도구용입니다. 값은 만들 때 한 번만 보이고 다시 볼 수 없습니다.')}</span>
      {dlg?.kind === 'new' && <CreateDialog target={target} pairReady={pairReady} tenants={session.tenants.map((t) => t.id)} onClose={() => setDlg(undefined)} onDone={onChange} />}
      {dlg?.kind === 'revoke' && <RevokeDialog user={target} c={dlg.c} mine onClose={() => setDlg(undefined)} onDone={onChange} />}
    </>
  );
}

/** 사용자 상세(관리자): 토큰 목록 · 만들기 · 회수 */
export function AdminTokens({ user, rev, list, onDone }: { user: { id: string; username: string; enabled: boolean; systemAdmin: boolean }; rev: number; list: UserCredential[]; onDone: () => void }) {
  const features = useClusterFeatureSet();
  const rows = tokenRows(list);
  const [dlg, setDlg] = useState<{ kind: 'new' } | { kind: 'revoke'; c: CompatRow }>();
  const ready = features ? features.has(COMPAT_TOKEN_FEATURE) : true;
  const pairReady = features ? features.has(COMPAT_PAIR_FEATURE) : true;
  const tq = usePoll((s) => (dlg?.kind === 'new' ? tenantList(s) : Promise.resolve(undefined)), [dlg?.kind], 0, kindsLive('tenant'));
  if (!ready && !rows.length) return null;
  const why = !ready ? NOT_READY : !user.enabled ? tr('꺼진 계정에는 만들 수 없습니다') : undefined;
  const target: Target = { id: user.id, username: user.username, rev, forOther: true, systemAdmin: user.systemAdmin };
  return (
    <>
      <div className="row between">
        <b>{tr('외부 도구용 토큰')}</b>
        <button type="button" className="btn sm" disabled={!!why} title={why} onClick={() => setDlg({ kind: 'new' })}>
          {tr('＋ 토큰 만들기…')}
        </button>
      </div>
      {rows.length ? <TokenTable rows={rows} admin onRevoke={(c) => setDlg({ kind: 'revoke', c })} /> : <span className="small muted">{tr('아직 없습니다.')}</span>}
      <span className="small muted">{tr('관리자는 켜진 계정에 토큰을 만들 수 있습니다(값은 그때 한 번만 보임). 범위는 꼭 골라야 하며, 클러스터 범위는 대상이 시스템 관리자일 때만입니다.')}</span>
      {dlg?.kind === 'new' && (
        <CreateDialog target={target} pairReady={pairReady} tenants={tq.data?.map((t) => t.id)} onClose={() => setDlg(undefined)} onDone={onDone} />
      )}
      {dlg?.kind === 'revoke' && <RevokeDialog user={target} c={dlg.c} onClose={() => setDlg(undefined)} onDone={onDone} />}
    </>
  );
}

function CreateDialog({ target, pairReady, tenants: options, onClose, onDone }: { target: Target; pairReady: boolean; tenants?: string[]; onClose: () => void; onDone: () => void }) {
  const m = useMutation();
  const [label, setLabel] = useState('');
  const [format, setFormat] = useState<TokenFormat>('bearer');
  const [purposes, setPurposes] = useState<string[]>(['registry']);
  const [cluster, setCluster] = useState(false);
  const [tenants, setTenants] = useState<string[]>([]);
  const [readOnly, setReadOnly] = useState(false);
  const exp = useExpiry(String(90 * 86400));
  const [result, setResult] = useState<{ token?: string; label: string; format: TokenFormat }>();
  const all = purposes.includes('*');
  const toggle = (p: string, on: boolean) => setPurposes(on ? [...purposes.filter((x) => x !== p), p] : purposes.filter((x) => x !== p));
  const labelErr = tokenLabelError(label);
  const body = compatTokenBody({ expected: target.rev, purposes, tenants, cluster, readOnly, expiresIn: exp.expiresIn, label, format, forOther: target.forOther });
  const noScope = target.forOther && !cluster && !tenants.length;
  const blocked = !body || !!labelErr || exp.dateBad || (!target.forOther && !cluster && !(options ?? []).length);
  const send = async () => {
    if (!body) return;
    let extra: CompatTokenResult = {};
    const op = await m.run(target.forOther ? userCompatTokensPath(target.id) : MY_COMPAT_TOKENS_PATH, { ...body }, 'POST', (r) => (extra = r as CompatTokenResult));
    if (op?.state === 'applied') {
      setResult({ token: extra.token, label: label.trim() || purposeText(purposes), format });
      onDone();
    }
  };
  const code = m.error instanceof ApiError ? m.error.code : undefined;
  if (m.op?.state === 'applied' && result) return <TokenOnceDialog {...result} username={target.username} onClose={onClose} />;
  return (
    <Dialog
      title={target.forOther ? tr('{username} · 외부 도구용 토큰 만들기', { username: target.username }) : tr('외부 도구용 토큰 만들기')}
      width={560}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose}>
            {tr('취소')}
          </button>
          <button type="button" className="btn primary" disabled={m.busy || blocked} onClick={() => void send()}>
            {m.busy ? tr('보내는 중…') : tr('만들기')}
          </button>
        </>
      }
    >
      <Field label={tr('이름표')} error={labelErr === 'long' ? tr('64자 이하로 적으세요') : labelErr === 'line' ? tr('한 줄로 적으세요') : undefined} hint={tr('어느 도구에 넣었는지 알아보는 이름 (예: ci-push)')}>
        <input value={label} maxLength={80} onChange={(e) => setLabel(e.target.value)} />
      </Field>
      <Field label={tr('형식')} group>
        <span className="col" style={{ gap: 6 }}>
          <label className="check">
            <input type="radio" name="token-format" checked={format === 'bearer'} onChange={() => setFormat('bearer')} /> <span className="mono">bearer</span> <span className="muted small">{tr('그대로 쓰는 토큰 (기본)')}</span>
          </label>
          {/* pair(T2)는 sfcd #1468과 web-api 69의 format "pair"가 들어온 뒤 켠다 */}
          {PAIR_FORMAT && (
            <>
          <label className="check" title={pairReady ? undefined : tr('모든 노드를 올린 뒤 고를 수 있습니다')}>
            <input type="radio" name="token-format" checked={format === 'pair'} disabled={!pairReady} onChange={() => setFormat('pair')} /> <span className="mono">pair</span>{' '}
            <span className="muted small">{tr('원문은 refresh 토큰, 쓰는 쪽이 /token에서 access JWT를 받음')}</span>
          </label>
          <span className="small muted">{pairReady ? tr('갱신할 때마다 도구가 다음 refresh를 새로 만들어 씁니다.') : tr('pair는 모든 노드를 올린 뒤 고를 수 있습니다.')}</span>
            </>
          )}
        </span>
      </Field>
      <Field label={tr('용도')} group>
        <span className="row" style={{ gap: 14, flexWrap: 'wrap' }}>
          {COMPAT_PURPOSES.map((p) => (
            <label key={p} className="check">
              <input type="checkbox" checked={purposes.includes(p)} disabled={all} onChange={(e) => toggle(p, e.target.checked)} /> <span className="mono">{p}</span>
            </label>
          ))}
          <label className="check">
            <input type="checkbox" checked={all} onChange={(e) => setPurposes(e.target.checked ? ['*'] : ['registry'])} /> {tr('모든 용도')} <span className="mono">*</span>
          </label>
        </span>
      </Field>
      <Field label={tr('범위')} group error={noScope ? tr('범위를 고르세요') : undefined}>
        <span className="col" style={{ gap: 6 }}>
          <label className="check">
            <input type="radio" name="token-scope" checked={!cluster} onChange={() => setCluster(false)} /> {tr('테넌트')}
          </label>
          {!cluster && (
            <span className="row" style={{ gap: 6, flexWrap: 'wrap', paddingLeft: 22 }}>
              {options === undefined ? (
                <span className="small muted">{tr('테넌트 목록을 읽는 중…')}</span>
              ) : options.length ? (
                options.map((t) => (
                  <label key={t} className="check small">
                    <input type="checkbox" checked={tenants.includes(t)} onChange={(e) => setTenants(e.target.checked ? [...tenants, t] : tenants.filter((x) => x !== t))} /> <span className="mono">{t}</span>
                  </label>
                ))
              ) : (
                <span className="small muted">{tr('속한 테넌트가 없습니다')}</span>
              )}
              {!target.forOther && !!options?.length && !tenants.length && <span className="small muted">{tr('비우면 내가 속한 테넌트 모두')}</span>}
            </span>
          )}
          <label className="check" title={target.systemAdmin ? undefined : target.forOther ? tr('대상이 시스템 관리자일 때만') : tr('시스템 관리자만')}>
            <input type="radio" name="token-scope" checked={cluster} disabled={!target.systemAdmin} onChange={() => setCluster(true)} /> {target.forOther ? tr('클러스터 (대상이 시스템 관리자일 때만)') : tr('클러스터 (시스템 관리자만)')}
          </label>
        </span>
      </Field>
      <label className="check">
        <input type="checkbox" checked={readOnly} onChange={(e) => setReadOnly(e.target.checked)} /> {tr('읽기만')} <span className="muted small">{tr('pull · 내려받기만')}</span>
      </label>
      <div className="row" style={{ gap: 10, alignItems: 'flex-start' }}>
        <Field label={tr('만료')}>
          <select value={exp.expiry} onChange={(e) => exp.setExpiry(e.target.value)}>
            {EXPIRY.map((x) => (
              <option key={x.v} value={x.v}>
                {x.label}
              </option>
            ))}
          </select>
        </Field>
        {exp.expiry === 'date' && (
          <Field label={tr('날짜')} error={exp.date && exp.dateBad ? tr('오늘 뒤의 날짜를 고르세요') : undefined}>
            <input type="date" value={exp.date} onChange={(e) => exp.setDate(e.target.value)} />
          </Field>
        )}
      </div>
      {code === 'no-tenant' && <div className="note er small">{tr('속한 테넌트가 없어 테넌트 범위로 만들 수 없습니다.')}</div>}
      {(code === 'stale' || casFailed(m.op)) && <div className="note wa small">{tr('그사이 계정이 바뀌었습니다. 창을 닫고 다시 열어 주세요.')}</div>}
      {code !== 'no-tenant' && code !== 'stale' && <MutationError error={m.error} />}
      {m.op && m.op.state !== 'applied' && <OpPanel op={m.op} onChange={m.setOp} />}
    </Dialog>
  );
}

function TokenOnceDialog({ token, label, format, username, onClose }: { token?: string; label: string; format: TokenFormat; username: string; onClose: () => void }) {
  const toast = useToast();
  const [shown, setShown] = useState(token);
  const close = () => (setShown(undefined), onClose());
  const copy = (v: string, what: string) => void navigator.clipboard?.writeText(v).then(() => toast(tr('{what}를 복사했습니다.', { what })), () => toast(tr('{what}를 복사하지 못했습니다.', { what }), 'er'));
  const reg = `<${tr('레지스트리 주소')}>`;
  const example =
    format === 'pair'
      ? `POST https://${reg}/token\ngrant_type=refresh_token&refresh_token=$TOKEN\n&sfc_new_refresh_sha256=sha256($NEXT)&service=${reg}`
      : `echo $TOKEN | docker login ${reg} -u ${username} --password-stdin`;
  return (
    <Dialog
      title={format === 'pair' ? tr('{label} 토큰 (pair) · 한 번만 보기', { label }) : tr('{label} 토큰 · 한 번만 보기', { label })}
      width={560}
      onClose={close}
      footer={
        <button type="button" className="btn primary" onClick={close}>
          {tr('닫기')}
        </button>
      }
    >
      {shown ? (
        <div className="row" style={{ gap: 8, alignItems: 'center' }}>
          <code className="mono" style={{ fontSize: 14, padding: '6px 10px', background: 'var(--surface-2)', borderRadius: 6, flex: 1, wordBreak: 'break-all' }}>{shown}</code>
          <button type="button" className="btn sm" onClick={() => copy(shown, tr('토큰'))}>
            {tr('복사')}
          </button>
        </div>
      ) : (
        <span className="small">{tr('토큰을 만들었지만 원문을 받지 못했습니다. 회수한 뒤 다시 만드세요.')}</span>
      )}
      {format === 'pair' && <div className="note small">{tr('이것은 첫 refresh 토큰입니다. 갱신할 때마다 도구가 다음 refresh 원문($NEXT)을 직접 만들어 그 sha256을 함께 보내고, 성공하면 $NEXT가 다음 refresh가 됩니다.')}</div>}
      <div className="note wa small">{tr('이 창을 닫으면 다시 볼 수 없습니다.')}</div>
      <b className="small">{format === 'pair' ? tr('pair 사용 예 (access JWT 받기)') : tr('bearer 사용 예')}</b>
      <div className="row" style={{ gap: 8, alignItems: 'flex-start' }}>
        <code className="mono small" style={{ flex: 1, whiteSpace: 'pre-wrap' }}>
          {example}
          {format === 'pair' && `\n→ access_token (${tr('수명 = 접근 수명')}) · ${tr('성공하면 $NEXT가 다음 refresh')}`}
        </code>
        <button type="button" className="btn sm" onClick={() => copy(example, tr('명령'))}>
          {tr('복사')}
        </button>
      </div>
    </Dialog>
  );
}
