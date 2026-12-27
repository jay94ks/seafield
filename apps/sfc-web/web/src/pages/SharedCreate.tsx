// SPDX-License-Identifier: Apache-2.0

// 공유 자원 만들기 다이얼로그(캔버스 v82 NetworksIx · VolumesIx · VaultIx).
// 칸 검사는 입력을 돕는 정도이고, 권한·중복·겹침의 최종 판단은 웹 서버(422)와 sfcd(결과 코드)가 한다.
import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { ApiError, enc } from '../api/client';
import { apps as fetchApps, storageRoots, tenantStorage, usableRoot, vaultList, type VaultScope } from '../api/endpoints';
import type { NetworkView, NodeView, OpView, SecretView, StorageRoot } from '../api/types';
import { Dialog } from '../components/Dialog';
import { Field } from '../components/ui';
import { Pick } from '../components/Selector';
import { NODE_KIND, ROOT_KIND, rootItem, useNodeItems } from '../lib/pickSources';
import { registerPathError, registerPlace } from '../lib/registerPath';
import { tr } from '../i18n';
import { MutationError, OpPanel, casFailed, useMutation } from '../components/OpPanel';
import { usePoll } from '../lib/usePoll';
import { fmtBytes } from '../lib/format';
import { cidrCandidates, cidrProblem, firstHost, hostIn, parseCidr, suggestCidr } from '../lib/cidr';
import { AddrOne, type AddrCheck } from '../components/AddressPicker';
import { addrText, type Addr } from '../lib/addr';
import { appsLive, volumesLive } from '../lib/liveTopics';
import { NodeName, nodeName } from '../lib/nodeNames';

const NAME_RE = /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/;
const nameProblem = (n: string, taken: string[], what: string) =>
  !n ? undefined : !NAME_RE.test(n) ? tr('소문자·숫자·-만 쓸 수 있습니다') : taken.includes(n) ? tr('같은 이름의 {what}이(가) 있습니다', { what: what }) : undefined;
const GiB = 1024 ** 3;
const SERVER_WAIT = tr('서버 기능 대기');

/** 노드 고르기 칸에 쓸 노드 목록(남은 디스크 함께) */
export function useNodes(tenant: string) {
  return toFree(useNodeItems(tenant).nodes);
}
const toFree = (ns: NodeView[]) => ns.map((n) => ({ id: n.id, free: n.disk ? n.disk.total - n.disk.used : undefined }));

type Step = {
  title: string;
  run: () => Promise<OpView | undefined>;
  /** 보관함 쓰기(값·비밀번호): 같은 opId로 이어 가기(값 함께 / 값 없이), 새 opId로 다시 */
  again?: (withValue: boolean) => Promise<OpView | undefined>;
  fresh?: () => Promise<OpView | undefined>;
};

/**
 * 만들기 다이얼로그 틀. review가 있으면 '변경 검토' → 요약 → '만들기', 없으면 바로 보낸다.
 * steps는 차례로 보낸다(앞 단계가 applied일 때만 다음).
 */
function CreateDialog({
  title,
  ok,
  review,
  valid,
  summary,
  steps,
  ms,
  onClose,
  onDone,
  children,
  onRefused,
}: {
  title: string;
  ok: string;
  review: boolean;
  valid: boolean;
  summary: [string, ReactNode][];
  steps: Step[];
  ms: ReturnType<typeof useMutation>[];
  onClose: () => void;
  onDone: () => void;
  children: ReactNode;
  /** 첫 단계의 보내기 전 거절(4xx)을 입력 칸 옆에 보일 수 있으면 true를 돌려준다. 그러면 입력 단계로 돌아간다 */
  onRefused?: (e: unknown) => boolean;
}) {
  const [phase, setPhase] = useState<'edit' | 'review' | 'sent'>('edit');
  const [ops, setOps] = useState<(OpView | undefined)[]>([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>();
  const done = useRef(false);
  /** from번째 단계부터 차례로 보낸다. first가 있으면 그 단계는 first로 보낸다(다시 보내기) */
  const sendFrom = async (from: number, first?: () => Promise<OpView | undefined>) => {
    setBusy(true);
    setError(undefined);
    setPhase('sent');
    const out = ops.slice(0, from);
    try {
      for (let i = from; i < steps.length; i++) {
        const op = await (i === from && first ? first() : steps[i].run());
        out[i] = op;
        setOps([...out]);
        if (!op || op.state !== 'applied') break;
      }
    } catch (e) {
      setError(e);
    } finally {
      setBusy(false);
    }
    if (out.length === steps.length && out.every((o) => o?.state === 'applied') && !done.current) {
      done.current = true;
      onDone();
    }
  };
  const send = () => sendFrom(0);
  /** 보낸 뒤 '뒤로': 지난 오류를 지우고 보내지 못한 단계는 비워 다시 검토할 때 이전 거절이 남지 않게 한다 */
  const back = () => {
    setError(undefined);
    ms.forEach((m, i) => !ops[i] && m.reset());
    setPhase(review ? 'review' : 'edit');
  };
  // 첫 단계가 보내기 전에 거절됐고(op 없음) 그 거절을 입력 칸에 보일 수 있으면 입력 단계로 돌아간다.
  // 새 작업 ID로 다시 보내도록 첫 단계를 비운다(거절된 요청은 op를 만들지 않았다)
  const firstError = ms[0]?.error;
  useEffect(() => {
    if (phase !== 'sent' || busy || ops[0] || firstError === undefined || !onRefused?.(firstError)) return;
    ms[0].reset();
    setOps([]);
    setPhase('edit');
  }, [phase, busy, ops, firstError, onRefused, ms]);
  const footer =
    phase === 'sent' ? (
      <>
        {!busy && ops.some((o) => !o) && (
          <button type="button" className="btn" onClick={back}>
            
            {tr('뒤로')}
          </button>
        )}
        <button type="button" className="btn" onClick={onClose} disabled={busy}>
          
          {tr('닫기')}
        </button>
      </>
    ) : phase === 'review' ? (
      <>
        <button type="button" className="btn" onClick={() => setPhase('edit')}>
          
          {tr('뒤로')}
        </button>
        <button type="button" className="btn primary" disabled={busy} onClick={() => void send()}>
          
          {tr('만들기')}
        </button>
      </>
    ) : (
      <>
        <button type="button" className="btn" onClick={onClose}>
          
          {tr('취소')}
        </button>
        <button type="button" className="btn primary" disabled={!valid || busy} onClick={() => (review ? setPhase('review') : void send())}>
          {review ? tr('변경 검토') : ok}
        </button>
      </>
    );
  return (
    <Dialog title={title} onClose={busy ? () => undefined : onClose} footer={footer}>
      {phase === 'edit' && <div className="col" style={{ gap: 12 }}>{children}</div>}
      {phase === 'review' && (
        <div className="col" style={{ gap: 10 }}>
          <div className="kv2">
            {summary.map(([k, v]) => (
              <span key={k} style={{ display: 'contents' }}>
                <span className="muted">{k}</span>
                <span>{v}</span>
              </span>
            ))}
          </div>
          {steps.length > 1 && (
            <ol className="small" style={{ margin: 0, paddingLeft: 18 }}>
              {steps.map((s) => (
                <li key={s.title}>{s.title}</li>
              ))}
            </ol>
          )}
          <span className="small muted">{tr('‘만들기’를 누르면 작업 원본에 서명해 저장한 뒤 sfcd로 보냅니다.')}</span>
        </div>
      )}
      {phase === 'sent' && (
        <div className="col" style={{ gap: 10 }}>
          {ops.map((op, i) =>
            op ? (
              <div key={i} className="col" style={{ gap: 6 }}>
                {steps.length > 1 && <b className="small">{steps[i].title}</b>}
                {casFailed(op) && <div className="note wa small">{tr('그사이 다른 사람이 바꿨습니다. 닫고 다시 해 주세요.')}</div>}
                <OpPanel op={op} onChange={(o) => setOps((xs) => xs.map((x, j) => (j === i ? o : x)))} onContinue={steps[i].again ? () => sendFrom(i, () => steps[i].again!(true)) : undefined} />
                {steps[i].again && op.state !== 'applied' && !busy && (
                  <div className="row">
                    {op.errorCode === 'needs-input' && (
                      <button type="button" className="btn sm primary" onClick={() => void sendFrom(i, () => steps[i].again!(true))}>
                        
                        {tr('같은 작업으로 값 다시 보내기')}
                      </button>
                    )}
                    {op.errorCode === 'input-unknown' && (
                      <button type="button" className="btn sm primary" onClick={() => void sendFrom(i, () => steps[i].again!(false))}>
                        
                        {tr('결과 확인 (값은 다시 보내지 않음)')}
                      </button>
                    )}
                    {op.state === 'failed' && op.errorCode === 'write-not-applied' && steps[i].fresh && (
                      <button type="button" className="btn sm primary" onClick={() => void sendFrom(i, steps[i].fresh)}>
                        
                        {tr('새 작업으로 다시 넣기')}
                      </button>
                    )}
                  </div>
                )}
              </div>
            ) : null,
          )}
          {busy && <span className="small muted">{tr('보내는 중…')}</span>}
        </div>
      )}
      <MutationError error={error} />
      <StepErrors ms={ms} />
    </Dialog>
  );
}

/**
 * useMutation 하나를 Step으로. secret(값·비밀번호 칸 이름)을 주면 보관함 쓰기 규칙을 따른다:
 * 같은 opId로 이어 갈 때 input-unknown이면 값을 빼고 보내고, write-not-applied면 새 opId로 다시 넣는다.
 */
function useStep(title: string, path: string, body: () => Record<string, unknown>, secret?: string) {
  const m = useMutation();
  const step: Step = {
    title,
    // 보내지 못하면 undefined. 오류는 m.error로 남아 StepErrors가 보여 준다.
    run: () => m.run(path, body()),
  };
  if (secret) {
    step.again = (withValue) => {
      const b = body();
      if (!withValue) delete b[secret];
      return m.run(path, b);
    };
    step.fresh = () => {
      m.reset();
      return m.run(path, body());
    };
  }
  return { m, step };
}

/** 단계별 보내기 오류(422 invalid 등) */
function StepErrors({ ms }: { ms: ReturnType<typeof useMutation>[] }) {
  return (
    <>
      {ms.map((m, i) => (
        <MutationError key={i} error={m.error} />
      ))}
    </>
  );
}

// ── 망 ─────────────────────────────────────────────

/** 망 만들기(UI-50). 쓰는 범위만 다르고 둘 다 같은 tun 망이다: '이 노드에서만'은 멤버 하나 + local 옵션 */
export function NetworkCreateDialog({ tenant, nets, onClose, onDone }: { tenant: string; nets: NetworkView[]; onClose: () => void; onDone: () => void }) {
  const nodeItems = useNodeItems(tenant, { needWork: true });
  const nodes = useMemo(() => toFree(nodeItems.nodes), [nodeItems.nodes]);
  // 망마다 노드별 CIDR이 따로 있다(망 행의 cidr는 쉼표로 이은 글자)
  const used0 = nets.flatMap((n) => (n.members.length ? n.members.map((x) => ({ name: n.name, node: x.node, cidr: x.cidr })) : n.cidr.split(/,\s*/).map((c) => ({ name: n.name, node: undefined as string | undefined, cidr: c }))));
  const [name, setName] = useState('');
  const [scope, setScope] = useState<'local' | 'mesh'>('local');
  const [zone, setZone] = useState('');
  // 이 노드에서만: 노드 하나, CIDR, 고급(게이트웨이·MTU). 터널 주소는 sfcd가 노드마다 고정된 노드 주소로 채운다(#584)
  const [node, setNode] = useState('');
  const [cidr, setCidr] = useState(() => suggestCidr(used0.map((x) => x.cidr)));
  const [gateway, setGateway] = useState('');
  const [mtu, setMtu] = useState('');
  // 다른 노드와: 노드마다 CIDR
  const [rows, setRows] = useState<Record<string, { on: boolean; cidr: string }>>({});
  useEffect(() => {
    if (!node && nodes[0]) setNode(nodes[0].id);
  }, [node, nodes]);
  // 노드마다 겹치지 않는 /24를 차례로 추천한다. 처음 두 노드를 켜 둔다.
  useEffect(() => {
    if (!nodes.length || Object.keys(rows).length) return;
    const used = used0.map((x) => x.cidr);
    const next: typeof rows = {};
    nodes.forEach((n, i) => {
      const c = suggestCidr(used);
      used.push(c);
      next[n.id] = { on: i < 2, cidr: c };
    });
    setRows(next);
  }, [nodes, nets, rows]);
  const set = (id: string, patch: Partial<{ on: boolean; cidr: string }>) => setRows((x) => ({ ...x, [id]: { ...x[id], ...patch } }));
  const on = nodes.filter((n) => rows[n.id]?.on);
  const taken = used0;
  const cidrErr = (id: string) => {
    const others = on.filter((n) => n.id !== id).map((n) => ({ name: name || tr('이 망'), node: n.id, cidr: rows[n.id].cidr }));
    return cidrProblem(rows[id]?.cidr ?? '', [...taken, ...others]);
  };
  // 주소 고르기: 겹치면 막고(이 테넌트 망), 빈 대역을 추천한다
  const netChecks = (a: Addr): AddrCheck[] => {
    const e = a.v === 6 ? tr('망 대역은 IPv4만 받습니다') : cidrProblem(addrText(a), taken);
    return e ? [{ level: 'block', text: e }] : [];
  };
  const suggest = { sizes: [24, 20, 16], pick: (bits: number) => cidrCandidates(taken, bits) };
  const c = parseCidr(cidr);
  const localCidrErr = cidrProblem(cidr, taken);
  const gwErr = gateway && c && !hostIn(c, gateway) ? tr('{cidr} 안의 호스트 주소여야 합니다', { cidr: cidr }) : undefined;
  const mtuN = mtu ? Number(mtu) : 0;
  const mtuErr = mtu && !(mtuN >= 1280 && mtuN <= 9000) ? '1280 ~ 9000' : undefined;
  const nameErr = nameProblem(name, nets.map((n) => n.name), tr('망'));
  const zoneErr = zone && !/^[a-z0-9.-]+\.[a-z0-9-]+$/.test(zone) ? tr('shop.sfc.test 같은 도메인 이름') : undefined;
  const local = scope === 'local';
  const valid = !!name && !nameErr && !zoneErr && (local ? !!node && !localCidrErr && !gwErr && !mtuErr : on.length >= 1 && on.every((n) => !cidrErr(n.id)));
  const body = () =>
    local
      ? { kind: 'tun', name, members: [{ node, cidr, ...(gateway ? { gateway } : {}) }], ...(mtuN ? { mtu: mtuN } : {}), toggles: { local: true } }
      : { kind: 'tun', name, members: on.map((n) => ({ node: n.id, cidr: rows[n.id].cidr })) };
  const create = useStep(tr('망 만들기 (create-tun-network)'), `/t/${enc(tenant)}/networks`, body);
  const dns = useStep(tr('도메인 이름 규칙 (configure-network-dns)'), `/t/${enc(tenant)}/networks/${enc(name)}/dns`, () => ({ zone, expected: 0 }));
  const radio = (k: 'local' | 'mesh', label: string, note: string) => (
    <label className="check" style={{ alignItems: 'flex-start' }}>
      <input type="radio" name="net-scope" checked={scope === k} onChange={() => setScope(k)} />
      <span>
        {label}
        <span className="muted small" style={{ display: 'block' }}>
          {note}
        </span>
      </span>
    </label>
  );
  return (
    <CreateDialog ms={[create.m, dns.m]}
      title={tr('망 만들기')}
      ok={tr('만들기')}
      review
      valid={valid}
      onClose={onClose}
      onDone={onDone}
      steps={zone ? [create.step, dns.step] : [create.step]}
      summary={[
        [tr('이름'), <code key="n">{name}</code>],
        [tr('쓰는 범위'), local ? tr('이 노드에서만 쓰는 망') : tr('다른 노드와 이을 수 있는 망')],
        [tr('참여 노드'), local ? `${nodeName(node)} ${cidr}` : on.map((n) => `${nodeName(n.id)} ${rows[n.id].cidr}`).join(' / ')],
        ...(local ? ([[tr('게이트웨이'), <code key="g">{gateway || (c ? firstHost(c) : '')}</code>], ['MTU', mtuN || 1500]] as [string, ReactNode][]) : []),
        [tr('도메인 영역'), zone || tr('없음')],
      ]}
    >
      <Field label={tr('이름')} error={nameErr}>
        <input className="mono" value={name} onChange={(e) => setName(e.target.value.trim())} placeholder={local ? 'shop-cache' : 'shop-mesh'} />
      </Field>
      <div className="col" style={{ gap: 6 }}>
        <span className="small">{tr('쓰는 범위')}</span>
        {radio('local', tr('이 노드에서만 쓰는 망'), tr('노드 한 대에 묶입니다. 다른 노드의 컨테이너는 붙을 수 없습니다.'))}
        {radio('mesh', tr('다른 노드와 이을 수 있는 망'), tr('노드를 여럿 고르거나, 하나로 시작해 나중에 더할 수 있습니다.'))}
      </div>
      {local ? (
        <>
          <Field label={tr('노드')} group>
            <Pick kind={NODE_KIND} items={nodeItems.items} loading={nodeItems.loading} value={node} onChange={setNode} where={tr('망 만들기 › 노드')} />
          </Field>
          <Field label="CIDR" error={localCidrErr} hint={tr('직접 정합니다. 처음에는 겹치지 않는 추천 값이 채워집니다. 10.254.0.0/16은 시스템 망이 쓰므로 쓸 수 없습니다.')}>
            <AddrOne value={cidr} onChange={setCidr} ariaLabel="CIDR" checks={netChecks} suggest={suggest} where={tr('새 망 › 대역 · 하나')} />
          </Field>
        </>
      ) : (
        <>
          <div className="table-wrap">
            <table className="tbl">
              <thead>
                <tr>
                  <th style={{ width: 28 }} />
                  <th>{tr('노드')}</th>
                  <th>CIDR</th>
                </tr>
              </thead>
              <tbody>
                {nodes.map((n) => {
                  const r = rows[n.id];
                  const ce = r?.on ? cidrErr(n.id) : undefined;
                  return (
                    <tr key={n.id}>
                      <td>
                        <input type="checkbox" aria-label={tr('{id} 참여', { id: nodeName(n.id) })} checked={!!r?.on} onChange={(e) => set(n.id, { on: e.target.checked })} />
                      </td>
                      <td><NodeName id={n.id} /></td>
                      <td>
                        {r?.on ? (
                          <>
                            <AddrOne value={r.cidr} onChange={(v) => set(n.id, { cidr: v })} ariaLabel={`${n.id} CIDR`} checks={netChecks} suggest={suggest} where={tr('새 망 › {node} 대역', { node: nodeName(n.id) })} />
                            {ce && <div className="small" style={{ color: 'var(--er)' }}>{ce}</div>}
                          </>
                        ) : (
                          '—'
                        )}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
          <span className="small muted">{tr('노드 하나만 골라도 됩니다(나중에 더하기). CIDR은 직접 정하고, 처음에는 겹치지 않는 추천 값이 채워집니다. 터널 주소는 노드마다 고정된 노드 주소를 sfcd가 씁니다. 10.254.0.0/16은 시스템 망이 쓰므로 쓸 수 없습니다.')}</span>
        </>
      )}
      <Field label={tr('도메인 영역 (선택)')} error={zoneErr} hint={local ? undefined : tr('넣으면 만든 뒤 이름 규칙까지 한 번의 변경 검토로 보여 줍니다')}>
        <input className="mono" value={zone} onChange={(e) => setZone(e.target.value.trim())} placeholder={local ? 'shop-cache.sfc.test' : 'shop-mesh.sfc.test'} />
      </Field>
      {local && (
        <details>
          <summary className="small linkish">{tr('고급 · 게이트웨이 · MTU')}</summary>
          <div className="g2" style={{ marginTop: 8 }}>
            <Field label={tr('게이트웨이')} error={gwErr} hint={tr('비우면 첫 주소')}>
              <input className="mono" value={gateway} placeholder={c ? firstHost(c) : ''} onChange={(e) => setGateway(e.target.value.trim())} />
            </Field>
            <Field label="MTU" error={mtuErr} hint={tr('비우면 1500')}>
              <input inputMode="numeric" value={mtu} placeholder="1500" onChange={(e) => setMtu(e.target.value.replace(/\D/g, ''))} />
            </Field>
          </div>
        </details>
      )}
    </CreateDialog>
  );
}

// ── 데이터 저장소 ──────────────────────────────────

const parseGiB = (s: string) => (s ? Math.round(Number(s) * GiB) : 0);
const gibProblem = (s: string) => (s && !(Number(s) > 0 && Number(s) <= 1024) ? tr('0보다 크고 1 TiB(1024 GiB) 이하') : undefined);

// 데몬(#1240)이 노드 한도 때문에 용량을 요구하면 창을 닫지 않고 용량 칸에 알린다
const sizeRequiredText = () => tr('이 노드에는 데이터 저장소 한도가 있어 용량을 넣어야 합니다');
function sizeRequiredError(e: unknown): boolean {
  return e instanceof ApiError && e.code === 'VOLUME_SIZE_REQUIRED';
}

export function ManagedVolumeDialog({ tenant, taken, onClose, onDone }: { tenant: string; taken: string[]; onClose: () => void; onDone: () => void }) {
  const nodeItems = useNodeItems(tenant, { needWork: true });
  const nodes = useMemo(() => toFree(nodeItems.nodes), [nodeItems.nodes]);
  const appList = usePoll((s) => fetchApps(tenant, s), [tenant], 0, appsLive(tenant));
  const appNames = useMemo(() => [...new Set((appList.data?.items ?? []).map((a) => a.app))], [appList.data]);
  const [name, setName] = useState('');
  const [app, setApp] = useState('');
  const [node, setNode] = useState('');
  const [size, setSize] = useState('');
  const [sizeRequired, setSizeRequired] = useState(false);
  const [owner, setOwner] = useState('1000:1000');
  const [mode, setMode] = useState('0770');
  useEffect(() => {
    if (!node && nodes[0]) setNode(nodes[0].id);
    if (!app && appNames[0]) setApp(appNames[0]);
  }, [node, nodes, app, appNames]);
  const [uid, gid] = owner.split(':').map((x) => Number(x));
  const ownerErr = !/^\d+:\d+$/.test(owner) ? tr('uid:gid 숫자로') : !uid || !gid ? tr('root(0)는 안 됨') : uid >= 2 ** 32 - 1 || gid >= 2 ** 32 - 1 ? tr('너무 큰 값') : undefined;
  const nameErr = nameProblem(name, taken, tr('데이터 저장소'));
  const appErr = app && !NAME_RE.test(app) ? tr('앱 이름 규칙(소문자·숫자·-)') : undefined;
  const valid = !!name && !nameErr && !!app && !appErr && !!node && !ownerErr && !gibProblem(size) && (!sizeRequired || !!size);
  const create = useStep(tr('관리 데이터 저장소 만들기 (begin-volume-create)'), `/t/${enc(tenant)}/volumes`, () => ({ kind: 'managed', name, app, node, uid, gid, mode, ...(size ? { capacityBytes: parseGiB(size) } : {}) }));
  return (
    <CreateDialog ms={[create.m]}
      title={tr('관리 데이터 저장소 만들기')}
      ok={tr('만들기')}
      review
      onRefused={(e) => sizeRequiredError(e) && (setSizeRequired(true), true)}
      valid={valid}
      onClose={onClose}
      onDone={onDone}
      steps={[create.step]}
      summary={[
        [tr('이름'), <code key="n">{name}</code>],
        [tr('소속 앱'), app],
        [tr('노드'), node],
        [tr('용량'), size ? `${size} GiB` : tr('정하지 않음 (관측만)')],
        [tr('소유자'), <code key="o">{owner}</code>],
        [tr('권한'), <code key="m">{mode}</code>],
      ]}
    >
      <Field label={tr('이름')} error={nameErr}>
        <input className="mono" value={name} onChange={(e) => setName(e.target.value.trim())} placeholder="shop-media" />
      </Field>
      <Field label={tr('소속 앱')} error={appErr} hint={tr('이 앱 이름 아래에 만듭니다. 아직 배포하지 않은 앱 이름도 됩니다')}>
        <input className="mono" list="sa-apps" value={app} onChange={(e) => setApp(e.target.value.trim())} />
        <datalist id="sa-apps">
          {appNames.map((a) => (
            <option key={a} value={a} />
          ))}
        </datalist>
      </Field>
      <div className="g2">
        <Field label={tr('노드')} hint={tr('저장 경로는 노드가 정합니다')} group>
          <Pick kind={NODE_KIND} items={nodeItems.items} loading={nodeItems.loading} value={node} onChange={setNode} where={tr('관리 데이터 저장소 만들기 › 노드')} />
        </Field>
        <Field label={tr('용량 (GiB)')} error={gibProblem(size) ?? (sizeRequired && !size ? sizeRequiredText() : undefined)} hint={tr('비우면 정하지 않음')}>
          <input inputMode="decimal" value={size} placeholder="50" onChange={(e) => setSize(e.target.value.replace(/[^\d.]/g, ''))} />
        </Field>
      </div>
      <div className="g2">
        <Field label={tr('소유자 uid:gid')} error={ownerErr} hint={tr('root(0)는 안 됨')}>
          <input className="mono" value={owner} onChange={(e) => setOwner(e.target.value.trim())} />
        </Field>
        <Field label={tr('권한')}>
          <select value={mode} onChange={(e) => setMode(e.target.value)}>
            {['0770', '0750', '0700'].map((x) => (
              <option key={x}>{x}</option>
            ))}
          </select>
        </Field>
      </div>
      <span className="small muted">{tr('쓰기 방식(단일 쓰기 등)은 앱이 붙일 때 app.yaml에서 정합니다.')}</span>
      <label className="row small" title={SERVER_WAIT}>
        <input type="checkbox" disabled />  {tr('매일 03:00 백업 (보존 5개)')} <span className="muted">· {SERVER_WAIT}</span>
      </label>
    </CreateDialog>
  );
}

/** 이 테넌트가 쓸 수 있는 저장 경로(GET /t/{t}/storage, 관리 권한). 못 읽으면 시스템 관리자는 /storage를 거른다. */
export function useAllowedRoots(tenant: string, isAdmin: boolean) {
  return usePoll(
    async (s) => {
      try {
        const roots = (await tenantStorage(tenant, s)).items;
        if (!isAdmin) return { roots, wait: false };
        // 테넌트 행에는 용량 한도가 없다. 시스템 관리자는 전체 목록에서 채운다
        const all = await storageRoots(s).then((p) => p.items, () => [] as StorageRoot[]);
        const full = new Map(all.map((r) => [`${r.node}/${r.name}`, r]));
        return { roots: roots.map((r) => ({ ...r, capacityBytes: full.get(`${r.node}/${r.name}`)?.capacityBytes, allTenants: full.get(`${r.node}/${r.name}`)?.allTenants })), wait: false };
      } catch (e) {
        if (!isAdmin) {
          // 보기 권한만 있는 계정은 저장 경로를 읽지 못합니다. 그 밖의 실패는 알립니다
          if (e instanceof ApiError && e.status === 403) return { roots: [] as StorageRoot[], wait: true };
          throw e;
        }
        const all = (await storageRoots(s)).items;
        return { roots: all.filter((r) => r.allTenants || r.tenants.includes(tenant)), wait: false, err: e };
      }
    },
    [tenant, isAdmin], 0, volumesLive(tenant));
}

export function FixedVolumeDialog({ tenant, isAdmin, taken, initial, onClose, onDone }: { tenant: string; isAdmin: boolean; taken: string[]; initial?: string; onClose: () => void; onDone: () => void }) {
  const q = useAllowedRoots(tenant, isAdmin);
  // 노드마다 기본 저장 경로를 먼저 둔다(#684)
  const roots = (q.data?.roots ?? []).filter(usableRoot).sort((a, b) => a.node.localeCompare(b.node) || Number(!!b.isDefault) - Number(!!a.isDefault));
  const [name, setName] = useState('');
  const [pick, setPick] = useState(initial ?? '');
  const [path, setPath] = useState('');
  const [size, setSize] = useState('');
  const [sizeRequired, setSizeRequired] = useState(false);
  useEffect(() => {
    if (!pick && roots[0]) setPick(`${roots[0].node}/${roots[0].name}`);
  }, [pick, roots]);
  const root = roots.find((r) => `${r.node}/${r.name}` === pick);
  const nameErr = nameProblem(name, taken, tr('데이터 저장소'));
  // 경로는 이 테넌트 폴더(<저장 경로>/tenants/<테넌트>/) 아래의 상대 경로다. 비우면 데이터 저장소 이름
  const pathErr = registerPathError(path);
  const place = root ? registerPlace(root.path, tenant, path, name) : undefined;
  // 한도가 있는 저장 경로는 용량을 적어야 받는다. 테넌트 행에는 한도가 없어(모름) 그때는 노드가 정한다
  const needSize = !!root?.capacityBytes || sizeRequired;
  const valid = !!name && !nameErr && !!root && !pathErr && !gibProblem(size) && (!needSize || !!size);
  const create = useStep(tr('고정 데이터 저장소 등록 (register-fixed-volume)'), `/t/${enc(tenant)}/volumes`, () => ({
    kind: 'fixed',
    name,
    node: root!.node,
    storage: root!.name,
    ...(path ? { path } : {}),
    rootGeneration: root!.generation,
    ...(size ? { capacityBytes: parseGiB(size) } : {}),
  }));
  return (
    <CreateDialog ms={[create.m]} title={tr('고정 데이터 저장소 등록')} ok={tr('등록')} review={false} valid={valid} onRefused={(e) => sizeRequiredError(e) && (setSizeRequired(true), true)} onClose={onClose} onDone={onDone} steps={[create.step]} summary={[]}>
      <Field label={tr('이름')} error={nameErr}>
        <input className="mono" value={name} onChange={(e) => setName(e.target.value.trim())} placeholder="media-ssd" />
      </Field>
      <Field label={tr('노드 · 저장 경로')} hint={q.data?.wait || q.error ? tr('저장 경로 목록을 읽지 못했습니다(볼륨 또는 레지스트리 관리 권한이 필요합니다)') : tr('허용되고 비우는 중이 아닌 저장 경로만 보입니다')}>
        <Pick
          kind={ROOT_KIND}
          items={q.data ? roots.map((r) => rootItem(r, { id: `${r.node}/${r.name}`, withNode: true })) : undefined}
          loading={q.loading}
          value={pick}
          onChange={setPick}
          disabled={!!q.data && !roots.length}
          placeholder={q.data && !roots.length ? tr('허용된 저장 경로 없음') : undefined}
          where={tr('고정 데이터 저장소 등록 › 노드 · 저장 경로')}
        />
      </Field>
      <div className="g2">
        <Field label={tr('경로 (선택)')} error={pathErr} hint={place ? tr('만들어질 위치: {place}', { place }) : tr('비우면 데이터 저장소 이름을 씁니다')}>
          <input className="mono" value={path} onChange={(e) => setPath(e.target.value.trim())} placeholder={name || 'media'} />
        </Field>
        <Field label={needSize ? tr('용량 (GiB)') : tr('용량 (선택, GiB)')} error={gibProblem(size) ?? (sizeRequired && !size ? sizeRequiredText() : undefined)} hint={root?.capacityBytes ? tr('이 저장 경로는 한도 {fmtBytes}가 있어 용량을 적어야 합니다', { fmtBytes: fmtBytes(root.capacityBytes) }) : undefined}>
          <input inputMode="decimal" value={size} onChange={(e) => setSize(e.target.value.replace(/[^\d.]/g, ''))} />
        </Field>
      </div>
      <div className="note small">{tr('고정 데이터 저장소는 클러스터가 백업·이동하지 않습니다. 그 노드에서만 쓸 수 있고, 다른 노드로 옮겨도 데이터는 따라가지 않습니다. 폴더가 없으면 노드가 만들고(root 소유, 0755), 등록을 풀어도 데이터는 지우지 않습니다.')}</div>
    </CreateDialog>
  );
}

// ── 비밀값 ─────────────────────────────────────────

const groupsOf = (items: SecretView[]) => items.filter((v) => v.kind === 'group');

/**
 * 만든 뒤 값·비밀번호를 넣을 path. path 모양은 sfcd가 정하므로 목록을 다시 읽어 ID로 찾는다.
 * 못 찾으면 부모 path 아래로 짐작한다.
 */
async function vaultPathOf(scope: VaultScope, parent: string, id: string) {
  let after = '';
  for (let i = 0; i < 20; i++) {
    const p = await vaultList(scope, undefined, after);
    const hit = p.items.find((v) => v.id === id && v.parent === parent);
    if (hit) return hit.path;
    if (!p.next) break;
    after = p.next;
  }
  return id;
}

/** 보관함 쓰기 단계(값·비밀번호). path는 보내기 직전에 정한다. 이어 가기 규칙은 useStep과 같다 */
function useSecretStep(title: string, path: string, where: () => Promise<string>, body: (p: string) => Record<string, unknown>, secret: string) {
  const m = useMutation();
  const target = useRef<string>();
  const at = async () => (target.current ??= await where());
  const step: Step = {
    title,
    run: async () => m.run(path, body(await at())),
    again: async (withValue) => {
      const b = body(await at());
      if (!withValue) delete b[secret];
      return m.run(path, b);
    },
    fresh: async () => {
      m.reset();
      return m.run(path, body(await at()));
    },
  };
  return { m, step };
}

export function VaultGroupDialog({ scope, items, onClose, onDone }: { scope: VaultScope; items: SecretView[]; onClose: () => void; onDone: () => void }) {
  const root = scope.root;
  const [name, setName] = useState('');
  const [locked, setLocked] = useState(true);
  const [pw, setPw] = useState(['', '']);
  const [profile, setProfile] = useState('');
  const nameErr = nameProblem(name, items.filter((v) => v.parent === root).map((v) => v.id), tr('항목'));
  const pwErr = locked && pw[1] && pw[0] !== pw[1] ? tr('비밀번호가 다릅니다') : undefined;
  const valid = !!name && !nameErr && (!locked || (pw[0].length >= 8 && pw[0] === pw[1] && !!profile));
  // 최상위 묶음의 ID는 테넌트 이름이다
  const create = useStep(tr('묶음 만들기 (vault-create)'), scope.base, () => ({ kind: 'group', parent: root, id: name }));
  const lock = useSecretStep(tr('묶음 비밀번호 설정 (vault-password)'), `${scope.base}/password`, () => vaultPathOf(scope, root, name), (path) => ({ path, password: pw[0], profile }), 'password');
  useEffect(() => () => setPw(['', '']), []);
  return (
    <CreateDialog ms={[create.m, lock.m]} title={tr('묶음 만들기')} ok={tr('만들기')} review={false} valid={valid} onClose={onClose} onDone={() => (setPw(['', '']), onDone())} steps={locked ? [create.step, lock.step] : [create.step]} summary={[]}>
      <Field label={tr('이름')} error={nameErr}>
        <input className="mono" value={name} onChange={(e) => setName(e.target.value.trim())} placeholder="payment-cred" />
      </Field>
      <label className="row small" style={{ alignItems: 'flex-start', flexWrap: 'nowrap' }}>
        <input type="checkbox" checked={locked} onChange={(e) => setLocked(e.target.checked)} />
        <span>
          
          {tr('비밀번호로 보호')}
          <span className="muted" style={{ display: 'block' }}>{tr('보호된 묶음의 비밀값을 앱이 쓸 때, 권한 있는 사람이 이 비밀번호를 넣어 승인합니다')}</span>
        </span>
      </label>
      {locked && (
        <div className="g2">
          <Field label={tr('묶음 비밀번호')} hint={tr('보호 입력 · 웹에 남지 않음 · 8자 이상')}>
            <input type="password" autoComplete="new-password" value={pw[0]} onChange={(e) => setPw([e.target.value, pw[1]])} />
          </Field>
          <Field label={tr('확인')} error={pwErr}>
            <input type="password" autoComplete="new-password" value={pw[1]} onChange={(e) => setPw([pw[0], e.target.value])} />
          </Field>
        </div>
      )}
      {locked && (
        <Field label={tr('검증값 보관 방식 (profile)')} hint={tr('비밀번호 검증값을 둘 쓰기 프로필 · 예: auth')}>
          <input className="mono" value={profile} onChange={(e) => setProfile(e.target.value.trim())} />
        </Field>
      )}
    </CreateDialog>
  );
}

/** 묶음 비밀번호 정하기·바꾸기(vault-password). 비밀번호는 입력 칸에만 있고 닫으면 지운다 */
export function VaultPasswordDialog({ scope, group, onClose, onDone }: { scope: VaultScope; group: SecretView; onClose: () => void; onDone: () => void }) {
  const [pw, setPw] = useState(['', '']);
  const pwErr = pw[1] && pw[0] !== pw[1] ? tr('비밀번호가 다릅니다') : undefined;
  // 처음 정할 때만 검증값을 둘 보관 방식이 필요하다. 그 뒤로는 묶음이 가진 것을 쓴다.
  const [profile, setProfile] = useState('');
  const first = !group.protected;
  const valid = pw[0].length >= 8 && pw[0] === pw[1] && (!first || !!profile);
  const path = group.path;
  const lock = useSecretStep(tr('묶음 비밀번호 설정 (vault-password)'), `${scope.base}/password`, async () => path, (p) => ({ path: p, password: pw[0], ...(first ? { profile } : {}) }), 'password');
  useEffect(() => () => setPw(['', '']), []);
  return (
    <CreateDialog ms={[lock.m]} title={tr('{id} 비밀번호 {v}', { id: group.id, v: group.protected ? tr('바꾸기') : tr('정하기') })} ok={group.protected ? tr('바꾸기') : tr('정하기')} review={false} valid={valid} onClose={onClose} onDone={() => (setPw(['', '']), onDone())} steps={[lock.step]} summary={[]}>
      <span className="small muted">
        {group.protected ? tr('바꾸면 앞으로의 승인은 새 비밀번호로 합니다. 이미 받은 승인은 그대로입니다.') : tr('정하면 이 묶음은 보호됩니다. 앱이 그 아래 비밀값을 쓰려면 권한 있는 사람이 이 비밀번호로 승인합니다.')}
      </span>
      <div className="g2">
        <Field label={tr('새 비밀번호')} hint={tr('보호 입력 · 웹에 남지 않음 · 8자 이상')}>
          <input type="password" autoComplete="new-password" value={pw[0]} onChange={(e) => setPw([e.target.value, pw[1]])} />
        </Field>
        <Field label={tr('확인')} error={pwErr}>
          <input type="password" autoComplete="new-password" value={pw[1]} onChange={(e) => setPw([pw[0], e.target.value])} />
        </Field>
      </div>
      {first && (
        <Field label={tr('검증값 보관 방식 (profile)')} hint={tr('비밀번호 검증값을 둘 쓰기 프로필 · 예: auth · 처음 정할 때만')}>
          <input className="mono" value={profile} onChange={(e) => setProfile(e.target.value.trim())} />
        </Field>
      )}
    </CreateDialog>
  );
}

export function VaultSecretDialog({ scope, items, group, onClose, onDone }: { scope: VaultScope; items: SecretView[]; group?: string; onClose: () => void; onDone: () => void }) {
  const root = scope.root;
  const groups = groupsOf(items).filter((g) => g.status === 'active');
  const [name, setName] = useState('');
  // 부모 묶음 ID. 최상위는 테넌트 이름
  const [parent, setParent] = useState(group ?? root);
  const [keysText, setKeysText] = useState('value');
  const [values, setValues] = useState<Record<string, [string, string]>>({});
  const [profile, setProfile] = useState('');
  const [object, setObject] = useState('');
  const keys = [...new Set(keysText.split(',').map((k) => k.trim()).filter(Boolean))];
  const keysErr = !keys.length ? tr('키 이름을 하나 이상') : keys.length > 64 ? tr('64개까지') : keys.find((k) => !/^[A-Za-z0-9_.-]+$/.test(k)) ? tr('영문·숫자·_ . -만') : undefined;
  const nameErr = nameProblem(name, items.filter((v) => v.parent === parent).map((v) => v.id), tr('항목'));
  const mismatch = keys.filter((k) => (values[k]?.[0] ?? '') !== (values[k]?.[1] ?? ''));
  const filled = keys.every((k) => values[k]?.[0]);
  const valid = !!name && !nameErr && !keysErr && filled && !mismatch.length;
  const create = useStep(tr('비밀값 만들기 (vault-create)'), scope.base, () => ({ kind: 'secret', parent, id: name, keys, ...(profile ? { profile } : {}), ...(object ? { object } : {}) }));
  const write = useSecretStep(tr('값 넣기 (vault-value)'), `${scope.base}/value`, () => vaultPathOf(scope, parent, name), (path) => ({ path, values: Object.fromEntries(keys.map((k) => [k, values[k][0]])), keys }), 'values');
  // 닫으면 입력한 값을 메모리에서도 지운다.
  useEffect(() => () => setValues({}), []);
  return (
    <CreateDialog ms={[create.m, write.m]} title={tr('비밀값 만들기')} ok={tr('만들기')} review={false} valid={valid} onClose={onClose} onDone={() => (setValues({}), onDone())} steps={[create.step, write.step]} summary={[]}>
      <Field label={tr('이름')} error={nameErr}>
        <input className="mono" value={name} onChange={(e) => setName(e.target.value.trim())} placeholder="stripe-key" />
      </Field>
      <Field label={tr('묶음')}>
        <select value={parent} onChange={(e) => setParent(e.target.value)}>
          <option value={root}>{tr('묶음 없음')}</option>
          {groups.map((g) => (
            <option key={g.id} value={g.id}>
              {g.id}
            </option>
          ))}
        </select>
      </Field>
      <Field label={tr('키 이름')} error={keysErr} hint={tr('여러 키면 쉼표로 · 1~64개')}>
        <input className="mono" value={keysText} onChange={(e) => setKeysText(e.target.value)} />
      </Field>
      {keys.slice(0, 8).map((k) => (
        <div key={k} className="g2">
          <Field label={keys.length > 1 ? tr('값 · {k}', { k: k }) : tr('값')} hint={tr('보호 입력(SecretInput) · 웹에 남지 않음')}>
            <input type="password" autoComplete="new-password" value={values[k]?.[0] ?? ''} onChange={(e) => setValues((v) => ({ ...v, [k]: [e.target.value, v[k]?.[1] ?? ''] }))} />
          </Field>
          <Field label={tr('확인')} error={values[k]?.[1] && mismatch.includes(k) ? tr('값이 다릅니다') : undefined}>
            <input type="password" autoComplete="new-password" value={values[k]?.[1] ?? ''} onChange={(e) => setValues((v) => ({ ...v, [k]: [v[k]?.[0] ?? '', e.target.value] }))} />
          </Field>
        </div>
      ))}
      {keys.length > 8 && <span className="small muted">{tr('키가 8개보다 많으면 나머지 값은 만든 뒤 ‘새 값 쓰기’로 넣습니다.')}</span>}
      <details>
        <summary className="small linkish">{tr('고급 · 보관 방식 · 대상')}</summary>
        <div className="g2" style={{ marginTop: 8 }}>
          <Field label={tr('보관 방식 (profile)')} hint={tr('비우면 테넌트 기본')}>
            <input className="mono" value={profile} onChange={(e) => setProfile(e.target.value.trim())} />
          </Field>
          <Field label={tr('대상 (object)')} hint={tr('외부 보관소의 객체 이름')}>
            <input className="mono" value={object} onChange={(e) => setObject(e.target.value.trim())} />
          </Field>
        </div>
      </details>
    </CreateDialog>
  );
}
