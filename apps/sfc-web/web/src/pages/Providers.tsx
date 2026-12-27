// SPDX-License-Identifier: Apache-2.0

// 설정 › 외부 공급자 (캔버스 v2 ClusterSettingsProviders, 설계 devel/design/provider-accounts.md P3).
// Hostinger · iwinv · Let’s Encrypt 계정을 한 곳에서 연결하고, 다른 화면은 계정을 고르기만 한다.
// 키는 입력 상태에만 두고 보낸 뒤 지운다. 저장·주소·기록 어디에도 남기지 않는다.
import { useState } from 'react';
import { Link } from 'react-router-dom';
import { ApiError } from '../api/client';
import { checkDnsProvider, dnsProviders, type DnsProvider } from '../api/dns';
import { PROVIDERS, providers, vendorName, type ProviderAccount, type ProviderFeature, type ProviderVendor, type ProvidersView } from '../api/providers';
import type { OpView } from '../api/types';
import { Badge, Card, Field, PageHeader } from '../components/ui';
import { Dialog } from '../components/Dialog';
import { Empty, Load } from '../components/states';
import { Menu } from '../components/Menu';
import { MutationError, OpPanel, sendOp, useMutation } from '../components/OpPanel';
import { useToast } from '../components/Toast';
import { usePoll } from '../lib/usePoll';
import { kindsLive } from '../lib/liveTopics';
import { SettingsTabs } from './AiSettings';
import { tr } from '../i18n';

const FEATURE: Record<ProviderFeature, string> = { dns: tr('DNS'), 'vps-managed': tr('관리형 VPS'), 'vps-owned': tr('보유 VPS'), acme: tr('인증서 발급') };
const FEATURE_ORDER: ProviderFeature[] = ['dns', 'vps-owned', 'vps-managed', 'acme'];
/** 쓰는 곳 링크: 기능마다 그 화면 */
const FEATURE_PAGE: Record<ProviderFeature, string> = { dns: '/system/domains', 'vps-managed': '/c/nodes/vps', 'vps-owned': '/c/nodes/owned-vps', acme: '/system/domains/certs' };
const ERROR: Record<string, string> = {
  exists: tr('같은 이름의 계정이 이미 있습니다. 키를 바꾸려면 그 계정의 ‘키 바꾸기’를 쓰세요.'),
  limit: tr('공급자 계정은 클러스터에 최대 32개입니다.'),
  unchanged: tr('바뀐 것이 없습니다.'),
  'in-use': tr('쓰는 곳이 남아 있어 끌 수 없습니다. 쓰는 곳을 먼저 정리하세요.'),
  unavailable: tr('키를 봉인할 수 없습니다. 웹이 붙은 노드가 투표 노드일 때만 봉인됩니다.'),
  'dns-auth-failed': tr('공급자가 토큰을 거부했습니다. 토큰과 권한을 확인하세요.'),
};
const errCode = (e: unknown) => (e instanceof ApiError ? e.code : '');

const DAY = 86400;
const now = () => Math.floor(Date.now() / 1000);
const ymd = (sec: number) => new Date(sec * 1000).toISOString().slice(0, 10);
function expiry(a: ProviderAccount): { text: string; warn: boolean } | undefined {
  if (!a.tokenExpires) return undefined;
  const left = a.tokenExpires - now();
  if (left <= 0) return { text: tr('만료됨'), warn: true };
  if (left <= 14 * DAY) return { text: tr('만료 {n}일 남음', { n: Math.ceil(left / DAY) }), warn: true };
  return { text: tr('만료 {d}', { d: ymd(a.tokenExpires) }), warn: false };
}
function keyText(a: ProviderAccount, v?: ProviderVendor) {
  const lost = a.keyLost ? ` · ${tr('키를 잃었습니다. 키를 바꾸세요')}` : '';
  if (v?.key === 'acme' || a.acme) return (a.acme?.eab ? tr('ACME 계정 키 · EAB') : tr('ACME 계정 키')) + lost;
  if (v?.key === 'key-pair') return `Access ••••${a.keyHint}${lost}`;
  return `${tr('API 토큰')} ••••${a.keyHint}${lost}`;
}
function usesText(a: ProviderAccount) {
  const n = (f: string) => a.uses.filter((u) => u.feature === f).length;
  const parts = [n('dns') ? tr('도메인 {n}', { n: n('dns') }) : '', n('acme') ? tr('인증서 {n}', { n: n('acme') }) : ''].filter(Boolean);
  if (a.features.includes('vps-managed')) parts.push(tr('VPS 노드는 VPS 화면'));
  if (a.features.includes('vps-owned')) parts.push(tr('보유 VPS는 VPS 화면'));
  return parts.join(' · ') || '—';
}

type Chip = '' | 'dns' | 'vps' | 'acme' | 'problem';

/** 설정 › 외부 공급자 */
export function ProvidersPage() {
  const q = usePoll((s) => providers(undefined, s), [], 0, kindsLive('provider-account', 'dns-provider', 'vps', 'acme-account'));
  const dq = usePoll((s) => dnsProviders(s).catch(() => [] as DnsProvider[]), [], 0, kindsLive('dns-provider', 'provider-account'));
  const [chip, setChip] = useState<Chip>('');
  const [sel, setSel] = useState<string>();
  const [dlg, setDlg] = useState<{ kind: 'add' } | { kind: 'rotate' | 'remove'; a: ProviderAccount }>();
  const toast = useToast();
  const close = () => (setDlg(undefined), q.refresh(), dq.refresh());
  const dnsOf = (a: ProviderAccount) => dq.data?.find((p) => p.id === a.name);
  const problem = (a: ProviderAccount) => !!expiry(a)?.warn || (a.features.includes('dns') && dnsOf(a)?.lastCheckOk === false && !!dnsOf(a)?.lastCheck);
  const check = async (a: ProviderAccount) => {
    try {
      await checkDnsProvider(a.name);
      toast(tr('✓ {name} 연결 정상', { name: a.name }));
    } catch (e) {
      toast(tr('! {name} 확인 실패 · {why}', { name: a.name, why: e instanceof Error ? e.message : String(e) }), 'er');
    }
    dq.refresh();
  };
  const recheckAll = async () => {
    const xs = (q.data?.accounts ?? []).filter((a) => a.features.includes('dns'));
    for (const a of xs) await checkDnsProvider(a.name).catch(() => undefined);
    q.refresh();
    dq.refresh();
    toast(tr('공급자 계정을 다시 읽었습니다'));
  };
  return (
    <>
      <PageHeader
        title={tr('설정')}
        actions={
          <>
            <button type="button" className="btn" onClick={() => void recheckAll()}>
              {tr('↻ 모두 다시 확인')}
            </button>
            <button type="button" className="btn primary" onClick={() => setDlg({ kind: 'add' })}>
              {tr('＋ 계정 연결')}
            </button>
          </>
        }
      />
      <SettingsTabs />
      <span className="small muted">{tr('Hostinger · iwinv · Let’s Encrypt 같은 외부 공급자 계정을 여기서 한 번 연결하면, DNS · VPS · 인증서 화면에서 골라 씁니다. 키를 바꾸거나 끊는 것도 여기서만 합니다.')}</span>
      <Load q={q} what={tr('공급자 계정을 불러오지 못했습니다')}>
        {(v) => {
          const xs = v.accounts;
          const has = (a: ProviderAccount, c: Chip) => (c === '' ? true : c === 'problem' ? problem(a) : c === 'vps' ? a.features.some((f) => f.startsWith('vps')) : a.features.includes(c as ProviderFeature));
          const count = (c: Chip) => xs.filter((a) => has(a, c)).length;
          const rows = xs.filter((a) => has(a, chip));
          const cur = xs.find((a) => a.name === sel) ?? rows[0];
          const chipBtn = (c: Chip, label: string) => (
            <button key={c || 'all'} type="button" className={`chip${chip === c ? ' on' : ''}`} aria-pressed={chip === c} onClick={() => setChip(c)}>
              {label} {count(c)}
            </button>
          );
          return (
            <>
              <div className="row" style={{ gap: 8, flexWrap: 'wrap' }}>
                {chipBtn('', tr('전체'))}
                {chipBtn('dns', tr('DNS'))}
                {chipBtn('vps', tr('VPS'))}
                {chipBtn('acme', tr('인증서'))}
                {chipBtn('problem', tr('문제 있음'))}
              </div>
              <Card title={tr('공급자 계정 ({n})', { n: rows.length })}>
                {xs.length === 0 ? (
                  <Empty title={tr('연결한 공급자 계정이 없습니다')} action={<button type="button" className="btn primary" onClick={() => setDlg({ kind: 'add' })}>{tr('＋ 계정 연결')}</button>}>
                    {tr('DNS 레코드, VPS 노드, 인증서 자동 발급은 여기서 연결한 계정을 골라 씁니다.')}
                  </Empty>
                ) : rows.length === 0 ? (
                  <Empty kind="filtered" title={tr('조건에 맞는 계정이 없습니다')} />
                ) : (
                  <div className="table-wrap">
                    <table className="tbl">
                      <thead>
                        <tr>
                          <th>{tr('이름')}</th>
                          <th>{tr('공급자')}</th>
                          <th>{tr('쓰는 기능')}</th>
                          <th>{tr('쓰는 곳')}</th>
                          <th>{tr('키')}</th>
                          <th>{tr('상태')}</th>
                          <th aria-label={tr('메뉴')} />
                        </tr>
                      </thead>
                      <tbody>
                        {rows.map((a) => {
                          const vend = v.vendors.find((x) => x.id === a.vendor);
                          const ex = expiry(a);
                          return (
                            <tr key={a.name} className={cur?.name === a.name ? 'selected' : undefined} aria-selected={cur?.name === a.name} onClick={() => setSel(a.name)} style={{ cursor: 'pointer' }}>
                              <td className="mono">
                                <b>{a.name}</b>
                              </td>
                              <td>{vendorName(a.vendor)}</td>
                              <td>
                                <span className="row" style={{ gap: 4, flexWrap: 'wrap' }}>
                                  {FEATURE_ORDER.filter((f) => a.features.includes(f)).map((f) => (
                                    <Badge key={f}>{FEATURE[f]}</Badge>
                                  ))}
                                </span>
                              </td>
                              <td className="small">{usesText(a)}</td>
                              <td className="small">
                                <span className="mono">{keyText(a, vend)}</span>
                                {ex && <div className={ex.warn ? 'er-text' : 'muted'}>{ex.text}</div>}
                                {a.acme?.email && <div className="muted">{a.acme.email}</div>}
                              </td>
                              <td>
                                <StateBadge a={a} dns={dnsOf(a)} />
                              </td>
                              <td onClick={(e) => e.stopPropagation()}>
                                <Menu
                                  label={tr('{name} 메뉴', { name: a.name })}
                                  items={[
                                    { label: tr('키 바꾸기…'), onSelect: () => setDlg({ kind: 'rotate', a }) },
                                    ...(a.features.includes('dns') ? [{ label: tr('다시 확인'), onSelect: () => void check(a) }] : []),
                                    { label: tr('연결 끊기…'), danger: true, onSelect: () => setDlg({ kind: 'remove', a }), disabledReason: a.uses.length ? tr('쓰는 곳이 남아 있습니다') : undefined },
                                  ]}
                                />
                              </td>
                            </tr>
                          );
                        })}
                      </tbody>
                    </table>
                  </div>
                )}
                <span className="small muted">{tr('줄을 누르면 아래에 계정 상세가 열립니다.')}</span>
              </Card>
              {cur && <Detail v={v} a={cur} dns={dnsOf(cur)} onDlg={(kind) => setDlg({ kind, a: cur })} onCheck={() => void check(cur)} onChanged={() => q.refresh()} />}
              <span className="small muted">{tr('키는 클러스터(sfcd)에 한 벌만 봉인해 둡니다. 클러스터 기록에는 이름 · 공급자 · 켠 기능 · 키 끝 4자리 · 만료만 남습니다. DNS 레코드 바꾸기와 인증서 발급은 웹이 쓸 때만 키를 빌려 메모리에 두고, VPS 요금 · 트래픽 감시는 sfcd가 직접 부릅니다.')}</span>
            </>
          );
        }}
      </Load>
      {dlg?.kind === 'add' && q.data && <ConnectDialog v={q.data} onClose={close} />}
      {dlg?.kind === 'rotate' && q.data && <RotateDialog v={q.data} a={dlg.a} onClose={close} />}
      {dlg?.kind === 'remove' && <RemoveDialog a={dlg.a} onClose={close} />}
    </>
  );
}

function StateBadge({ a, dns }: { a: ProviderAccount; dns?: DnsProvider }) {
  const ex = expiry(a);
  if (ex?.warn && a.tokenExpires && a.tokenExpires <= now()) return <Badge tone="er">{tr('토큰 만료됨')}</Badge>;
  if (a.features.includes('dns') && dns?.lastCheck && !dns.lastCheckOk) return <Badge tone="er" title={dns.lastError}>{tr('키 거부됨')}</Badge>;
  if (ex?.warn) return <Badge tone="wa">{ex.text}</Badge>;
  if (a.acme) return <Badge tone="ok">{tr('등록됨')}</Badge>;
  if (a.features.includes('dns') && !dns?.lastCheck) return <Badge tone="un">{tr('확인 전')}</Badge>;
  return <Badge tone="ok">{tr('연결됨')}</Badge>;
}

/** 계정 상세: 기능 켜고 끄기 · 쓰는 곳 · 키 바꾸기 · 연결 끊기 */
function Detail({ v, a, dns, onDlg, onCheck, onChanged }: { v: ProvidersView; a: ProviderAccount; dns?: DnsProvider; onDlg: (k: 'rotate' | 'remove') => void; onCheck: () => void; onChanged: () => void }) {
  const vend = v.vendors.find((x) => x.id === a.vendor);
  const m = useMutation();
  const toggle = async (f: ProviderFeature, on: boolean) => {
    let next = on ? [...a.features, f] : a.features.filter((x) => x !== f);
    // 관리형 VPS와 보유 VPS는 함께 켤 수 없다
    if (on && f === 'vps-managed') next = next.filter((x) => x !== 'vps-owned');
    if (on && f === 'vps-owned') next = next.filter((x) => x !== 'vps-managed');
    const op = await sendOp(m, PROVIDERS.one(a.name), { features: [...new Set(next)].sort(), expected: v.revision }, 'PATCH');
    if (op?.state === 'applied') onChanged();
  };
  const ex = expiry(a);
  return (
    <Card title={tr('계정 상세 · {name}', { name: a.name })}>
      <div className="kv">
        <span>{tr('공급자')}</span>
        <span>{vendorName(a.vendor)}</span>
        <span>{tr('키')}</span>
        <span>
          <span className="mono">{keyText(a, vend)}</span>
          {ex ? ` · ${ex.text}` : ''}
          {a.acme?.email ? ` · ${a.acme.email}` : ''}
        </span>
        {dns && (
          <>
            <span>{tr('확인')}</span>
            <span>
              {dns.lastCheck ? (dns.lastCheckOk ? tr('정상') : tr('실패 · {why}', { why: dns.lastError ?? '' })) : tr('확인 전')}
              {dns.account ? ` · ${tr('계정 {name}', { name: dns.account })}` : ''}
              {dns.remaining >= 0 ? ` · ${tr('요청 여유 {n}', { n: dns.remaining })}` : ''}
            </span>
          </>
        )}
        <span>{tr('저장')}</span>
        <span>{tr('클러스터에 봉인해 한 벌만 둠 · 웹은 쓸 때만 빌림')}</span>
        {a.addedBy && (
          <>
            <span>{tr('연결한 사람')}</span>
            <span>
              {a.addedBy}
              {a.addedAt ? ` · ${ymd(a.addedAt)}` : ''}
            </span>
          </>
        )}
      </div>
      <div className="col" style={{ gap: 8 }}>
        {(vend?.features ?? a.features).map((f) => {
          const on = a.features.includes(f);
          const uses = a.uses.filter((u) => u.feature === f);
          return (
            <div key={f} className="row" style={{ gap: 8, flexWrap: 'wrap', alignItems: 'center' }}>
              <label className="row nowrap" style={{ gap: 6 }}>
                <input type="checkbox" style={{ width: 'auto', height: 'auto' }} checked={on} disabled={m.busy || (on && uses.length > 0)} title={on && uses.length ? tr('쓰는 곳이 남아 있어 끌 수 없습니다') : undefined} onChange={(e) => void toggle(f, e.target.checked)} />
                <b>{FEATURE[f]}</b>
              </label>
              <span className="small muted">{uses.length ? tr('{refs} 이(가) 씀', { refs: uses.map((u) => u.ref).join(' · ') }) : on ? tr('켬 · 아직 쓰는 곳 없음') : tr('꺼짐')}</span>
              {on && (
                <Link className="small" to={FEATURE_PAGE[f]}>
                  {tr('보기 →')}
                </Link>
              )}
            </div>
          );
        })}
      </div>
      <div className="small muted">{tr('이름은 바꿀 수 없습니다. 다른 화면이 이름으로 계정을 가리키기 때문입니다. 새 이름으로 계정을 새로 연결하고, 쓰는 곳을 옮긴 뒤 이 계정을 끊으세요.')}</div>
      {m.error !== undefined && (ERROR[errCode(m.error)] ? <div className="note er small">{ERROR[errCode(m.error)]}</div> : <MutationError error={m.error} />)}
      {m.op && m.op.state !== 'applied' && <OpPanel op={m.op} onChange={(o: OpView) => m.setOp(o)} />}
      <div className="row" style={{ gap: 8 }}>
        <button type="button" className="btn" onClick={() => onDlg('rotate')}>
          {tr('키 바꾸기')}
        </button>
        {a.features.includes('dns') && (
          <button type="button" className="btn" onClick={onCheck}>
            {tr('다시 확인')}
          </button>
        )}
        <button type="button" className="btn danger" disabled={a.uses.length > 0} title={a.uses.length ? tr('쓰는 곳이 남아 있습니다') : undefined} onClick={() => onDlg('remove')}>
          {tr('연결 끊기')}
        </button>
      </div>
      <span className="small muted">{tr('쓰는 곳이 남아 있으면 연결을 끊을 수 없습니다. 기능을 끄는 것도 그 기능을 쓰는 곳이 없을 때만 됩니다. 키를 바꾸면 쓰는 화면 모두 새 키로 바로 바뀝니다.')}</span>
    </Card>
  );
}

function Footer({ m, label, ok, onSend, onClose, danger }: { m: ReturnType<typeof useMutation>; label: string; ok: boolean; onSend: () => void; onClose: () => void; danger?: boolean }) {
  return m.op?.state === 'applied' ? (
    <button type="button" className="btn primary" onClick={onClose}>
      {tr('닫기')}
    </button>
  ) : (
    <>
      <button type="button" className="btn" onClick={onClose}>
        {tr('취소')}
      </button>
      <button type="button" className={danger ? 'btn danger solid' : 'btn primary'} disabled={!ok || m.busy || (!!m.op && !['unknown', 'failed', 'rejected'].includes(m.op.state))} onClick={onSend}>
        {m.busy ? tr('보내는 중…') : label}
      </button>
    </>
  );
}
function OpErrors({ m }: { m: ReturnType<typeof useMutation> }) {
  const code = errCode(m.error);
  return (
    <>
      {ERROR[code] ? <div className="note er small">{ERROR[code]}</div> : <MutationError error={m.error} />}
      {m.op && <OpPanel op={m.op} onChange={(o: OpView) => m.setOp(o)} />}
    </>
  );
}

/** 키 칸: 공급자의 key 모양대로. 값은 이 창의 상태에만 있다 */
function KeyFields({ kind, k, set, disabled, fresh }: { kind: ProviderVendor['key']; k: Keys; set: (k: Keys) => void; disabled: boolean; fresh?: boolean }) {
  const pw = (label: string, field: keyof Keys, hint?: string) => (
    <Field label={label} hint={hint}>
      <input type="password" className="mono" autoComplete="off" spellCheck={false} value={k[field]} disabled={disabled} onChange={(e) => set({ ...k, [field]: e.target.value })} />
    </Field>
  );
  if (kind === 'token') return pw(fresh ? tr('새 API 토큰') : tr('API 토큰'), 'token', tr('전용 계정에서 만료일을 정해 만든 토큰을 권합니다. 저장한 뒤에는 끝 4자리만 보입니다.'));
  if (kind === 'key-pair')
    return (
      <div className="g2">
        {pw('Access Key', 'accessKey')}
        {pw('Secret Key', 'secretKey')}
      </div>
    );
  return (
    <div className="g2">
      {pw(tr('EAB 키 ID (필요한 CA만)'), 'accessKey')}
      {pw(tr('EAB HMAC 키'), 'secretKey')}
    </div>
  );
}
interface Keys {
  token: string;
  accessKey: string;
  secretKey: string;
}
const NO_KEYS: Keys = { token: '', accessKey: '', secretKey: '' };
const keyBody = (kind: ProviderVendor['key'], k: Keys) => (kind === 'token' ? { token: k.token } : kind === 'key-pair' ? { accessKey: k.accessKey, secretKey: k.secretKey } : k.accessKey ? { accessKey: k.accessKey, secretKey: k.secretKey } : {});
const keyOk = (kind: ProviderVendor['key'], k: Keys) => (kind === 'token' ? !!k.token && k.token.length <= 4096 : kind === 'key-pair' ? !!k.accessKey && !!k.secretKey : !k.accessKey === !k.secretKey);
const NAME_RE = /^[a-z0-9][a-z0-9-]{0,31}$/;

/** ＋ 계정 연결: 공급자 → 이름 · 키 → 쓸 기능 → 저장 */
function ConnectDialog({ v, onClose }: { v: ProvidersView; onClose: () => void }) {
  const m = useMutation();
  const [vendor, setVendor] = useState(v.vendors[0]?.id ?? '');
  const vend = v.vendors.find((x) => x.id === vendor);
  const [name, setName] = useState('');
  const [keys, setKeys] = useState<Keys>(NO_KEYS);
  const [features, setFeatures] = useState<ProviderFeature[]>(vend?.features.slice(0, 1) ?? []);
  const [email, setEmail] = useState('');
  const [agree, setAgree] = useState(false);
  const [expires, setExpires] = useState('');
  const acme = vend?.key === 'acme';
  const pick = (id: string) => {
    setVendor(id);
    setKeys(NO_KEYS);
    setFeatures(v.vendors.find((x) => x.id === id)?.features.slice(0, 1) ?? []);
  };
  const toggle = (f: ProviderFeature, on: boolean) =>
    setFeatures((cur) => {
      let next = on ? [...cur, f] : cur.filter((x) => x !== f);
      if (on && f === 'vps-managed') next = next.filter((x) => x !== 'vps-owned');
      if (on && f === 'vps-owned') next = next.filter((x) => x !== 'vps-managed');
      return [...new Set(next)];
    });
  const nameBad = name && !NAME_RE.test(name) ? tr('영문 소문자 · 숫자 · - 만 (1~32자)') : v.accounts.some((a) => a.name === name) ? tr('같은 이름의 계정이 있습니다') : undefined;
  const expSec = expires ? Math.floor(Date.parse(`${expires}T00:00:00Z`) / 1000) : undefined;
  const ok = !!vend && !!name && !nameBad && features.length > 0 && keyOk(vend.key, keys) && (!acme || agree);
  const send = async () => {
    if (!vend) return;
    const op = await sendOp(m, PROVIDERS.add, {
      name,
      vendor,
      features: [...features].sort(),
      ...keyBody(vend.key, keys),
      ...(expSec ? { tokenExpires: expSec } : {}),
      ...(acme ? { email: email.trim() || undefined, agreeTos: true } : {}),
    });
    if (op && op.state !== 'unknown') setKeys(NO_KEYS);
  };
  return (
    <Dialog title={tr('외부 공급자 계정 연결')} width={560} onClose={onClose} footer={<Footer m={m} label={tr('저장')} ok={ok} onSend={() => void send()} onClose={onClose} />}>
      <Field label={tr('공급자')}>
        <div className="row" style={{ gap: 6, flexWrap: 'wrap' }}>
          {v.vendors.map((x) => (
            <button key={x.id} type="button" className={`chip${x.id === vendor ? ' on' : ''}`} aria-pressed={x.id === vendor} disabled={!!m.op} onClick={() => pick(x.id)}>
              {vendorName(x.id)}
            </button>
          ))}
        </div>
      </Field>
      <Field label={tr('이름')} error={nameBad}>
        <input value={name} placeholder={`${vendor}-main`} onChange={(e) => setName(e.target.value.trim())} disabled={!!m.op} autoComplete="off" />
      </Field>
      {vend && <KeyFields kind={vend.key} k={keys} set={setKeys} disabled={!!m.op} />}
      {vend && vend.key !== 'acme' && (
        <Field label={tr('토큰 만료일 (선택)')} hint={tr('비우면 공급자가 알려 준 만료를 씁니다. 14일 · 3일 · 1일 전에 알립니다.')}>
          <input type="date" value={expires} onChange={(e) => setExpires(e.target.value)} disabled={!!m.op} style={{ width: 'auto' }} />
        </Field>
      )}
      {acme && (
        <>
          <Field label={tr('연락 이메일 (선택)')}>
            <input type="email" value={email} onChange={(e) => setEmail(e.target.value)} disabled={!!m.op} autoComplete="off" />
          </Field>
          <label className="row nowrap" style={{ gap: 6 }}>
            <input type="checkbox" style={{ width: 'auto', height: 'auto' }} checked={agree} disabled={!!m.op} onChange={(e) => setAgree(e.target.checked)} /> {tr('인증 기관의 약관에 동의합니다')}
          </label>
          <span className="small muted">{tr('계정 키는 키를 봉인하는 투표 노드가 만듭니다.')}</span>
        </>
      )}
      {vend && (
        <Field label={tr('쓸 기능')} group>
          {vend.features.map((f) => (
            <label key={f} className="row nowrap" style={{ gap: 6 }}>
              <input type="checkbox" style={{ width: 'auto', height: 'auto' }} checked={features.includes(f)} disabled={!!m.op} onChange={(e) => toggle(f, e.target.checked)} /> {FEATURE[f]}
              <span className="small muted">{f === 'dns' ? tr('어느 도메인에 붙일지는 도메인 화면에서 고릅니다') : f === 'vps-owned' ? tr('붙일 VM은 노드 › 보유 VPS에서 고릅니다') : f === 'vps-managed' ? tr('VPS 노드는 노드 › VPS에서 만듭니다') : tr('인증서 화면에서 이 계정을 고릅니다')}</span>
            </label>
          ))}
          {vend.features.includes('vps-managed') && vend.features.includes('vps-owned') && <span className="small muted">{tr('관리형 VPS와 보유 VPS는 함께 켤 수 없습니다.')}</span>}
        </Field>
      )}
      {features.includes('dns') && <span className="small muted">{tr('DNS를 켜면 저장하기 전에 토큰을 시험합니다. 실패하면 저장하지 않습니다.')}</span>}
      <OpErrors m={m} />
    </Dialog>
  );
}

function RotateDialog({ v, a, onClose }: { v: ProvidersView; a: ProviderAccount; onClose: () => void }) {
  const m = useMutation();
  const vend = v.vendors.find((x) => x.id === a.vendor);
  const kind = vend?.key ?? 'token';
  const [keys, setKeys] = useState<Keys>(NO_KEYS);
  const [expires, setExpires] = useState('');
  const expSec = expires ? Math.floor(Date.parse(`${expires}T00:00:00Z`) / 1000) : undefined;
  const send = async () => {
    const op = await sendOp(m, PROVIDERS.rotate(a.name), { ...keyBody(kind, keys), ...(expSec ? { tokenExpires: expSec } : {}), expected: v.revision });
    if (op && op.state !== 'unknown') setKeys(NO_KEYS);
  };
  const ok = kind === 'acme' ? keyOk(kind, keys) : kind === 'token' ? !!keys.token : !!keys.accessKey && !!keys.secretKey;
  return (
    <Dialog title={tr('{name} 키 바꾸기', { name: a.name })} width={560} onClose={onClose} footer={<Footer m={m} label={tr('바꾸기')} ok={ok} onSend={() => void send()} onClose={onClose} />}>
      <span className="small muted">
        {tr('지금 키 끝 4자: {hint}', { hint: `••••${a.keyHint || '????'}` })}
      </span>
      <KeyFields kind={kind} k={keys} set={setKeys} disabled={!!m.op} fresh />
      {kind !== 'acme' && (
        <Field label={tr('토큰 만료일 (선택)')}>
          <input type="date" value={expires} onChange={(e) => setExpires(e.target.value)} disabled={!!m.op} style={{ width: 'auto' }} />
        </Field>
      )}
      <span className="small muted">
        {a.features.some((f) => f.startsWith('vps')) ? tr('VPS 계정은 SSH 키도 새로 생겨, 공급자에 등록한 SSH 키 ID는 다시 등록해야 합니다. ') : ''}
        {a.acme ? tr('ACME 계정은 인증 기관에 다시 등록합니다. ') : ''}
        {a.features.includes('dns') ? tr('DNS는 새 토큰이 시험을 통과해야 바뀝니다.') : ''}
      </span>
      <OpErrors m={m} />
    </Dialog>
  );
}

function RemoveDialog({ a, onClose }: { a: ProviderAccount; onClose: () => void }) {
  const m = useMutation();
  const [typed, setTyped] = useState('');
  const send = () => sendOp(m, PROVIDERS.one(a.name), {}, 'DELETE');
  return (
    <Dialog title={tr('{name} 연결을 끊을까요?', { name: a.name })} width={560} onClose={onClose} footer={<Footer m={m} label={tr('연결 끊기')} danger ok={typed === a.name && a.uses.length === 0} onSend={() => void send()} onClose={onClose} />}>
      {a.uses.length > 0 ? (
        <div className="note er small">{tr('쓰는 곳이 남아 있어 끊을 수 없습니다: {refs}', { refs: a.uses.map((u) => u.ref).join(', ') })}</div>
      ) : (
        <span className="small">{tr('클러스터에 봉인한 키를 지우고 계정을 목록에서 뺍니다. 공급자 쪽 계정과 키는 그대로입니다. 되돌릴 수 없습니다.')}</span>
      )}
      <Field label={tr('확인하려면 계정 이름을 적으세요')}>
        <input className="mono" value={typed} onChange={(e) => setTyped(e.target.value)} disabled={!!m.op} autoComplete="off" placeholder={a.name} />
      </Field>
      <OpErrors m={m} />
    </Dialog>
  );
}
