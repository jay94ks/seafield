// SPDX-License-Identifier: Apache-2.0

// 도메인 상세 › 레코드 탭 (캔버스 v2 DomainRecordsSlots, web-api 71).
// 위: 클러스터 레코드(Domain → Record → Slot, 웹이 공급자를 이 기록대로 맞춘다). 아래: 관리 안 됨(공급자에만 있는 RRSet, 가져오기).
// 기존 plan/apply 화면은 '공급자에서 직접 바꾸기…'로만 연다(legacy).
import { useRef, useState, type ReactNode } from 'react';
import { Link } from 'react-router-dom';
import { ApiError, newOpId } from '../api/client';
import { toOp } from '../api/endpoints';
import {
  IMPORT_TYPES,
  KIND_TYPE,
  MAX_SLOTS,
  RECORD_KINDS,
  TTL_DEFAULT,
  clampTtl,
  errorAt,
  familyOf,
  importRecord,
  nodeKind,
  patchRecords,
  recordId,
  recordOps,
  recordOrder,
  slotError,
  slotId,
  syncRecords,
  ttlError,
  type ClusterRecord,
  type DomainRecords,
  type PublishState,
  type RecordKind,
  type RecordOp,
  type RecordSlot,
  type SlotView,
} from '../api/clusterRecords';
import { fqdn, inRange, nameProblem, type DnsDomain } from '../api/dns';
import type { OpView } from '../api/types';
import { Badge, Card, Field, Segmented } from './ui';
import { Empty, ErrorBand, Load } from './states';
import { ConfirmDialog, Dialog } from './Dialog';
import { Menu } from './Menu';
import { Pick, type SelItem } from './Selector';
import { useToast } from './Toast';
import { ERROR_REASON } from './OpPanel';
import { useClusterFeatureSet } from './compatShared';
import { NODE_KIND } from '../lib/pickSources';
import type { usePoll } from '../lib/usePoll';
import { ago } from '../lib/format';
import { tr } from '../i18n';

export const RECORDS_FEATURE = 'dns-records-v1';
type Q = ReturnType<typeof usePoll<DomainRecords>>;

const STATE: Record<PublishState, ['ok' | 'pr' | 'er' | 'wa' | 'un', string]> = {
  'in-sync': ['ok', tr('맞음')],
  pending: ['pr', tr('맞추는 중')],
  failed: ['er', tr('실패')],
  kept: ['wa', tr('유지')],
  'no-provider': ['un', tr('기록만')],
};
const KIND_LABEL: Record<RecordKind, string> = { 'host-v4': 'A (IPv4)', 'host-v6': 'AAAA (IPv6)', cname: 'CNAME', txt: 'TXT', mx: 'MX' };
const famText = (k: RecordKind) => (k === 'host-v6' ? 'IPv6' : 'IPv4');

/** 못 푼 칸 문구 */
const unresolvedText = (u?: string) => (u === 'node-gone' ? tr('노드 없음') : tr('외부 주소 없음'));

function warningText(r: ClusterRecord): string[] {
  const p = r.publish;
  const out: string[] = [];
  for (const w of p?.warnings ?? []) {
    if (w === 'some-unresolved') out.push(tr('칸 {n}개 빠짐', { n: r.slots.filter((s) => s.unresolved).length }));
    else if (w === 'ttl-raised') out.push(tr('TTL {ttl}으로 올림', { ttl: p?.ttl ?? '' }));
    else if (w === 'all-unresolved-kept') out.push(tr('마지막 값 유지'));
    else if (w === 'txt-split') out.push(tr('조각으로 나눠 게시'));
    else out.push(w);
  }
  if (p?.state === 'failed') out.push(p.error ?? tr('공급자 오류'));
  return out;
}

export function SlotChip({ kind, s }: { kind: RecordKind; s: SlotView | RecordSlot }) {
  if (s.manual) {
    const v = kind === 'mx' ? `${s.priority ?? ''} ${s.sourceText ?? ''}` : (s.sourceText ?? '');
    return (
      <span className="chip" title={v}>
        <span className="mono">{v}</span>
      </span>
    );
  }
  const view = s as SlotView;
  if (view.unresolved)
    return (
      <span className="chip no" title={unresolvedText(view.unresolved)}>
        ⬡ {s.sourceNode} · {unresolvedText(view.unresolved)}
      </span>
    );
  return (
    <span className="chip node" title={tr('노드 주소를 따라갑니다')}>
      ⬡ {s.sourceNode}
      {view.resolved?.length ? <span className="mono"> → {view.resolved.join(', ')}</span> : null}
    </span>
  );
}

/** DNS_* 거절 문구. 칸·TTL 아래 또는 창 위에 쓴다 */
function rejectText(code: string, slot?: RecordSlot, kind?: RecordKind): string {
  switch (code) {
    case 'DNS_RECORDS_STALE':
      return tr('그사이 이 도메인 레코드가 바뀌었습니다. 다시 읽고 확인하세요.');
    case 'DNS_RECORD_TTL_RANGE':
      return tr('TTL은 5초에서 1시간 사이여야 합니다.');
    case 'DNS_SLOT_SOURCE_NO_ADDRESS':
      return tr('{node}에 {fam} 외부 접속 주소가 없습니다. 노드 › 게이트웨이에서 외부망 설정을 저장하거나 다른 노드를 고르세요.', { node: slot?.sourceNode ?? tr('그 노드'), fam: kind ? famText(kind) : '' });
    case 'DNS_RECORDS_FULL':
      return tr('한 도메인에 레코드는 1,024개, 한 레코드에 칸은 32개까지입니다.');
    case 'DNS_SLOT_SOURCE_NODE_ADMIN':
      return tr('노드 칸은 시스템 관리자만 바꿀 수 있습니다.');
    case 'DNS_RECORD_CONFLICT':
      return tr('이미 있는 레코드입니다.');
    case 'DNS_RECORD_INVALID':
      return tr('이름이나 값의 형식이 맞지 않습니다.');
    case 'DNS_RECORD_UNKNOWN':
    case 'DNS_SLOT_UNKNOWN':
      return tr('그사이 지워진 레코드나 칸입니다. 다시 읽고 확인하세요.');
    case 'DNS_DOMAIN_UNKNOWN':
      return tr('인그레스에 없거나 승인 대기 중인 도메인입니다.');
    default:
      return ERROR_REASON(code);
  }
}

/** 거절 하나: code와 at. op가 rejected·failed로 끝난 것도 같은 모양으로 */
interface Reject {
  code: string;
  at?: string;
  error?: unknown;
}
class OpRejected extends Error {
  constructor(readonly op: OpView) {
    super(op.errorCode ?? op.state);
  }
}
function toReject(e: unknown): Reject {
  if (e instanceof OpRejected) return { code: e.op.errorCode ?? (e.op.state === 'unknown' ? 'unknown' : 'rejected') };
  if (e instanceof ApiError && /^DNS_|^FEATURE_UNAVAILABLE$/.test(e.code)) return { code: e.code, at: errorAt(e) };
  return { code: '', error: e };
}

/** delta를 순서대로 보낸다. 하나라도 거절이면 거기서 멈춘다. 같은 내용의 delta는 같은 opId(응답을 잃었을 때 다시 저장하면 같은 작업으로 확인) */
function useSender(domain: string) {
  const ids = useRef(new Map<string, string>());
  return async (ops: RecordOp[], expected: number) => {
    for (const [i, op] of ops.entries()) {
      const body = { ...op, ...(i === 0 ? { expected } : {}) };
      const key = JSON.stringify(body);
      if (!ids.current.has(key)) ids.current.set(key, newOpId());
      const r = await patchRecords(domain, { ...body, opId: ids.current.get(key)! });
      if (r.op) {
        const v = toOp(r.op);
        if (v.state === 'rejected' || v.state === 'failed' || v.state === 'unknown') throw new OpRejected(v);
      }
    }
  };
}

export function ClusterRecordsTab({ domain, admin, rq, legacy, legacyOpen }: { domain: DnsDomain; admin: boolean; rq: Q; legacy?: ReactNode; legacyOpen?: boolean }) {
  const fs = useClusterFeatureSet();
  const featureOff = !!fs && !fs.has(RECORDS_FEATURE);
  const [direct, setDirect] = useState(false);
  const [dlg, setDlg] = useState<{ kind: 'add' } | { kind: 'edit'; r: ClusterRecord } | { kind: 'del'; r: ClusterRecord } | { kind: 'import'; u: DomainRecords['unmanaged'][number] } | { kind: 'clear' }>();
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<unknown>();
  const toast = useToast();
  const send = useSender(domain.domain);
  const doc = rq.data;
  const left = !!doc?.left;
  const canWrite = !featureOff && !left && (admin || !!domain.myNames?.length);
  const noWrite = featureOff ? tr('모든 노드가 {f}을 켜기 전에는 바꿀 수 없습니다', { f: RECORDS_FEATURE }) : left ? tr('이 도메인의 레코드 기록을 쓸 수 없습니다') : !canWrite ? tr('이 도메인에 바꿀 수 있는 이름 범위가 없습니다') : undefined;
  const noProvider = !domain.provider || doc?.publish?.state === 'no-provider';
  const showLegacy = !!legacy && (direct || legacyOpen);

  const sync = async () => {
    setBusy(true);
    setErr(undefined);
    try {
      await syncRecords(domain.domain);
      toast(tr('공급자를 다시 맞추기 시작했습니다'));
      void rq.refresh();
    } catch (e) {
      setErr(e);
    } finally {
      setBusy(false);
    }
  };
  const runOne = async (op: RecordOp, done: string) => {
    if (!doc) return;
    setBusy(true);
    setErr(undefined);
    try {
      await send([op], doc.revision);
      toast(done);
      setDlg(undefined);
      void rq.refresh();
    } catch (e) {
      const r = toReject(e);
      setErr(r.error ?? new ApiError(422, { code: r.code, message: rejectText(r.code) }));
    } finally {
      setBusy(false);
    }
  };

  return (
    <>
      {featureOff && <div className="note wa">{tr('기능 없음 · 모든 노드가 {f}을 켜기 전에는 레코드를 바꿀 수 없습니다. 지금은 읽기만 합니다.', { f: RECORDS_FEATURE })}</div>}
      {doc && noProvider && (
        <div className="note un">
          {tr('공급자 없음 · 이 도메인에 DNS 공급자가 연결되지 않아 기록만 합니다.')} {admin && <Link to="/c/settings/providers">{tr('공급자 연결하기')}</Link>}
        </div>
      )}
      {left &&
        (admin ? (
          <div className="note wa row" style={{ justifyContent: 'space-between' }}>
            <span>{tr('떠난 기록 · 이 도메인의 옛 레코드 기록이 남아 있습니다. 새로 쓰려면 먼저 비우세요.')}</span>
            <button type="button" className="btn sm danger" disabled={featureOff} onClick={() => setDlg({ kind: 'clear' })}>
              {tr('옛 기록 비우기…')}
            </button>
          </div>
        ) : (
          <div className="note un">{tr('이 도메인의 레코드 기록을 쓸 수 없습니다.')}</div>
        ))}
      {err !== undefined && !dlg && <ErrorBand error={err} what={tr('보내지 못했습니다')} />}
      <Card
        title={tr('클러스터 레코드')}
        actions={
          <>
            {doc && <PublishHead doc={doc} />}
            {admin && !noProvider && (
              <button type="button" className="btn sm" disabled={busy || left} onClick={() => void sync()} title={tr('공급자 쪽에서 손으로 바꾼 값을 이 기록대로 되돌립니다')}>
                {tr('지금 다시 맞추기')}
              </button>
            )}
            <button type="button" className="btn primary sm" disabled={!canWrite || !doc} title={noWrite} onClick={() => setDlg({ kind: 'add' })}>
              {tr('＋ 레코드 추가…')}
            </button>
          </>
        }
      >
        <Load q={rq} what={tr('레코드 기록을 읽지 못했습니다')}>
          {(d) =>
            !d.records.length ? (
              <Empty kind="first" title={left && !admin ? tr('이 도메인의 레코드 기록을 쓸 수 없습니다') : tr('클러스터가 기록한 레코드가 없습니다')}>
                {!left && (noProvider ? tr('레코드를 추가하세요. 공급자를 연결하면 웹이 이 기록대로 맞춥니다.') : tr('레코드를 추가하거나, 아래 관리 안 됨에서 공급자 레코드를 가져오세요.'))}
              </Empty>
            ) : (
              <div className="table-wrap">
                <table className="tbl">
                  <thead>
                    <tr>
                      <th>{tr('이름')}</th>
                      <th>{tr('종류')}</th>
                      <th>TTL</th>
                      <th>{tr('값 (칸)')}</th>
                      <th>{tr('게시')}</th>
                      <th />
                    </tr>
                  </thead>
                  <tbody>
                    {[...d.records].sort(recordOrder).map((r) => {
                      const st = r.publish ? STATE[r.publish.state] : undefined;
                      const warn = warningText(r);
                      return (
                        <tr key={r.id}>
                          <td className="mono">{r.name}</td>
                          <td>
                            <span className="rt">{KIND_TYPE[r.kind] ?? r.kind}</span>
                          </td>
                          <td>{r.ttl}</td>
                          <td className="wrap">
                            <span className="row" style={{ gap: 4, flexWrap: 'wrap' }}>
                              {r.slots.map((s) => (
                                <SlotChip key={s.id} kind={r.kind} s={s} />
                              ))}
                            </span>
                          </td>
                          <td>
                            {st ? (
                              <Badge tone={st[0]} title={r.publish?.error}>
                                {st[1]}
                              </Badge>
                            ) : (
                              '—'
                            )}
                            {warn.length > 0 && <div className="small muted">{warn.join(' · ')}</div>}
                          </td>
                          <td>
                            <Menu
                              items={[
                                { label: tr('편집…'), onSelect: () => setDlg({ kind: 'edit', r }), disabledReason: noWrite },
                                { label: tr('지우기…'), danger: true, onSelect: () => setDlg({ kind: 'del', r }), disabledReason: noWrite },
                              ]}
                            />
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            )
          }
        </Load>
        <span className="small muted">{tr('클러스터가 기록한 레코드입니다. 웹이 공급자를 이 기록대로 맞춥니다. 노드 칸(⬡)은 그 노드의 외부 접속 주소를 따라갑니다.')}</span>
      </Card>
      {!noProvider && (
        <Card
          title={tr('관리 안 됨 · 공급자에만 있는 레코드')}
          actions={
            legacy && (
              <button type="button" className="btn sm" aria-expanded={showLegacy} onClick={() => setDirect((v) => !v)}>
                {showLegacy ? tr('직접 바꾸기 닫기') : tr('공급자에서 직접 바꾸기…')}
              </button>
            )
          }
        >
          {doc?.publish?.error && <div className="note er">{doc.publish.error}</div>}
          {!doc?.unmanaged.length ? (
            <span className="muted">{tr('공급자에만 있는 레코드가 없습니다')}</span>
          ) : (
            <div className="table-wrap">
              <table className="tbl">
                <thead>
                  <tr>
                    <th>{tr('이름')}</th>
                    <th>{tr('종류')}</th>
                    <th>TTL</th>
                    <th>{tr('값')}</th>
                    <th />
                  </tr>
                </thead>
                <tbody>
                  {doc.unmanaged.map((u) => (
                    <tr key={`${u.name}|${u.type}`}>
                      <td className="mono">{u.name}</td>
                      <td>
                        <span className="rt">{u.type}</span>
                      </td>
                      <td>{u.ttl}</td>
                      <td className="mono el" title={u.values.join('\n')}>
                        {u.values.join(', ')}
                      </td>
                      <td>
                        {IMPORT_TYPES.includes(u.type) ? (
                          <button type="button" className="btn sm" disabled={!canWrite} title={noWrite} onClick={() => setDlg({ kind: 'import', u })}>
                            {tr('가져오기…')}
                          </button>
                        ) : (
                          <span className="small muted">{tr('가져올 수 없는 종류')}</span>
                        )}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
          <span className="small muted">{tr('웹은 이 레코드를 건드리지 않습니다. 가져오면 값마다 직접 입력 칸으로 옮겨 이 기록이 관리합니다. 고치려면 가져오거나 \'공급자에서 직접 바꾸기\'를 쓰세요.')}</span>
        </Card>
      )}
      {showLegacy && legacy}
      {doc && (dlg?.kind === 'add' || dlg?.kind === 'edit') && (
        <RecordEditDialog
          domain={domain}
          doc={doc}
          record={dlg.kind === 'edit' ? dlg.r : undefined}
          admin={admin}
          send={send}
          onReload={() => void rq.refresh()}
          onClose={() => setDlg(undefined)}
          onSaved={() => {
            toast(dlg.kind === 'edit' ? tr('레코드를 고쳤습니다') : tr('레코드를 추가했습니다'));
            setDlg(undefined);
            void rq.refresh();
          }}
        />
      )}
      {dlg?.kind === 'del' && (
        <ConfirmDialog
          title={tr('{type} {name} 레코드를 지울까요?', { type: KIND_TYPE[dlg.r.kind], name: dlg.r.name })}
          target={dlg.r.name}
          actionLabel={tr('지우기')}
          busy={busy}
          onClose={() => (setDlg(undefined), setErr(undefined))}
          onConfirm={() => void runOne({ op: 'record-remove', recordId: dlg.r.id }, tr('레코드를 지웠습니다'))}
        >
          <p>{noProvider ? tr('이 기록에서 레코드를 지웁니다.') : tr('공급자에서도 이 레코드를 지웁니다. {fq}을(를) 찾는 요청이 최대 {ttl}초 뒤부터 실패합니다.', { fq: fqdn(dlg.r.name, domain.domain), ttl: dlg.r.ttl })}</p>
          {err !== undefined && <ErrorBand error={err} what={tr('지우지 못했습니다')} />}
        </ConfirmDialog>
      )}
      {dlg?.kind === 'clear' && (
        <ConfirmDialog title={tr('옛 레코드 기록을 비울까요?')} target={domain.domain} actionLabel={tr('비우기')} busy={busy} onClose={() => (setDlg(undefined), setErr(undefined))} onConfirm={() => void runOne({ op: 'clear' }, tr('옛 기록을 비웠습니다'))}>
          <p>{tr('떠난 기록의 레코드 {n}개를 지웁니다. 공급자 값은 건드리지 않습니다. 되돌릴 수 없습니다.', { n: doc?.records.length ?? 0 })}</p>
          {err !== undefined && <ErrorBand error={err} what={tr('비우지 못했습니다')} />}
        </ConfirmDialog>
      )}
      {doc && dlg?.kind === 'import' && (
        <ImportDialog
          domain={domain.domain}
          doc={doc}
          u={dlg.u}
          onClose={() => setDlg(undefined)}
          onDone={(clamped) => {
            toast(clamped ? tr('가져왔습니다. TTL을 5–3600초에 맞췄습니다') : tr('가져왔습니다'));
            setDlg(undefined);
            void rq.refresh();
          }}
          onGone={() => {
            toast(tr('공급자에 이 레코드가 없습니다. 목록을 새로 읽습니다'));
            setDlg(undefined);
            void rq.refresh();
          }}
        />
      )}
    </>
  );
}

function PublishHead({ doc }: { doc: DomainRecords }) {
  const counts = new Map<PublishState, number>();
  for (const r of doc.records) if (r.publish && r.publish.state !== 'in-sync') counts.set(r.publish.state, (counts.get(r.publish.state) ?? 0) + 1);
  return (
    <span className="row small muted" style={{ gap: 8 }}>
      {doc.publish?.provider && (
        <span>
          {tr('공급자')} <b className="mono">{doc.publish.provider}</b>
        </span>
      )}
      {[...counts].map(([s, n]) => (
        <Badge key={s} tone={STATE[s][0]}>
          {STATE[s][1]} {n}
        </Badge>
      ))}
      {doc.publish?.syncedAt ? <span>{tr('마지막 맞춤 {t}', { t: ago(new Date(doc.publish.syncedAt * 1000).toISOString()) })}</span> : null}
      <span>revision {doc.revision}</span>
    </span>
  );
}

// ── 추가·편집 창 ──

type Draft = RecordSlot;
const blank = (id: string): Draft => ({ id, manual: true, sourceText: '' });

function RecordEditDialog({
  domain,
  doc,
  record,
  admin,
  send,
  onReload,
  onClose,
  onSaved,
}: {
  domain: DnsDomain;
  doc: DomainRecords;
  record?: ClusterRecord;
  admin: boolean;
  send: ReturnType<typeof useSender>;
  onReload: () => void;
  onClose: () => void;
  onSaved: () => void;
}) {
  const [name, setName] = useState(record?.name ?? '');
  const [kind, setKind] = useState<RecordKind>(record?.kind ?? 'host-v4');
  const [ttl, setTtl] = useState(String(record?.ttl ?? TTL_DEFAULT));
  const [slots, setSlots] = useState<Draft[]>(record ? record.slots.map(({ resolved: _r, unresolved: _u, ...s }) => s) : [blank('s1')]);
  const [busy, setBusy] = useState(false);
  const [rej, setRej] = useState<Reject>();
  const [tried, setTried] = useState(false);

  const n = name.trim().toLowerCase().replace(new RegExp(`\\.?${domain.domain.replace(/\./g, '\\.')}\\.?$`), '') || (name.trim() ? '@' : '');
  const others = doc.records.filter((r) => r.id !== record?.id);
  const nameBad = nameProblem(n, true) ?? (!admin && !inRange(n, domain.myNames ?? []) ? tr('배정받은 범위 밖입니다({v})', { v: (domain.myNames ?? []).join(', ') || tr('없음') }) : undefined);
  const conflict = others.some((r) => r.name === n && r.kind === kind)
    ? tr('이미 있는 레코드입니다')
    : others.some((r) => r.name === n && (kind === 'cname') !== (r.kind === 'cname') && (kind === 'cname' || r.kind === 'cname'))
      ? tr('CNAME은 같은 이름의 다른 종류와 함께 쓸 수 없습니다')
      : undefined;
  const ttlN = Number(ttl);
  const ttlBad = ttlError(ttlN) ? tr('5초에서 1시간(3600초) 사이로 적으세요') : undefined;
  const rid = record?.id ?? recordId(n, kind, others.map((r) => r.id));
  const fam = familyOf(kind);
  const choices = doc.nodeChoices ?? [];
  const addrs = (node?: string) => (node && fam ? (choices.find((c) => c.node === node)?.[fam] ?? []) : []);
  const nodeItems = (keep?: string): SelItem[] =>
    choices.map((c) => {
      const a = fam ? c[fam] : [];
      return { id: c.node, label: c.node, meta: a.length ? `${famText(kind)} ${a.join(', ')}` : undefined, disabled: a.length || c.node === keep ? undefined : tr('등록된 외부 접속 주소 없음') };
    });

  const SLOT_TEXT: Record<string, string> = {
    empty: tr('값을 적으세요'),
    v4: tr('IPv4 주소 하나를 적으세요'),
    v6: tr('IPv6 주소 하나를 적으세요'),
    host: tr('호스트 이름을 적으세요(예: shop.example.com.)'),
    'txt-long': tr('2048바이트까지입니다'),
    priority: tr('우선순위는 0–65535'),
    node: tr('노드를 고르세요'),
    'node-kind': tr('노드 칸은 A·AAAA에만 씁니다'),
  };
  const slotBad = (s: Draft) => {
    const e = slotError(kind, s);
    return e ? SLOT_TEXT[e] : undefined;
  };
  const anyBad = !!nameBad || !!conflict || !!ttlBad || slots.some((s) => slotBad(s));
  const ops = recordOps(record, { id: rid, name: n, kind, ttl: ttlN, slots });
  // 서버 거절이 가리키는 곳: <record>/<slot>이면 그 칸, <record>면 TTL·종류, 아니면 창 위
  // sfcd는 칸 ID만 at에 줄 수도 있다: 이 창의 칸 ID와 맞으면 그 칸으로 본다. 창에 없는 칸(뺀 칸)이면 창 위에
  const atId = rej?.at?.includes('/') ? rej.at.split('/')[1] : rej?.at !== rid ? rej?.at : undefined;
  const atSlot = atId && slots.some((x) => x.id === atId) ? atId : undefined;
  const atRecord = rej?.at && !atId ? rej.code : undefined;
  const topRej = rej && !atSlot && !(atRecord === 'DNS_RECORD_TTL_RANGE' || atRecord === 'DNS_RECORD_CONFLICT') ? rej : undefined;
  const gone = rej?.code === 'DNS_SLOT_SOURCE_NO_ADDRESS' && atId && !atSlot ? (record?.slots.find((x) => x.id === atId) ?? undefined) : undefined;

  const set = (id: string, patch: Partial<Draft>) => setSlots((xs) => xs.map((s) => (s.id === id ? { ...s, ...patch } : s)));
  const save = async () => {
    setTried(true);
    if (anyBad) return;
    if (!ops.length) return onClose();
    setBusy(true);
    setRej(undefined);
    try {
      await send(ops, doc.revision);
      onSaved();
    } catch (e) {
      setRej(toReject(e));
    } finally {
      setBusy(false);
    }
  };
  const txtLong = kind === 'txt' && slots.some((s) => new TextEncoder().encode((s.sourceText ?? '').trim()).length > 255);

  return (
    <Dialog
      title={record ? tr('레코드 편집 · {name} ({type})', { name: record.name, type: KIND_TYPE[record.kind] }) : tr('레코드 추가')}
      width={720}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose}>
            {tr('취소')}
          </button>
          <button type="button" className="btn primary" disabled={busy || (tried && anyBad) || (!!record && !ops.length)} onClick={() => void save()}>
            {busy ? tr('보내는 중…') : record ? tr('저장') : tr('추가')}
          </button>
        </>
      }
    >
      {topRej &&
        (topRej.error !== undefined ? (
          <ErrorBand error={topRej.error} what={tr('저장하지 못했습니다')} />
        ) : (
          <div className="band-er" role="alert">
            <span>{rejectText(topRej.code, gone, kind)}</span>
            {topRej.code === 'DNS_RECORDS_STALE' && (
              <button type="button" className="btn sm" onClick={() => (onReload(), setRej(undefined))}>
                {tr('다시 읽기')}
              </button>
            )}
          </div>
        ))}
      <Field label={tr('이름')} hint={tr('@ = 도메인 자신, *.shop = 와일드카드{v}', { v: n && !nameBad ? ` · ${fqdn(n, domain.domain)}` : '' })} error={(name || tried) && nameBad}>
        <span className="row" style={{ gap: 6 }}>
          <input className="mono grow" aria-label={tr('이름')} value={name} placeholder="www" onChange={(e) => setName(e.target.value)} />
          <span className="mono muted">.{domain.domain}</span>
        </span>
      </Field>
      <div className="g2">
        <Field label={tr('종류')} error={(n && conflict) || (atRecord === 'DNS_RECORD_CONFLICT' ? rejectText(atRecord) : undefined)} hint={record ? tr('종류는 바꿀 수 없습니다') : undefined}>
          {record ? (
            <span className="mono">{KIND_LABEL[kind]}</span>
          ) : (
            <select
              value={kind}
              onChange={(e) => {
                const k = e.target.value as RecordKind;
                setKind(k);
                setSlots([blank('s1')]);
              }}
            >
              {RECORD_KINDS.map((k) => (
                <option key={k} value={k}>
                  {KIND_LABEL[k]}
                </option>
              ))}
            </select>
          )}
        </Field>
        <Field label={tr('TTL (초)')} hint={tr('5초 ~ 1시간, 기본 300. 바꾸면 최대 이전 TTL초 안에 반영됩니다.')} error={ttlBad || (atRecord === 'DNS_RECORD_TTL_RANGE' ? rejectText(atRecord) : undefined)}>
          <input inputMode="numeric" value={ttl} onChange={(e) => setTtl(e.target.value)} />
        </Field>
      </div>
      <div className="col" style={{ gap: 8 }}>
        <b>{tr('값 칸 ({n} / {max})', { n: slots.length, max: kind === 'cname' ? 1 : MAX_SLOTS })}</b>
        {slots.map((s) => {
          const bad = tried || (s.manual ? !!s.sourceText : !!s.sourceNode) ? slotBad(s) : undefined;
          const srv = atSlot === s.id && rej ? rejectText(rej.code, s, kind) : undefined;
          const nodeOk = nodeKind(kind) && admin;
          const roNode = !s.manual && !admin;
          const now = addrs(s.sourceNode);
          return (
            <div key={s.id} className="col" style={{ gap: 4 }}>
              <div className="row" style={{ gap: 6, alignItems: 'flex-start' }}>
                {nodeOk && (
                  <Segmented<'manual' | 'node'>
                    label={tr('값 넣는 방법')}
                    value={s.manual ? 'manual' : 'node'}
                    options={[
                      ['manual', tr('직접 입력')],
                      ['node', tr('노드')],
                    ]}
                    onChange={(v) => set(s.id, v === 'manual' ? { manual: true, sourceNode: undefined } : { manual: false, sourceText: undefined, priority: undefined })}
                  />
                )}
                <div className="grow">
                  {roNode ? (
                    <span title={tr('노드 칸은 시스템 관리자만 바꿀 수 있습니다')}>
                      <SlotChip kind={kind} s={record?.slots.find((x) => x.id === s.id) ?? s} />
                    </span>
                  ) : !s.manual ? (
                    <Pick kind={NODE_KIND} items={nodeItems(s.sourceNode)} value={s.sourceNode ?? ''} onChange={(v) => set(s.id, { sourceNode: v })} where={tr('도메인 › 레코드 › 노드 칸')} />
                  ) : kind === 'mx' ? (
                    <span className="row" style={{ gap: 6 }}>
                      <input aria-label={tr('우선순위')} inputMode="numeric" style={{ width: 72 }} placeholder="10" value={s.priority ?? ''} onChange={(e) => set(s.id, { priority: e.target.value === '' ? undefined : Number(e.target.value) })} />
                      <input aria-label={tr('메일 호스트')} className="mono grow" placeholder="mx1.example.com." value={s.sourceText ?? ''} onChange={(e) => set(s.id, { sourceText: e.target.value })} />
                    </span>
                  ) : kind === 'txt' ? (
                    <textarea aria-label={tr('값')} className="mono" rows={2} style={{ width: '100%' }} placeholder="v=spf1 -all" value={s.sourceText ?? ''} onChange={(e) => set(s.id, { sourceText: e.target.value })} />
                  ) : (
                    <input aria-label={tr('값')} className="mono" style={{ width: '100%' }} placeholder={kind === 'cname' ? 'shop.example.com.' : kind === 'host-v6' ? '2001:db8::1' : '203.0.113.10'} value={s.sourceText ?? ''} onChange={(e) => set(s.id, { sourceText: e.target.value })} />
                  )}
                </div>
                {kind !== 'cname' && !roNode && (
                  <button type="button" className="btn sm" aria-label={tr('칸 빼기')} disabled={slots.length === 1} title={slots.length === 1 ? tr('마지막 칸은 뺄 수 없습니다. 레코드를 지우세요') : undefined} onClick={() => setSlots((xs) => xs.filter((x) => x.id !== s.id))}>
                    ✕
                  </button>
                )}
              </div>
              {!s.manual && s.sourceNode && !roNode && (now.length ? <span className="small muted">{tr('지금 값 {v} · 노드 주소가 바뀌면 따라갑니다', { v: now.join(', ') })}</span> : !srv && <span className="small" style={{ color: 'var(--er)' }}>{choices.some((c) => c.node === s.sourceNode) ? tr('이 노드에 {fam} 외부 접속 주소가 없어 게시에서 빠집니다', { fam: famText(kind) }) : tr('클러스터에 없는 노드라 게시에서 빠집니다')}</span>)}
              {(srv || bad) && <span className="small" style={{ color: 'var(--er)' }}>{srv ?? bad}</span>}
            </div>
          );
        })}
        {kind !== 'cname' && (
          <div>
            <button type="button" className="btn sm" disabled={slots.length >= MAX_SLOTS} onClick={() => setSlots((xs) => [...xs, blank(slotId([...xs.map((x) => x.id), ...(record?.slots.map((x) => x.id) ?? [])]))])}>
              {tr('＋ 칸 더하기')}
            </button>
          </div>
        )}
        {!nodeKind(kind) && <span className="small muted">{tr('MX·CNAME·TXT는 직접 입력만 됩니다. CNAME은 칸 하나입니다.')}</span>}
        {nodeKind(kind) && !admin && <span className="small muted">{tr('노드 칸은 시스템 관리자만 만들고 바꿀 수 있습니다.')}</span>}
        {txtLong && <span className="small muted">{tr('255바이트가 넘는 값은 공급자에 조각으로 나눠 게시합니다.')}</span>}
      </div>
    </Dialog>
  );
}

// ── 가져오기 창 ──

function ImportDialog({ domain, doc, u, onClose, onDone, onGone }: { domain: string; doc: DomainRecords; u: DomainRecords['unmanaged'][number]; onClose: () => void; onDone: (clamped: boolean) => void; onGone: () => void }) {
  const [ttl, setTtl] = useState(String(clampTtl(u.ttl)));
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>();
  const opId = useRef(newOpId());
  const ttlBad = ttlError(Number(ttl)) ? tr('5초에서 1시간(3600초) 사이로 적으세요') : undefined;
  const mx = u.type === 'MX';
  const go = async () => {
    setBusy(true);
    setError(undefined);
    try {
      const r = await importRecord(domain, { opId: opId.current, expected: doc.revision, name: u.name, type: u.type, ttl: Number(ttl) });
      const v = r.op ? toOp(r.op) : undefined;
      if (v && (v.state === 'rejected' || v.state === 'failed')) {
        opId.current = newOpId();
        throw new ApiError(422, { code: v.errorCode ?? 'rejected', message: rejectText(v.errorCode ?? 'rejected') });
      }
      onDone(!!r.warnings?.includes('ttl-clamped') || Number(ttl) !== u.ttl);
    } catch (e) {
      if (e instanceof ApiError && e.status === 404) return onGone();
      if (e instanceof ApiError && e.status < 500) opId.current = newOpId();
      setError(e instanceof ApiError && /^DNS_/.test(e.code) ? new ApiError(e.status, { ...e.body, message: rejectText(e.code) }) : e);
    } finally {
      setBusy(false);
    }
  };
  return (
    <Dialog
      title={tr('가져오기 · {name} ({type})', { name: u.name, type: u.type })}
      width={560}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose}>
            {tr('취소')}
          </button>
          <button type="button" className="btn primary" disabled={busy || !!ttlBad} onClick={() => void go()}>
            {busy ? tr('가져오는 중…') : tr('가져오기')}
          </button>
        </>
      }
    >
      {error !== undefined && <ErrorBand error={error} what={tr('가져오지 못했습니다')} />}
      <p className="small">{tr('공급자에서 이 레코드를 다시 읽어, 값마다 직접 입력 칸으로 옮깁니다. 옮긴 뒤에는 이 기록이 공급자 값을 맞춥니다(지금 값은 그대로).')}</p>
      <div className="table-wrap">
        <table className="tbl">
          <thead>
            <tr>
              {mx && <th>{tr('우선순위')}</th>}
              <th>{tr('값')}</th>
            </tr>
          </thead>
          <tbody>
            {u.values.map((v) => {
              const [p, ...rest] = v.split(' ');
              return (
                <tr key={v}>
                  {mx && <td>{p}</td>}
                  <td className="mono">{mx ? rest.join(' ') : v}</td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>
      <Field label={tr('TTL (초)')} hint={tr('공급자 값 {ttl}. 5–3600 밖이면 맞춘 값으로 가져옵니다.', { ttl: u.ttl })} error={ttlBad}>
        <input inputMode="numeric" value={ttl} onChange={(e) => setTtl(e.target.value)} />
      </Field>
    </Dialog>
  );
}
