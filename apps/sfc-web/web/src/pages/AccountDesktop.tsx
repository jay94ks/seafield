// SPDX-License-Identifier: Apache-2.0

// 내 계정 (UI-04 · UI-05, 캔버스 v215 Account · AccountIx): 계정 · 접근 가능한 테넌트 · 내 로그인 수단(한 표) · 열린 세션 ·
// 최근 로그인 · 이 브라우저에 저장된 키 · 화면 설정. 열린 세션 · 최근 로그인은 /me/sessions · /me/logins(#621). 로그인 수단 이름 바꾸기 · 비밀번호 바꾸기는 데몬 API가 생기면 채운다.
import { downloadText } from '../lib/download';
import { useEffect, useState } from 'react';
import { Link, useNavigate, useSearchParams } from 'react-router-dom';
import { api, newOpId, noEndpoint } from '../api/client';
import type { DOp } from '../api/dto';
import { clientText, LOGIN_METHOD, ownLogins, ownSessions, sessionPath, type OwnLogin, type OwnSession } from '../api/me';
import { accountScope } from '../api/endpoints';
import { currentSessionKey, useAuth, useSession } from '../auth/session';
import type { OwnCredentials, UserCredential } from '../api/types';
import { ed25519Supported, exportKeyPem, listKeys, markRegistered, removeKey, setKeyUser, shortKey, type StoredKey } from '../auth/keystore';
import { Badge, Card, Field, HelpBox, KV, PageHeader } from '../components/ui';
import { CardApproveNote, CardStatusBadge } from '../components/RecoveryCard';
import { issuedDay } from '../lib/recoveryCard';
import { serialHead } from '../api/recovery';
import { Load } from '../components/states';
import { Dialog } from '../components/Dialog';
import { Menu, type MenuItem } from '../components/Menu';
import { MutationError, OpPanel, useMutation } from '../components/OpPanel';
import { useToast } from '../components/Toast';
import { usePoll, type Loaded } from '../lib/usePoll';
import { loginRecordLive, ownAccountLive } from '../lib/liveTopics';
import { dayTime, fmtTime, until } from '../lib/format';
import { applyPrefs, DEFAULT_PREFS, loadPrefs, savePrefs, timeZones, tzLabel, type UiPrefs } from '../lib/uiPrefs';
import { NewKeyDialog, selfKeyPayload } from './Account';
import { browserChoice, commitLang, currentLang, LANG_NAME, langPreview, langSource, previewLang, restoreLang, type LangChoice, type LangSource } from '../i18n';
import { ImportKeyDialog, ReloginDialog } from './Login';
import { CompatCard } from '../components/CompatPasswords';
import { VpnKeysCard } from '../components/VpnKeys';
import { FederationCard } from '../components/CompatFederations';
import { useClusterFeatureSet } from '../components/compatShared';
import { PasswordDialog } from '../components/PasswordDialog';
import { tr } from '../i18n';
import { NodeName, nodeName } from '../lib/nodeNames';

const KIND: Record<UserCredential['kind'], string> = { key: tr('개인키'), password: tr('비밀번호'), token: tr('API 토큰'), card: tr('복구 카드'), compat: tr('외부 도구용 비밀번호'), vpn: tr('VPN 접속 키') };
const METHOD: Record<string, string> = { key: tr('개인키'), password: tr('비밀번호'), token: tr('API 토큰') };
const day = (iso?: string) => (iso ? new Date(iso).toLocaleDateString('ko-KR', { month: 'long', day: 'numeric' }) : '—');
const WAIT = tr('클러스터가 아직 주지 않습니다');

type Creds = Loaded<OwnCredentials>;

export function AccountDesktop({ creds }: { creds: Creds }) {
  const session = useSession();
  const [local, setLocal] = useState<StoredKey[]>(() => listKeys());
  const reloadLocal = () => setLocal(listKeys());
  const [creating, setCreating] = useState(false);
  const [importing, setImporting] = useState(false);
  const [supported, setSupported] = useState<boolean>();
  useEffect(() => {
    void ed25519Supported().then(setSupported);
  }, []);
  const refresh = () => (reloadLocal(), creds.refresh());
  const rev = creds.data?.accountRevision ?? session.user.revision;
  const sq = usePoll((s) => ownSessions(s), [], 0, ownAccountLive(session.user.id));
  // 두 외부 도구 카드가 함께 쓴다(기능 목록은 한 번만 읽는다)
  const features = useClusterFeatureSet();
  return (
    <>
      <PageHeader title={tr('내 계정')} ids="UI-04 · UI-05" />
      <HelpBox terms={tr('로그인 수단 (credential) · 승인 키 (approval key, 독립 승인에 쓰는 키) · 세션 (session) · 테넌트 (tenant)')}>
        <b>{tr('이 화면은')}</b> {' '}{tr('내 로그인 수단(개인키·비밀번호·API 토큰), 이 브라우저에 저장된 키, 지금 열린 세션과 최근 로그인을 한곳에서 봅니다. 개인키는 이 브라우저에서 만들거나 가져오고, 비밀번호는 여기서 바꾸며, API 토큰은 관리자가 발급하고 나는 보거나 회수만 합니다.')}</HelpBox>
      <div className="grid-2">
        <AccountCard sq={sq} />
        <TenantsCard />
      </div>
      <CredentialsCard creds={creds} local={local} onImport={() => setImporting(true)} onCreate={() => setCreating(true)} createDisabled={supported === false} onChange={refresh} />
      {creds.data && <VpnKeysCard own={creds.data} onChange={refresh} />}
      {creds.data && <CompatCard own={creds.data} onChange={refresh} features={features} />}
      {creds.data && <FederationCard own={creds.data} onChange={refresh} features={features} />}
      <div className="main-side">
        <SessionsCard sq={sq} creds={creds.data} local={local} />
        <LoginsCard creds={creds.data} local={local} />
      </div>
      <div className="grid-2">
        <BrowserKeysCard local={local} creds={creds.data} rev={rev} onChange={refresh} />
        <PrefsCard />
      </div>
      {creating && <NewKeyDialog username={session.user.username} userId={session.user.id} accountRevision={rev} onClose={() => setCreating(false)} onDone={refresh} />}
      {importing && (
        <ImportKeyDialog
          fixedUser={session.user.username}
          onClose={() => setImporting(false)}
          onDone={() => {
            setImporting(false);
            reloadLocal();
          }}
        />
      )}
    </>
  );
}

function AccountCard({ sq }: { sq: SessionsQ }) {
  const session = useSession();
  const { logout } = useAuth();
  const navigate = useNavigate();
  const [dlg, setDlg] = useState<'relogin' | 'logout'>();
  const [others, setOthers] = useState(false);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<unknown>();
  const rest = (sq.data?.items ?? []).filter((x) => !x.current);
  const out = async () => {
    setBusy(true);
    setErr(undefined);
    try {
      if (others) await revokeAll(rest);
      await logout();
      navigate('/login');
    } catch (e) {
      setErr(e);
      setBusy(false);
    }
  };
  return (
    <Card title={tr('계정')}>
      <KV
        items={[
          [tr('사용자'), <b>{session.user.username}</b>],
          [tr('권한'), session.user.systemAdmin ? tr('시스템 관리자') : tr('일반 사용자')],
          [
            tr('이 세션'),
            <>
              {METHOD[session.method]} · {fmtTime(session.expiresAt)}{tr('까지')}{' '}<span className="muted small">({until(session.expiresAt)})</span>
            </>,
          ],
          [tr('동작 범위'), <MyScope id={session.user.id} />],
        ]}
      />
      <div className="row">
        <button type="button" className="btn" onClick={() => setDlg('relogin')}>
          {tr('세션 새로 로그인')}</button>
        <button type="button" className="btn danger" onClick={() => setDlg('logout')}>
          {tr('로그아웃')}</button>
      </div>
      {dlg === 'relogin' && <ReloginDialog title={tr('로그인을 연장할까요?')} extend onLoggedOut={() => navigate('/login')} onClose={() => setDlg(undefined)} />}
      {dlg === 'logout' && (
        <Dialog
          title={tr('로그아웃')}
          width={420}
          onClose={() => setDlg(undefined)}
          footer={
            <>
              <button type="button" className="btn" onClick={() => setDlg(undefined)}>
                {tr('취소')}</button>
              <button type="button" className="btn danger solid" disabled={busy} onClick={() => void out()}>
                {tr('로그아웃')}</button>
            </>
          }
        >
          <p className="small">{tr('세션 키를 지우고 로그인 화면으로 갑니다.')}</p>
          <label className="row" style={{ gap: 6 }}>
            <input type="checkbox" checked={others} disabled={!rest.length} onChange={(e) => setOthers(e.target.checked)} />
            <span className="small">
              {tr('다른 브라우저의 내 세션도 모두 끝내기')}{' '}<span className="muted">{rest.length ? tr('노드에서 내 세션 {length}개를 회수합니다', { length: rest.length }) : sq.data ? tr('다른 세션이 없습니다') : tr('세션 목록을 읽지 못했습니다')}</span>
            </span>
          </label>
          {err !== undefined && <MutationError error={err} />}
        </Dialog>
      )}
    </Card>
  );
}

function TenantsCard() {
  const session = useSession();
  const { tenant, setTenant } = useAuth();
  const toast = useToast();
  return (
    <Card title={tr('접근 가능한 테넌트')}>
      <div className="table-wrap">
        <table className="tbl">
          <thead>
            <tr>
              <th>{tr('테넌트')}</th>
              <th>{tr('권한')}</th>
              <th />
            </tr>
          </thead>
          <tbody>
            {session.tenants.map((t) => (
              <tr key={t.id}>
                <td>{t.id}</td>
                <td>{t.role === 'manager' ? tr('읽기 · 배포 · 관리 권한 전체') : tr('읽기')}</td>
                <td>
                  {t.id === tenant ? (
                    <Badge tone="ok">{tr('현재 선택')}</Badge>
                  ) : (
                    <button type="button" className="btn sm" onClick={() => (setTenant(t.id), toast(tr('테넌트를 {id}로 바꿨습니다. 이 화면 상태만 바뀌며 웹 서버에는 저장하지 않습니다.', { id: t.id })))}>
                      {tr('선택')}</button>
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <span className="small muted">{tr('선택은 화면 상태이며 클러스터에 기본 테넌트를 만들지 않습니다. 권한을 바꾸려면 시스템 관리자에게 요청하세요.')}</span>
    </Card>
  );
}

/** 이 브라우저에 같은 공개키가 있으면 그 키 */
const localOf = (local: StoredKey[], c: UserCredential) => (c.publicKey ? local.find((k) => k.publicKey === c.publicKey) : undefined);
const credName = (c: UserCredential, here?: StoredKey) => c.label ?? here?.label;

function CredentialsCard({ creds, local, onImport, onCreate, createDisabled, onChange }: { creds: Creds; local: StoredKey[]; onImport: () => void; onCreate: () => void; createDisabled: boolean; onChange: () => void }) {
  const toast = useToast();
  const [, setSp] = useSearchParams();
  const showCred = (id: string) => {
    setSp({ cred: id }, { replace: true });
    document.getElementById('sessions')?.scrollIntoView({ behavior: 'smooth', block: 'start' });
  };
  const [disabling, setDisabling] = useState<UserCredential>();
  const copy = (text: string, what: string) => void navigator.clipboard?.writeText(text).then(() => toast(tr('{what}를 복사했습니다.', { what })), () => toast(tr('{what}를 복사하지 못했습니다.', { what }), 'er'));
  const n = creds.data?.credentials.filter((x) => x.kind !== 'compat' && x.kind !== 'vpn').length;
  const [pwDlg, setPwDlg] = useState(false);
  const hasPw = !!creds.data?.credentials.some((x) => x.kind === 'password' && x.enabled);
  return (
    <>
    {pwDlg && <PasswordDialog onClose={() => setPwDlg(false)} onDone={onChange} />}
    <Card
      title={tr('내 로그인 수단{p0}', { p0: n === undefined ? '' : ` (${n})` })}
      actions={
        <>
          <button type="button" className="btn" disabled={!creds.data} onClick={() => setPwDlg(true)}>
            {hasPw ? tr('비밀번호 바꾸기…') : tr('비밀번호 설정…')}</button>
          <button type="button" className="btn" onClick={onImport}>
            {tr('개인키 가져오기…')}</button>
          <button type="button" className="btn primary" disabled={createDisabled} title={createDisabled ? tr('이 페이지에서 안전한 난수를 만들 수 없어 키를 만들 수 없습니다') : undefined} onClick={onCreate}>
            {tr('이 브라우저에서 새 키 만들기')}</button>
        </>
      }
    >
      <Load q={creds}>
        {(c) => {
          // 복구 카드는 로그인 수단이 아니다: 마지막 수단 셈에서 뺀다
          const enabled = c.credentials.filter((x) => x.enabled && x.kind !== 'card' && x.kind !== 'compat' && x.kind !== 'vpn').length;
          const last = (k: UserCredential) => k.enabled && enabled <= 1;
          const card = c.credentials.find((x) => x.kind === 'card');
          return (
            <>
            <div className="table-wrap">
              <table className="tbl" style={{ minWidth: 900 }}>
                <thead>
                  <tr>
                    <th>{tr('종류')}</th>
                    <th>{tr('이름')}</th>
                    <th>{tr('공개키 · 값')}</th>
                    <th>{tr('만든 날')}</th>
                    <th>{tr('마지막 사용')}</th>
                    <th>{tr('상태')}</th>
                    <th />
                  </tr>
                </thead>
                <tbody>
                  {c.credentials.filter((k) => k.kind !== 'compat' && k.kind !== 'vpn').map((k, i) => {
                    // 외부 도구용 비밀번호(compat)는 로그인 수단이 아니라 아래 카드에서 다룬다
                    // ⑦ 내 계정의 카드 줄은 읽기만: 일련번호 · 발급일 · 상태. 칸 값은 어디에도 없다
                    if (k.kind === 'card')
                      return (
                        <tr key={k.id || `card-${i}`}>
                          <td>{KIND.card}</td>
                          <td className="mono">{k.recovery ? serialHead(k.recovery.serialPrefix) : <code>{k.id}</code>}</td>
                          <td>
                            <span className="muted">{tr('칸 값은 어디에도 보관하지 않음')}</span>
                          </td>
                          <td>{k.recovery ? issuedDay(k.recovery.issuedAt) : <span className="muted">—</span>}</td>
                          <td>{k.lastUsedAt ? fmtTime(k.lastUsedAt) : <span className="muted">—</span>}</td>
                          <td>
                            <CardStatusBadge enabled={k.enabled} r={k.recovery} />
                          </td>
                          <td />
                        </tr>
                      );
                    const here = localOf(local, k);
                    const name = credName(k, here);
                    const expired = !!k.expiresAt && Date.parse(k.expiresAt) < Date.now();
                    const items: MenuItem[] =
                      k.kind === 'key'
                        ? [
                            { label: tr('이름 바꾸기'), disabledReason: WAIT },
                            { label: tr('공개키 복사'), onSelect: () => k.publicKey && copy(k.publicKey, tr('공개키')) },
                            { label: '', sep: true },
                            { label: tr('비활성화…'), danger: true, onSelect: () => setDisabling(k), disabledReason: !k.enabled ? tr('이미 꺼져 있습니다') : last(k) ? tr('마지막 로그인 수단은 끌 수 없습니다') : undefined },
                          ]
                        : k.kind === 'password'
                          ? [
                              { label: tr('비밀번호 바꾸기…'), disabledReason: WAIT },
                              { label: tr('비밀번호 로그인 끄기…'), danger: true, onSelect: () => setDisabling(k), disabledReason: !k.enabled ? tr('이미 꺼져 있습니다') : last(k) ? tr('마지막 로그인 수단은 끌 수 없습니다') : undefined },
                            ]
                          : [
                              { label: tr('토큰 끝자리 복사'), onSelect: () => k.tail && copy(k.tail, tr('토큰 끝자리')), disabledReason: k.tail ? undefined : WAIT },
                              { label: tr('이 토큰의 세션 보기'), onSelect: () => showCred(k.id) },
                              { label: '', sep: true },
                              { label: tr('회수…'), danger: true, onSelect: () => setDisabling(k), disabledReason: !k.enabled ? tr('이미 꺼져 있습니다') : last(k) ? tr('마지막 로그인 수단은 끌 수 없습니다') : undefined },
                            ];
                    return (
                      <tr key={k.id || `${k.kind}-${i}`}>
                        <td>{KIND[k.kind]}</td>
                        <td>
                          {name ? k.approvalKey ? <><b>{name}</b> <span className="muted" style={{ fontSize: 11 }}>{tr('승인 키')}</span></> : name : <span className="muted">{k.kind === 'password' ? '—' : <code>{k.id}</code>}</span>}
                        </td>
                        <td>{k.kind === 'key' && k.publicKey ? <span className="mono">ed25519 {shortKey(k.publicKey)}</span> : k.kind === 'password' ? <span className="muted">{tr('클러스터 검증값만 보관')}</span> : k.tail ? <span className="mono">sfc_tk_…{k.tail}</span> : <span className="muted">—</span>}</td>
                        <td>{k.createdAt ? `${day(k.createdAt)}${k.createdBy ? tr(' · {createdBy} 발급', { createdBy: k.createdBy }) : ''}` : <span className="muted">—</span>}</td>
                        <td>{k.lastUsedAt ? fmtTime(k.lastUsedAt) : <span className="muted">—</span>}</td>
                        <td>
                          <span className="col" style={{ gap: 2 }}>
                            {expired ? <Badge tone="un">{tr('만료됨')}</Badge> : <Badge tone={k.enabled ? 'ok' : 'un'}>{k.enabled ? tr('활성') : tr('꺼짐')}</Badge>}
                            {k.expiresAt && !expired && <span className="muted" style={{ fontSize: 11 }}>{day(k.expiresAt)} {' '}{tr('만료')}</span>}
                          </span>
                        </td>
                        <td>
                          <Menu label={tr('{p0} {p1} 작업', { p0: KIND[k.kind], p1: name ?? '' })} items={items} />
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
            {(!card || card.recovery?.locked) && <CardApproveNote user={c.username} locked={!!card} />}
            </>
          );
        }}
      </Load>
      <span className="small muted">{tr('마지막 활성 수단은 끌 수 없습니다. 비활성화한 수단은 관리자가 사용자 화면에서 다시 켭니다. API 토큰은 관리자가 발급하며, 여기서는 회수만 할 수 있습니다.')}</span>
      {disabling && creds.data && <DisableDialog c={disabling} own={creds.data} local={local} onClose={() => setDisabling(undefined)} onDone={onChange} />}
    </Card>
    </>
  );
}

/** 개인키·비밀번호 끄기, 토큰 회수 (disable-credential) */
function DisableDialog({ c, own, local, onClose, onDone }: { c: UserCredential; own: OwnCredentials; local: StoredKey[]; onClose: () => void; onDone: () => void }) {
  const session = useSession();
  const m = useMutation();
  const here = localOf(local, c);
  const name = credName(c, here) ?? c.id;
  // 이 브라우저가 이 세션을 연 키(메모리에 기억한 공개키)와 같으면 지금 세션 키다
  const current = c.kind === 'key' && !!c.publicKey && c.publicKey.toLowerCase() === currentSessionKey();
  const [confirm, setConfirm] = useState('');
  const title = c.kind === 'token' ? tr('{name} 토큰 회수', { name }) : c.kind === 'password' ? tr('비밀번호 로그인 끄기') : tr('{name} 키를 비활성화할까요?', { name });
  const verb = c.kind === 'token' ? tr('회수') : c.kind === 'password' ? tr('끄기') : tr('비활성화');
  const body =
    c.kind === 'token'
      ? tr('회수하면 이 토큰으로 열린 세션도 끝나고, 이 토큰을 쓰는 스크립트는 바로 실패합니다. 다시 쓰려면 관리자에게 새 토큰을 받아야 합니다.')
      : c.kind === 'password'
        ? tr('비밀번호로는 더 로그인할 수 없습니다. 다시 켜려면 관리자가 사용자 화면에서 켜야 합니다.')
        : current
          ? tr('지금 이 세션이 쓰는 키입니다. 비활성화하면 이 세션은 곧 끝나고, 이 키로는 다시 로그인할 수 없습니다. 다른 키나 비밀번호가 있는지 확인하세요.')
          : tr('그 키로 열린 세션도 함께 회수합니다. 다시 켜려면 관리자가 사용자 화면에서 켜야 합니다.');
  const run = () =>
    void m.submit({ action: 'disable-credential', expected: own.accountRevision, target: c.id, payload: { User: session.user.id, Credential: c.id } }).then((op) => {
      if (op?.state === 'applied' && here) markRegistered(here.id, false);
      onDone();
    });
  return (
    <Dialog
      title={title}
      width={420}
      onClose={onClose}
      footer={
        m.op ? (
          <button type="button" className="btn primary" onClick={onClose}>
            {tr('닫기')}</button>
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              {tr('취소')}</button>
            <button type="button" className="btn danger solid" disabled={m.busy || (current && confirm !== name)} onClick={run}>
              {verb}
            </button>
          </>
        )
      }
    >
      {current ? <div className="note wa small">{body}</div> : <p className="small">{body}</p>}
      {current && !m.op && (
        <Field label={<>{tr('확인하려면')}{' '}<b className="mono">{name}</b>{tr('을(를) 입력하세요')}</>}>
          <input className="mono" value={confirm} onChange={(e) => setConfirm(e.target.value)} autoComplete="off" />
        </Field>
      )}
      <MutationError error={m.error} />
      {m.op && <OpPanel op={m.op} onChange={(o) => (m.setOp(o), onDone())} />}
    </Dialog>
  );
}

/** 데몬 API가 없으면(404) 기다리는 중이라고 말한다 */
function useOptional<T>(load: (s: AbortSignal) => Promise<T>) {
  const [st, setSt] = useState<{ data?: T; wait?: boolean; error?: unknown }>({});
  useEffect(() => {
    const ctl = new AbortController();
    load(ctl.signal).then(
      (data) => setSt({ data }),
      (error: unknown) => !ctl.signal.aborted && setSt(noEndpoint(error) ? { wait: true } : { error }),
    );
    return () => ctl.abort();
  }, []);
  return st;
}

type SessionsQ = Loaded<{ items: OwnSession[]; missing: string[] }>;

/** 세션들을 차례로 끊는다(지금 세션은 노드가 422로 거절하므로 보내지 않는다) */
async function revokeAll(list: OwnSession[]) {
  for (const x of list) {
    const r = await api.del<{ op?: DOp }>(sessionPath(x.id), { opId: newOpId() });
    if (r.op && (r.op.state === 'failed' || r.op.state === 'rejected')) throw new Error(tr('{p0} ({node}) 세션을 끝내지 못했습니다{p2}.', { p0: clientText(x.client), node: x.node, p2: r.op.errorCode ? ` (${r.op.errorCode})` : '' }));
  }
}

/** 자격 증명 ID → 화면 이름(비밀번호는 이름 없음) */
function credLabel(id: string | undefined, method: string, creds?: OwnCredentials, local: StoredKey[] = []): string {
  const kind = LOGIN_METHOD[method] ?? method;
  if (!id || method === 'password') return kind;
  const c = creds?.credentials.find((x) => x.id === id);
  const name = c ? credName(c, localOf(local, c)) : undefined;
  return `${kind} ${name ?? (id.length > 14 ? `${id.slice(0, 12)}…` : id)}`;
}
const missingNote = (m: string[]) => (m.length ? <div className="note wa small">{m.join(', ')} {' '}{tr('노드가 답하지 않아 그 노드가 연 세션·기록은 빠져 있을 수 있습니다.')}</div> : null);

function SessionsCard({ sq, creds, local }: { sq: SessionsQ; creds?: OwnCredentials; local: StoredKey[] }) {
  const session = useSession();
  const [sp, setSp] = useSearchParams();
  const cred = sp.get('cred') ?? '';
  const [ending, setEnding] = useState<OwnSession[]>();
  const wait = noEndpoint(sq.error);
  const all = sq.data?.items ?? [];
  const rows = cred ? all.filter((x) => x.credential === cred) : all;
  const rest = all.filter((x) => !x.current);
  const credName0 = cred ? credLabel(cred, creds?.credentials.find((x) => x.id === cred)?.kind === 'token' ? 'token' : 'private-key', creds, local) : '';
  return (
    <div id="sessions">
      <Card
        title={tr('열린 세션{p0}', { p0: sq.data ? ` (${all.length})` : '' })}
        actions={
          <button type="button" className="btn danger" disabled={!rest.length} title={wait ? WAIT : !rest.length ? tr('다른 세션이 없습니다') : undefined} onClick={() => setEnding(rest)}>
            {tr('이 세션 말고 모두 끝내기')}</button>
        }
      >
        {cred && (
          <div className="note info small">
            {credName0}{tr('로 열린 세션만 봅니다.')}{' '}
            <button type="button" className="linkish" onClick={() => setSp({}, { replace: true })}>
              {tr('모두 보기')}</button>
          </div>
        )}
        {wait ? (
          <SessionsWaiting />
        ) : (
          <Load q={sq} what={tr('열린 세션을 읽지 못했습니다')}>
            {() => (
              <div className="table-wrap">
                <table className="tbl">
                  <thead>
                    <tr>
                      <th>{tr('브라우저 · 주소')}</th>
                      <th>{tr('로그인 수단')}</th>
                      <th>{tr('노드')}</th>
                      <th>{tr('남은 시간')}</th>
                      <th />
                    </tr>
                  </thead>
                  <tbody>
                    {!rows.length && (
                      <tr>
                        <td colSpan={5} className="muted">
                          {cred ? tr('이 수단으로 열린 세션이 없습니다.') : tr('열린 세션이 없습니다.')}
                        </td>
                      </tr>
                    )}
                    {rows.map((x) => (
                      <tr key={x.id}>
                        <td>
                          <b>{clientText(x.client)}</b> {x.current && <Badge tone="pr">{tr('이 세션')}</Badge>}
                          <div className="mono small muted">{x.address}</div>
                        </td>
                        <td>{credLabel(x.credential, x.method, creds, local)}</td>
                        <td className="mono"><NodeName id={x.node} /></td>
                        <td>{until(x.current ? session.expiresAt : x.expiresAt)}</td>
                        <td style={{ textAlign: 'right' }}>
                          {!x.current && (
                            <button type="button" className="btn sm" onClick={() => setEnding([x])}>
                              {tr('끝내기')}</button>
                          )}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </Load>
        )}
        {sq.data && missingNote(sq.data.missing)}
        <span className="small muted">{tr('세션은 정해진 시간이 지나면 끝납니다. 끝내면 그 세션의 다음 요청부터 거절됩니다. 이 세션은 로그아웃으로 끝냅니다.')}</span>
        {ending && <EndSessionsDialog list={ending} onClose={() => setEnding(undefined)} onDone={() => void sq.refresh()} />}
      </Card>
    </div>
  );
}

function SessionsWaiting() {
  const session = useSession();
  return (
    <>
      <div className="table-wrap">
        <table className="tbl">
          <tbody>
            <tr>
              <td>
                <b>{tr('이 브라우저')}</b> <Badge tone="pr">{tr('이 세션')}</Badge>
              </td>
              <td>{METHOD[session.method]}</td>
              <td>{until(session.expiresAt)}</td>
            </tr>
          </tbody>
        </table>
      </div>
      <span className="small muted">{tr('다른 브라우저·CLI 세션 목록은 클러스터가 아직 주지 않습니다.')}</span>
    </>
  );
}

function EndSessionsDialog({ list, onClose, onDone }: { list: OwnSession[]; onClose: () => void; onDone: () => void }) {
  const toast = useToast();
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<unknown>();
  const go = async () => {
    setBusy(true);
    setErr(undefined);
    try {
      await revokeAll(list);
      toast(tr('세션 {length}개를 끝냈습니다.', { length: list.length }));
      onDone();
      onClose();
    } catch (e) {
      setErr(e);
      onDone();
      setBusy(false);
    }
  };
  return (
    <Dialog
      title={list.length > 1 ? tr('다른 세션 {length}개 끝내기', { length: list.length }) : tr('세션 끝내기')}
      width={420}
      danger
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose}>
            {tr('취소')}</button>
          <button type="button" className="btn danger solid" disabled={busy} onClick={() => void go()}>
            {busy ? tr('끝내는 중…') : tr('끝내기')}
          </button>
        </>
      }
    >
      <p className="small">
        {list.map((x) => `${clientText(x.client)} (${nodeName(x.node)})`).join(', ')} {' '}{tr('세션을 끝냅니다. 그 세션의 다음 요청부터 거절되고, 다시 로그인해야 합니다. 로그인 수단은 그대로입니다.')}</p>
      {err !== undefined && <MutationError error={err} />}
    </Dialog>
  );
}

function LoginsCard({ creds, local }: { creds?: OwnCredentials; local: StoredKey[] }) {
  const lq = usePoll((s) => ownLogins(undefined, s), [], 0, loginRecordLive);
  const [more, setMore] = useState<OwnLogin[]>([]);
  const [next, setNext] = useState<string>();
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<unknown>();
  // 새로 읽으면 더 본 쪽은 버린다
  useEffect(() => {
    setMore([]);
    setNext(lq.data?.next);
  }, [lq.data]);
  const loadMore = async () => {
    if (!next) return;
    setBusy(true);
    try {
      const r = await ownLogins(next);
      setMore((m) => [...m, ...r.items]);
      setNext(r.next);
    } catch (e) {
      setErr(e);
    } finally {
      setBusy(false);
    }
  };
  const wait = noEndpoint(lq.error);
  const line = (x: OwnLogin) => {
    const who = credLabel(x.credential, x.method, creds, local);
    if (x.ok) return [who, x.client ? clientText(x.client) : '', x.address, nodeName(x.node)].filter(Boolean).join(' · ');
    return [`${x.reason === 'throttled' ? tr('시도 한도 초과') : tr('실패')} · ${who}`, x.address, x.count > 1 ? tr('{count}번 (마지막 {p1})', { count: x.count, p1: fmtTime(x.lastAt) }) : '', nodeName(x.node)].filter(Boolean).join(' · ');
  };
  const d = lq.data;
  return (
    <Card title={tr('최근 로그인')} actions={d?.budgetMax !== undefined && <span className="small muted" title={tr('이 사용자 이름으로 지금 더 받아 주는 비밀번호·토큰 시도 수(답한 노드 기준, 12초마다 하나씩 다시 참)')}>{tr('시도 한도')}{' '}{d.budgetLeft ?? 0}/{d.budgetMax} {' '}{tr('남음')}</span>}>
      {wait ? (
        <span className="small muted">{tr('로그인 기록은 클러스터가 아직 주지 않습니다.')}</span>
      ) : (
        <Load q={lq} what={tr('로그인 기록을 읽지 못했습니다')}>
          {(r) => (
            <div className="col" style={{ gap: 6 }}>
              {![...r.items, ...more].length && <span className="small muted">{tr('최근 30일 로그인 기록이 없습니다.')}</span>}
              {[...r.items, ...more].map((x, i) => (
                <div key={`${x.node}/${x.at}/${i}`} className="row" style={{ gap: 10, alignItems: 'baseline' }}>
                  <span className="small muted" style={{ minWidth: 110 }}>
                    {dayTime(x.at)}
                  </span>
                  <span className={`small ${x.ok ? '' : 'er'}`}>{line(x)}</span>
                </div>
              ))}
              {next && (
                <button type="button" className="linkish small" disabled={busy} onClick={() => void loadMore()}>
                  {busy ? tr('읽는 중…') : tr('더 보기')}
                </button>
              )}
              {err !== undefined && <MutationError error={err} />}
              {missingNote(r.missing)}
            </div>
          )}
        </Load>
      )}
      <Link to="/system/ops/web" className="small">
        {tr('전체 기록 (작업 기록 › 웹)')}</Link>
    </Card>
  );
}

function BrowserKeysCard({ local, creds, rev, onChange }: { local: StoredKey[]; creds?: OwnCredentials; rev: number; onChange: () => void }) {
  const session = useSession();
  const [user, setUser] = useState<StoredKey>();
  const [exp, setExp] = useState<StoredKey>();
  const [del, setDel] = useState<StoredKey>();
  const [reg, setReg] = useState<StoredKey>();
  const mine = (k: StoredKey) => !!creds?.credentials.some((c) => c.kind === 'key' && c.enabled && c.publicKey === k.publicKey);
  return (
    <Card title={tr('이 브라우저에 저장된 키 ({length})', { length: local.length })} actions={<span className="muted small">{tr('이 브라우저에만 있음 · 암호화됨')}</span>}>
      {local.length === 0 ? (
        <span className="small muted">{tr('이 브라우저에 저장된 키가 없습니다.')}</span>
      ) : (
        <div className="table-wrap">
          <table className="tbl">
            <thead>
              <tr>
                <th>{tr('키 이름')}</th>
                <th>{tr('기본 사용자')}</th>
                <th>{tr('공개키')}</th>
                <th>{tr('이 계정에 등록')}</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {local.map((k) => (
                <tr key={k.id}>
                  <td>{k.username === session.user.username ? <b>{k.label}</b> : k.label}</td>
                  <td>{k.username}</td>
                  <td className="mono">{shortKey(k.publicKey)}</td>
                  <td>{creds ? mine(k) ? <Badge tone="ok">{tr('등록됨')}</Badge> : <Badge tone="un">{tr('이 계정엔 없음')}</Badge> : <span className="muted">…</span>}</td>
                  <td>
                    <Menu
                      label={tr('{label} 키 작업', { label: k.label })}
                      items={[
                        { label: tr('기본 사용자 바꾸기…'), onSelect: () => setUser(k) },
                        ...(creds && !mine(k) ? [{ label: tr('이 계정에 등록…'), onSelect: () => setReg(k) }] : []),
                        { label: tr('내보내기…'), hint: tr('암호화된 PEM'), onSelect: () => setExp(k) },
                        { label: '', sep: true },
                        { label: tr('이 브라우저에서 지우기…'), danger: true, onSelect: () => setDel(k) },
                      ]}
                    />
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      <span className="small muted">{tr('같은 키를 여러 사용자가 쓸 수 있습니다. 기본 사용자는 로그인 화면에서 이름 칸이 비어 있을 때 채우는 이름입니다. 브라우저 저장소를 지우면 이 키들도 사라지니, 다른 수단을 남겨 두세요.')}</span>
      {user && <KeyUserDialog k={user} onClose={() => setUser(undefined)} onDone={onChange} />}
      {exp && <ExportKeyDialog k={exp} onClose={() => setExp(undefined)} />}
      {del && <RemoveKeyDialog k={del} registered={mine(del)} onClose={() => setDel(undefined)} onDone={onChange} />}
      {reg && <RegisterKeyDialog k={reg} rev={rev} onClose={() => setReg(undefined)} onDone={onChange} />}
    </Card>
  );
}

function KeyUserDialog({ k, onClose, onDone }: { k: StoredKey; onClose: () => void; onDone: () => void }) {
  const [name, setName] = useState(k.username);
  const ok = name.trim() !== '';
  return (
    <Dialog
      title={tr('{label} 기본 사용자', { label: k.label })}
      width={420}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose}>
            {tr('취소')}</button>
          <button type="button" className="btn primary" disabled={!ok} onClick={() => (setKeyUser(k.id, name.trim()), onDone(), onClose())}>
            {tr('바꾸기')}</button>
        </>
      }
    >
      <Field label={tr('기본 사용자')} hint={tr('로그인 화면에서 이 키를 고르고 이름 칸이 비어 있으면 채웁니다. 이 브라우저에만 저장합니다.')}>
        <input value={name} onChange={(e) => setName(e.target.value)} autoComplete="off" />
      </Field>
    </Dialog>
  );
}

function ExportKeyDialog({ k, onClose }: { k: StoredKey; onClose: () => void }) {
  const [pass, setPass] = useState('');
  const [same, setSame] = useState(true);
  const [f1, setF1] = useState('');
  const [f2, setF2] = useState('');
  const [error, setError] = useState<string>();
  const [busy, setBusy] = useState(false);
  const ready = !!pass && (same || (f1.length >= 8 && f1 === f2)) && !busy;
  const save = async () => {
    setBusy(true);
    setError(undefined);
    try {
      downloadText(`${k.label.replace(/[^A-Za-z0-9._-]+/g, '-') || 'sfc-key'}.pem`, await exportKeyPem(k, pass, same ? pass : f1), 'application/x-pem-file');
      onClose();
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  };
  return (
    <Dialog
      title={tr('{label} 키 내보내기', { label: k.label })}
      width={420}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose}>
            {tr('취소')}</button>
          <button type="button" className="btn primary" disabled={!ready} onClick={() => void save()}>
            {busy ? tr('암호화하는 중…') : tr('내려받기')}</button>
        </>
      }
    >
      <p className="small note wa">{tr('파일은 암호로 잠깁니다. 파일과 암호 문구를 함께 가진 사람은 이 계정으로 로그인할 수 있습니다.')}</p>
      <p className="small muted">{tr('sfcli에서 가져오려면 내려받은 파일에 먼저 chmod 600을 하세요.')}</p>
      <Field label={tr('암호 문구')} error={error}>
        <input type="password" value={pass} onChange={(e) => setPass(e.target.value)} onKeyDown={(e) => e.key === 'Enter' && ready && void save()} autoComplete="off" />
      </Field>
      <label className="check">
        <input type="checkbox" checked={same} onChange={(e) => setSame(e.target.checked)} /> {tr('이 키의 암호 문구를 그대로 쓰기')}
      </label>
      {!same && (
        <div className="row2">
          <Field label={tr('파일의 암호 문구')} hint={tr('8자 이상')}>
            <input type="password" value={f1} onChange={(e) => setF1(e.target.value)} autoComplete="new-password" />
          </Field>
          <Field label={tr('암호 문구 확인')} error={f2 && f1 !== f2 ? tr('두 암호 문구가 다릅니다') : undefined}>
            <input type="password" value={f2} onChange={(e) => setF2(e.target.value)} autoComplete="new-password" />
          </Field>
        </div>
      )}
    </Dialog>
  );
}

function RemoveKeyDialog({ k, registered, onClose, onDone }: { k: StoredKey; registered: boolean; onClose: () => void; onDone: () => void }) {
  return (
    <Dialog
      title={tr('{label} 키를 이 브라우저에서 지울까요?', { label: k.label })}
      width={420}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose}>
            {tr('취소')}</button>
          <button type="button" className="btn danger solid" onClick={() => (removeKey(k.id), onDone(), onClose())}>
            {tr('지우기')}</button>
        </>
      }
    >
      <p className="small">
        {tr('이 브라우저 저장소에서만 지웁니다.')}{' '}{registered ? tr('클러스터에 등록된 공개키는 그대로라 다른 곳에 같은 키가 있으면 계속 로그인할 수 있습니다. ') : ''}{tr('원본 키를 따로 보관하지 않았다면 이 브라우저에서는 이 키로 다시 로그인할 수 없습니다.')}</p>
    </Dialog>
  );
}

/** 이 브라우저의 키를 내 계정의 로그인 수단으로 등록 (add-credential). 공개키와, 그 키로 서명한 증명만 보낸다(#642) */
function RegisterKeyDialog({ k, rev, onClose, onDone }: { k: StoredKey; rev: number; onClose: () => void; onDone: () => void }) {
  const session = useSession();
  const m = useMutation();
  const [pass, setPass] = useState('');
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<unknown>();
  const run = async () => {
    setErr(undefined);
    setBusy(true);
    try {
      const { revision, payload } = await selfKeyPayload(k, pass, session.user.id, rev);
      setPass('');
      const op = await m.submit({ action: 'add-credential', expected: revision, target: k.label, payload });
      if (op?.state === 'applied') markRegistered(k.id, true);
      onDone();
    } catch (e) {
      setErr(e);
    } finally {
      setBusy(false);
    }
  };
  return (
    <Dialog
      title={tr('{label} 키를 이 계정에 등록', { label: k.label })}
      width={420}
      onClose={onClose}
      footer={
        m.op ? (
          <button type="button" className="btn primary" onClick={onClose}>
            {tr('닫기')}</button>
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              {tr('취소')}</button>
            <button type="button" className="btn primary" disabled={m.busy || busy || !pass} onClick={() => void run()}>
              {busy || m.busy ? tr('서명하는 중…') : tr('등록')}
            </button>
          </>
        )
      }
    >
      <p className="small">
        {tr('공개키')}{' '}<span className="mono">{shortKey(k.publicKey)}</span>{tr('만')}{' '}{session.user.username}{tr('의 로그인 수단으로 등록합니다. 개인키는 이 브라우저 밖으로 나가지 않습니다.')}</p>
      {!m.op && (
        <Field label={tr('이 키의 암호 문구')} hint={tr('이 키가 맞다는 증명에 이 키로 한 번 서명합니다. 암호 문구는 어디에도 저장하지 않습니다.')}>
          <input type="password" autoComplete="current-password" value={pass} onChange={(e) => setPass(e.target.value)} onKeyDown={(e) => e.key === 'Enter' && pass && !busy && void run()} autoFocus />
        </Field>
      )}
      {err !== undefined && <MutationError error={err} />}
      <MutationError error={m.error} />
      {m.op && <OpPanel op={m.op} onChange={(o) => (m.setOp(o), o.state === 'applied' && markRegistered(k.id, true), onDone())} />}
    </Dialog>
  );
}

/** 지금 화면 언어가 어디서 왔나 */
const LANG_SOURCE: Record<LangSource, string> = { account: tr('기본 언어'), browser: tr('이 브라우저'), system: tr('브라우저 설정') };

function PrefsCard() {
  const toast = useToast();
  const session = useSession();
  const st = useOptional(loadPrefs);
  const [p, setP] = useState<UiPrefs>({});
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>();
  // 언어 두 칸은 고르면 저장 전에도 화면을 바꿔 미리 보인다(페이지를 다시 열어 바뀜). 미리 보는 값은 다시 열어도 이어진다
  const preview = langPreview();
  const [browser, setBrowser] = useState<LangChoice>(() => preview?.browser ?? browserChoice());
  useEffect(() => {
    if (st.data) setP(preview ? { ...st.data, language: preview.account } : st.data);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [st.data]);
  // 저장하지 않고 이 화면을 떠나면 원래 언어로 돌아간다(같은 화면에서 다시 그리는 것은 떠난 것이 아님)
  useEffect(
    () => () => {
      window.setTimeout(() => {
        if (!window.location.pathname.startsWith('/account')) restoreLang();
      });
    },
    [],
  );
  const pickLang = (account: LangChoice, b: LangChoice) => {
    setP((cur) => ({ ...cur, language: account }));
    setBrowser(b);
    previewLang(account, b);
  };
  const v = { ...DEFAULT_PREFS, ...Object.fromEntries(Object.entries(p).filter(([, x]) => x !== undefined)) } as typeof DEFAULT_PREFS;
  const own = Intl.DateTimeFormat().resolvedOptions().timeZone;
  const save = async () => {
    setBusy(true);
    setError(undefined);
    try {
      const saved = await savePrefs({ ...p, language: p.language ?? '' });
      toast(tr('✓ 화면 설정을 저장했습니다. 다른 브라우저에도 다음 로그인부터 적용됩니다.'));
      applyPrefs(saved);
      commitLang(saved.language ?? '', browser);
    } catch (e) {
      setError(e);
    } finally {
      setBusy(false);
    }
  };
  const set = (k: keyof UiPrefs, x: unknown) => setP((cur) => ({ ...cur, [k]: x }));
  return (
    <Card title={tr('화면 설정')}>
      <div className="g2">
        <Field label={tr('기본 언어 · Language (내 계정)')} hint={tr('저장하면 다른 브라우저·모바일에도 적용됩니다')}>
          <select value={p.language ?? ''} onChange={(e) => pickLang(e.target.value as LangChoice, browser)} disabled={!st.data} aria-label={tr('기본 언어 · Language')}>
            <option value="">{tr('정하지 않음')}</option>
            <option value="ko">{LANG_NAME.ko}</option>
            <option value="en">{LANG_NAME.en}</option>
          </select>
        </Field>
        <Field label={tr('이 브라우저의 언어')} hint={p.language ? tr('로그인 중에는 내 계정의 기본 언어({p0})가 우선합니다', { p0: LANG_NAME[p.language] }) : tr('이 브라우저에만 저장됩니다')}>
          <select value={browser} onChange={(e) => pickLang(p.language ?? '', e.target.value as LangChoice)} disabled={!st.data}>
            <option value="">{tr('브라우저 설정 따름')}</option>
            <option value="ko">{LANG_NAME.ko}</option>
            <option value="en">{LANG_NAME.en}</option>
          </select>
        </Field>
        <Field label={tr('시간대')}>
          <select value={v.timeZone} onChange={(e) => set('timeZone', e.target.value || undefined)} disabled={!st.data}>
            <option value="">{tr('브라우저 따름 ·')}{' '}{tzLabel(own)}</option>
            {timeZones().map((tz) => (
              <option key={tz} value={tz}>
                {tzLabel(tz)}
              </option>
            ))}
          </select>
        </Field>
        <Field label={tr('화면 테마')}>
          <select value={v.theme} onChange={(e) => set('theme', e.target.value as UiPrefs['theme'])} disabled={!st.data}>
            <option value="system">{tr('시스템 설정 따름')}</option>
            <option value="light">{tr('밝게')}</option>
            <option value="dark">{tr('어둡게')}</option>
          </select>
        </Field>
        <Field label={tr('표 줄 간격')}>
          <select value={v.density} onChange={(e) => set('density', e.target.value as UiPrefs['density'])} disabled={!st.data}>
            <option value="normal">{tr('보통')}</option>
            <option value="compact">{tr('좁게')}</option>
          </select>
        </Field>
        {session.user.systemAdmin && (
          <Field label={tr('대시보드 시작하기 카드')} group>
            <label className="row small" style={{ gap: 6 }}>
              <input type="checkbox" checked={!v.hideStart} onChange={(e) => set('hideStart', !e.target.checked)} disabled={!st.data} />
              {tr('보이기 (모든 단계를 마치면 저절로 사라짐)')}</label>
          </Field>
        )}
      </div>
      <span className="small muted">{st.wait ? tr('웹 서버는 아직 화면 설정을 저장하지 않습니다.') : tr('이 설정은 내 계정에 저장돼 다른 브라우저에서도 같습니다(웹 앱 데이터).')}</span>
      <span className="small muted">
        {tr('지금 화면 언어:')}{' '}{LANG_NAME[currentLang()]} · {LANG_SOURCE[langSource()]}
        {preview ? tr(' · 미리 보는 중(저장하지 않으면 떠날 때 돌아갑니다)') : ''}
      </span>
      <MutationError error={error ?? st.error} />
      <div className="row" style={{ justifyContent: 'flex-end' }}>
        <button type="button" className="btn primary" disabled={!st.data || busy} onClick={() => void save()}>
          {tr('저장')}</button>
      </div>
    </Card>
  );
}

/** 내 동작 범위. 읽기만 하고, 바꾸는 것은 시스템 관리자가 사용자 화면에서 한다 */
export function MyScope({ id }: { id: string }) {
  const q = usePoll((sig) => accountScope(id, sig), [id], 0);
  if (q.error) return <span className="small muted">{noEndpoint(q.error) ? tr('서버 기능 대기') : tr('읽지 못했습니다')}</span>;
  const sc = q.data;
  if (!sc) return <span className="muted">…</span>;
  const parts = [sc.actions.length ? tr('허용 동작 {p0}', { p0: sc.actions.join(', ') }) : '', sc.keyOnly ? tr('키로만 로그인') : ''].filter(Boolean);
  return (
    <span>
      {parts.length ? parts.join(' · ') : tr('제한 없음')}
      <br />
      <span className="small muted">{tr('바꾸려면 시스템 관리자에게 요청합니다.')}</span>
    </span>
  );
}
