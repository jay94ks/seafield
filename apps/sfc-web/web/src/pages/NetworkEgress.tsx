// SPDX-License-Identifier: Apache-2.0

// 망 › 바깥 연결 탭 (UI-52E, 캔버스 v297 NetworkEgress · NetworkEgressIx). 계약 docs/reference/web-api/58-egress.md:
// 클러스터·테넌트 GET/PATCH, 앱 GET(읽기만, app.yaml x-sfc.egress). 항목은 하나씩 더하고 빼며 누르면 바로 반영한다(읽은 revision + add·remove 하나).
import { useEffect, useState, type ReactNode } from 'react';
import { Link } from 'react-router-dom';
import { ApiError } from '../api/client';
import { appPath, apps, tenantList } from '../api/endpoints';
import {
  canonEgress,
  checkEgress,
  coveringDeny,
  egress,
  EGRESS,
  egressErrorText,
  isAll,
  kindLine,
  kindOf,
  levelText,
  nearFirst,
  parseEgress,
  type EgressDelta,
  type EgressFrom,
  type EgressSourced,
  type EgressView,
} from '../api/egress';
import { Dialog } from '../components/Dialog';
import { LevelStrip } from '../components/LevelStrip';
import { casFailed, MutationError, OpPanel, sendOp, useMutation } from '../components/OpPanel';
import { Load } from '../components/states';
import { Badge, Card, Field, HelpBox, type Tone } from '../components/ui';
import { DataTable } from '../components/DataTable';
import { eulReul } from '../lib/josa';
import { usePoll, type Loaded } from '../lib/usePoll';
import { NetFrame, useNetLists } from './NetFrame';
import { tr } from '../i18n';
import { BOOK, anyLive, appsLive, bookLive, kindsLive } from '../lib/liveTopics';

type Level = 'cluster' | 'tenant';
type ListName = 'allow' | 'deny';
const FROM_TONE: Record<string, Tone> = { cluster: 'tag', tenant: 'pr', app: 'ok' };
const FromBadge = ({ from }: { from: EgressFrom }) => <Badge tone={FROM_TONE[from.level] ?? 'tag'}>{levelText(from)}</Badge>;
const errCode = (e: unknown) => (e instanceof ApiError ? e.code : undefined);
const isConflict = (e: unknown) => e instanceof ApiError && e.status === 409;
const CONFLICT_TEXT = tr('! 다른 사람이 먼저 바꿨습니다. 새 목록을 불러왔으니 다시 확인하세요.');

type AppRow = { app: string; v?: EgressView };

export function NetworkEgressPage() {
  const { tenant, nq, rq, bq } = useNetLists();
  const cq = usePoll((s) => egress(EGRESS.cluster, s), [], 0, bookLive(BOOK.egress));
  const tq = usePoll((s) => (tenant ? egress(EGRESS.tenant(tenant), s) : Promise.resolve(undefined)), [tenant], 0, bookLive(BOOK.egress));
  const aq = usePoll(
    async (s): Promise<AppRow[]> => {
      if (!tenant) return [];
      const p = await apps(tenant, s);
      return Promise.all(p.items.map(async (a) => ({ app: a.app, v: await egress(EGRESS.app(tenant, a.app), s).catch(() => undefined) })));
    },
    [tenant], 0, anyLive(bookLive(BOOK.egress), appsLive(tenant)));
  // 클러스터 범위: 테넌트별 더한 것 (단계 띠와 아래 카드가 함께 쓴다)
  const ttq = usePoll(
    async (s) => {
      if (tenant) return [];
      const ts = await tenantList(s);
      return Promise.all(ts.map(async (t) => ({ tenant: t.id, v: await egress(EGRESS.tenant(t.id), s).catch(() => undefined) })));
    },
    [tenant], 0, anyLive(bookLive(BOOK.egress), kindsLive('tenant')));
  const reloadAll = () => void Promise.all([cq.refresh(), tq.refresh(), aq.refresh(), ttq.refresh()]);
  const counts = (v?: EgressView) => (v ? tr('허용 {a} · 금지 {d}', { a: v.own.allow.length, d: v.own.deny.length }) : '…');
  const adding = (rows?: { v?: EgressView }[]) => (rows ?? []).filter((r) => r.v && (r.v.own.allow.length > 0 || r.v.own.deny.length > 0)).length;
  const strip = tenant
    ? [
        { title: tr('클러스터'), text: tr('{counts} · 클러스터 관리자가 정책에서 바꿈', { counts: counts(cq.data) }) },
        { title: tr('테넌트 {tenant} · 여기', { tenant }), text: tr('{counts} · 여기서 바꿈', { counts: counts(tq.data ?? undefined) }), here: true },
        { title: tr('앱'), text: tr('앱 {n}개가 더함 · 앱 상세 › 바깥 연결', { n: adding(aq.data) }) },
      ]
    : [
        { title: tr('클러스터 · 여기'), text: tr('{counts} · 여기서 바꿈', { counts: counts(cq.data) }), here: true },
        { title: tr('테넌트'), text: tr('테넌트 {n}개가 더함 · 각 테넌트 › 네트워크', { n: adding(ttq.data) }) },
        { title: tr('앱'), text: tr('각 앱 상세 › 바깥 연결') },
      ];
  return (
    <NetFrame
      ids="UI-52E"
      q={cq}
      nq={nq}
      rq={rq}
      bq={bq}
      actions={
        <span className="muted" style={{ fontSize: 13 }}>
          {tr('클러스터 → 테넌트 → 앱 · 합집합, 금지가 이김')}</span>
      }
      help={
        <HelpBox terms={tr('바깥 연결 (egress) · 허용 (allow) · 금지 (deny) · 물려받음 (inherited) · 실제로 열린 대상 (effective) · 금지로 빠짐 (removed)')}>
          <b>{tr('이 화면은')}</b> {' '}{tr('테넌트 앱이 인터넷의 어느 곳으로 나갈 수 있는지 정합니다. 기본은 모두 막힘이고, 클러스터·테넌트·앱 세 목록 중 하나에 든 대상만 열립니다. 금지 목록은 클러스터와 테넌트에만 있고, 어느 단계의 금지든 허용보다 앞섭니다. 도메인은 각 노드가 풀어 둔 주소를 TTL 동안만 엽니다. 포트는 고르지 않습니다(열리면 모든 포트).')}</HelpBox>
      }
    >
      <LevelStrip cells={strip} />
      {tenant ? (
        <div className="else">
          <span>{tr('클러스터 단계({counts})는 이 화면에서 바꾸지 않습니다', { counts: counts(cq.data) })}</span>
          <Link to="/c/settings/policy">{tr('클러스터 › 정책 › 바깥 연결 →')}</Link>
        </div>
      ) : (
        <Load q={cq} what={tr('클러스터 설정을 불러오지 못했습니다')}>
          {(v) => <StageCard level="cluster" view={v} onChanged={reloadAll} />}
        </Load>
      )}
      {tenant && (
        <Load q={tq} what={tr('테넌트 설정을 불러오지 못했습니다')}>
          {(v) => v && <StageCard key={tenant} level="tenant" tenant={tenant} view={v} apps={aq.data} onChanged={reloadAll} />}
        </Load>
      )}
      {tenant && <AppsCard tenant={tenant} q={aq} />}
      {!tenant && <TenantsCard q={ttq} />}
    </NetFrame>
  );
}

/** 클러스터 범위: 테넌트별 더한 것 (캔버스 ClusterPolicyEgress). 개수만 보이고 바꾸기는 그 테넌트 범위에서 */
function TenantsCard({ q }: { q: Loaded<{ tenant: string; v?: EgressView }[]> }) {
  return (
    <Card title={tr('테넌트별 더한 것')}>
      <Load q={q} rows={3} what={tr('테넌트 목록을 불러오지 못했습니다')}>
        {(rows) =>
          rows.length === 0 ? (
            <span className="muted">{tr('테넌트가 없습니다.')}</span>
          ) : (
            <div style={{ overflowX: 'auto' }}>
              <table className="tbl">
                <thead>
                  <tr>
                    <th>{tr('테넌트')}</th>
                    <th>{tr('허용')}</th>
                    <th>{tr('금지')}</th>
                    <th aria-label={tr('이동')} />
                  </tr>
                </thead>
                <tbody>
                  {rows.map((r) => (
                    <tr key={r.tenant}>
                      <td>{r.tenant}</td>
                      <td>{r.v ? r.v.own.allow.length : '—'}</td>
                      <td>{r.v ? r.v.own.deny.length : '—'}</td>
                      <td style={{ textAlign: 'right' }}>
                        <Link className="btn sm" to={`/t/${encodeURIComponent(r.tenant)}/network/egress`}>
                          {tr('{t} 범위로 →', { t: r.tenant })}
                        </Link>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )
        }
      </Load>
      <span className="small muted">{tr('테넌트 단계는 그 테넌트 범위에서 바꿉니다. 여기서는 개수만 봅니다.')}</span>
    </Card>
  );
}

// ── 단계 카드(클러스터 · 테넌트) ──

type DialogState = { kind: 'add'; list: ListName } | { kind: 'remove'; entry: string };

function StageCard({ level, tenant, view, apps: appRows, onChanged }: { level: Level; tenant?: string; view: EgressView; apps?: AppRow[]; onChanged: () => void }) {
  const cluster = level === 'cluster';
  const path = cluster ? EGRESS.cluster : EGRESS.tenant(tenant ?? '');
  const self: EgressFrom = cluster ? { level: 'cluster' } : { level: 'tenant', tenant };
  const [dialog, setDialog] = useState<DialogState>();
  const [stale, setStale] = useState(false);
  const m = useMutation();
  const can = view.editable;

  const ownDeny: EgressSourced[] = view.own.deny.map((entry) => ({ entry, from: self }));
  const allDeny = [...view.inherited.deny, ...ownDeny];

  const apply = async (allow?: EgressDelta, deny?: EgressDelta) => {
    setStale(false);
    const body: Record<string, unknown> = { revision: view.revision };
    if (allow) body.allow = allow;
    if (deny) body.deny = deny;
    const op = await sendOp(m, path, body, 'PATCH');
    if (!op) return;
    if (casFailed(op)) {
      setStale(true);
      onChanged();
    } else if (op.state === 'applied') {
      setDialog(undefined);
      onChanged();
    } else setDialog(undefined); // 진행 중: 카드 아래 작업 칸에서 이어 본다
  };
  useEffect(() => {
    if (isConflict(m.error)) {
      setStale(true);
      onChanged();
    }
  }, [m.error]);
  const close = () => {
    setDialog(undefined);
    if (m.error !== undefined) m.reset();
  };
  const code = errCode(m.error);
  const errorText = stale ? undefined : code && !isConflict(m.error) ? egressErrorText(code) : undefined;
  const errorNote = stale ? <div className="note wa small">{CONFLICT_TEXT}</div> : errorText ? <div className="note er small">{errorText}</div> : !isConflict(m.error) && <MutationError error={m.error} />;

  const ownAllowRows = view.own.allow.map((entry) => ({ entry, from: self, deniedBy: coveringDeny(allDeny, entry) }));
  const inhAllowRows = nearFirst(view.inherited.allow).map((r) => ({ ...r, deniedBy: coveringDeny(ownDeny, r.entry) }));

  return (
    <Card
      title={cluster ? tr('클러스터') : tr('테넌트 · {tenant}', { tenant: tenant ?? '' })}
      actions={
        <span className="row" style={{ gap: 8, alignItems: 'center' }}>
          <span className="muted" style={{ fontSize: 12 }}>
            {tr('버전 r')}{view.revision}
          </span>
          <Badge tone="un">{cluster ? tr('클러스터 관리자만 바꿈') : tr('테넌트 망 관리 권한(network)으로 바꿈')}</Badge>
        </span>
      }
    >
      <div className="egrid">
        <div className="stack" style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
          <EntryList
            head={cluster ? tr('허용 · 모든 테넌트 앱에 열림') : tr('허용 · 이 테넌트가 더함')}
            empty={cluster ? tr('없음 · 테넌트·앱 목록에 든 대상만 나갈 수 있습니다') : tr('없음 · 이 테넌트 앱은 클러스터 허용 대상만 나갈 수 있습니다')}
            rows={ownAllowRows.map((r) => ({
              entry: r.entry,
              tail: r.deniedBy ? <DeniedTag d={r.deniedBy} /> : undefined,
              gone: !!r.deniedBy,
              onRemove: can ? () => setDialog({ kind: 'remove', entry: r.entry }) : undefined,
            }))}
            add={can ? { text: tr('＋ 허용 추가'), onClick: () => setDialog({ kind: 'add', list: 'allow' }) } : undefined}
            busy={m.busy}
          />
          {!cluster && (
            <EntryList
              ro
              head={tr('허용 · 물려받음 (여기서 고칠 수 없음)')}
              empty={tr('없음')}
              rows={inhAllowRows.map((r) => ({ entry: r.entry, gone: !!r.deniedBy, tail: r.deniedBy ? <DeniedTag d={r.deniedBy} /> : <FromBadge from={r.from} /> }))}
            />
          )}
        </div>
        <div className="stack" style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
          <EntryList
            deny
            head={cluster ? tr('금지 · 모든 테넌트 앱에 걸림 (허용보다 앞섬)') : tr('금지 · 이 테넌트가 더함')}
            empty={tr('없음')}
            rows={view.own.deny.map((entry) => ({ entry, onRemove: can ? () => void apply(undefined, { remove: [entry] }) : undefined }))}
            add={can ? { text: tr('＋ 금지 추가'), onClick: () => setDialog({ kind: 'add', list: 'deny' }) } : undefined}
            busy={m.busy}
          />
          {!cluster && <EntryList deny ro head={tr('금지 · 물려받음 (여기서 풀 수 없음)')} empty={tr('없음')} rows={view.inherited.deny.map((d) => ({ entry: d.entry, tail: <FromBadge from={d.from} /> }))} />}
        </div>
      </div>
      <span className="muted" style={{ fontSize: 12 }}>
        {cluster
          ? tr('항목은 하나씩 더하고 뺍니다(누르면 바로 반영, 통째 교체 없음). 주소·대역(CIDR)·도메인·*.도메인을 받고, 0.0.0.0/0은 ‘공개 인터넷 전체’입니다. 사설 대역(집 NAS 192.168.1.20 같은)은 클러스터 단계에서만 열 수 있습니다.')
          : tr('테넌트 단계에는 사설 대역(10/8, 172.16/12, 192.168/16, 100.64/10)을 넣을 수 없습니다. 테넌트끼리 잇는 것은 ‘테넌트 간 연결’·‘가상 브릿지’로 합니다. 클러스터에서 물려받은 사설 대역 허용은 그대로 쓰입니다.')}
      </span>
      {!can && <div className="note small">{tr('바꾸려면')}{' '}{cluster ? tr('클러스터 관리 권한이') : tr('테넌트의 망 관리 권한(network)이')} {' '}{tr('필요합니다.')}</div>}
      {view.effective.length === 0 && <div className="note wa small">{tr('세 목록이 모두 비면 앱은 바깥으로 나갈 수 없습니다(기본값).')}</div>}
      {!dialog && errorNote}
      {m.op && !casFailed(m.op) && m.op.state !== 'applied' && (
        <OpPanel
          op={m.op}
          onChange={(o) => {
            m.setOp(o);
            if (o.state === 'applied') onChanged();
            else if (casFailed(o)) {
              setStale(true);
              onChanged();
            }
          }}
        />
      )}
      {dialog?.kind === 'add' && (
        <AddDialog
          level={level}
          tenant={tenant}
          list={dialog.list}
          view={view}
          denies={allDeny}
          busy={m.busy}
          errorNote={errorNote}
          onClose={close}
          onAdd={(e) => void (dialog.list === 'allow' ? apply({ add: [e] }) : apply(undefined, { add: [e] }))}
        />
      )}
      {dialog?.kind === 'remove' && (
        <RemoveDialog level={level} tenant={tenant} entry={dialog.entry} apps={appRows} busy={m.busy} errorNote={errorNote} onClose={close} onRemove={() => void apply({ remove: [dialog.entry] })} />
      )}
    </Card>
  );
}

const DeniedTag = ({ d }: { d: EgressSourced }) => (
  <span style={{ fontSize: 11, color: 'var(--er)', whiteSpace: 'nowrap' }} title={tr('금지 {entry}', { entry: d.entry })}>
    {levelText(d.from)} {' '}{tr('금지')}</span>
);

type ListRow = { entry: string; tail?: ReactNode; gone?: boolean; onRemove?: () => void };
/** 한 목록: 항목 · 종류 · (출처) · ✕, 맨 아래 ＋ 추가 */
function EntryList({ head, empty, rows, add, ro, deny, busy }: { head: string; empty: string; rows: ListRow[]; add?: { text: string; onClick: () => void }; ro?: boolean; deny?: boolean; busy?: boolean }) {
  return (
    <div className={`ulist${ro ? ' ro' : ''}${deny ? ' deny' : ''}`} role="list" aria-label={head}>
      <div className="uh">{head}</div>
      {rows.length === 0 && <div className="ur foot muted small">{empty}</div>}
      {rows.map((r) => (
        <div className="ur eg" role="listitem" key={r.entry}>
          <span className={`mono${r.gone ? ' gone' : ''}`} style={{ overflowWrap: 'anywhere', color: deny ? 'var(--er)' : undefined }}>
            {deny ? '⊘ ' : ''}
            {r.entry}
          </span>
          <span className="muted" style={{ fontSize: 11, whiteSpace: 'nowrap' }}>
            {kindOf(r.entry)}
          </span>
          <span>{r.tail}</span>
          {r.onRemove ? (
            <button type="button" className="linkish" style={{ color: 'var(--muted)' }} aria-label={`${r.entry} ${deny ? tr('금지 지우기') : tr('허용 빼기')}`} disabled={busy} onClick={r.onRemove}>
              ✕
            </button>
          ) : (
            <span />
          )}
        </div>
      ))}
      {add && (
        <div className="ur foot">
          <button type="button" className="linkish" disabled={busy} onClick={add.onClick}>
            {add.text}
          </button>
        </div>
      )}
    </div>
  );
}

// ── 다이얼로그 ──

const dirWord = (entry: string) => {
  const k = parseEgress(entry)?.kind;
  return k === 'prefix' ? tr('이 대역으로') : k === 'addr' ? tr('이 주소로') : tr('이 도메인으로');
};

function AddDialog({ level, tenant, list, view, denies, busy, errorNote, onClose, onAdd }: { level: Level; tenant?: string; list: ListName; view: EgressView; denies: EgressSourced[]; busy: boolean; errorNote: ReactNode; onClose: () => void; onAdd: (entry: string) => void }) {
  const [raw, setRaw] = useState('');
  const [step, setStep] = useState<'input' | 'all' | 'deny'>('input');
  const cluster = level === 'cluster';
  const e = parseEgress(raw);
  const typed = raw.trim();
  const code = typed ? checkEgress(typed, level, list) : undefined;
  const canon = e?.text ?? typed;
  const d = list === 'allow' && typed && !code ? coveringDeny(denies, canon) : undefined;
  const dup = !!typed && !code && (list === 'allow' ? view.own.allow : view.own.deny).includes(canon);
  const error = code ? egressErrorText(code) : d ? egressErrorText('ENTRY_DENIED', d) : dup ? tr('이미 이 단계 {p0} 목록에 있습니다', { p0: list === 'allow' ? tr('허용') : tr('금지') }) : undefined;
  const ok = !!typed && !error && !busy;
  const where = cluster ? tr('클러스터') : tr('테넌트 {tenant}', { tenant: tenant ?? '' });
  const submit = () => {
    if (list === 'allow' && isAll(canon) && step !== 'all') return setStep('all');
    if (list === 'deny' && cluster && step !== 'deny') return setStep('deny');
    onAdd(canon);
  };
  const back = (
    <button type="button" className="btn" onClick={onClose}>
      {tr('취소')}</button>
  );
  if (step === 'all')
    return (
      <Dialog title={tr('공개 인터넷 전체를 열까요?')} width={420} onClose={onClose} footer={<>{back}<button type="button" className="btn primary" disabled={busy} onClick={submit}>{busy ? tr('보내는 중…') : tr('열기')}</button></>}>
        <p className="small">{cluster ? tr('모든 테넌트 앱이') : tr('이 테넌트의 모든 앱이')} {' '}{tr('금지 목록을 뺀 모든 공개 주소로 나갈 수 있게 됩니다. 사설·예약 대역은 여전히 막힙니다. 허용된 연결은 앱이 도는 노드의 공개 주소로 나갑니다. 종량제 노드는 트래픽 비용이 듭니다.')}</p>
        {errorNote}
      </Dialog>
    );
  if (step === 'deny')
    return (
      <Dialog
        title={tr('클러스터 전체에서 {canon}{p1} 금지할까요?', { canon, p1: eulReul(canon) })}
        width={420}
        danger
        onClose={onClose}
        footer={
          <>
            {back}
            <button type="button" className="btn danger solid" disabled={busy} onClick={submit}>
              {busy ? tr('보내는 중…') : tr('금지 추가')}
            </button>
          </>
        }
      >
        <p className="small">
          {dirWord(canon)} {' '}{tr('지금 열려 있는 연결은 끊깁니다. 어느 테넌트·앱에서도 다시 허용할 수 없고, 풀려면 이 클러스터 금지를 지워야 합니다. 도메인 금지는 그 도메인이 지금 돌려주는 주소를 막습니다. 허용 도메인과 같은 주소(같은 CDN)를 쓰면 그 허용 도메인도 막힙니다.')}</p>
        {errorNote}
      </Dialog>
    );
  return (
    <Dialog
      title={tr('{p0} 추가 · {where}', { p0: list === 'allow' ? tr('허용') : tr('금지'), where })}
      width={420}
      onClose={onClose}
      footer={
        <>
          {back}
          <button type="button" className={`btn ${list === 'deny' && !cluster ? 'danger solid' : 'primary'}`} disabled={!ok} onClick={submit}>
            {busy ? tr('보내는 중…') : tr('추가')}
          </button>
        </>
      }
    >
      <Field label={tr('대상')} hint={tr('예: 1.1.1.1 · 1.1.1.0/24 · api.example.com · *.example.com')} error={error}>
        <input className="mono" value={raw} onChange={(x) => setRaw(x.target.value)} placeholder="api.example.com" autoFocus aria-label={tr('대상')} onKeyDown={(x) => x.key === 'Enter' && ok && submit()} />
      </Field>
      {e && !code && (
        <p className="small">
          {tr('알아본 종류:')}{' '}{kindLine(e)}
          {canon !== typed && (
            <>
              {' '}
              {tr('· 저장되는 값')}{' '}<span className="mono">{canon}</span>
            </>
          )}
        </p>
      )}
      <p className="small muted">{tr('포트는 고르지 않습니다. 대문자·끝의 점은 지우고, 한글 도메인은 퓨니코드로 저장합니다.')}{list === 'deny' ? tr(' 금지는 어느 단계의 허용보다 앞섭니다.') : ''}</p>
      {errorNote}
    </Dialog>
  );
}

/** 이 단계 허용을 빼면 새 연결이 막히는 앱: 실제 목록에서 이 단계 것으로 들어 있고 앱 목록에도 없는 앱 */
export function losingApps(rows: AppRow[] | undefined, entry: string, level: Level): string[] {
  const e = canonEgress(entry);
  return (rows ?? []).filter((r) => r.v && r.v.effective.some((x) => x.entry === e && x.from.level === level) && !r.v.own.allow.includes(e)).map((r) => r.app);
}

function RemoveDialog({ level, tenant, entry, apps: rows, busy, errorNote, onClose, onRemove }: { level: Level; tenant?: string; entry: string; apps?: AppRow[]; busy: boolean; errorNote: ReactNode; onClose: () => void; onRemove: () => void }) {
  const lose = level === 'tenant' ? losingApps(rows, entry, level) : [];
  return (
    <Dialog
      title={tr('{entry} 허용을 뺄까요?', { entry })}
      width={420}
      danger
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose}>
            {tr('취소')}</button>
          <button type="button" className="btn danger solid" disabled={busy} onClick={onRemove}>
            {busy ? tr('보내는 중…') : tr('빼기')}
          </button>
        </>
      }
    >
      <p className="small">
        {level === 'cluster'
          ? tr('다른 단계 목록에 이 대상이 없는 모든 테넌트 앱의 새 연결이 막힙니다.')
          : lose.length
            ? tr('이 테넌트에서 이 대상을 쓰는 앱 {length}개({p1})의 새 연결이 막힙니다.', { length: lose.length, p1: lose.join(', ') })
            : tr('{tenant}에서 이 허용만으로 이 대상을 쓰는 앱은 없습니다.', { tenant: tenant ?? '' })}{' '}
        {tr('이미 열린 연결은 끝날 때까지 유지됩니다.')}</p>
      {errorNote}
    </Dialog>
  );
}

// ── 앱별 ──

function AppsCard({ tenant, q }: { tenant: string; q: Loaded<AppRow[]> }) {
  const [open, setOpen] = useState<AppRow>();
  return (
    <Card
      title={tr('앱별 ({tenant})', { tenant: tenant ?? '' })}
      actions={
        <span className="muted" style={{ fontSize: 12 }}>
          {tr('앱 목록은 앱 정의(app.yaml)의')}{' '}<span className="mono">x-sfc.egress</span> {' '}{tr('에서 바꾸고 배포로 반영합니다')}</span>
      }
    >
      <Load q={q} what={tr('앱 목록을 불러오지 못했습니다')}>
        {(rows) => (
          <DataTable
            rows={rows}
            rowKey={(r) => r.app}
            emptyTitle={tr('앱이 없습니다')}
            columns={[
              { key: 'app', header: tr('앱'), value: (r) => r.app, render: (r) => <Link to={appPath(tenant, r.app)}>{r.app}</Link> },
              { key: 'own', header: tr('앱 목록'), value: (r) => r.v?.own.allow.join(' ') ?? '', render: (r) => (!r.v ? <span className="muted small">{tr('읽지 못함')}</span> : r.v.own.allow.length ? <span className="mono small">{r.v.own.allow.join(', ')}</span> : <span className="muted small">{tr('없음')}</span>) },
              { key: 'eff', header: tr('실제로 열린 대상'), value: (r) => r.v?.effective.length ?? -1, render: (r) => (r.v ? <EffectiveFlow v={r.v} /> : null) },
              { key: 'removed', header: tr('금지로 빠짐'), value: (r) => r.v?.removed.length ?? 0, render: (r) => (r.v ? <RemovedFlow v={r.v} /> : null) },
              {
                key: 'view',
                header: '',
                value: () => '',
                render: (r) =>
                  r.v ? (
                    <button type="button" className="linkish small" onClick={() => setOpen(r)}>
                      {tr('보기')}</button>
                  ) : null,
              },
            ]}
          />
        )}
      </Load>
      <span className="small muted">{tr('세 목록 중 하나에 들면 열리고(합집합), 금지는 어느 단계든 이깁니다. 아무 목록에도 없으면 지금처럼 막힙니다. 클러스터 시스템 대역·다른 테넌트 망·loopback·링크 로컬·multicast·문서용 대역은 어떤 목록으로도 열리지 않습니다. 앱 목록의 항목이 금지에 걸려도 배포는 되고 경고만 남습니다.')}</span>
      {open?.v && (
        <Dialog
          title={tr('바깥 연결 · {app}', { app: open.app })}
          width={720}
          onClose={() => setOpen(undefined)}
          footer={
            <button type="button" className="btn" onClick={() => setOpen(undefined)}>
              {tr('닫기')}</button>
          }
        >
          <AppEgressBody tenant={tenant} app={open.app} v={open.v} />
        </Dialog>
      )}
    </Card>
  );
}

function EffectiveFlow({ v }: { v: EgressView }) {
  if (!v.effective.length) return <span className="muted small">{tr('없음 · 바깥으로 나갈 수 없음')}</span>;
  return (
    <span className="uflow">
      {nearFirst(v.effective).map((r) => (
        <span key={r.entry} style={{ display: 'inline-flex', gap: 4, alignItems: 'center' }}>
          <span className="mono">{r.entry}</span>
          <FromBadge from={r.from} />
        </span>
      ))}
    </span>
  );
}

function RemovedFlow({ v }: { v: EgressView }) {
  if (!v.removed.length) return <span className="muted small">{tr('없음')}</span>;
  return (
    <span className="uflow">
      {nearFirst(v.removed).map((r) => (
        <span key={r.entry} style={{ display: 'inline-flex', gap: 4, alignItems: 'center' }} title={tr('{p0} 금지 {deny}', { p0: levelText(r.deniedBy), deny: r.deny })}>
          <span className="mono gone">{r.entry}</span>
          <span style={{ fontSize: 11, color: 'var(--er)' }}>{levelText(r.deniedBy)} {' '}{tr('금지')}</span>
        </span>
      ))}
      {v.removed.some((r) => r.from.level === 'app') && <Badge tone="wa">{tr('배포 때 경고')}</Badge>}
    </span>
  );
}

/** 앱 단계 보기(캔버스 Ix '앱 상세 › 설정 · 바깥 연결'): 앱 목록과 yaml, 실제로 열린 대상·금지로 빠짐 */
export function AppEgressBody({ tenant, app, v }: { tenant: string; app: string; v: EgressView }) {
  return (
    <div className="ustage">
      <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
        <span className="row" style={{ gap: 8, alignItems: 'center' }}>
          <Badge tone="un">{tr('앱 정의에서 바꿈')}</Badge>
        </span>
        <EntryList ro head={tr('앱 목록 (x-sfc.egress)')} empty={tr('없음 · 클러스터·테넌트 목록만 씁니다')} rows={v.own.allow.map((entry) => ({ entry }))} />
        <pre className="mono small" style={{ margin: 0 }}>{`x-sfc:\n  egress:${v.own.allow.length ? v.own.allow.map((e) => `\n    - ${e}`).join('') : ' []'}`}</pre>
        <span>
          <Link className="btn primary" to={`${appPath(tenant, app)}/edit`}>
            {tr('앱 정의에서 고치기')}</Link>
        </span>
      </div>
      <div className="ulist ro" role="list" aria-label={tr('실제로 열린 대상')}>
        <div className="uh">{tr('실제로 열린 대상')}</div>
        {v.effective.length === 0 && v.removed.length === 0 && <div className="ur foot muted small">{tr('없음 ·')}{' '}{app}{tr('는 바깥으로 나갈 수 없습니다')}</div>}
        {nearFirst(v.effective).map((r) => (
          <div className="ur eg" role="listitem" key={r.entry}>
            <span className="mono" style={{ overflowWrap: 'anywhere' }}>
              {r.entry}
            </span>
            <span className="muted" style={{ fontSize: 11, whiteSpace: 'nowrap' }}>
              {kindOf(r.entry)}
            </span>
            <FromBadge from={r.from} />
            <span />
          </div>
        ))}
        {nearFirst(v.removed).map((r) => (
          <div className="ur eg" role="listitem" key={`x/${r.entry}`}>
            <span className="mono gone" style={{ overflowWrap: 'anywhere' }}>
              {r.entry}
            </span>
            <span style={{ fontSize: 11, color: 'var(--er)', whiteSpace: 'nowrap' }}>{levelText(r.deniedBy)} {' '}{tr('금지')}</span>
            <span className="muted" style={{ fontSize: 11 }}>
              <span className="mono">{r.deny}</span> {' '}{tr('로 빠짐')}</span>
            <span />
          </div>
        ))}
      </div>
    </div>
  );
}
