// SPDX-License-Identifier: Apache-2.0

// 외부 JWT 교환 규칙 (compat-federation, sfcd #1474, web-api 70, 캔버스 AccountDeleteCompat ⑨).
// 내 계정: 외부 도구용 비밀번호·토큰 카드 아래 별도 카드. 사용자 상세(관리자): 아무 계정에 만들기 · 키 관리 · 회수.
// 교환 자체는 화면이 아니라 CI가 docker login으로 한다. 규칙 고치기는 없다: 회수한 뒤 새로 만든다.
import { useState } from 'react';
import { COMPAT_PURPOSES } from '../api/compatPasswords';
import { claimOf, claimText, ruleIdError, claimsError, FEDERATION_ALGS, FEDERATION_FEATURE, federationBody, federationKeysPath, jwkError, MAX_CLAIMS, MAX_FEDERATIONS, MY_FEDERATIONS_PATH, needsKid, readJwk, userFederationsPath, type JwkSummary } from '../api/compatFederations';
import { tokenLabelError } from '../api/compatTokens';
import { ApiError } from '../api/client';
import { tenantList } from '../api/endpoints';
import type { OwnCredentials, UserCredential } from '../api/types';
import { useSession } from '../auth/session';
import { usePoll } from '../lib/usePoll';
import { EXPIRY, ExpiryCell, compatName, federationRows, purposeText, RevokeDialog, scopeText, useClusterFeatureSet, useExpiry, type FederationRow } from './compatShared';
import { Dialog } from './Dialog';
import { Menu } from './Menu';
import { casFailed, MutationError, OpPanel, useMutation } from './OpPanel';
import { useToast } from './Toast';
import { Card, Field } from './ui';
import { tr } from '../i18n';
import { kindsLive } from '../lib/liveTopics';

const NOT_READY = tr('모든 노드를 올린 뒤 쓸 수 있습니다');
const LIFE = [0, 300, 900, 1800, 3600, 6 * 3600, 86400];
/** 최대 수명 글: 0 = 클러스터 access 수명 */
export const lifeText = (s: number) => (!s ? tr('기본') : s % 3600 === 0 ? tr('{n}시간', { n: s / 3600 }) : tr('{n}분', { n: Math.round(s / 60) }));

interface Target {
  id: string;
  username: string;
  rev: number;
  forOther: boolean;
  systemAdmin: boolean;
}

function FederationTable({ rows, onKeys, onRevoke }: { rows: FederationRow[]; onKeys: (c: FederationRow) => void; onRevoke: (c: FederationRow) => void }) {
  return (
    <div className="table-wrap">
      <table className="tbl">
        <thead>
          <tr>
            <th>{tr('이름')}</th>
            <th>{tr('발급자 · 대상')}</th>
            <th>{tr('claim 규칙')}</th>
            <th>{tr('용도 · 범위')}</th>
            <th>{tr('키')}</th>
            <th>{tr('최대 수명')}</th>
            <th />
          </tr>
        </thead>
        <tbody>
          {rows.map((c) => {
            const f = c.compat.federation;
            return (
              <tr key={c.id} style={c.enabled ? undefined : { opacity: 0.6 }}>
                <td>
                  {c.label || <span className="muted mono">{c.id}</span>}
                  {!c.enabled && <div className="small muted">{tr('사용 중지')}</div>}
                </td>
                <td>
                  <div className="mono small">{f.issuer.replace(/^https:\/\//, '')}</div>
                  <div className="muted small">
                    aud <span className="mono">{f.audience}</span>
                  </div>
                </td>
                <td className="mono small" style={{ whiteSpace: 'normal', wordBreak: 'break-all', maxWidth: 360 }}>
                  {f.claims.map((x) => (
                    <div key={x.name}>{claimText(x)}</div>
                  ))}
                </td>
                <td>
                  <div className="mono small">
                    {purposeText(c.compat.purposes)}
                    {c.compat.readOnly ? ` · ${tr('읽기만')}` : ''}
                  </div>
                  <div className="small">{scopeText(c.compat)}</div>
                  {c.expiresAt && (
                    <div className="small">
                      <ExpiryCell at={c.expiresAt} />
                    </div>
                  )}
                </td>
                <td>{tr('{n}개', { n: f.keys.length })}</td>
                <td>{lifeText(f.maxAccessSeconds)}</td>
                <td>
                  <Menu
                    label={tr('{p} 규칙 작업', { p: compatName(c) })}
                    items={[
                      { label: tr('키 관리…'), onSelect: () => onKeys(c) },
                      { label: tr('회수…'), danger: true, onSelect: () => onRevoke(c) },
                    ]}
                  />
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}

type Dlg = { kind: 'new' } | { kind: 'keys'; c: FederationRow } | { kind: 'revoke'; c: FederationRow };

function useFederationBody({ target, rows, ready, tenants, onChange, admin }: { target: Target; rows: FederationRow[]; ready: boolean; tenants?: string[]; onChange: () => void; admin?: boolean }) {
  const [dlg, setDlg] = useState<Dlg>();
  const full = rows.length >= MAX_FEDERATIONS;
  const why = !ready ? NOT_READY : full ? tr('계정당 {max}개까지입니다. 쓰지 않는 규칙을 회수한 뒤 만드세요', { max: MAX_FEDERATIONS }) : undefined;
  const button = (
    <button type="button" className={admin ? 'btn sm' : 'btn'} disabled={!!why} title={why} onClick={() => setDlg({ kind: 'new' })}>
      {tr('＋ 규칙 만들기…')}
    </button>
  );
  const keysOf = dlg?.kind === 'keys' ? rows.find((r) => r.id === dlg.c.id) : undefined;
  return {
    button,
    body: (
      <>
        {rows.length ? <FederationTable rows={rows} onKeys={(c) => setDlg({ kind: 'keys', c })} onRevoke={(c) => setDlg({ kind: 'revoke', c })} /> : <span className="small muted">{tr('아직 없습니다.')}</span>}
        <span className="small muted">{tr('CI 같은 바깥 발급자의 JWT를 이 계정의 짧은 access 토큰으로 바꿉니다. 계정 권한과 규칙의 용도·범위가 겹치는 만큼만 갖습니다. 공개키는 미리 등록하며, 클러스터는 키를 가져오지 않습니다. 계정당 {max}개.', { max: MAX_FEDERATIONS })}</span>
        <code className="mono small">{`echo $OIDC_TOKEN | docker login <${tr('레지스트리 주소')}> -u ${target.username} --password-stdin`}</code>
        {dlg?.kind === 'new' && <CreateDialog target={target} tenants={tenants} onClose={() => setDlg(undefined)} onDone={onChange} />}
        {dlg?.kind === 'keys' && keysOf && <KeysDialog target={target} c={keysOf} onClose={() => setDlg(undefined)} onDone={onChange} />}
        {dlg?.kind === 'revoke' && <RevokeDialog user={target} c={dlg.c} mine={!target.forOther} onClose={() => setDlg(undefined)} onDone={onChange} />}
      </>
    ),
  };
}

/** 내 계정: 외부 도구용 비밀번호·토큰 카드 아래 별도 카드 */
export function FederationCard({ own, onChange }: { own: OwnCredentials; onChange: () => void }) {
  const session = useSession();
  const features = useClusterFeatureSet();
  const ready = features ? features.has(FEDERATION_FEATURE) : true;
  const rows = federationRows(own.credentials);
  const target: Target = { id: own.userId, username: own.username, rev: own.accountRevision, forOther: false, systemAdmin: session.user.systemAdmin };
  const { button, body } = useFederationBody({ target, rows, ready, tenants: session.tenants.map((t) => t.id), onChange });
  if (!ready && !rows.length)
    return (
      <Card title={tr('외부 JWT 교환 규칙')}>
        <span className="small muted">{tr('모든 노드를 올린 뒤 쓸 수 있습니다 ({feature}).', { feature: FEDERATION_FEATURE })}</span>
      </Card>
    );
  return (
    <Card title={tr('외부 JWT 교환 규칙')} actions={button}>
      {body}
    </Card>
  );
}

/** 사용자 상세(관리자): 아무 계정에 만들기 · 키 관리 · 회수 */
export function AdminFederations({ user, rev, list, onDone }: { user: { id: string; username: string; enabled: boolean; systemAdmin: boolean }; rev: number; list: UserCredential[]; onDone: () => void }) {
  const features = useClusterFeatureSet();
  const ready = features ? features.has(FEDERATION_FEATURE) : true;
  const rows = federationRows(list);
  const tq = usePoll((s) => tenantList(s), [], 0, kindsLive('tenant'));
  const target: Target = { id: user.id, username: user.username, rev, forOther: true, systemAdmin: user.systemAdmin };
  const { button, body } = useFederationBody({ target, rows, ready: ready && user.enabled, tenants: tq.data?.map((t) => t.id), onChange: onDone, admin: true });
  if (!ready && !rows.length) return null;
  return (
    <>
      <div className="row between">
        <b>{tr('외부 JWT 교환 규칙')}</b>
        <span title={ready && !user.enabled ? tr('꺼진 계정에는 만들 수 없습니다') : undefined}>{button}</span>
      </div>
      {body}
    </>
  );
}

const jwkErrorText = (e: ReturnType<typeof jwkError>) =>
  e === 'unreadable'
    ? tr('JWK 또는 JWKS(JSON)로 읽을 수 없습니다')
    : e === 'private'
      ? tr('비밀 키 부분(d·p·q 등)이 들어 있습니다. 공개키만 붙여 넣으세요')
    : e === 'set-kid'
      ? tr('JWKS는 키마다 kid가 있어 kid 칸을 쓰지 않습니다')
      : e === 'need-kid'
        ? tr('kid가 없는 키가 있습니다')
        : e === 'many'
          ? tr('키는 규칙당 8개까지입니다')
          : e === 'dup'
            ? tr('kid가 겹칩니다')
            : e === 'alg'
              ? tr('허용 알고리즘은 {list}입니다', { list: FEDERATION_ALGS.join(' · ') })
              : undefined;

/** 공개키 칸: 붙여 넣기 또는 파일. kid 칸은 하나짜리 JWK에 kid가 없을 때만 */
function KeyField({ text, setText, kid, setKid, have }: { text: string; setText: (v: string) => void; kid: string; setKid: (v: string) => void; have?: string[] }) {
  const j: JwkSummary | undefined = text.trim() ? readJwk(text) : undefined;
  const err = text.trim() ? jwkError(j, kid, have) : undefined;
  const pick = (f?: File) => void f?.text().then(setText);
  return (
    <>
      <Field label={tr('공개키')} error={err && err !== 'need-kid' ? jwkErrorText(err) : err === 'need-kid' && j?.set ? jwkErrorText(err) : undefined} hint={tr('공개키 JWK 하나 또는 JWKS 문서를 붙여 넣거나 파일을 고르세요. JWKS는 키마다 kid가 있어야 합니다.')}>
        <textarea className="mono" rows={4} value={text} spellCheck={false} placeholder='{"kty":"RSA","kid":"…","n":"…","e":"AQAB"}' onChange={(e) => setText(e.target.value)} />
      </Field>
      <span className="row" style={{ gap: 8 }}>
        <label className="btn sm">
          {tr('파일 고르기…')}
          <input type="file" accept=".json,.jwk,.jwks,application/json" style={{ display: 'none' }} onChange={(e) => pick(e.target.files?.[0])} />
        </label>
        {j && !err && <span className="small muted">{j.set ? tr('JWKS · 키 {n}개', { n: j.keys.length }) : tr('JWK 하나')}</span>}
      </span>
      {needsKid(j) && (
        <Field label="kid" error={err === 'need-kid' ? tr('이 JWK에는 kid가 없어 직접 적어야 합니다') : undefined}>
          <input className="mono" value={kid} onChange={(e) => setKid(e.target.value)} />
        </Field>
      )}
    </>
  );
}

const claimErrorText = (e: ReturnType<typeof claimsError>) =>
  e === 'no-sub'
    ? tr('sub 규칙은 꼭 있어야 합니다')
    : e === 'empty'
      ? tr('이름과 값을 모두 적으세요')
      : e === 'dup'
        ? tr('같은 claim 이름이 두 번 있습니다')
        : e === 'many'
          ? tr('claim 규칙은 {max}개까지입니다', { max: MAX_CLAIMS })
          : e === 'sub-prefix'
            ? tr('sub 접두가 너무 넓습니다(예: repo:*). 저장소나 프로젝트까지 적으세요')
            : undefined;

function CreateDialog({ target, tenants: options, onClose, onDone }: { target: Target; tenants?: string[]; onClose: () => void; onDone: () => void }) {
  const m = useMutation();
  const [label, setLabel] = useState('');
  const [name, setName] = useState('');
  const [issuer, setIssuer] = useState('');
  const [audience, setAudience] = useState('');
  const [claims, setClaims] = useState<{ name: string; text: string }[]>([{ name: 'sub', text: '' }]);
  const [keys, setKeys] = useState('');
  const [kid, setKid] = useState('');
  const [purposes, setPurposes] = useState<string[]>(['registry']);
  const [cluster, setCluster] = useState(false);
  const [tenants, setTenants] = useState<string[]>([]);
  const [readOnly, setReadOnly] = useState(false);
  const [life, setLife] = useState(0);
  const exp = useExpiry();
  const toast = useToast();
  const all = purposes.includes('*');
  const toggle = (p: string, on: boolean) => setPurposes(on ? [...purposes.filter((x) => x !== p), p] : purposes.filter((x) => x !== p));
  const parsed = claims.map((c) => claimOf(c.name, c.text));
  const claimErr = claimsError(parsed);
  const labelErr = tokenLabelError(label);
  const body = federationBody({ expected: target.rev, purposes, tenants, cluster, readOnly, expiresIn: exp.expiresIn, label, name, issuer, audience, claims: parsed, keys, kid, maxAccessSeconds: life, forOther: target.forOther });
  const noScope = target.forOther && !cluster && !tenants.length;
  const blocked = !body || !!labelErr || exp.dateBad;
  const send = async () => {
    if (!body) return;
    const op = await m.run(target.forOther ? userFederationsPath(target.id) : MY_FEDERATIONS_PATH, { ...body }, 'POST');
    if (op?.state === 'applied') {
      toast(tr('{p} 규칙을 만들었습니다', { p: label.trim() || issuer.trim() }));
      onDone();
      onClose();
    }
  };
  const code = m.error instanceof ApiError ? m.error.code : undefined;
  const setClaim = (i: number, v: Partial<{ name: string; text: string }>) => setClaims(claims.map((c, j) => (j === i ? { ...c, ...v } : c)));
  return (
    <Dialog
      title={target.forOther ? tr('{username} · 외부 JWT 교환 규칙 만들기', { username: target.username }) : tr('외부 JWT 교환 규칙 만들기')}
      width={720}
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
      <Field label={tr('이름')} error={labelErr === 'long' ? tr('64자 이하로 적으세요') : labelErr === 'line' ? tr('한 줄로 적으세요') : undefined} hint={tr('어느 CI인지 알아보는 이름 (예: gh-deploy)')}>
        <input value={label} maxLength={80} onChange={(e) => setLabel(e.target.value)} />
      </Field>
      <Field label={tr('규칙 ID (선택)')} error={ruleIdError(name.trim()) || code === 'name-taken' ? (code === 'name-taken' ? tr('이미 있는 ID입니다') : tr('소문자 · 숫자 · - 만 씁니다')) : undefined} hint={tr('sfcli에서 이 규칙을 가리킬 때 씁니다. 비우면 federation-N')}>
        <input className="mono" value={name} maxLength={63} placeholder="federation-1" onChange={(e) => setName(e.target.value)} />
      </Field>
      <div className="g2">
        <Field label={tr('발급자 (iss)')}>
          <input className="mono" value={issuer} placeholder="https://token.actions.githubusercontent.com" onChange={(e) => setIssuer(e.target.value)} />
        </Field>
        <Field label={tr('대상 (aud)')}>
          <input className="mono" value={audience} placeholder="seafield" onChange={(e) => setAudience(e.target.value)} />
        </Field>
      </div>
      <Field label={tr('claim 규칙')} group error={claims.some((c) => c.text.trim()) ? claimErrorText(claimErr) : undefined} hint={tr('sub는 꼭. 값 끝이 *면 접두, 아니면 완전 일치')}>
        <span className="col" style={{ gap: 6 }}>
          {claims.map((c, i) => (
            <span key={i} className="row" style={{ gap: 6 }}>
              <input className="mono" style={{ width: 140 }} value={c.name} readOnly={i === 0} aria-label={tr('claim 이름')} onChange={(e) => setClaim(i, { name: e.target.value })} />
              <span className="muted">=</span>
              <input className="mono grow" value={c.text} placeholder={i === 0 ? 'repo:jay94ks/app:*' : ''} aria-label={tr('claim 값')} onChange={(e) => setClaim(i, { text: e.target.value })} />
              {i > 0 && (
                <button type="button" className="btn sm" aria-label={tr('{name} 빼기', { name: c.name || 'claim' })} onClick={() => setClaims(claims.filter((_, j) => j !== i))}>
                  ✕
                </button>
              )}
            </span>
          ))}
          <button type="button" className="linkish small" style={{ alignSelf: 'flex-start' }} disabled={claims.length >= MAX_CLAIMS} onClick={() => setClaims([...claims, { name: '', text: '' }])}>
            {tr('＋ claim 더하기')}
          </button>
        </span>
      </Field>
      <KeyField text={keys} setText={setKeys} kid={kid} setKid={setKid} />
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
            <input type="radio" name="fed-scope" checked={!cluster} onChange={() => setCluster(false)} /> {tr('테넌트')}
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
            <input type="radio" name="fed-scope" checked={cluster} disabled={!target.systemAdmin} onChange={() => setCluster(true)} /> {target.forOther ? tr('클러스터 (대상이 시스템 관리자일 때만)') : tr('클러스터 (시스템 관리자만)')}
          </label>
        </span>
      </Field>
      <label className="check">
        <input type="checkbox" checked={readOnly} onChange={(e) => setReadOnly(e.target.checked)} /> {tr('읽기만')} <span className="muted small">{tr('pull · 내려받기만')}</span>
      </label>
      <div className="row" style={{ gap: 10, alignItems: 'flex-start', flexWrap: 'wrap' }}>
        <Field label={tr('최대 수명')} hint={tr('발급 토큰 수명 = 최대 수명 · 클러스터 access 수명 · 바깥 JWT 만료 가운데 가장 이른 것. refresh는 없습니다.')}>
          <select value={life} onChange={(e) => setLife(Number(e.target.value))}>
            {LIFE.map((v) => (
              <option key={v} value={v}>
                {v ? lifeText(v) : tr('기본 (클러스터 access 수명)')}
              </option>
            ))}
          </select>
        </Field>
        <Field label={tr('규칙 만료')}>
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
      {code === 'invalid-jwk' && <div className="note er small">{tr('공개키를 받지 않았습니다. 비밀 키 부분이 없는 JWK·JWKS인지, 키마다 kid가 있는지, 허용 알고리즘({list})인지 확인하세요.', { list: FEDERATION_ALGS.join(' · ') })}</div>}
      {code === 'sub-prefix' && <div className="note er small">{claimErrorText('sub-prefix')}</div>}
      {(code === 'stale' || casFailed(m.op)) && <div className="note wa small">{tr('그사이 계정이 바뀌었습니다. 창을 닫고 다시 열어 주세요.')}</div>}
      {code !== 'invalid-jwk' && code !== 'sub-prefix' && code !== 'stale' && code !== 'name-taken' && <MutationError error={m.error} />}
      {m.op && m.op.state !== 'applied' && <OpPanel op={m.op} onChange={m.setOp} />}
    </Dialog>
  );
}

/** 등록 공개키 관리: 빼기 표시와 더할 키를 모아 한 번에 보낸다(delta). 마지막 키는 뺄 수 없다 */
function KeysDialog({ target, c, onClose, onDone }: { target: Target; c: FederationRow; onClose: () => void; onDone: () => void }) {
  const m = useMutation();
  const toast = useToast();
  const keys = c.compat.federation.keys;
  const [remove, setRemove] = useState<string[]>([]);
  const [adding, setAdding] = useState(false);
  const [text, setText] = useState('');
  const [kid, setKid] = useState('');
  const kept = keys.filter((k) => !remove.includes(k.kid)).map((k) => k.kid);
  const j = text.trim() ? readJwk(text) : undefined;
  const addErr = text.trim() ? jwkError(j, kid, kept) : undefined;
  const added = text.trim() && !addErr ? (j?.keys.length ?? 0) : 0;
  const lastGone = kept.length + added === 0;
  const dirty = remove.length > 0 || added > 0;
  const name = compatName(c);
  const send = async () => {
    const op = await m.run(federationKeysPath(c.id, target.forOther ? target.id : undefined), { expected: c.compat.revision ?? target.rev, ...(added ? { add: text, ...(needsKid(j) ? { kid: kid.trim() } : {}) } : {}), ...(remove.length ? { remove } : {}) }, 'POST');
    if (op?.state === 'applied') {
      toast(tr('{p} 규칙의 키를 바꿨습니다', { p: name }));
      onDone();
      onClose();
    }
  };
  const code = m.error instanceof ApiError ? m.error.code : undefined;
  return (
    <Dialog
      title={tr('{p} · 등록 공개키', { p: name })}
      width={560}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose}>
            {dirty ? tr('취소') : tr('닫기')}
          </button>
          {dirty && (
            <button type="button" className="btn primary" disabled={m.busy || lastGone || (!!text.trim() && !!addErr)} onClick={() => void send()}>
              {m.busy ? tr('보내는 중…') : tr('적용')}
            </button>
          )}
        </>
      }
    >
      <div className="table-wrap">
        <table className="tbl">
          <thead>
            <tr>
              <th>kid</th>
              <th>{tr('알고리즘')}</th>
              <th />
            </tr>
          </thead>
          <tbody>
            {keys.map((k) => {
              const gone = remove.includes(k.kid);
              const only = !gone && kept.length === 1 && !added;
              return (
                <tr key={k.kid} style={gone ? { opacity: 0.5, textDecoration: 'line-through' } : undefined}>
                  <td className="mono">{k.kid}</td>
                  <td className="mono">{k.alg}</td>
                  <td style={{ textAlign: 'right' }}>
                    {gone ? (
                      <button type="button" className="btn sm" onClick={() => setRemove(remove.filter((x) => x !== k.kid))}>
                        {tr('되살리기')}
                      </button>
                    ) : (
                      <button type="button" className="btn sm" disabled={only} title={only ? tr('키를 모두 뺄 수는 없습니다') : undefined} onClick={() => setRemove([...remove, k.kid])}>
                        {tr('빼기')}
                      </button>
                    )}
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>
      <span className="small muted">{tr('발급자가 키를 돌리면 새 키를 먼저 더하고, 옛 키는 그 뒤에 뺍니다. 키를 모두 뺄 수는 없습니다. 허용 알고리즘 {list}.', { list: FEDERATION_ALGS.join(' · ') })}</span>
      {adding ? (
        <KeyField text={text} setText={setText} kid={kid} setKid={setKid} have={kept} />
      ) : (
        <button type="button" className="linkish small" style={{ alignSelf: 'flex-start' }} onClick={() => setAdding(true)}>
          {tr('＋ 키 더하기 (JWK·JWKS 붙여넣기)…')}
        </button>
      )}
      {lastGone && <div className="note er small">{tr('키를 모두 뺄 수는 없습니다.')}</div>}
      {code === 'invalid-jwk' && <div className="note er small">{tr('공개키를 받지 않았습니다. 비밀 키 부분이 없는 JWK·JWKS인지, 키마다 kid가 있는지, 허용 알고리즘({list})인지 확인하세요.', { list: FEDERATION_ALGS.join(' · ') })}</div>}
      {(code === 'stale' || casFailed(m.op)) && <div className="note wa small">{tr('그사이 규칙이 바뀌었습니다. 창을 닫고 다시 열어 주세요.')}</div>}
      {code !== 'invalid-jwk' && code !== 'stale' && <MutationError error={m.error} />}
      {m.op && m.op.state !== 'applied' && <OpPanel op={m.op} onChange={m.setOp} />}
    </Dialog>
  );
}
