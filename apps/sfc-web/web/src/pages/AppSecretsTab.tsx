// SPDX-License-Identifier: Apache-2.0

// 앱 상세 › 비밀값 (캔버스 v2 TenantAppSecrets, web-api 64-app-secrets.md).
// 이 앱에만 있는 비밀값(앱 범위)과, app.yaml이 부르는 이름을 앱 → 테넌트 → 클러스터 순서로 찾은 결과를 보인다.
// 값 쓰기·만들기는 보관함 작업이라 배포 없이 여기서 한다. 값은 어디에도 보이지 않는다(생성한 값만 한 번).
import { useState } from 'react';
import { Link, useNavigate } from 'react-router-dom';
import { appSecretNameProblem, appSecrets, appSecretsPath, resolveAppSecret, SCOPE_LABEL, type AppSecretRow, type AppSecrets, type Resolve, type ScopeName } from '../api/appSecrets';
import { appPath, tenantVault, vaultUsages } from '../api/endpoints';
import type { AppView, VaultUsage } from '../api/types';
import { useTenantRole } from '../auth/session';
import { Dialog } from '../components/Dialog';
import { Menu } from '../components/Menu';
import { MutationError, OpPanel, useMutation } from '../components/OpPanel';
import { OnceDialog } from '../components/SecretGen';
import { PublicKeyDialog, usePublicKeys } from '../components/PublicKeys';
import { Load } from '../components/states';
import { Badge, Card, Field, HelpBox } from '../components/ui';
import { tr } from '../i18n';
import { secretBindings, secretRefs, type BindingWay, type SecretBinding, type SecretRef } from '../lib/secretRefs';
import { usePoll } from '../lib/usePoll';
import { BOOK, bookLive } from '../lib/liveTopics';
import { NewValueCard, type OnceShow } from './Vault';
import { ApprovalCard, GrantedCard } from './VaultApproval';
import { ALIAS_RE, aliasKey, ENV_RE, KEY_RE, linkSecret, LinkError, serviceNames, SOCKET_RE, unlinkSecret, type LinkWay } from '../lib/secretLink';

const enc = encodeURIComponent;
const SCOPE_TONE: Record<ScopeName, string> = { app: 'kc', tenant: 'kc t', cluster: 'kc c' };
export const ScopeChip = ({ s }: { s: ScopeName }) => <span className={SCOPE_TONE[s]}>{SCOPE_LABEL[s]}</span>;

export function AppSecretsTab({ a, current }: { a: AppView; current?: string }) {
  const role = useTenantRole();
  const canWrite = role.canDeploy;
  const q = usePoll((s) => appSecrets(a.tenant, a.app, s), [a.tenant, a.app], 0, bookLive(BOOK.vault));
  const [once, setOnce] = useState<OnceShow>();
  return (
    <>
      <HelpBox terms={tr('앱 범위 (app scope) · 찾는 순서 (resolve) · 가림 (shadow)')}>
        <b>{tr('이 탭은')}</b> {tr('이 앱의 서비스가 받는 비밀값을 봅니다. 이름은 앱 → 테넌트 → 클러스터 순서로 올라가며 찾고, 먼저 찾은 곳의 값을 씁니다. 값은 어디에도 보이지 않습니다. 앱 비밀값 만들기와 값 쓰기는 배포 없이 여기서 합니다.')}
      </HelpBox>
      <Load q={q} what={tr('앱 비밀값을 불러오지 못했습니다')} rows={4}>
        {(v) => <Body a={a} v={v} current={current} canWrite={canWrite} onChange={() => void q.refresh()} onOnce={setOnce} />}
      </Load>
      <div className="row small" style={{ justifyContent: 'flex-end' }}>
        <span className="muted">{tr('테넌트 전체 비밀값과 묶음은 한곳에서 관리합니다')}</span>
        <Link to={`/t/${enc(a.tenant)}/data/vault`}>{tr('테넌트 › 데이터 › 비밀값 →')}</Link>
      </div>
      {once && <OnceDialog secret={once.secret} values={once.values} specs={once.specs} after={tr('파일 · 환경 변수로 받는 서비스는 같은 app.yaml로 다시 배포해야 새 값을 받습니다. 소켓으로 받는 값은 바로 전달됩니다.')} onClose={() => setOnce(undefined)} />}
    </>
  );
}

// ── 이름 찾는 순서 ──

const refKey = (r: SecretRef) => `${r.group ? 'g' : 's'}:${r.name}`;

function Body({ a, v, current, canWrite, onChange, onOnce }: { a: AppView; v: AppSecrets; current?: string; canWrite: boolean; onChange: () => void; onOnce: (x: OnceShow) => void }) {
  // app.yaml이 부르는 이름 + 앱 범위에만 있는 이름
  const names = new Map<string, SecretRef>();
  for (const r of secretRefs(current)) names.set(refKey(r), r);
  for (const it of v.items) if (!it.parentName) names.set(refKey({ name: it.name, group: it.kind === 'group' }), { name: it.name, group: it.kind === 'group' });
  const list = [...names.values()].sort((x, y) => x.name.localeCompare(y.name));
  const key = list.map(refKey).join(',');
  const rq = usePoll((s) => Promise.all(list.map((r) => resolveAppSecret(a.tenant, a.app, r.name, r.group, s))), [a.tenant, a.app, key, v.collection ?? 0], 0, bookLive(BOOK.vault));
  const [tick, setTick] = useState(0);
  return (
    <>
      <ServicesCard a={a} v={v} current={current} resolves={rq.data} canWrite={canWrite} names={list} />
      <div className="grid-2">
        <ResolveCard a={a} list={list} rq={rq} />
        <ScopeCard a={a} v={v} canWrite={canWrite} onChange={onChange} onOnce={onOnce} />
      </div>
      <ApprovalCard tenant={a.tenant} items={[]} canDeploy={canWrite} app={a.app} onApproved={() => setTick((x) => x + 1)} />
      <GrantedCard tenant={a.tenant} reload={tick} app={a.app} />
      <span className="small muted">{tr('비밀번호로 보호된 묶음만 나옵니다. 승인은 배포할 때 배포 검토의 ‘필요한 승인’ 단계에서 받고, 못 받은 것은 승인 대기 메뉴에 모입니다(어디서 승인하든 같은 기록). 승인 기다리는 동안 그 배포는 시작하지 않습니다.')}</span>
    </>
  );
}

// ── 서비스가 받는 비밀값 (캔버스 TenantAppSecrets 위 표, Sync1130Apps 규칙) ──
const WAY: Record<BindingWay, string> = { file: tr('파일'), env: tr('환경 변수'), from: tr('묶어 받기 (from)'), socket: tr('소켓') };
const FIXED_SCOPE = /^(app|tenant|cluster)\//;

function ServicesCard({ a, v, current, resolves, canWrite, names }: { a: AppView; v: AppSecrets; current?: string; resolves?: Resolve[]; canWrite: boolean; names: SecretRef[] }) {
  const rows = secretBindings(current);
  const navigate = useNavigate();
  const [linking, setLinking] = useState(false);
  const [unlinking, setUnlinking] = useState<SecretBinding>();
  // 연결은 app.yaml에 저장되어 새 버전으로 배포된다: 고친 글을 앱 편집(검사 → 미리보기 → 배포)에 넘긴다
  const review = (yaml: string, from: string) => navigate(`${appPath(a.tenant, a.app)}/edit`, { state: { yaml, from } });
  const off = !current ? tr('지금 app.yaml을 읽는 중입니다') : canWrite ? undefined : tr('이 테넌트의 배포 권한이 필요합니다');
  const found = (b: SecretBinding): ScopeName | undefined => {
    const fixed = FIXED_SCOPE.exec(b.source)?.[1] as ScopeName | undefined;
    if (fixed) return fixed;
    return b.ref ? resolves?.find((r) => refKey(r) === refKey(b.ref!))?.chosen || undefined : undefined;
  };
  const appRev = (b: SecretBinding) => (found(b) === 'app' && b.ref ? v.items.find((x) => x.name === b.ref!.name && !x.parentName && (x.kind === 'group') === b.ref!.group)?.revision : undefined);
  const needsDeploy = rows.some((b) => b.way !== 'socket');
  return (
    <Card
      title={tr('서비스가 받는 비밀값 ({n})', { n: rows.length })}
      flush
      actions={
        <span className="row" style={{ gap: 6 }}>
          {needsDeploy && (
            <Link className="btn sm" to={`/t/${enc(a.tenant)}/apps/${enc(a.app)}/edit`} title={tr('지금 app.yaml 그대로 검사 → 미리보기 → 배포')}>
              {tr('다시 배포')}
            </Link>
          )}
          <button type="button" className="btn sm" disabled={!!off} title={off} onClick={() => setLinking(true)}>
            {tr('＋ 비밀값 연결…')}
          </button>
        </span>
      }
    >
      {rows.length === 0 ? (
        <div className="muted small" style={{ padding: '10px 12px' }}>
          {tr('이 앱의 서비스는 비밀값을 받지 않습니다.')}
        </div>
      ) : (
        <table className="tbl">
          <thead>
            <tr>
              <th>{tr('서비스')}</th>
              <th>{tr('받는 이름')}</th>
              <th>{tr('방식')}</th>
              <th>{tr('찾은 곳 · 비밀값')}</th>
              <th>{tr('값을 바꾸면')}</th>
              <th aria-label={tr('작업')} />
            </tr>
          </thead>
          <tbody>
            {rows.map((b, i) => {
              const sc = found(b);
              const rev = appRev(b);
              return (
                <tr key={i}>
                  <td className="mono">{b.service}</td>
                  <td className="mono break-any">{b.way === 'socket' ? 'sfev.sock' : (b.as ?? <span className="muted">—</span>)}</td>
                  <td>{WAY[b.way]}</td>
                  <td>
                    <span className="row" style={{ gap: 6, flexWrap: 'wrap' }}>
                      {sc ? <ScopeChip s={sc} /> : resolves ? <Badge tone="er">{tr('찾지 못함')}</Badge> : null}
                      <span className="mono break-any">{b.source.replace(FIXED_SCOPE, '')}</span>
                      {rev !== undefined && <span className="mono small muted">rev {rev}</span>}
                    </span>
                  </td>
                  <td className="small">{b.way === 'socket' ? tr('바로 전달') : tr('다음 배포부터')}</td>
                  <td>
                    <Menu label={tr('{name} 연결 메뉴', { name: b.as ?? b.source })} button="⋯" items={[{ label: tr('연결 끊기…'), danger: true, onSelect: () => setUnlinking(b), disabledReason: off }]} />
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
      )}
      {needsDeploy && (
        <div className="small muted" style={{ padding: '8px 12px' }}>
          {tr('값을 바꾼 뒤에는 같은 app.yaml로 다시 배포해야 새 값을 받습니다. 컨테이너를 다시 시작하는 것만으로는 옛 값이 그대로입니다. 소켓(sfev.sock)으로 받는 값은 바로 전달됩니다.')}
        </div>
      )}
      {linking && current && <LinkDialog a={a} yaml={current} names={[...new Set([...names.filter((n) => !n.group).map((n) => n.name), ...v.items.filter((x) => x.kind !== 'group' && !x.parentName).map((x) => x.name)])].sort()} onClose={() => setLinking(false)} onReview={(y) => review(y, tr('비밀값 연결을 더한 app.yaml'))} />}
      {unlinking && current && <UnlinkDialog a={a} yaml={current} b={unlinking} onClose={() => setUnlinking(undefined)} onReview={(y) => review(y, tr('비밀값 연결을 뺀 app.yaml'))} />}
    </Card>
  );
}

/** ＋ 비밀값 연결 (캔버스 TenantAppSecrets 다이얼로그). 고친 app.yaml 줄을 보이고, 보내기는 앱 편집의 검토 → 배포 */
function LinkDialog({ a, yaml, names, onClose, onReview }: { a: AppView; yaml: string; names: string[]; onClose: () => void; onReview: (yaml: string) => void }) {
  const svcs = serviceNames(yaml);
  const [service, setService] = useState(svcs[0] ?? '');
  const [way, setWay] = useState<LinkWay>('env');
  const [source, setSource] = useState('');
  const [key, setKey] = useState('value');
  const [name, setName] = useState('');
  const [target, setTarget] = useState('');
  const [mode, setMode] = useState<'0400' | '0440'>('0400');
  const had = way === 'socket' ? undefined : aliasKey(yaml, source);
  const srcErr = !source ? undefined : way === 'socket' ? (SOCKET_RE.test(source) ? undefined : tr('이름 · group/이름 · app/ · tenant/ · cluster/ 접두어')) : ALIAS_RE.test(source) ? undefined : tr('소문자 · 숫자 · . _ - 로 된 이름 (범위 접두어 없이)');
  const reserved = ['app', 'tenant', 'cluster', 'group', 'apps'].includes(source.replace(/^(app|tenant|cluster)\//, '').replace(/^group\//, ''));
  const keyErr = way !== 'socket' && !had && key && !KEY_RE.test(key) ? tr('영문 · 숫자 · . _ - 128자까지') : undefined;
  const nameErr = way === 'env' && name && !ENV_RE.test(name) ? tr('[A-Za-z_][A-Za-z0-9_]* 모양이어야 합니다') : undefined;
  const ready = !!service && !!source && !srcErr && !reserved && !keyErr && (way !== 'env' || (!!name && !nameErr)) && (way !== 'file' || !!(target || source)) && (way === 'socket' || !!(had ?? key));
  let out: string | undefined;
  let err: string | undefined;
  if (ready) {
    try {
      out = linkSecret(yaml, { service, source, way, key: had ?? key, name: way === 'env' ? name : undefined, target: way === 'file' ? target || undefined : undefined, mode: way === 'file' ? mode : undefined });
    } catch (e) {
      err = e instanceof LinkError ? (e.message === 'env name in use' ? tr('이 서비스에 같은 환경 변수 이름이 이미 있습니다') : e.message === 'already linked' ? tr('이미 연결되어 있습니다') : e.message) : String(e);
    }
  }
  return (
    <Dialog
      title={tr('비밀값 연결 · {app}', { app: a.app })}
      width={560}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose}>
            {tr('취소')}
          </button>
          <button type="button" className="btn primary" disabled={!out} onClick={() => out && onReview(out)}>
            {tr('검토 후 배포…')}
          </button>
        </>
      }
    >
      <div className="row" style={{ gap: 10, alignItems: 'flex-start' }}>
        <Field label={tr('서비스')}>
          <select value={service} onChange={(e) => setService(e.target.value)}>
            {svcs.map((s) => (
              <option key={s} value={s}>
                {s}
              </option>
            ))}
          </select>
        </Field>
        <Field label={tr('비밀값')} hint={tr('이름만 쓰면 앱 → 테넌트 → 클러스터 순서로 찾습니다')} error={srcErr ?? (reserved ? tr('예약 이름 app · tenant · cluster · group · apps는 비밀값 이름으로 못 씁니다') : undefined)}>
          <input className="mono" list="app-secret-names" value={source} onChange={(e) => setSource(e.target.value.trim())} placeholder="signing-key" />
          <datalist id="app-secret-names">
            {names.map((n) => (
              <option key={n} value={n} />
            ))}
          </datalist>
        </Field>
      </div>
      <Field label={tr('방식')} hint={tr('바이너리 · 64KiB 넘는 값은 파일. 소켓은 이 서비스가 sfev.sock을 켰을 때만')} group>
        <span className="row" style={{ gap: 12 }} role="radiogroup" aria-label={tr('방식')}>
          {(['file', 'env', 'socket'] as const).map((w) => (
            <label key={w} className="row" style={{ gap: 6, cursor: 'pointer' }}>
              <input type="radio" name="link-way" checked={way === w} onChange={() => setWay(w)} />
              {WAY[w]}
            </label>
          ))}
        </span>
      </Field>
      {way !== 'socket' && (
        <Field label={tr('키')} hint={had ? tr('이 app.yaml에 같은 별칭이 있어 그 키({key})를 씁니다', { key: had }) : tr('비밀값 안의 키 이름')} error={keyErr}>
          <input className="mono" value={had ?? key} disabled={!!had} onChange={(e) => setKey(e.target.value.trim())} />
        </Field>
      )}
      {way === 'env' && (
        <Field label={tr('이름')} hint={tr('[A-Za-z_][A-Za-z0-9_]* · 일반 환경 변수와 같은 이름이면 배포 검사에서 막힙니다')} error={nameErr}>
          <input className="mono" value={name} onChange={(e) => setName(e.target.value.trim())} placeholder="APP_SIGNING_KEY" />
        </Field>
      )}
      {way === 'file' && (
        <div className="row" style={{ gap: 10, alignItems: 'flex-start' }}>
          <Field label={tr('경로')} hint={tr('비우면 /run/secrets/{source}. 상대 경로는 /run/secrets/ 아래', { source: source || '…' })}>
            <input className="mono" value={target} onChange={(e) => setTarget(e.target.value.trim())} placeholder={`/run/secrets/${source || 'name'}`} />
          </Field>
          <Field label={tr('권한')}>
            <select value={mode} onChange={(e) => setMode(e.target.value as '0400' | '0440')}>
              <option value="0400">0400</option>
              <option value="0440">0440</option>
            </select>
          </Field>
        </div>
      )}
      {err && <div className="bn warn">{err}</div>}
      <span className="small muted">{tr('저장하면 앱 편집으로 넘어가 검사 → 미리보기를 거쳐 새 버전으로 배포합니다. 파일 · 환경 변수는 그 서비스의 컨테이너를 다시 만듭니다. 값 쓰기 · 승인은 배포 없이 이 탭에서 합니다.')}</span>
    </Dialog>
  );
}

/** ⋯ 연결 끊기: 그 줄을 뺀 app.yaml을 앱 편집으로 넘긴다. 비밀값 자체는 지우지 않는다 */
function UnlinkDialog({ a, yaml, b, onClose, onReview }: { a: AppView; yaml: string; b: SecretBinding; onClose: () => void; onReview: (yaml: string) => void }) {
  let out: string | undefined;
  let err: string | undefined;
  try {
    out = unlinkSecret(yaml, b);
  } catch (e) {
    err = e instanceof Error ? e.message : String(e);
  }
  const what = b.way === 'socket' ? tr('소켓 {source}', { source: b.source }) : b.way === 'from' ? tr('묶어 받기 {source}', { source: b.source }) : `${WAY[b.way]} ${b.as ?? b.source}`;
  return (
    <Dialog
      title={tr('{what} 연결을 끊을까요?', { what })}
      width={420}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose}>
            {tr('취소')}
          </button>
          <button type="button" className="btn primary" disabled={!out} onClick={() => out && onReview(out)}>
            {tr('검토 후 배포…')}
          </button>
        </>
      }
    >
      <span>{tr('{service}의 {what}이(가) 빠진 새 버전을 배포합니다. 비밀값 {source} 자체는 지우지 않습니다.', { service: b.service, what, source: b.source })}</span>
      {err && <div className="bn warn">{tr('app.yaml에서 이 연결을 찾지 못했습니다: {err}', { err })}</div>}
      <span className="small muted">{tr('앱 {app} 편집으로 넘어가 검사 → 미리보기를 거쳐 배포합니다.', { app: a.app })}</span>
    </Dialog>
  );
}

function ResolveCard({ a, list, rq }: { a: AppView; list: SecretRef[]; rq: ReturnType<typeof usePoll<Resolve[]>> }) {
  return (
    <Card title={tr('이름 찾는 순서')}>
      <div className="chain">
        <span className="n">{tr('앱 {app}', { app: a.app })}</span>
        <span className="ar">→</span>
        <span className="n">{tr('테넌트 {t}', { t: a.tenant })}</span>
        <span className="ar">→</span>
        <span className="n">{tr('클러스터')}</span>
      </div>
      {list.length === 0 ? (
        <span className="muted small">{tr('이 앱이 부르는 비밀값이 없습니다.')}</span>
      ) : (
        <Load q={rq} rows={list.length} what={tr('찾는 순서를 읽지 못했습니다')}>
          {(rs) => (
            <div className="gtbl">
              <div className="gr th" style={{ gridTemplateColumns: COLS }}>
                <span>{tr('이름')}</span>
                <span>{tr('앱')}</span>
                <span>{tr('테넌트')}</span>
                <span>{tr('클러스터')}</span>
                <span>{tr('쓰는 것')}</span>
              </div>
              {rs.map((r) => (
                <ResolveRow key={refKey(r)} r={r} />
              ))}
            </div>
          )}
        </Load>
      )}
      <span className="small muted">{tr('x-sfc.secrets의 from · env · socket과 secrets의 이름 모두 이 순서로 찾습니다. app/ · tenant/ · cluster/ 접두어를 붙이면 그 한 곳만 봅니다. 읽을 권한이 없는 단계를 만나면 다음으로 넘어가지 않고 거절합니다. 어디에도 없으면 배포 계획에서 막습니다.')}</span>
    </Card>
  );
}
const COLS = 'minmax(0,1.6fr) 0.6fr 0.7fr 0.7fr minmax(0,1.4fr)';

/** ✓ 찾음 · — 없음 · 잠김(읽을 수 없음) · 종류가 다르면 ✕ */
function stepMark(r: Resolve, s: ScopeName) {
  const st = r.steps.find((x) => x.scope === s);
  if (!st) return <span className="muted">—</span>;
  if (!st.readable) return <span className="muted" title={tr('이 계정은 이 범위를 읽을 수 없습니다')}>{tr('볼 수 없음')}</span>;
  if (!st.found) return <span className="muted">—</span>;
  const wrong = st.kind && st.kind !== (r.group ? 'group' : 'object');
  return wrong ? <span title={tr('종류가 다릅니다 (비밀값 · 묶음)')}>✕</span> : <span>✓</span>;
}

function ResolveRow({ r }: { r: Resolve }) {
  const hidden = r.chosen ? r.steps.filter((x) => x.found && x.readable && x.scope !== r.chosen && ORDER.indexOf(x.scope) > ORDER.indexOf(r.chosen as ScopeName)).map((x) => x.scope) : [];
  return (
    <div className="gr" style={{ gridTemplateColumns: COLS }}>
      <span className="mono break-any">
        {r.group ? <span className="muted">group/</span> : null}
        {r.name}
      </span>
      <span>{stepMark(r, 'app')}</span>
      <span>{stepMark(r, 'tenant')}</span>
      <span>{stepMark(r, 'cluster')}</span>
      <span className="row" style={{ gap: 6, flexWrap: 'wrap' }}>
        {r.code ? (
          <Badge tone="er">{r.code === 'SECRET_APP_SCOPE' ? tr('앱 범위 규칙에 걸림') : r.chosen ? tr('종류가 다름') : tr('없음 · 배포가 막힘')}</Badge>
        ) : r.chosen ? (
          <ScopeChip s={r.chosen} />
        ) : null}
        {!r.code && hidden.map((h) => <span key={h} className="muted small">{tr('{s} 것 가림', { s: SCOPE_LABEL[h] })}</span>)}
      </span>
    </div>
  );
}
const ORDER: ScopeName[] = ['app', 'tenant', 'cluster'];

// ── 이 앱의 비밀값 (앱 범위) ──

function ScopeCard({ a, v, canWrite, onChange, onOnce }: { a: AppView; v: AppSecrets; canWrite: boolean; onChange: () => void; onOnce: (x: OnceShow) => void }) {
  const scope = tenantVault(a.tenant);
  const uq = usePoll((s) => (v.group ? vaultUsages(scope, v.group, s) : Promise.resolve([] as VaultUsage[])), [a.tenant, v.group, v.collection ?? 0], 0, bookLive(BOOK.vault));
  const navigate = useNavigate();
  const [creating, setCreating] = useState<'secret' | 'group'>();
  const [writing, setWriting] = useState<string>();
  const need = canWrite ? undefined : tr('이 테넌트의 관리자 권한이 필요합니다');
  const usersOf = (it: AppSecretRow) => [...new Set((uq.data ?? []).filter((u) => u.secrets.includes(it.id)).map((u) => u.service ?? u.standalone ?? '?'))];
  const rows = [...v.items].sort((x, y) => (x.parentName || x.name).localeCompare(y.parentName || y.name) || Number(y.kind === 'group') - Number(x.kind === 'group') || x.name.localeCompare(y.name));
  const groups = v.items.filter((x) => x.kind === 'group' && x.status === 'active');
  const target = writing ? v.items.find((x) => x.name === writing && x.kind === 'object') : undefined;
  return (
    <Card
      title={tr('이 앱의 비밀값 (앱 범위)')}
      actions={
        <span className="row">
          <button type="button" className="btn sm" disabled={!!need} title={need} onClick={() => setCreating('secret')}>
            {tr('＋ 비밀값 만들기…')}
          </button>
          <button type="button" className="btn sm" disabled={!!need} title={need} onClick={() => setCreating('group')}>
            {tr('＋ 묶음 만들기…')}
          </button>
        </span>
      }
    >
      {rows.length === 0 ? (
        <span className="muted small">{tr('이 앱에만 있는 비밀값이 아직 없습니다. 테넌트 비밀값과 같은 이름으로 만들면 이 앱에서만 그 값을 가립니다.')}</span>
      ) : (
        <div className="gtbl">
          <div className="gr th" style={{ gridTemplateColumns: SCOLS }}>
            <span>{tr('비밀값')}</span>
            <span>{tr('리비전')}</span>
            <span>{tr('쓰는 서비스')}</span>
            <span />
          </div>
          {rows.map((it) => {
            const users = usersOf(it);
            const off = it.status !== 'active' ? tr('무효화했거나 설정 중인 항목입니다') : it.pendingWrite ? tr('진행 중인 쓰기가 있습니다') : need;
            return (
              <div key={it.id} className="gr" style={{ gridTemplateColumns: SCOLS }}>
                <span className="row break-any" style={{ gap: 6, flexWrap: 'wrap' }}>
                  {it.parentName && <span className="muted">{it.parentName} /</span>}
                  <span className="mono">{it.name}</span>
                  {it.kind === 'group' && <Badge tone="tag">{tr('묶음')}</Badge>}
                  {it.status !== 'active' && <Badge tone="wa">{it.status}</Badge>}
                  {it.shadows.map((s) => (
                    <span key={s} className="muted small">
                      {tr('{s} 것 가림', { s: SCOPE_LABEL[s] })}
                    </span>
                  ))}
                </span>
                <span className="mono">rev {it.revision}</span>
                <span>{uq.data ? users.join(', ') || <span className="muted">—</span> : '…'}</span>
                <RowMenu base={scope.base} it={it} off={off} onWrite={() => setWriting(it.name)} onOpen={() => navigate(`/t/${enc(a.tenant)}/data/vault?id=${enc(it.id)}`)} />
              </div>
            );
          })}
        </div>
      )}
      <span className="small muted">{tr('테넌트 보관함 안의 예약 묶음 apps/{app}입니다. 다른 앱은 이름을 찾을 때 여기를 보지 않습니다. 앱을 내려도 남고, 완전 삭제하면 함께 폐기합니다.', { app: a.app })}</span>
      {creating && <CreateDialog a={a} v={v} kind={creating} groups={groups} onClose={() => setCreating(undefined)} onDone={(name) => (setCreating(undefined), onChange(), creating === 'secret' && setWriting(name))} />}
      {target && (
        <Dialog title={tr('새 값 쓰기 · {name}', { name: target.name })} width={560} onClose={() => setWriting(undefined)}>
          <NewValueCard key={`${target.id}/${target.revision}`} scope={scope} v={target} canDeploy={canWrite} onDone={() => (setWriting(undefined), onChange())} onOnce={(x) => onOnce({ ...x, secret: target.name })} />
        </Dialog>
      )}
    </Card>
  );
}
const SCOLS = 'minmax(0,2fr) 0.6fr minmax(0,1fr) 40px';

/** 행 ⋯ 메뉴. 생성기로 쓴 키 쌍이 있으면 '공개 키 보기'가 붙는다 */
function RowMenu({ base, it, off, onWrite, onOpen }: { base: string; it: AppSecretRow; off?: string; onWrite: () => void; onOpen: () => void }) {
  const pub = usePublicKeys(base, it.kind === 'object' ? it.id : undefined, it.revision);
  const [show, setShow] = useState(false);
  return (
    <>
      <Menu
        label={tr('{name} 메뉴', { name: it.name })}
        button="⋯"
        items={[
          ...(it.kind === 'object' ? [{ label: tr('새 값 쓰기…'), onSelect: onWrite, disabledReason: off }] : []),
          ...(Object.keys(pub).length ? [{ label: tr('공개 키 보기'), onSelect: () => setShow(true) }] : []),
          { label: tr('보관함에서 열기 (접근 권한 · 무효화 · 폐기)'), onSelect: onOpen },
        ]}
      />
      {show && <PublicKeyDialog name={it.name} keys={pub} onClose={() => setShow(false)} />}
    </>
  );
}

function CreateDialog({ a, v, kind, groups, onClose, onDone }: { a: AppView; v: AppSecrets; kind: 'secret' | 'group'; groups: AppSecretRow[]; onClose: () => void; onDone: (name: string) => void }) {
  const m = useMutation();
  const [name, setName] = useState('');
  const [parent, setParent] = useState('');
  const [keysText, setKeysText] = useState('value');
  const keys = [...new Set(keysText.split(',').map((k) => k.trim()).filter(Boolean))];
  const keysErr = kind === 'group' ? undefined : !keys.length ? tr('키 이름을 하나 이상') : keys.length > 64 ? tr('64개까지') : keys.find((k) => !/^[A-Za-z0-9_.-]+$/.test(k)) ? tr('영문·숫자·_ . -만') : undefined;
  const taken = v.items.some((x) => x.name === name && x.status !== 'retired');
  const nameErr = appSecretNameProblem(name, a.app, v.generation) ?? (taken ? tr('이 앱 범위에 같은 이름이 있습니다') : undefined);
  // 같은 이름이 테넌트·클러스터에 있으면 이 앱에서만 가린다(경고)
  const rq = usePoll((s) => (name && !nameErr ? resolveAppSecret(a.tenant, a.app, name, kind === 'group', s) : Promise.resolve(undefined)), [a.tenant, a.app, name, kind, !!nameErr], 0, bookLive(BOOK.vault));
  const above = (rq.data?.steps ?? []).filter((s) => s.scope !== 'app' && s.found && s.readable);
  const valid = !!name && !nameErr && !keysErr;
  const op = m.op;
  const send = async () => {
    if (m.op || m.error) m.reset();
    const o = await m.run(appSecretsPath(a.tenant, a.app), { name, kind, ...(parent ? { parent } : {}), ...(kind === 'secret' ? { keys } : {}) });
    if (o?.state === 'applied') onDone(name);
  };
  return (
    <Dialog
      title={kind === 'group' ? tr('앱 묶음 만들기 · {app}', { app: a.app }) : tr('앱 비밀값 만들기 · {app}', { app: a.app })}
      width={560}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose}>
            {op?.state === 'applied' ? tr('닫기') : tr('취소')}
          </button>
          {op?.state !== 'applied' && (
            <button type="button" className="btn primary" disabled={!valid || m.busy} onClick={() => void send()}>
              {m.busy ? tr('보내는 중…') : tr('만들기')}
            </button>
          )}
        </>
      }
    >
      <Field label={tr('범위')}>
        <span>{tr('앱 {app} (고정)', { app: a.app })}</span>
      </Field>
      <Field label={tr('이름')} error={nameErr} hint={tr('예약 이름 app · tenant · cluster · group · apps는 쓸 수 없습니다')}>
        <input className="mono" value={name} onChange={(e) => setName(e.target.value.trim())} placeholder={kind === 'group' ? 'payments' : 'signing-key'} />
      </Field>
      <Field label={tr('묶음')} hint={tr('이 앱 범위의 묶음만')}>
        <select value={parent} onChange={(e) => setParent(e.target.value)}>
          <option value="">{tr('묶음 없음')}</option>
          {groups.map((g) => (
            <option key={g.id} value={g.name}>
              {g.name}
            </option>
          ))}
        </select>
      </Field>
      {kind === 'secret' && (
        <Field label={tr('키 이름')} error={keysErr} hint={tr('여러 키면 쉼표로 · 만든 뒤 바로 값 쓰기(직접 입력 또는 생성기)로 이어 갑니다')}>
          <input className="mono" value={keysText} onChange={(e) => setKeysText(e.target.value)} />
        </Field>
      )}
      {above.length > 0 && (
        <div className="note wa small">
          {tr('{where}에 같은 이름 {name}이(가) 있습니다. 만들면 이 앱은 다음 배포부터 그것 대신 이 앱의 것을 씁니다. 다른 앱은 그대로입니다.', { where: above.map((s) => SCOPE_LABEL[s.scope]).join(' · '), name })}
        </div>
      )}
      {op && <OpPanel op={op} onChange={(o) => (m.setOp(o), o.state === 'applied' && onDone(name))} />}
      <MutationError error={m.error} />
    </Dialog>
  );
}
