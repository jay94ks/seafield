// SPDX-License-Identifier: Apache-2.0

// 이미지 관리 › 내장 저장소 탭 (UI-80, 캔버스 Registry · RegistryIx). 인그레스는 트리의 registry/forward:v1 자리라 인그레스 › 경로에서 만든다(#1178).
// 계약: docs/reference/web-api.md "내장 저장소 (UI-80)". 정의 검사·데이터 저장소 확인·노드 권한은 sfcd 몫이다.
// 켜짐(enabled)과 서비스 중(status=serving)은 다르다: 서비스 중은 노드 보고이지 외부 TLS 접속 검사가 아니다.
import { useEffect, useMemo, useRef, useState } from 'react';
import { ApiError, api, noEndpoint } from '../api/client';
import { clusterRegistryPath, dashboard, imageTrust, imageTrustPath, registries, registryPath, registrySourcesPath, volumes as fetchVolumes } from '../api/endpoints';
import type { RegistryStatus } from '../api/dto';
import type { RegistryView } from '../api/types';
import { Link } from 'react-router-dom';
import { useSession, useTenantRole } from '../auth/session';
import { Badge, Card, Field, HelpBox, KV, type Tone } from '../components/ui';
import { Load } from '../components/states';
import { Refresh } from '../components/Refresh';
import { Dialog } from '../components/Dialog';
import { DiffView } from '../components/Code';
import { MutationError, OpPanel, useMutation } from '../components/OpPanel';
import { useToast } from '../components/Toast';
import { fmtBytes, until } from '../lib/format';
import { eulReul } from '../lib/josa';
import { usePoll } from '../lib/usePoll';
import { dashboardLive, registriesLive, tenantRecordLive, volumesLive } from '../lib/liveTopics';
import { ChangeWhereBox, registryPlace } from './IngressTree';
import { Pick } from '../components/Selector';
import { NODE_KIND, nodeItems, useNodeItems } from '../lib/pickSources';
import { tr } from '../i18n';

const NEED = tr('이 테넌트의 관리 권한이 필요합니다');
/** tenant ''는 클러스터 내장 저장소(/cluster/registries, #1146) */
const regPath = (tenant: string, id: string) => (tenant ? registryPath(tenant, id) : clusterRegistryPath(id));
const GiB = 1 << 30;

export const STATUS: Record<RegistryStatus, [string, Tone]> = {
  serving: [tr('서비스 중'), 'ok'],
  pending: [tr('시작 대기'), 'pr'],
  draining: [tr('비우는 중'), 'wa'],
  stopping: [tr('멈추는 중'), 'wa'],
  stopped: [tr('정지'), 'un'],
  deleted: [tr('삭제됨'), 'un'],
};

const ERR: Record<string, string> = {
  deleted: tr('지운 저장소 ID입니다. 다른 ID를 쓰세요.'),
  'not-stopped': tr('멈춘 뒤에만 지울 수 있습니다. 먼저 정지하세요.'),
};
const Err = ({ e }: { e: unknown }) => {
  if (e === undefined) return null;
  if (e instanceof ApiError && ERR[e.code]) return <div className="note wa small">{ERR[e.code]}</div>;
  return <MutationError error={e} />;
};

/** 저장소 주소(authority)를 쓰는 지금의 이미지 사용 수. 신뢰 출처 끝점이 없으면 undefined */
function useRegistryUses(tenant: string) {
  const q = usePoll((s) => imageTrust(tenant, s).catch((e) => (noEndpoint(e) ? undefined : Promise.reject(e))), [tenant], 0, tenantRecordLive(tenant));
  return (endpoint: string) => {
    if (!q.data) return undefined;
    const apps = new Set(q.data.uses.filter((u) => u.image.startsWith(`${endpoint}/`)).map((u) => u.app ?? tr('단독 {standalone}', { standalone: u.standalone })));
    return [...apps];
  };
}

export function RegistryTab() {
  const { tenant, canDeploy, isAdmin } = useTenantRole();
  const q = usePoll((s) => registries(tenant, s), [tenant], 0, registriesLive(tenant));
  const usesOf = useRegistryUses(tenant);
  const [sel, setSel] = useState<string>();
  const [cred, setCred] = useState<string>();
  const [dlg, setDlg] = useState<{ kind: 'create' } | { kind: 'stop' | 'delete' | 'start'; r: RegistryView } | { kind: 'source'; r: RegistryView }>();
  const refresh = () => void q.refresh();
  return (
    <>
      <HelpBox terms={tr('이미지 저장소 (Registry) · 접속 주소 (endpoint) · 받기/올리기 (pull/push)')}>
        <b>{tr('이 화면은')}</b>  {tr('앱 이미지를 올려 두고 받아 가는 이 테넌트(')}{tenant}{tr(')의 이미지 저장소를 관리합니다. 이미지 저장소는 테넌트마다 따로 있어서, 위에서 테넌트를 바꾸면 그 테넌트의 저장소만 보입니다. 다른 테넌트의 앱은 이 저장소의 이미지를 받을 수 없습니다.')}
      </HelpBox>
      <Card
        title={tr('내장 저장소')}
        actions={
          <>
            <Refresh q={q} />
            <button type="button" className="btn primary" disabled={!canDeploy} title={canDeploy ? undefined : NEED} onClick={() => setDlg({ kind: 'create' })}>
              
              {tr('이미지 저장소 만들기')}
            </button>
          </>
        }
      >
        <Load q={q} what={tr('저장소 목록을 읽지 못했습니다')}>
          {(p) => {
            const rows = p.items;
            // 클러스터 저장소 줄은 켜고 끄기만 한다(설정·접속 정보는 시스템 관리자의 클러스터 › 이미지)
            const own = rows.filter((r) => !r.cluster);
            const cur = own.find((r) => r.id === sel) ?? own.find((r) => !r.deleted);
            return (
              <>
                <div className="table-wrap">
                  <table className="tbl">
                    <thead>
                      <tr>
                        <th>ID</th>
                        <th>{tr('접속 주소')}</th>
                        <th>{tr('노드')}</th>
                        <th>{tr('목표')}</th>
                        <th>{tr('관측')}</th>
                        <th aria-label={tr('작업')} />
                      </tr>
                    </thead>
                    <tbody>
                      {rows.map((r) => {
                        const st = r.status ? STATUS[r.status] : undefined;
                        const stopped = r.status === 'stopped';
                        return (
                          <tr key={`${r.cluster ? 'c' : 't'}/${r.id}`} className={cur?.id === r.id && !r.cluster ? 'sel' : undefined} style={cur?.id === r.id && !r.cluster ? { background: 'var(--accent-bg)' } : undefined} onClick={() => !r.deleted && !r.cluster && setSel(r.id)}>
                            <td>
                              <b>{r.id}</b>
                              {r.cluster && (
                                <>
                                  {' '}
                                  <Badge tone="pr">{tr('클러스터')}</Badge>
                                </>
                              )}
                              {r.name && r.name !== r.id && <div className="small muted">{r.name}</div>}
                            </td>
                            <td className="mono small">{r.endpoint}</td>
                            <td>{r.node ?? '—'}</td>
                            <td>{r.enabled === undefined ? '—' : r.enabled ? <Badge tone="ok">{tr('켜짐')}</Badge> : <Badge tone="un">{tr('꺼짐')}</Badge>}</td>
                            <td>{st ? <Badge tone={st[1]}>{st[0]}</Badge> : <Badge tone={r.active ? 'ok' : 'un'}>{r.active ? tr('사용 중') : tr('꺼짐')}</Badge>}</td>
                            <td className="row" style={{ gap: 6, justifyContent: 'flex-end' }} onClick={(e) => e.stopPropagation()}>
                              {r.cluster ? (
                                <label className="row nowrap small" style={{ gap: 6 }} title={isAdmin ? undefined : tr('테넌트 관리자만 바꿉니다')}>
                                  <span className="muted">{tr('이 테넌트에서')}</span>
                                  <button type="button" role="switch" aria-checked={!r.disabled} aria-label={tr('{id} 이 테넌트에서 쓰기', { id: r.id })} className="swb" disabled={!isAdmin} onClick={() => setDlg({ kind: 'source', r })}>
                                    <span className={`sw${r.disabled ? '' : ' y'}`} />
                                  </button>
                                </label>
                              ) : r.deleted ? null : r.enabled ? (
                                <button type="button" className="btn sm" disabled={!canDeploy} title={canDeploy ? undefined : NEED} onClick={() => setDlg({ kind: 'stop', r })}>
                                  
                                  {tr('정지')}
                                </button>
                              ) : (
                                <button type="button" className="btn sm" disabled={!canDeploy} title={canDeploy ? undefined : NEED} onClick={() => setDlg({ kind: 'start', r })}>
                                  
                                  {tr('시작')}
                                </button>
                              )}
                              {!r.cluster && !r.deleted && !r.enabled && (
                                <button type="button" className="btn sm danger" disabled={!canDeploy || !stopped} title={!canDeploy ? NEED : !stopped ? tr('완전히 멈춘 뒤에 지울 수 있습니다') : undefined} onClick={() => setDlg({ kind: 'delete', r })}>
                                  
                                  {tr('삭제')}
                                </button>
                              )}
                              {!r.cluster && !r.deleted && (
                                <button type="button" className="btn sm" disabled={!r.enabled} title={r.enabled ? undefined : tr('켜진 저장소에서만 발급합니다')} onClick={() => (setSel(r.id), setCred(r.id))}>
                                  
                                  {tr('자격 발급')}
                                </button>
                              )}
                            </td>
                          </tr>
                        );
                      })}
                      {!rows.length && (
                        <tr>
                          <td colSpan={6} className="muted">
                            
                            {tr('이 테넌트에 내장 저장소가 없습니다.')}
                          </td>
                        </tr>
                      )}
                    </tbody>
                  </table>
                </div>
                <span className="small muted">{tr('서비스 중은 노드 보고 관측이며 외부 TLS 접속 성공을 뜻하지 않습니다. 삭제는 정의만 지우고 데이터 저장소 데이터는 보존합니다.')}</span>
                <div className="grid-2">
                  {cur && cur.limits && <SettingsCard key={cur.id} tenant={tenant} r={cur} canDeploy={canDeploy} onDone={refresh} />}
                  {cur && !cur.deleted && <CredentialCard key={`cred/${cur.id}`} tenant={tenant} r={cur} focus={cred === cur.id} />}
                </div>
                {cur && !cur.deleted && (
                  <ChangeWhereBox
                    to={`/t/${encodeURIComponent(tenant)}/ingress?find=${encodeURIComponent(registryPlace(cur.endpoint)?.address.split(':')[0] ?? cur.endpoint)}`}
                    text={tr('클러스터 밖의 docker login · push · pull은 인그레스 트리의 저장소 자리(registry/forward:v1)로 들어옵니다. 자리는 테넌트 › 인그레스 › 경로의 ‘＋ 저장소 자리…’에서 만들고 켜고 끕니다.')}
                  />
                )}
              </>
            );
          }}
        </Load>
      </Card>
      {dlg?.kind === 'create' && <CreateDialog tenant={tenant} taken={(q.data?.items ?? []).map((r) => r.id)} onClose={() => setDlg(undefined)} onDone={refresh} />}
      {dlg?.kind === 'source' && <SourceDialog tenant={tenant} r={dlg.r} expected={q.data?.sourcesRevision ?? 0} apps={usesOf(dlg.r.endpoint)} onClose={() => setDlg(undefined)} onDone={refresh} />}
      {dlg && dlg.kind !== 'create' && dlg.kind !== 'source' && <ActDialog tenant={tenant} r={dlg.r} act={dlg.kind} apps={usesOf(dlg.r.endpoint)} onClose={() => setDlg(undefined)} onDone={refresh} />}
    </>
  );
}

// ── 클러스터 저장소 켜고 끄기 (테넌트 관리자, 캔버스 v13 ClusterRegistries) ──────────────────────────────

function SourceDialog({ tenant, r, expected, apps, onClose, onDone }: { tenant: string; r: RegistryView; expected: number; apps?: string[]; onClose: () => void; onDone: () => void }) {
  const m = useMutation();
  const toast = useToast();
  const off = !r.disabled;
  const send = async () => {
    if (m.op || m.error) m.reset();
    const o = await m.run(registrySourcesPath(tenant), { [off ? 'disable' : 'enable']: [`builtin/${r.id}`], expected }, 'PATCH');
    if (o?.state === 'applied') (onDone(), toast(off ? tr('{id}을(를) 이 테넌트에서 껐습니다.', { id: r.id }) : tr('{id}을(를) 이 테넌트에서 켰습니다.', { id: r.id })), onClose());
  };
  return (
    <Dialog
      title={off ? tr('{id}을(를) 끌까요? (테넌트 {tenant})', { id: r.id, tenant }) : tr('{id}을(를) 켤까요? (테넌트 {tenant})', { id: r.id, tenant })}
      danger={off}
      width={420}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose}>
            {tr('취소')}</button>
          <button type="button" className={off ? 'btn danger solid' : 'btn primary'} disabled={m.busy} onClick={() => void send()}>
            {m.busy ? tr('보내는 중…') : off ? tr('끄기') : tr('켜기')}
          </button>
        </>
      }
    >
      <div className="col" style={{ gap: 12 }}>
        {off ? (
          <div>
            {apps === undefined
              ? tr('이 저장소 이미지를 쓰는 앱이 다음 배포부터 이미지를 찾지 못합니다. 지금 도는 컨테이너는 그대로입니다.')
              : apps.length
                ? tr('이 저장소 이미지를 쓰는 앱 {n}개({list})가 다음 배포부터 이미지를 찾지 못합니다. 지금 도는 컨테이너는 그대로입니다.', { n: apps.length, list: apps.slice(0, 3).join(', ') + (apps.length > 3 ? tr(' 등') : '') })
                : tr('지금 이 저장소 이미지를 쓰는 앱은 없습니다. 끄면 이 테넌트에서 이 저장소 이미지를 받지 않습니다.')}
          </div>
        ) : (
          <div>{tr('다시 켜면 이 테넌트의 앱이 이 클러스터 저장소의 이미지를 받을 수 있습니다.')}</div>
        )}
        <Err e={m.error} />
        {m.op && m.op.state !== 'applied' && <OpPanel op={m.op} onChange={(o) => (m.setOp(o), o.state === 'applied' && (onDone(), onClose()))} />}
      </div>
    </Dialog>
  );
}

// ── 설정 (변경 검토 → 적용) ──────────────────────────────

/** 노드가 보고한 보관함 인증서 ID. 시스템 관리자에게만 상세로 가는 링크 */
export function RegistryCert({ id }: { id?: string }) {
  const admin = !!useSession().user.systemAdmin;
  if (!id) return <span className="muted small">{tr('아직 보고 없음')}</span>;
  const short = id.slice(0, 12);
  return admin ? (
    <Link className="mono" to={`/system/domains/certs/${id}`} title={id}>
      {short}
    </Link>
  ) : (
    <span className="mono" title={id}>
      {short}
    </span>
  );
}

interface Form {
  endpoint: string;
  address: string;
  node: string;
  quotaGiB: string;
  maxRequests: string;
}
const formOf = (r: RegistryView): Form => ({
  endpoint: r.endpoint,
  address: r.address ?? '',
  node: r.node ?? '',
  quotaGiB: r.limits ? String(+(r.limits.blobs.totalBytes / GiB).toFixed(2)) : '',
  maxRequests: r.limits ? String(r.limits.maxRequests) : '',
});
const FORM_LABEL: Record<keyof Form, string> = { endpoint: 'authority', address: 'address', node: 'node', quotaGiB: 'quota', maxRequests: 'max_requests' };
const shown = (k: keyof Form, v: string) => (k === 'quotaGiB' ? `${v}GiB` : v);

/** authority(host[:port])의 포트. 없으면 443 */
export const authorityPort = (a: string) => {
  const m = /:(\d+)$/.exec(a.trim());
  return m ? m[1] : '443';
};
/** 바뀐 칸만 PUT 본문으로. limits는 읽은 값을 고쳐 통째로 보낸다 */
export function registryChanges(r: RegistryView, f: Form): Record<string, unknown> {
  const o = formOf(r);
  const body: Record<string, unknown> = {};
  if (f.endpoint.trim() !== o.endpoint) body.authority = f.endpoint.trim();
  if (f.address.trim() !== o.address) body.address = f.address.trim();
  if (f.node !== o.node) body.node = f.node;
  if (r.limits && (f.quotaGiB !== o.quotaGiB || f.maxRequests !== o.maxRequests)) {
    const total = Math.round(Number(f.quotaGiB) * GiB);
    body.limits = { ...r.limits, blobs: { ...r.limits.blobs, totalBytes: total, blobBytes: Math.min(r.limits.blobs.blobBytes, total) }, maxRequests: Number(f.maxRequests) };
  }
  return body;
}

export function SettingsCard({ tenant, r, canDeploy, onDone }: { tenant: string; r: RegistryView; canDeploy: boolean; onDone: () => void }) {
  const [f, setF] = useState<Form>(() => formOf(r));
  const nodes = useNodeItems(tenant, { needReady: true, keep: r.node });
  const [review, setReview] = useState(false);
  // 적용 뒤(revision이 바뀌면) 칸을 새로 읽은 값으로 맞춘다. 검토 창은 닫지 않는다
  const rev = r.revision;
  useEffect(() => setF(formOf(r)), [rev]); // eslint-disable-line react-hooks/exhaustive-deps
  const set = (k: keyof Form) => (e: { target: { value: string } }) => setF((x) => ({ ...x, [k]: e.target.value }));
  const o = formOf(r);
  const dirty = (Object.keys(f) as (keyof Form)[]).filter((k) => f[k].trim() !== o[k]);
  const portBad = authorityPort(f.endpoint) !== (/:(\d+)$/.exec(f.address.trim())?.[1] ?? '');
  const numBad = !(Number(f.quotaGiB) > 0) || !(Number.isInteger(Number(f.maxRequests)) && Number(f.maxRequests) > 0);
  const off = !canDeploy || r.deleted;
  return (
    <Card title={tr('{id} 설정', { id: r.id })}>
      <div className="grid" style={{ gridTemplateColumns: 'repeat(auto-fit, minmax(220px, 1fr))', gap: 12 }}>
        <Field label={tr('접속 주소')} hint={tr('TLS 이름 host[:포트]')}>
          <input className="mono" value={f.endpoint} onChange={set('endpoint')} disabled={off} spellCheck={false} />
        </Field>
        <Field label={tr('받는 주소')} hint={tr('노드에서 듣는 IP:포트')} error={portBad ? tr('접속 주소의 포트와 같아야 합니다') : undefined}>
          <input className="mono" value={f.address} onChange={set('address')} disabled={off} spellCheck={false} />
        </Field>
        <Field label={tr('TLS 인증서')} hint={tr('접속 주소의 호스트로 인증서 보관함에서 찾습니다')}>
          <RegistryCert id={r.certificateID} />
        </Field>
        <Field label={tr('저장 데이터 저장소')} hint={tr('만든 뒤에는 바꿀 수 없습니다')}>
          <select value={r.volume ?? ''} disabled>
            <option>{r.volume ?? '—'}  {tr('(보존 고정)')}</option>
          </select>
        </Field>
        <Field label={tr('노드')} group>
          <Pick kind={NODE_KIND} items={nodes.items} loading={nodes.loading} value={f.node} onChange={(v) => setF((x) => ({ ...x, node: v }))} disabled={off} where={tr('{id} 설정 › 노드', { id: r.id })} />
        </Field>
        <Field label={tr('저장 상한 (GiB)')} hint={r.limits ? tr('지금 {fmtBytes}', { fmtBytes: fmtBytes(r.limits.blobs.totalBytes) }) : undefined}>
          <input type="number" min={1} value={f.quotaGiB} onChange={set('quotaGiB')} disabled={off} />
        </Field>
        <Field label={tr('동시 요청 상한')}>
          <input type="number" min={1} value={f.maxRequests} onChange={set('maxRequests')} disabled={off} />
        </Field>
      </div>
      <div className="row" style={{ justifyContent: 'flex-end', gap: 8 }}>
        {dirty.length > 0 && (
          <button type="button" className="btn" onClick={() => setF(o)}>
            
            {tr('되돌리기')}
          </button>
        )}
        <button type="button" className="btn primary" disabled={off || !dirty.length || portBad || numBad} title={!canDeploy ? NEED : undefined} onClick={() => setReview(true)}>
          
          {tr('변경 검토')}
        </button>
      </div>
      {review && (
        <SettingsReview
          tenant={tenant}
          r={r}
          lines={dirty.flatMap((k) => [
            { op: '-' as const, text: `${FORM_LABEL[k]}: ${shown(k, o[k]) || '—'}` },
            { op: '+' as const, text: `${FORM_LABEL[k]}: ${shown(k, f[k].trim())}` },
          ])}
          body={registryChanges(r, f)}
          onClose={() => setReview(false)}
          onDone={onDone}
        />
      )}
    </Card>
  );
}

function SettingsReview({ tenant, r, lines, body, onClose, onDone }: { tenant: string; r: RegistryView; lines: { op: '+' | '-'; text: string }[]; body: Record<string, unknown>; onClose: () => void; onDone: () => void }) {
  const m = useMutation();
  // 검토 창을 연 순간의 revision을 expected로 고정한다
  const [sent] = useState(() => ({ ...body, expected: r.revision }));
  const [diff] = useState(lines);
  const send = async () => {
    if (m.op || m.error) m.reset();
    const o = await m.run(regPath(tenant, r.id), sent, 'PUT');
    if (o?.state === 'applied') onDone();
  };
  const finished = m.op?.state === 'applied';
  return (
    <Dialog
      title={tr('{id} 설정 변경', { id: r.id })}
      onClose={onClose}
      footer={
        finished ? (
          <button type="button" className="btn primary" onClick={onClose}>
            
            {tr('닫기')}
          </button>
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              
              {tr('취소')}
            </button>
            <button type="button" className="btn primary" disabled={m.busy} onClick={() => void send()}>
              {m.busy ? tr('보내는 중…') : tr('적용')}
            </button>
          </>
        )
      }
    >
      <div className="col" style={{ gap: 12 }}>
        <DiffView lines={diff} />
        {r.enabled && <span className="small muted">{tr('저장소가 잠깐 다시 시작됩니다.')}</span>}
        <Err e={m.error} />
        {m.op && <OpPanel op={m.op} onChange={(o) => (m.setOp(o), o.state === 'applied' && onDone())} />}
      </div>
    </Dialog>
  );
}

// ── 정지 · 시작 · 삭제 ──────────────────────────────

export function ActDialog({ tenant, r, act, apps, onClose, onDone }: { tenant: string; r: RegistryView; act: 'stop' | 'start' | 'delete'; apps?: string[]; onClose: () => void; onDone: () => void }) {
  const m = useMutation();
  const toast = useToast();
  const [typed, setTyped] = useState('');
  const need = act === 'start' ? undefined : r.id;
  const send = async () => {
    if (m.op || m.error) m.reset();
    const o = await m.run(`${regPath(tenant, r.id)}/${act}`, { expected: r.revision });
    if (o?.state === 'applied') {
      onDone();
      if (act === 'start') (toast(tr('{id} 시작을 요청했습니다. 서비스 중이 되면 상태가 바뀝니다.', { id: r.id })), onClose());
    }
  };
  const finished = m.op?.state === 'applied';
  const title = act === 'stop' ? tr('{id}{eulReul} 정지할까요?', { id: r.id, eulReul: eulReul(r.id) }) : act === 'delete' ? tr('{id}{eulReul} 삭제할까요?', { id: r.id, eulReul: eulReul(r.id) }) : tr('{id}{eulReul} 시작할까요?', { id: r.id, eulReul: eulReul(r.id) });
  return (
    <Dialog
      title={title}
      danger={act !== 'start'}
      width={act === 'start' ? 420 : 560}
      onClose={onClose}
      footer={
        finished ? (
          <button type="button" className="btn primary" onClick={onClose}>
            
            {tr('닫기')}
          </button>
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              
              {tr('취소')}
            </button>
            <button type="button" className={act === 'start' ? 'btn primary' : 'btn danger solid'} disabled={m.busy || (!!need && typed !== need)} onClick={() => void send()}>
              {m.busy ? tr('보내는 중…') : act === 'stop' ? tr('정지') : act === 'delete' ? tr('삭제') : tr('시작')}
            </button>
          </>
        )
      }
    >
      <div className="col" style={{ gap: 12 }}>
        {act === 'stop' && (
          <div>
            
            {tr('정지하는 동안 이 저장소에서 이미지를 받을 수 없습니다. 이미 받아 둔 이미지로 도는 컨테이너는 그대로지만 재시작·이동·배포는 실패합니다.')}
            {apps ? tr(' 쓰는 앱 {length}개{v}.', { length: apps.length, v: apps.length ? ` (${apps.slice(0, 3).join(', ')}${apps.length > 3 ? tr(' 등') : ''})` : '' }) : ''}
          </div>
        )}
        {act === 'delete' && <div>{tr('저장소 정의만 지웁니다. 데이터 저장소')} {r.volume ?? '—'}{tr('는 남고, 데이터 저장소 화면에서 따로 지울 수 있습니다. 지운 ID는 다시 쓸 수 없습니다.')}</div>}
        {act === 'start' && <div>{r.node ?? tr('노드')}{tr('에서 저장소를 다시 켭니다. 노드가 보고하면 서비스 중으로 바뀝니다.')}</div>}
        {need && (
          <Field
            label={
              <>
                
                {tr('확인하려면')} <b className="mono">{need}</b>
                {eulReul(need)}  {tr('입력하세요')}
              </>
            }
          >
            <input className="mono" value={typed} onChange={(e) => setTyped(e.target.value)} disabled={finished} autoComplete="off" spellCheck={false} />
          </Field>
        )}
        <Err e={m.error} />
        {m.op && <OpPanel op={m.op} onChange={(o) => (m.setOp(o), o.state === 'applied' && onDone())} />}
      </div>
    </Dialog>
  );
}

// ── 만들기 ──────────────────────────────

const ID_RE = /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/;
const AUTH_RE = /^[a-z0-9.-]+(:\d{1,5})?$/;

function CreateDialog({ tenant, taken: live, onClose, onDone }: { tenant: string; taken: string[]; onClose: () => void; onDone: () => void }) {
  const [taken] = useState(live);
  const vols = usePoll((s) => fetchVolumes(tenant, s), [tenant], 0, volumesLive(tenant));
  const nodes = usePoll((s) => dashboard(tenant, s), [tenant], 0, dashboardLive);
  // 보존 고정 데이터 저장소만 저장소를 담을 수 있다(sfcd가 최종 판단)
  const candidates = useMemo(() => (vols.data?.items ?? []).filter((v) => v.kind === 'fixed' && v.retain && !v.app), [vols.data]);
  const [id, setId] = useState('');
  const [endpoint, setEndpoint] = useState('');
  const [volume, setVolume] = useState('');
  const [node, setNode] = useState('');
  const [trust, setTrust] = useState(true);
  const m = useMutation();
  const t = useMutation();
  const [trustErr, setTrustErr] = useState<unknown>();
  const vol = candidates.find((v) => v.name === volume);
  const idBad = id !== '' && (!ID_RE.test(id) || taken.includes(id));
  const epBad = endpoint !== '' && !AUTH_RE.test(endpoint.trim());
  const ok = ID_RE.test(id) && !taken.includes(id) && AUTH_RE.test(endpoint.trim()) && !!vol;
  // 내장 저장소는 테넌트 전용이라 그 저장소 전부(**)를 믿는다(sfcd는 경로 ** 또는 정확한 경로만 받는다)
  const rule = { registry: endpoint.trim(), repository: '**' };
  const addTrust = async () => {
    setTrustErr(undefined);
    try {
      const cur = await imageTrust(tenant);
      if (cur.rules.some((x) => x.registry === rule.registry && x.repository === rule.repository)) return;
      if (t.op || t.error) t.reset();
      await t.run(imageTrustPath(tenant), { add: [rule], expected: cur.revision }, 'PATCH');
    } catch (e) {
      setTrustErr(e);
    }
  };
  const send = async () => {
    if (m.op || m.error) m.reset();
    const body: Record<string, unknown> = { authority: endpoint.trim(), volume };
    if (node && node !== vol?.node) body.node = node;
    const o = await m.run(regPath(tenant, id), body, 'PUT');
    if (o?.state === 'applied') await applied();
  };
  // 적용은 send의 응답과 OpPanel 갱신 두 곳에서 올 수 있다. 한 번만 처리한다
  const done = useRef(false);
  const applied = async () => {
    if (done.current) return;
    done.current = true;
    onDone();
    if (trust) await addTrust();
  };
  const finished = m.op?.state === 'applied';
  return (
    <Dialog
      title={tr('이미지 저장소 만들기')}
      onClose={onClose}
      footer={
        finished ? (
          <button type="button" className="btn primary" onClick={onClose}>
            
            {tr('닫기')}
          </button>
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              
              {tr('취소')}
            </button>
            <button type="button" className="btn primary" disabled={m.busy || !ok} onClick={() => void send()}>
              {m.busy ? tr('보내는 중…') : tr('만들기')}
            </button>
          </>
        )
      }
    >
      <div className="col" style={{ gap: 12 }}>
        <Field label="ID" error={idBad ? (taken.includes(id) ? tr('이미 있는 ID입니다') : tr('소문자·숫자·- , 63자 이하')) : undefined}>
          <input className="mono" value={id} onChange={(e) => setId(e.target.value)} disabled={finished} placeholder="shop-ci" spellCheck={false} autoComplete="off" />
        </Field>
        <Field label={tr('접속 주소')} hint={tr('TLS 이름 host[:포트]. 받는 주소는 0.0.0.0:같은 포트로 정해집니다')} error={epBad ? tr('소문자 host[:포트]') : undefined}>
          <input className="mono" value={endpoint} onChange={(e) => setEndpoint(e.target.value)} disabled={finished} placeholder="registry-ci.sfc:5000" spellCheck={false} autoComplete="off" />
        </Field>
        <Field label={tr('저장 데이터 저장소')} hint={tr('이 테넌트의 보존 고정 데이터 저장소. 저장소 노드는 기본으로 그 노드입니다')}>
          <select value={volume} onChange={(e) => (setVolume(e.target.value), setNode(''))} disabled={finished}>
            <option value="">{tr('고르세요')}</option>
            {candidates.map((v) => (
              <option key={v.key} value={v.name}>
                {v.name} · {v.node ?? '—'}
                {v.capacityBytes ? ` (${fmtBytes(v.capacityBytes)})` : ''}
              </option>
            ))}
          </select>
        </Field>
        {vols.data && !candidates.length && <div className="note wa small">{tr('보존 고정 데이터 저장소가 없습니다. 데이터 저장소 화면에서 먼저 만드세요.')}</div>}
        <Field label={tr('노드')} group>
          <Pick
            kind={NODE_KIND}
            items={nodeItems(nodes.data?.nodes ?? [], { needReady: true, tag: (n) => (n.id === vol?.node ? tr('데이터 저장소 노드') : undefined) })}
            loading={nodes.loading}
            value={node || vol?.node || ''}
            onChange={setNode}
            disabled={finished || !vol}
            placeholder={!vol ? tr('데이터 저장소를 먼저 고르세요') : undefined}
            where={tr('새 저장소 › 노드')}
          />
        </Field>
        <KV
          items={[
            [tr('저장 상한 · 요청 상한'), <span className="muted">{tr('기본값(저장 상한 = 데이터 저장소 용량). 만든 뒤 설정에서 바꿉니다.')}</span>],
            [tr('TLS 인증서'), <span className="muted">{tr('접속 주소의 호스트로 인증서 보관함에서 찾습니다. 그 호스트가 등록된 도메인 아래에 있어야 합니다.')}</span>],
          ]}
        />
        <label className="row small" style={{ gap: 8 }}>
          <input type="checkbox" checked={trust} onChange={(e) => setTrust(e.target.checked)} disabled={finished} />
          
          {tr('이미지 신뢰 출처에')} <code>{`${endpoint.trim() || tr('접속 주소')}/**`}</code>  {tr('추가')}
        </label>
        <Err e={m.error} />
        {m.op && <OpPanel op={m.op} onChange={(o) => (m.setOp(o), o.state === 'applied' && void applied())} />}
        {t.op && (
          <>
            <span className="small">{tr('신뢰 출처 추가')}</span>
            <OpPanel op={t.op} onChange={t.setOp} />
          </>
        )}
        {(t.error !== undefined || trustErr !== undefined) && (
          <>
            <div className="note wa small">{tr('저장소는 만들었지만 신뢰 출처를 추가하지 못했습니다. 신뢰 출처 탭에서 추가하세요.')}</div>
            <MutationError error={t.error ?? trustErr} />
          </>
        )}
      </div>
    </Dialog>
  );
}

// ── 접근 자격 발급 (UI-81) ──────────────────────────────
// op가 아니라 바로 응답한다(no-store). 토큰은 이 카드의 상태에만 두고, 닫거나 다른 저장소를 고르면 버린다.
// 저장소·로그·작업 기록·URL 어디에도 넣지 않는다.

interface Cred {
  username: string;
  token: string;
  authority: string;
  repository: string;
  access: string[];
  expiresAt: string;
}
const ACCESS: [string, string][] = [
  ['pull', tr('받기')],
  ['push', tr('올리기')],
  ['pull,push', tr('받기,올리기')],
];

export function CredentialCard({ tenant, r, focus }: { tenant: string; r: RegistryView; focus: boolean }) {
  const toast = useToast();
  const [repo, setRepo] = useState(tenant ? `${tenant}/` : '');
  const [access, setAccess] = useState('pull');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>();
  const [cred, setCred] = useState<Cred>();
  const ref = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (focus) ref.current?.scrollIntoView({ block: 'nearest', behavior: 'smooth' });
  }, [focus]);
  // 만료되면 토큰을 버린다
  useEffect(() => {
    if (!cred) return;
    const ms = Date.parse(cred.expiresAt) - Date.now();
    const t = setTimeout(() => setCred(undefined), Math.max(0, ms));
    return () => clearTimeout(t);
  }, [cred]);
  const okRepo = /^[a-z0-9]+([._-][a-z0-9]+)*(\/[a-z0-9]+([._-][a-z0-9]+)*)*$/.test(repo);
  const issue = async () => {
    setBusy(true);
    setError(undefined);
    setCred(undefined);
    try {
      setCred(await api.post<Cred>(`${regPath(tenant, r.id)}/credential`, { repository: repo, access }));
    } catch (e) {
      setError(e);
    } finally {
      setBusy(false);
    }
  };
  const login = cred ? `docker login ${cred.authority} -u ${cred.username} --password-stdin` : '';
  return (
    <Card title={tr('접근 자격 발급')} className={focus ? 'focus' : undefined}>
      <div ref={ref} className="col" style={{ gap: 12 }}>
        <span className="small muted">
          {r.id} ({r.endpoint}{tr(')에서 이미지를 받거나 올릴 짧은 자격을 발급합니다. 받기는 배포 권한, 올리기는 저장소 관리 권한이 필요합니다.')}
        </span>
        <div className="grid" style={{ gridTemplateColumns: 'repeat(2, minmax(0,1fr))', gap: 12 }}>
          <Field label={tr('이미지 이름')} error={repo && !okRepo ? tr('소문자 경로 (예: shop/web)') : undefined}>
            <input className="mono" value={repo} onChange={(e) => setRepo(e.target.value.trim())} spellCheck={false} autoComplete="off" />
          </Field>
          <Field label={tr('권한')}>
            <select value={access} onChange={(e) => setAccess(e.target.value)}>
              {ACCESS.map(([v, l]) => (
                <option key={v} value={v}>
                  {l}
                </option>
              ))}
            </select>
          </Field>
        </div>
        <button type="button" className="btn primary" style={{ width: 'fit-content' }} disabled={busy || !okRepo || !r.enabled} title={r.enabled ? undefined : tr('켜진 저장소에서만 발급합니다')} onClick={() => void issue()}>
          {busy ? tr('발급 중…') : tr('발급')}
        </button>
        {error !== undefined && (error instanceof ApiError && error.status === 403 ? <div className="note wa small">{tr('발급하지 못했습니다. 저장소가 멈췄거나 이 권한이 없습니다.')}</div> : <MutationError error={error} />)}
        {cred && (
          <div style={{ border: '1px solid #DDE1E6', borderRadius: 8, padding: 12, display: 'flex', flexDirection: 'column', gap: 8, background: 'var(--surface-2)' }}>
            <div className="row between small">
              <span>
                
                {tr('사용자 이름')} <span className="mono">{cred.username}</span> · {cred.access.join(', ')} · <span className="mono">{cred.repository}</span>
              </span>
              <span className="muted">{until(cred.expiresAt)}  {tr('만료')}</span>
            </div>
            <div className="mono break-any" style={{ fontSize: 12 }}>
              {cred.token}
            </div>
            <div className="row between">
              <span className="small" style={{ color: 'var(--wa)' }}>
                
                {tr('이 카드를 닫으면 다시 볼 수 없습니다. 저장되지 않습니다.')}
              </span>
              <span className="row" style={{ gap: 6 }}>
                <button type="button" className="btn sm" onClick={() => void navigator.clipboard?.writeText(cred.token).then(() => toast(tr('토큰을 복사했습니다. {until} 만료됩니다.', { until: until(cred.expiresAt) })))}>
                  
                  {tr('복사')}
                </button>
                <button type="button" className="btn sm" onClick={() => setCred(undefined)}>
                  
                  {tr('닫기')}
                </button>
              </span>
            </div>
            <span className="small muted">
              <code className="break-any">{login}</code>  {tr('에 토큰을 표준 입력으로 넣으세요.')}
            </span>
          </div>
        )}
      </div>
    </Card>
  );
}
