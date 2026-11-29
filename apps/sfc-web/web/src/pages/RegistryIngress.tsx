// SPDX-License-Identifier: Apache-2.0

// 이미지 관리 › 내장 저장소 › 인그레스 카드 (UI-80I, 캔버스 v298 Registry · RegistryIx).
// 저장소 authority 호스트의 모든 경로를 한 노드의 인그레스 게이트웨이에 올린다. 웹에서만 바꾸고(set-registry-ingress),
// 저장소 정의가 아니라 기록의 칸이라 바꿔도 저장소는 다시 시작하지 않는다. expected는 ingressRevision(저장소 revision과 따로).
// 계약: docs/reference/web-api/08-ui-80.md "인그레스 맵핑". 거절 판단은 sfcd가 한다.
import { useEffect, useState } from 'react';
import { ApiError } from '../api/client';
import { registryIngress, registryPath } from '../api/endpoints';
import type { DRouteLimits } from '../api/dto';
import type { RegistryView } from '../api/types';
import { Badge, Card, Field, Segmented } from '../components/ui';
import { Dialog } from '../components/Dialog';
import { DiffView } from '../components/Code';
import { casFailed, MutationError, OpPanel, useMutation } from '../components/OpPanel';
import { registriesLive } from '../lib/liveTopics';
import { usePoll } from '../lib/usePoll';
import { fmtTime } from '../lib/format';
import { authorityParts, emptyForm, formOf, LIMIT_KEYS, LIMIT_TEXT, limitText, readForm, ROUTE_MAX, sameLimits, type LimitForm, type LimitKey } from '../lib/registryIngress';

type Gateway = 'external' | 'local';
const NEED = '바꾸려면 이 저장소의 관리 권한이 필요합니다';

/** sfcd가 거절·보고하는 코드 → 문구(캔버스 RegistryIx '받지 않는 설정') */
export function ingressCodeText(code: string, x: { node?: string; gateway?: string; port?: number; address?: string; host?: string } = {}): string {
  switch (code) {
    case 'REGISTRY_INGRESS_UNREACHABLE':
      return `저장소가 ${x.address ?? '받는 주소'} 하나에만 들어서 ${x.node ?? '인그레스 노드'}가 닿지 못합니다. 설정에서 받는 주소를 0.0.0.0:${x.port ?? 443}으로 바꾸세요`;
    case 'REGISTRY_INGRESS_TLS_REQUIRED':
      return `${x.node ?? '그 노드'} ${x.gateway ?? ''}에 TLS 리스너가 없습니다. 비밀번호와 토큰이 평문으로 지나가지 않도록 TLS 리스너에만 붙입니다`;
    case 'INGRESS_GATEWAY_REQUIRED':
      return `접속 주소에 :${x.port ?? 443}이 있는데 ${x.node ?? '그 노드'} ${x.gateway ?? ''}에 ${x.port ?? 443} 리스너가 없습니다. 인그레스 › 게이트웨이에서 리스너를 더하세요`;
    case 'INGRESS_ROUTE_TAKEN':
      return `다른 인그레스가 이미 ${x.host ?? '이 host'}를 씁니다. 경로와 상관없이 같은 host는 함께 쓸 수 없습니다`;
    case 'REGISTRY_NOT_SERVING':
      return '저장소가 아직 켜지지 않았거나 인증서가 없습니다';
    case 'INGRESS_LIMIT_EXCEEDED':
      return '테넌트 인그레스 한도를 넘는 값이 있습니다';
    default:
      return code;
  }
}

/** 받는 주소가 모든 주소(0.0.0.0·[::])에 들으면 다른 노드의 인그레스가 sfc-system 망으로 닿는다 */
const listensAll = (address?: string) => !address || /^(0\.0\.0\.0|\[::\]|:)/.test(address) || address.startsWith(':');

export function RegistryIngressCard({ tenant, r, canDeploy, onDone }: { tenant: string; r: RegistryView; canDeploy: boolean; onDone: () => void }) {
  const live = usePoll((s) => registryIngress(tenant, r.id, s), [tenant, r.id, r.ingressRevision], 0, registriesLive(tenant));
  const L = live.data;
  const cur = L?.ingress ?? r.ingress;
  const rev = L?.ingressRevision ?? r.ingressRevision ?? 0;
  const defaults = r.ingressDefaults;
  const { host, port, explicit } = authorityParts(r.endpoint);
  const [node, setNode] = useState(cur?.node ?? '');
  const [gateway, setGateway] = useState<Gateway>((cur?.gateway as Gateway) ?? 'external');
  const [blob, setBlob] = useState<LimitForm>(() => (defaults ? formOf(cur?.blobLimits, defaults.blobLimits, ['bodyBytes']) : emptyForm()));
  const [other, setOther] = useState<LimitForm>(() => (defaults ? formOf(cur?.limits, defaults.limits) : emptyForm()));
  const [dlg, setDlg] = useState<'review' | 'off'>();
  const [stale, setStale] = useState(false);
  const [showErrors, setShowErrors] = useState(false);
  // 새로 읽은 맵핑: 바꾼 게 없으면 칸을 그 값으로
  const reset = () => {
    setNode(cur?.node ?? '');
    setGateway((cur?.gateway as Gateway) ?? 'external');
    if (defaults) {
      setBlob(formOf(cur?.blobLimits, defaults.blobLimits, ['bodyBytes']));
      setOther(formOf(cur?.limits, defaults.limits));
    }
  };
  const maxReq = L?.limits?.routeRequests;
  const b = defaults ? readForm(blob, defaults.blobLimits, maxReq) : undefined;
  const o = defaults ? readForm(other, defaults.limits, maxReq) : undefined;
  const bad = !b || !o || Object.keys(b.errors).length > 0 || Object.keys(o.errors).length > 0;
  const dirty = !cur ? false : node !== cur.node || gateway !== cur.gateway || (!!b && !sameLimits(b.value, cur.blobLimits)) || (!!o && !sameLimits(o.value, cur.limits));
  useEffect(() => {
    if (!dirty) reset();
  }, [rev, cur?.node, cur?.gateway]);

  const gws = L?.gateways;
  const gwOf = (n: string, g: Gateway) => gws?.find((x) => x.node === n)?.[g];
  const portOK = (n: string, g: Gateway) => {
    const x = gwOf(n, g);
    return !!x && x.enabled && x.tlsPorts.includes(port);
  };
  const nodeChoices = gws ? gws.map((x) => x.node) : [];
  const ro = !canDeploy;
  const on = !!cur;
  const routeState = !on ? undefined : !L?.route ? (['관측 없음', 'un'] as const) : L.route.ready ? (['서비스 중', 'ok'] as const) : L.route.draining ? (['비우는 중', 'wa'] as const) : (['준비 중', 'pr'] as const);
  const problem = L?.ingressProblem ?? r.ingressProblem;
  const codeCtx = { node: node || cur?.node, gateway, port, address: r.address, host };
  const canApply = !ro && !!node && !bad && (!on || dirty);

  const limitsRow = (label: string, sub: string, f: LimitForm, set: (f: LimitForm) => void, d: DRouteLimits | undefined, errs: Partial<Record<LimitKey, string>> = {}, blobRow = false) => (
    <tr>
      <td>
        <b>{label}</b>
        <div className="small muted mono">{sub}</div>
      </td>
      {LIMIT_KEYS.map((k) => (
        <td key={k}>
          <input
            className="mono"
            style={{ width: '100%', minWidth: 64 }}
            value={f[k]}
            disabled={ro}
            placeholder={blobRow && k === 'bodyBytes' ? '저장소 최대 크기' : d ? limitText(k, d[k]) : ''}
            aria-label={`${label} · ${LIMIT_TEXT[k]}`}
            aria-invalid={!!errs[k]}
            onChange={(e) => set({ ...f, [k]: e.target.value })}
          />
          {errs[k] && <div className="small" style={{ color: 'var(--er)' }}>{errs[k]}</div>}
        </td>
      ))}
    </tr>
  );

  return (
    <Card
      title={
        <span className="row" style={{ gap: 8, alignItems: 'center' }}>
          <h2>{r.id} 인그레스</h2>
          {on && <span className="muted small">버전 r{rev}</span>}
          {on ? <Badge tone="ok">켜짐</Badge> : <Badge tone="un">꺼짐</Badge>}
          {routeState && <Badge tone={routeState[1]}>{routeState[0]}</Badge>}
        </span>
      }
    >
      {stale && <div className="note wa small">! 다른 사람이 먼저 인그레스 설정을 바꿨습니다. 새 설정을 불러왔으니 다시 확인하세요. 바꾸려던 값은 칸에 남겨 둡니다.</div>}
      <p className="small muted" style={{ margin: 0 }}>
        클러스터 밖의 docker login · push · pull 을 인그레스 노드로 받아 이 저장소로 보냅니다. 인그레스가 TLS를 끝내고, 저장소로 다시 TLS를 열어 보관함의 같은 인증서인지 확인합니다. 이 설정은 웹에서만 바꿉니다(sfcli에는 보기만 있음). 바꿔도 저장소는 다시 시작하지 않습니다.
      </p>
      {!on && <div className="note small">이 저장소는 클러스터 안에서만 닿습니다. 바깥에서 쓰려면 인그레스 노드와 게이트웨이를 고르세요.</div>}
      {problem && <div className="note er small">{ingressCodeText(problem.code, codeCtx)}</div>}
      <div className="grid-2">
        <Field label="인그레스 노드" hint={gws ? '게이트웨이별로 TLS 리스너가 있는 곳만 고를 수 있습니다' : undefined}>
          {gws ? (
            <select value={node} disabled={ro} onChange={(e) => setNode(e.target.value)} aria-label="인그레스 노드">
              {!node && <option value="">고르세요</option>}
              {nodeChoices.map((n) => (
                <option key={n} value={n} disabled={!portOK(n, 'external') && !portOK(n, 'local')}>
                  {n} · {(['external', 'local'] as const).map((g) => `${g} ${gwOf(n, g)?.tlsPorts.join(', ') || 'TLS 리스너 없음'}`).join(' · ')}
                </option>
              ))}
            </select>
          ) : (
            <input className="mono" value={node} disabled={ro} placeholder="노드 이름" onChange={(e) => setNode(e.target.value.trim())} aria-label="인그레스 노드" />
          )}
        </Field>
        <Field label="게이트웨이">
          <div>
            <Segmented<Gateway>
              label="게이트웨이"
              value={gateway}
              options={[
                ['external', 'external'],
                ['local', 'local'],
              ]}
              onChange={setGateway}
              disabled={ro ? { external: NEED, local: NEED } : gws && node ? { ...(portOK(node, 'external') ? {} : { external: `${port} TLS 리스너 없음` }), ...(portOK(node, 'local') ? {} : { local: `${port} TLS 리스너 없음` }) } : undefined}
            />
          </div>
        </Field>
      </div>
      <div className="kv small" style={{ display: 'grid', gridTemplateColumns: 'max-content 1fr', gap: '4px 16px' }}>
        <span className="muted">host</span>
        <span>
          <span className="mono">{host}</span> <span className="muted">접속 주소의 호스트로 고정</span>
        </span>
        <span className="muted">경로</span>
        <span>
          <span className="mono">/</span> <span className="muted">/v2/와 /token을 함께 받음</span>
        </span>
        <span className="muted">바깥 주소</span>
        <span>
          <span className="mono">https://{r.endpoint}</span>{' '}
          {node && (
            <span className="muted">
              {explicit ? `접속 주소에 :${port} 이 있어` : '접속 주소에 포트가 없어'} {node} {gateway}에 {port} TLS 리스너가 있어야 합니다
              {gws && (portOK(node, gateway) ? ' · 있음 ✓' : ' · 없음')}
            </span>
          )}
        </span>
      </div>
      {node && r.node && (
        <span className={`small ${listensAll(r.address) ? 'muted' : ''}`} style={listensAll(r.address) ? undefined : { color: 'var(--wa-text, var(--er))' }}>
          {node} → {r.node}는 sfc-system 망(노드 고정 IP)으로 갑니다. 받는 주소가 <span className="mono">{r.address ?? '—'}</span>
          {listensAll(r.address) ? '이라 닿습니다.' : ' 하나에만 들어서 닿지 못할 수 있습니다. 설정에서 받는 주소를 0.0.0.0으로 바꾸세요.'}
        </span>
      )}
      <div style={{ overflowX: 'auto' }}>
        <table className="tbl">
          <thead>
            <tr>
              <th>시간·크기 한도 묶음</th>
              {LIMIT_KEYS.map((k) => (
                <th key={k}>{LIMIT_TEXT[k]}</th>
              ))}
            </tr>
          </thead>
          <tbody>
            {limitsRow('blob 전송', '/v2/…/blobs/…', blob, setBlob, defaults?.blobLimits, b?.errors, true)}
            {limitsRow('그 밖', '/token, manifest, 목록', other, setOther, defaults?.limits, o?.errors)}
            <tr className="muted">
              <td className="small">
                넘을 수 없는 값
                <br />
                (인그레스 상한{L?.limits ? ` · 테넌트 ${tenant} 한도` : ''})
              </td>
              {LIMIT_KEYS.map((k) => (
                <td key={k} className="mono small">
                  {k === 'requests' && L?.limits ? Math.min(ROUTE_MAX.requests, L.limits.routeRequests) : limitText(k, ROUTE_MAX[k])}
                </td>
              ))}
            </tr>
          </tbody>
        </table>
      </div>
      <span className="small muted">큰 layer를 올리고 받는 blob 경로만 긴 한도를 씁니다. 칸을 비우면 처음 값을 씁니다. 멈춤 허용은 한 바이트도 오가지 않아도 기다리는 시간이고, 바이트가 오가면 다시 잽니다.</span>
      {on && (
        <div className="small">
          <span className="muted">관측 · </span>
          {cur?.node} {cur?.gateway}
          {L?.route?.error && <span style={{ color: 'var(--er)' }}> · {L.route.error}</span>}
          {' · '}
          {L?.errors.length ? (
            <button type="button" className="linkish" onClick={() => setShowErrors(!showErrors)}>
              최근 오류 {L.errors.length}건 · 오류 이유 {showErrors ? '접기' : '보기'}
            </button>
          ) : (
            <span className="muted">최근 오류 없음</span>
          )}
          {L?.route?.failures && Object.keys(L.route.failures).length > 0 && (
            <span className="muted">
              {' '}
              · 지난 {L.route.windowSeconds ?? 60}초 실패 {Object.entries(L.route.failures).map(([k, n]) => `${k} ${n}`).join(', ')}
            </span>
          )}
        </div>
      )}
      {showErrors && L && L.errors.length > 0 && (
        <div style={{ overflowX: 'auto' }}>
          <table className="tbl">
            <thead>
              <tr>
                <th>시각</th>
                <th>상태</th>
                <th>요청</th>
                <th>이유</th>
                <th>걸린 시간</th>
              </tr>
            </thead>
            <tbody>
              {L.errors.map((e, i) => (
                <tr key={`${e.at}/${i}`}>
                  <td>{fmtTime(e.at)}</td>
                  <td className="mono">{e.status}</td>
                  <td className="mono small" style={{ overflowWrap: 'anywhere' }}>
                    {e.method} {e.path}
                  </td>
                  <td className="mono small">{e.reason}</td>
                  <td>{Math.round(e.ms)}ms</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {ro ? (
        <span className="small muted">{NEED}.</span>
      ) : (
        <div className="row" style={{ justifyContent: 'flex-end', gap: 8 }}>
          {on && (
            <button type="button" className="btn" onClick={() => setDlg('off')}>
              인그레스 끄기
            </button>
          )}
          <button type="button" className="btn primary" disabled={!canApply || !r.enabled} title={!r.enabled ? '켜진 저장소에만 붙일 수 있습니다' : !node ? '인그레스 노드를 고르세요' : undefined} onClick={() => (setStale(false), setDlg('review'))}>
            {on ? '변경 검토' : '인그레스 켜기'}
          </button>
        </div>
      )}
      {dlg === 'review' && b && o && (
        <ReviewDialog
          tenant={tenant}
          r={r}
          rev={rev}
          cur={cur ?? undefined}
          next={{ node, gateway, limits: o.value, blobLimits: b.value }}
          onClose={() => setDlg(undefined)}
          onStale={() => (setStale(true), setDlg(undefined), void live.refresh(), onDone())}
          onDone={() => (void live.refresh(), onDone())}
        />
      )}
      {dlg === 'off' && <OffDialog tenant={tenant} r={r} rev={rev} host={host} onClose={() => setDlg(undefined)} onDone={() => (void live.refresh(), onDone())} />}
    </Card>
  );
}

type Mapping = { node: string; gateway: string; limits: DRouteLimits; blobLimits: DRouteLimits };
function diffLines(cur: Mapping | undefined, next: Mapping) {
  const out: { op: '+' | '-'; text: string }[] = [];
  const pair = (k: string, a: string | undefined, b: string) => {
    if (a === b) return;
    if (a !== undefined) out.push({ op: '-', text: `${k}: ${a}` });
    out.push({ op: '+', text: `${k}: ${b}` });
  };
  pair('인그레스 노드', cur?.node, next.node);
  pair('게이트웨이', cur?.gateway, next.gateway);
  for (const [label, key] of [['blob 전송', 'blobLimits'], ['그 밖', 'limits']] as const)
    for (const k of LIMIT_KEYS) pair(`${label} · ${LIMIT_TEXT[k]}`, cur ? limitText(k, cur[key][k]) : undefined, limitText(k, next[key][k]));
  return out;
}

function ReviewDialog({ tenant, r, rev, cur, next, onClose, onStale, onDone }: { tenant: string; r: RegistryView; rev: number; cur?: Mapping; next: Mapping; onClose: () => void; onStale: () => void; onDone: () => void }) {
  const m = useMutation();
  // 연 순간의 값과 ingressRevision을 고정한다
  const [sent] = useState(() => ({ ...next, expected: rev }));
  const [lines] = useState(() => diffLines(cur, next));
  const send = async () => {
    if (m.op || m.error) m.reset();
    const op = await m.run(`${registryPath(tenant, r.id)}/ingress`, sent, 'PUT');
    if (casFailed(op)) onStale();
    else if (op?.state === 'applied') onDone();
  };
  const unchanged = m.error instanceof ApiError && m.error.code === 'unchanged';
  const finished = m.op?.state === 'applied';
  return (
    <Dialog
      title={`${r.id} 인그레스 ${cur ? '변경' : '켜기'}`}
      onClose={onClose}
      footer={
        finished ? (
          <button type="button" className="btn primary" onClick={onClose}>
            닫기
          </button>
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              취소
            </button>
            <button type="button" className="btn primary" disabled={m.busy} onClick={() => void send()}>
              {m.busy ? '보내는 중…' : '적용'}
            </button>
          </>
        )
      }
    >
      <div className="col" style={{ gap: 12 }}>
        <DiffView lines={lines} />
        <span className="small muted">저장소 정의는 그대로라 다시 시작하지 않습니다. 진행 중인 올리기·받기는 끊기지 않고, 새 요청부터 새 한도를 씁니다.</span>
        {unchanged ? <div className="note small">지금 설정과 같습니다. 바뀐 칸이 없습니다.</div> : <MutationError error={m.error} />}
        {m.op && <OpPanel op={m.op} onChange={(op) => (m.setOp(op), casFailed(op) ? onStale() : op.state === 'applied' && onDone())} />}
      </div>
    </Dialog>
  );
}

function OffDialog({ tenant, r, rev, host, onClose, onDone }: { tenant: string; r: RegistryView; rev: number; host: string; onClose: () => void; onDone: () => void }) {
  const m = useMutation();
  const send = async () => {
    if (m.op || m.error) m.reset();
    const op = await m.run(`${registryPath(tenant, r.id)}/ingress`, { expected: rev }, 'DELETE');
    if (op?.state === 'applied') onDone();
  };
  const finished = m.op?.state === 'applied';
  const gone = m.error instanceof ApiError && m.error.code === 'no-ingress';
  return (
    <Dialog
      title={`${r.id} 인그레스를 끌까요?`}
      danger
      width={420}
      onClose={onClose}
      footer={
        finished || gone ? (
          <button type="button" className="btn primary" onClick={() => (gone && onDone(), onClose())}>
            닫기
          </button>
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              취소
            </button>
            <button type="button" className="btn danger solid" disabled={m.busy} onClick={() => void send()}>
              {m.busy ? '보내는 중…' : '끄기'}
            </button>
          </>
        )
      }
    >
      <p className="small" style={{ marginTop: 0 }}>
        클러스터 밖에서 <span className="mono">{host}</span>로 하던 docker login·push·pull이 끊깁니다. 진행 중인 올리기도 끊기고, docker가 다시 시도할 때 이어 올립니다. 저장소 자체와 클러스터 안의 받기는 그대로입니다. 설정(노드·게이트웨이·한도)은 지워집니다.
      </p>
      {gone ? <div className="note small">이미 꺼져 있습니다.</div> : <MutationError error={m.error} />}
      {m.op && <OpPanel op={m.op} onChange={(op) => (m.setOp(op), op.state === 'applied' && onDone())} />}
    </Dialog>
  );
}

