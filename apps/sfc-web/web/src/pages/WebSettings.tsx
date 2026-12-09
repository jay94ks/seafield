// SPDX-License-Identifier: Apache-2.0

// 시스템 › 웹 앱 설정 (UI-C1, 캔버스 WebSettings · WebSettingsIx v109).
// 모두 웹 앱 자체 설정이라 sfcd 몫이 없다. 계약에 아직 없는 칸(개인 키 로그인, 동시 세션, 웹훅·MCP 보관, 웹 앱 정보 일부, 봉인 키 바꾸기)은
// 데몬 응답에 그 칸이 없으면 '웹 기능 준비 중'으로 꺼 두고, 저장할 때도 보내지 않는다(데몬은 모르는 칸을 거절한다).
import { useState, type ReactNode } from 'react';
import { Link, useLocation } from 'react-router-dom';
import { SettingsTabs } from './AiSettings';
import { putClusterName, putWebSettings, resetSeal, webSettings } from '../api/endpoints';
import type { DSealStatus, DSettingsReply, DWebSettings } from '../api/dto';
import { Badge, Card, Field, HelpBox, PageHeader, type Tone } from '../components/ui';
import { ErrorBand, Load } from '../components/states';
import { Dialog } from '../components/Dialog';
import { Refresh } from '../components/Refresh';
import { useToast } from '../components/Toast';
import { usePoll } from '../lib/usePoll';
import { when } from './WebBackup';
import { ProviderLogCard } from './ProviderLog';
import { usePhone } from '../lib/viewport';
import { MTiles, useReadOnlyTop } from '../mobile/ReadOnly';
import { fmtBytes } from '../lib/format';
import { useUnsaved } from '../components/Unsaved';
import { kindsLive } from '../lib/liveTopics';
import { useAuth, useSession } from '../auth/session';
import { ApiError } from '../api/client';
import { MutationError } from '../components/OpPanel';
import { tr } from '../i18n';

const READY = tr('웹 기능 준비 중');
const SEAL: Record<string, [Tone, string]> = {
  ready: ['ok', tr('잠김 · 정상')],
  'no-key': ['wa', tr('봉인 키 없음')],
  'wrong-key': ['er', tr('키가 맞지 않음')],
  broken: ['er', tr('파일 손상')],
};
const KIND_NAME: Record<string, string> = {
  ai: tr('AI 제공자 키 (Claude · OpenAI)'),
  incident: tr('장애 대응 클러스터 키'),
  mcp: tr('MCP 서버 토큰'),
  webhook: tr('웹훅 서명 비밀 · 헤더 토큰'),
  dns: tr('DNS 공급자 토큰 · ACME 계정 키'),
  acme: tr('ACME 계정 키'),
  'deploy-check': tr('배포 확인 계정 키'),
};

export function WebSettingsPage() {
  return usePhone() ? <MWebSettings /> : <DesktopWebSettings />;
}

/** 휴대폰 웹 앱 설정 (UI-M11 ④ 모양): 값은 글자로만, 봉인 값은 보이지 않음 */
function MWebSettings() {
  const q = usePoll((s) => webSettings(s), [], 0, kindsLive('settings'));
  useReadOnlyTop(tr('웹 앱 설정'), tr('시스템 관리자'), tr('봉인 키·백업·로그인·보관 기간 바꾸기는 넓은 화면에서'));
  const text = (k: Key, v: unknown) => {
    const f = LOGIN.find((x) => x.key === k);
    const o = f?.options.find(([x]) => x === v);
    if (o) return o[1];
    if (typeof v === 'number') return v === 0 && ZERO_DEFAULT[k] ? tr('기본 ({daysLabel})', { daysLabel: daysLabel(ZERO_DEFAULT[k]!) }) : daysLabel(v);
    return v === undefined ? READY : String(v);
  };
  return (
    <Load q={q} what={tr('웹 앱 설정을 읽지 못했습니다')}>
      {(d) => {
        const [tone, label] = SEAL[d.seal.state] ?? ['er', d.seal.state];
        const files = d.seal.files ?? (d.seal.kinds ?? []).reduce((a, k) => a + k.count, 0);
        return (
          <>
            <div className={`mc${tone === 'er' ? ' xer' : ''}`}>
              <div className="hd">
                <b>{tr('봉인 키 · 봉인 파일')}</b>
                <Badge tone={tone}>{label}</Badge>
              </div>
              <div className="ln">{tr('봉인 파일')} {files}{tr('개')}{d.seal.next ? tr(' · 키 바꾸는 중') : ''}</div>
              {d.seal.reason && <div className="ln">{d.seal.reason}</div>}
            </div>
            <MTiles
              items={[
                { label: tr('웹 데이터'), value: fmtBytes(d.info.dbBytes), sub: tr('스키마 {schema}', { schema: d.info.schema }) },
                { label: tr('sfcd 연결'), value: d.info.connected === false ? tr('끊김') : tr('연결됨'), sub: d.info.sfcdVersion?.version ?? tr('웹 {version}', { version: d.info.version }), warn: d.info.connected === false },
              ]}
            />
            <div className="m-sec">
              <span>{tr('로그인 · 세션')}</span>
            </div>
            <div className="li">
              {LOGIN.map((f) => (
                <div key={f.key}>
                  <span className="el">{f.label}</span>
                  <span className="r">{text(f.key, d.settings[f.key])}</span>
                </div>
              ))}
            </div>
            <div className="m-sec">
              <span>{tr('기록 보관 기간')}</span>
            </div>
            <div className="li">
              {KEEP.map((f) => (
                <div key={f.label}>
                  <span className="el">{f.label}</span>
                  <span className="r">{f.fixed ?? (f.key ? text(f.key, d.settings[f.key]) : '—')}</span>
                </div>
              ))}
            </div>
          </>
        );
      }}
    </Load>
  );
}

function DesktopWebSettings() {
  const inSettings = useLocation().pathname.startsWith('/c/settings');
  const q = usePoll((s) => webSettings(s), [], 0, kindsLive('settings'));
  return (
    <>
      <PageHeader title={tr('설정')} ids="UI-C1" actions={<Refresh q={q} poll={false} />} after={<Badge tone="pr">{tr('시스템 관리자')}</Badge>} />
      {inSettings && <SettingsTabs />}
      <HelpBox terms={tr('웹 데이터 (bbolt 파일) · 봉인 파일 (SFC_WEB_SEAL_KEY로 잠근 토큰·키 파일) · 봉인 키')}>
        <b>{tr('이 화면은')}</b>  {tr('Seafield Cluster 웹 앱 자신의 설정입니다. 클러스터 설정이 아니라 웹 앱이 따로 가진 데이터(bbolt)와 봉인 파일, 로그인 방식, 기록 보관 기간을 다룹니다. 여기서 바꾼 것은 모두 설정 변경 기록에 남습니다.')}
      </HelpBox>
      <Load q={q}>
        {(d) => (
          <>
            {/* 같은 줄 카드 높이를 맞추려고 짧은 카드(로그인 · 웹 앱 정보)는 한 칸에 쌓는다 */}
            <div className="bn info" style={{ display: 'flex', justifyContent: 'space-between', gap: 12, flexWrap: 'wrap' }}>
              <span>{tr('웹 데이터(bbolt) 백업은 백업 메뉴에서 받고 되살립니다')}</span>
              <Link to="/c/backup/web">{tr('백업 › 웹 데이터 백업 →')}</Link>
            </div>
            <div className="grid-2">
              <SealCard seal={d.seal} onChanged={q.refresh} />
              <Settings key={JSON.stringify(d.settings)} d={d} onSaved={q.refresh} aside={<><ClusterNameCard /><InfoCard info={d.info} /></>} />
            </div>
            <ProviderLogCard />
          </>
        )}
      </Load>
    </>
  );
}

// ── 봉인 키 · 봉인 파일 ──
function SealCard({ seal, onChanged }: { seal: DSealStatus; onChanged: () => void }) {
  const [dlg, setDlg] = useState<'' | 'rekey' | 'reset'>('');
  const [tone, label] = SEAL[seal.state] ?? ['er', seal.state];
  const kinds = seal.kinds ?? [];
  const files = seal.files ?? kinds.reduce((a, k) => a + k.count, 0);
  const canRekey = seal.fingerprint !== undefined;
  return (
    <Card
      title={
        <div className="row between" style={{ width: '100%' }}>
          <h2>{tr('봉인 키 · 봉인 파일')}</h2>
          <span className="row" style={{ gap: 6 }}>{seal.next && <Badge tone="pr">{tr('키 바꾸는 중')}</Badge>}<Badge tone={tone}>{label}</Badge></span>
        </div>
      }
    >
      <dl className="kv2 c120" style={{ fontSize: 13 }}>
        <dt>{tr('봉인 키')}</dt>
        <dd>
          {seal.keySource === undefined ? (
            <span className="muted">{READY}  {tr('(키 출처·지문)')}</span>
          ) : (
            <>
              {seal.keySource === 'env' ? (
                <>
                  
                  {tr('환경 변수 {name}에서 받음', { name: 'SFC_WEB_SEAL_KEY' })}
                </>
              ) : (
                tr('키 파일에서 받음')
              )}
              {seal.fingerprint && (
                <>
                  {' '}
                  
                  {tr('· 지문')} <span className="mono">{seal.fingerprint}</span>
                </>
              )}
            </>
          )}
        </dd>
        <dt>{tr('봉인 파일')}</dt>
        <dd className="mono">{seal.dir ? tr('{dir} · 파일 {files}개', { dir: seal.dir, files: files }) : tr('파일 {files}개', { files: files })}</dd>
      </dl>
      {!seal.ready && (
        <div className={`note ${seal.state === 'no-key' ? 'wa' : 'er'} small`}>
          
          {tr('봉인 파일을 열 수 없습니다. SFC_WEB_SEAL_KEY가 없거나 다릅니다')}{seal.reason ? ` (${seal.reason})` : ''}{tr('. AI·MCP·웹훅·DNS 기능이 꺼진 채로 시작했습니다. 키를 되찾을 수 없으면 봉인 파일 초기화 후 값을 다시 넣으세요.')}
        </div>
      )}
      <div className="ltbl">
        <div className="srow th">
          <span>{tr('봉인 파일에 든 것')}</span>
          <span>{tr('개수')}</span>
          <span>{tr('마지막으로 바뀜')}</span>
        </div>
        {kinds.length === 0 && (
          <div className="srow">
            <span className="muted">{tr('아직 없음')}</span>
            <span />
            <span />
          </div>
        )}
        {kinds.map((k) => (
          <div key={k.kind} className="srow">
            <span>{KIND_NAME[k.kind] ?? k.kind}</span>
            <span>{k.count}</span>
            <span>{k.modified ? when(k.modified) : '—'}</span>
          </div>
        ))}
      </div>
      <span className="muted small">{tr('값은 이 화면에서도 보이지 않습니다. 봉인 키를 잃으면 이 값들은 되살릴 수 없고 다시 넣어야 합니다. 웹 데이터 백업에는 봉인 파일이 들어가지 않습니다.')}</span>
      <div className="row" style={{ justifyContent: 'flex-end', gap: 8 }}>
        {!seal.ready && seal.state !== 'no-key' && (
          <button type="button" className="btn danger" onClick={() => setDlg('reset')}>
            
            {tr('봉인 파일 초기화…')}
          </button>
        )}
        <button type="button" className="btn" disabled={!canRekey} title={seal.fingerprint === undefined ? READY : undefined} onClick={() => setDlg('rekey')}>
          
          {tr('봉인 키 바꾸기…')}
        </button>
      </div>
      {dlg === 'rekey' && <RekeyDialog seal={seal} onClose={() => setDlg('')} />}
      {dlg === 'reset' && <ResetDialog seal={seal} onClose={() => setDlg('')} onDone={onChanged} />}
    </Card>
  );
}

function RekeyDialog({ seal, onClose }: { seal: DSealStatus; onClose: () => void }) {
  const next = seal.next;
  return (
    <Dialog
      title={tr('봉인 키 바꾸기')}
      onClose={onClose}
      footer={
        <button type="button" className="btn primary" onClick={onClose}>
          
          {tr('닫기')}
        </button>
      }
    >
      <ol className="steps3">
        <li className={next ? 'done' : 'on'}>{tr('새 키 넣고 다시 시작')}</li>
        <li className={next ? 'on' : ''}>{tr('시작할 때 다시 봉인')}</li>
        <li>{tr('옛 키 버리기')}</li>
      </ol>
      <p style={{ margin: 0 }}>
        
        {tr('봉인 키는 화면에서 바꾸지 않습니다. 웹 앱 컨테이너에 새 키를')} <span className="mono">SFC_WEB_SEAL_KEY_NEXT</span>{tr('로 더 넣고 다시 시작하면, 웹 앱이 시작할 때 봉인 파일')} {seal.files ?? 0}{tr('개를 새 키로 다시 잠급니다.')}
      </p>
      <dl className="kv2 c120" style={{ fontSize: 13 }}>
        <dt>{tr('지금 키 지문')}</dt>
        <dd className="mono">{seal.fingerprint ?? '—'}</dd>
        <dt>{tr('새 키 지문')}</dt>
        <dd>
          {next ? (
            <>
              <span className="mono">{next.fingerprint}</span> <Badge tone="pr">{tr('키 바꾸는 중')}</Badge>
            </>
          ) : (
            <span className="muted">{tr('없음 · SFC_WEB_SEAL_KEY_NEXT가 아직 없습니다')}</span>
          )}
        </dd>
      </dl>
      {next && (
        <div className="note info small">
          
          {tr('새 키로 다시 잠갔습니다. 이제')} <span className="mono">SFC_WEB_SEAL_KEY</span>{tr('를 새 키 값으로 바꾸고')} <span className="mono">SFC_WEB_SEAL_KEY_NEXT</span>{tr('를 지운 뒤 웹 앱을 다시 시작하세요.')}
        </div>
      )}
      <span className="muted small">{tr('지문은 키 해시의 앞뒤 몇 글자입니다. 키 값은 화면에 나오지 않습니다. 백업 파일도 봉인 키로 잠기므로, 옛 키로 만든 백업을 되살리려면 그 키가 필요합니다.')}</span>
    </Dialog>
  );
}

function ResetDialog({ seal, onClose, onDone }: { seal: DSealStatus; onClose: () => void; onDone: () => void }) {
  const [typed, setTyped] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>();
  const kinds = seal.kinds ?? [];
  const go = async () => {
    setBusy(true);
    setError(undefined);
    try {
      await resetSeal();
      onDone();
      onClose();
    } catch (e) {
      setError(e);
    } finally {
      setBusy(false);
    }
  };
  return (
    <Dialog
      danger
      title={tr('봉인 파일을 초기화할까요?')}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose}>
            
            {tr('취소')}
          </button>
          <button type="button" className="btn danger solid" disabled={typed !== 'secrets' || busy} onClick={() => void go()}>
            {busy ? tr('지우는 중…') : tr('초기화')}
          </button>
        </>
      }
    >
      <p style={{ margin: 0 }}>
        {kinds.length ? kinds.map((k) => `${(KIND_NAME[k.kind] ?? k.kind).split(' (')[0]} ${k.count}`).join(', ') + tr('을(를) 지웁니다.') : tr('봉인 파일을 모두 지웁니다.')}  {tr('그 설정은 남고 값만 비어 “다시 넣기 필요”로 표시됩니다.')}
      </p>
      <Field label={<>{tr('확인하려면')} <span className="mono">secrets</span>{tr('을(를) 입력하세요')}</>}>
        <input value={typed} onChange={(e) => setTyped(e.target.value)} />
      </Field>
      {error !== undefined && <ErrorBand error={error} what={tr('초기화하지 못했습니다')} />}
    </Dialog>
  );
}

// ── 로그인 · 세션 / 기록 보관 기간 (설정 한 묶음) ──
type Key = keyof DWebSettings;
const opts = (vals: number[], label: (v: number) => string) => vals.map((v) => [v, label(v)] as [number, string]);
const daysLabel = (d: number) => (d % 365 === 0 ? tr('{v}년', { v: d / 365 }) : tr('{d}일', { d: d }));
// 0이면 데몬 기본값을 쓰는 칸 (#114)
const ZERO_DEFAULT: Partial<Record<Key, number>> = { webhookDeliveryRetentionDays: 30, mcpCallRetentionDays: 90, trashRetentionDays: 7 };
const DAYS = [7, 14, 30, 60, 90, 180, 365, 730, 1825, 3650];
const LOGIN: { key: Key; label: string; options: [number | boolean, string][] }[] = [
  { key: 'sessionIdleMinutes', label: tr('쓰지 않으면 끊김'), options: opts([0, 15, 30, 60, 120, 240, 480, 1440], (v) => (v === 0 ? tr('끊지 않음') : v % 60 === 0 ? tr('{v}시간', { v: v / 60 }) : tr('{v}분', { v: v }))) },
  { key: 'sessionMaxHours', label: tr('최대 세션 길이'), options: opts([0, 1, 4, 8, 12, 24, 72, 168, 720], (v) => (v === 0 ? tr('sfcd 세션 만료를 따름') : v % 24 === 0 ? tr('{v}일', { v: v / 24 }) : tr('{v}시간', { v: v }))) },
  {
    key: 'allowKeyLogin',
    label: tr('개인 키 로그인 (브라우저 키)'),
    options: [
      [true, tr('허용')],
      [false, tr('허용 안 함')],
    ],
  },
  { key: 'maxSessionsPerUser', label: tr('한 사용자 동시 세션'), options: opts([0, 1, 2, 3, 5, 10, 20, 50], (v) => (v === 0 ? tr('제한 없음') : tr('{v}개', { v: v }))) },
];
const KEEP: { key?: Key; label: string; min?: number; max?: number; fixed?: string }[] = [
  { key: 'notificationRetentionDays', label: tr('알림 (확인 후 보관 일수 · 기본 7일)') },
  { key: 'webhookDeliveryRetentionDays', label: tr('웹훅 전송 기록') },
  { key: 'auditRetentionDays', label: tr('웹 설정 변경 기록'), min: 30 },
  { key: 'mcpCallRetentionDays', label: tr('MCP 도구 호출 기록') },
  { key: 'opRetentionDays', label: tr('작업 기록 · 끝난 로그인 기록') },
  { key: 'trashRetentionDays', label: tr('지운 것 (작업 기록 › 지운 것)'), max: 30 },
  { label: tr('코디네이터 대화 · 장애 대응 기록'), fixed: tr('사용자가 지울 때까지 (고정)') },
  { label: tr('보관된 앱 (내린 앱의 app.yaml)'), fixed: tr('완전 삭제할 때까지 (고정)') },
];

function Settings({ d, onSaved, aside }: { d: DSettingsReply; onSaved: () => void; aside?: ReactNode }) {
  const toast = useToast();
  const cur = d.settings;
  const has = (k: Key) => cur[k] !== undefined;
  const [draft, setDraft] = useState<DWebSettings>({ ...cur });
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>();
  const [shrink, setShrink] = useState<{ label: string; from: number; to: number }[]>();
  const dirty = (Object.keys(cur) as Key[]).some((k) => draft[k] !== cur[k]);
  const loginDirty = LOGIN.some((f) => has(f.key) && draft[f.key] !== cur[f.key]);
  const changed = (Object.keys(cur) as Key[]).filter((k) => draft[k] !== cur[k]).length;
  const un = useUnsaved({ dirty: dirty && !busy, what: tr('웹 앱 설정'), count: changed, noDraft: tr('설정 몇 칸이라 초안을 남기지 않습니다. 나가면 바꾼 값이 사라집니다.') });
  const save = async () => {
    setBusy(true);
    setError(undefined);
    try {
      // 데몬이 준 칸만 보낸다
      await putWebSettings(Object.fromEntries((Object.keys(cur) as Key[]).map((k) => [k, draft[k]])) as unknown as DWebSettings);
      toast(tr('웹 앱 설정을 저장했습니다.'));
      setShrink(undefined);
      onSaved();
    } catch (e) {
      setError(e);
    } finally {
      setBusy(false);
    }
  };
  const ask = () => {
    const eff = (k: Key, v: unknown) => ((v as number) === 0 && ZERO_DEFAULT[k] ? ZERO_DEFAULT[k]! : (v as number));
    const less = KEEP.filter((r) => r.key && has(r.key) && eff(r.key, draft[r.key]) < eff(r.key, cur[r.key])).map((r) => ({ label: r.label, from: eff(r.key!, cur[r.key!]), to: eff(r.key!, draft[r.key!]) }));
    if (less.length) setShrink(less);
    else void save();
  };
  const select = (k: Key, options: [number | boolean, string][], style?: React.CSSProperties, label?: string) => {
    const v = draft[k];
    const all = v === undefined || options.some(([o]) => o === v) ? options : [...options, [v, typeof v === 'number' ? `${v}` : String(v)] as [number | boolean, string]];
    return (
      <select
        style={style}
        aria-label={label}
        value={v === undefined ? '' : String(v)}
        disabled={!has(k) || busy}
        title={has(k) ? undefined : READY}
        onChange={(e) => {
          const raw = e.target.value;
          setDraft({ ...draft, [k]: raw === 'true' ? true : raw === 'false' ? false : Number(raw) });
        }}
      >
        {!has(k) && <option value="">{READY}</option>}
        {all.map(([o, l]) => (
          <option key={String(o)} value={String(o)}>
            {l}
          </option>
        ))}
      </select>
    );
  };
  const saveBtn = (
    <button type="button" className="btn primary" disabled={!dirty || busy} onClick={ask}>
      {busy ? tr('저장 중…') : tr('변경 저장')}
    </button>
  );
  return (
    <>
      {un.guard}
      <Card title={tr('기록 보관 기간')}>
        <div className="ltbl">
          <div className="srow two th">
            <span>{tr('기록')}</span>
            <span>{tr('보관')}</span>
          </div>
          {KEEP.map((r) => (
            <div key={r.label} className="srow two">
              <span>{r.label}</span>
              {r.fixed ? <span className="muted">{r.fixed}</span> : select(
                    r.key!,
                    // 기본값과 같은 날 수는 '기본값 (N일)' 한 줄로만 둔다(검수 5회차 #9). 지금 값이 그 날 수면 select가 다시 붙인다.
                    [...(ZERO_DEFAULT[r.key!] ? [[0, tr('기본값 ({daysLabel})', { daysLabel: daysLabel(ZERO_DEFAULT[r.key!]!) })] as [number, string]] : []), ...opts((r.max ? [1, 3, 7, 14, 30] : DAYS).filter((x) => x >= (r.min ?? 1) && x <= (r.max ?? Infinity) && (x !== ZERO_DEFAULT[r.key!] || draft[r.key!] === x)), daysLabel)],
                    { height: 30 },
                    tr('{label} 보관', { label: r.label }),
                  )}
            </div>
          ))}
        </div>
        <div className="row" style={{ justifyContent: 'flex-end' }}>
          {un.badge}
          {saveBtn}
        </div>
        {error !== undefined && <ErrorBand error={error} what={tr('설정을 저장하지 못했습니다')} />}
      </Card>
      <div className="card-stack">
        <Card title={tr('로그인 · 세션')}>
          <div className="row2" style={{ gap: 12 }}>
            {LOGIN.map((f) => (
              <Field key={f.key} label={f.label} hint={has(f.key) ? undefined : READY}>
                {select(f.key, f.options)}
              </Field>
            ))}
          </div>
          <span className="muted small">{tr('비밀번호와 키 검사는 클러스터(sfcd)가 합니다. 웹 앱은 세션 시간만 정합니다. 쓰지 않으면 끊김은 자동 새로고침을 활동으로 세지 않습니다.')}</span>
          {loginDirty && <div className="row" style={{ justifyContent: 'flex-end' }}>{saveBtn}</div>}
        </Card>
        {aside}
      </div>
      {shrink && (
        <Dialog
          title={shrink.length === 1 ? tr('{label} 보관을 {daysLabel} → {daysLabel2}로 줄일까요?', { label: shrink[0].label, daysLabel: daysLabel(shrink[0].from), daysLabel2: daysLabel(shrink[0].to) }) : tr('보관 기간을 줄일까요?')}
          onClose={() => setShrink(undefined)}
          footer={
            <>
              <button type="button" className="btn" onClick={() => setShrink(undefined)}>
                
                {tr('취소')}
              </button>
              <button type="button" className="btn primary" disabled={busy} onClick={() => void save()}>
                
                {tr('줄이기')}
              </button>
            </>
          }
        >
          {shrink.map((x) => (
            <p key={x.label} style={{ margin: 0 }}>
              {daysLabel(x.to)}{tr('이 지난')} {x.label}{shrink.length > 1 ? `(${daysLabel(x.from)} → ${daysLabel(x.to)})` : ''}{tr('은 다음 정리 때(매시간) 지워집니다.')}
            </p>
          ))}
        </Dialog>
      )}
    </>
  );
}

// ── 웹 앱 정보 ──
// ── 클러스터 표시 이름 (#1133, 캔버스 v2 Shell '설정 › 일반') ──
// 웹 bbolt에만 있고 sfcd는 모른다. 비우면 클러스터 ID 앞 8자를 보인다. 바뀌면 모든 로그인의 세션이 다시 읽힌다.
const nameLen = (v: string) => [...v.trim()].length;
function ClusterNameCard() {
  // 다른 곳에서 바뀌면(세션 revision) 입력 칸을 새 값으로 다시 연다
  const c = useSession().cluster;
  return <ClusterNameForm key={c.revision} />;
}
function ClusterNameForm() {
  const c = useSession().cluster;
  const { refresh } = useAuth();
  const toast = useToast();
  const [v, setV] = useState(c.displayName ?? '');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>();
  const bad = nameLen(v) > 40 ? tr('40자까지입니다') : /[\u0000-\u001f\u007f]/.test(v) ? tr('줄바꿈·제어 문자는 쓸 수 없습니다') : undefined;
  const dirty = v.trim() !== (c.displayName ?? '');
  const save = async () => {
    setBusy(true);
    setError(undefined);
    try {
      await putClusterName(v.trim(), c.revision);
      await refresh();
      toast(v.trim() ? tr('클러스터 표시 이름을 {v}(으)로 바꿨습니다.', { v: v.trim() }) : tr('클러스터 표시 이름을 지웠습니다. ID 앞 8자를 보입니다.'));
    } catch (e) {
      setError(e);
    } finally {
      setBusy(false);
    }
  };
  return (
    <Card title={tr('클러스터 표시 이름')}>
      <Field label={tr('이름')} hint={tr('1~40자 · 비우면 클러스터 ID 앞 8자({p0})', { p0: c.id.slice(0, 8) })} error={bad}>
        <input value={v} maxLength={80} placeholder={c.id.slice(0, 8)} disabled={busy} onChange={(e) => setV(e.target.value)} aria-label={tr('클러스터 표시 이름')} />
      </Field>
      <span className="muted small">{tr('상단 범위 단추와 메뉴에 보이는 이름입니다. 웹 앱에만 있고 클러스터(sfcd)에는 넣지 않습니다. 바꾼 전후 값은 설정 변경 기록에 남습니다.')}</span>
      {error instanceof ApiError && error.status === 409 ? <div className="note wa small row between">
          <span>{tr('그사이 다른 사람이 이름을 바꿨습니다. 새로 읽은 값을 보고 다시 저장하세요.')}</span>
          <button type="button" className="btn sm" onClick={() => void refresh()}>
            {tr('새로 읽기')}</button>
        </div> : error ? <MutationError error={error} /> : null}
      {dirty && (
        <div className="row" style={{ justifyContent: 'flex-end', gap: 8 }}>
          <button type="button" className="btn" disabled={busy} onClick={() => (setV(c.displayName ?? ''), setError(undefined))}>
            {tr('되돌리기')}</button>
          <button type="button" className="btn primary" disabled={busy || !!bad} onClick={() => void save()}>
            {busy ? tr('저장 중…') : tr('저장')}</button>
        </div>
      )}
    </Card>
  );
}

function InfoCard({ info }: { info: DSettingsReply['info'] }) {
  const ready = (v: ReactNode | undefined) => (v === undefined || v === null || v === '' ? <span className="muted">{READY}</span> : v);
  return (
    <Card title={tr('웹 앱 정보')}>
      <dl className="kv2" style={{ gridTemplateColumns: '140px minmax(0, 1fr)', fontSize: 13 }}>
        <dt>{tr('웹 앱 버전')}</dt>
        <dd className="mono">sfc-web {info.version}</dd>
        <dt>{tr('클러스터 연결')}</dt>
        <dd>
          <span className="mono">{info.socket}</span> {info.connected ? <Badge tone="ok">{tr('연결됨')}</Badge> : <Badge tone="er">{tr('끊김')}</Badge>}
          {info.sfcdVersion ? (
            <span title={[info.sfcdVersion.commit && `commit ${info.sfcdVersion.commit}`, info.sfcdVersion.buildTime && tr('빌드 {v}', { v: new Date(info.sfcdVersion.buildTime).toLocaleString('ko-KR') })].filter(Boolean).join(' · ') || undefined}>
              {' '}
              · sfcd <span className="mono">{info.sfcdVersion.version}</span> <span className="muted">(SFCP {info.sfcdVersion.protocol})</span>
            </span>
          ) : (
            <span className="muted">  {tr('· sfcd 판: 서버 기능 대기')}</span>
          )}
        </dd>
        <dt>{tr('웹 데이터')}</dt>
        <dd>
          schema {info.schema}
          {info.dbPath ? (
            <>
              {' '}
              · <span className="mono">{info.dbPath}</span>
            </>
          ) : null}
        </dd>
        <dt>{tr('컨테이너')}</dt>
        <dd>{ready(info.container && `${info.container.tenant} / ${info.container.app} / ${info.container.service}-${info.container.instance} · ${info.container.node}`)}</dd>
      </dl>
    </Card>
  );
}
