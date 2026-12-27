// SPDX-License-Identifier: Apache-2.0

// 공유 자원 › 인그레스 › 앱 상세 (UI-5B, 캔버스 IngressDetail · IngressIx).
// 수신 주소·경로 규칙·컨테이너·분배 방식·경로별 웹훅·차단·오류 표본을 한 앱 단위로 본다. 관측과 적용은 sfcd 몫이고, 지금은 목업이다.
import { containerPath } from '../api/endpoints';
import { useEffect, useState } from 'react';
import { Link, useParams, useSearchParams } from 'react-router-dom';
import { BALANCE_NAME, GW_NAME, RESP_NAME, hasRouteCert, routeCertError, routeCertText, drainPath, ingress, ingressApp, ingressBlocks, retryText, ruleText, type Backend, type Balance, type BlockScope, type IngressBlock, type IngressInstance, type IngressRoute, type IngressView, type RouteDetail } from '../api/ingress';
import { createLink, testWebhook, webhookLinks, webhooks, type Webhook, type WebhookLink } from '../api/webhooks';
import { useSession } from '../auth/session';
import { Badge, Card, Field, PageHeader } from '../components/ui';
import { ErrorBand, Load } from '../components/states';
import { MutationError, OpPanel, useMutation } from '../components/OpPanel';
import { ConfirmDialog, Dialog } from '../components/Dialog';
import { Drawer } from '../components/Drawer';
import { Menu } from '../components/Menu';
import { useToast } from '../components/Toast';
import { ago, fmtTime } from '../lib/format';
import { usePoll } from '../lib/usePoll';
import { usePhone } from '../lib/viewport';
import { MIngressDetail } from './MIngressDetail';
import { eulReul } from '../lib/josa';
import { BlockDialog, ReleaseDialog, UnlinkDialog } from './Ingress';
import { ingressBlocksLive, ingressLive, kindsLive } from '../lib/liveTopics';
import { tr } from '../i18n';
import { NodeName, nodeName } from '../lib/nodeNames';
import { paths } from '../lib/paths';

const n = (x: number) => x.toLocaleString('ko-KR');
const NEED_NET = tr('이 테넌트에서 망(Network) 관리 권한이 있어야 긴급 차단할 수 있습니다. 테넌트 관리자에게 요청하세요.');
const since = (iso: string) => {
  const m = Math.max(0, Math.round((Date.now() - Date.parse(iso)) / 60000));
  return m < 60 ? tr('{m}분째', { m: m }) : fmtTime(iso);
};
const hhmmss = (iso: string) => new Date(iso).toLocaleTimeString('ko-KR', { hour12: false });
const routeText = (r: IngressRoute) => `${r.host} ${r.prefix || ''}`.trim();
/** 출발지 x.x.x.x → 같은 /24 */
const cidr24 = (src: string) => src.replace(/\.(x|\d+)$/, '.0/24');

export function IngressDetailPage() {
  return usePhone() ? <MIngressDetail /> : <DesktopIngressDetail />;
}

function DesktopIngressDetail() {
  const { tenant = '', app = '' } = useParams();
  // 앱이 여러 노드에 있으면 ?node=로 고른다(빼면 첫 매핑).
  const [sp] = useSearchParams();
  const pickNode = sp.get('node') ?? undefined;
  const session = useSession();
  const admin = !!session.user.systemAdmin;
  const canNet = admin || session.tenants.some((t) => t.id === tenant && t.role === 'manager');
  const dq = usePoll((s) => ingressApp(tenant, app, s, pickNode), [tenant, app, pickNode], 30_000, ingressLive(tenant));
  const bq = usePoll((s) => ingressBlocks(s), [], 30_000, ingressBlocksLive(tenant));
  const vq = usePoll((s) => ingress({ tenant }, s), [tenant], 0, ingressLive(tenant));
  const [block, setBlock] = useState<BlockScope | 'app'>();
  const [release, setRelease] = useState<IngressBlock>();
  const [drain, setDrain] = useState(false);
  const refresh = () => {
    dq.refresh();
    bq.refresh();
    vq.refresh();
  };
  // 걸린 차단만(해제 중 제외). 노드 하나에 걸린 차단은 지금 보는 노드 것만.
  const blocks = (bq.data?.items ?? []).filter((b) => b.state !== 'lifting' && (!b.scope.node || !dq.data || ['tenant', 'source', 'host'].includes(b.scope.kind) || b.scope.node === dq.data.instance.node)).filter((b) => (b.scope.tenant === tenant && (!b.scope.app || b.scope.app === app)) || (b.scope.kind === 'task' && dq.data?.instance.routes.some((r) => r.backends.some((x) => x.task === b.scope.task))));
  const ins = dq.data?.instance;
  const otherNodes = (vq.data?.instances ?? []).filter((i) => i.tenant === tenant && i.app === app && i.node !== ins?.node).map((i) => i.node);
  return (
    <div className="page">
      <PageHeader
        crumbs={
          <>
            <Link to="/shared/ingress">{tr('인그레스')}</Link> / {ins ? <Link to={`/shared/ingress?view=node&pick=${ins.node}`}><NodeName id={ins.node} /></Link> : '…'} / {app}
          </>
        }
        title={app}
        ids="UI-5B"
        after={
          ins && (
            <>
              <Badge>{tr('테넌트')} {tenant}</Badge>
              <Badge><NodeName id={ins.node} /></Badge>
              {ins.observed === false ? <Badge tone="un">{tr('관찰 전')}</Badge> : ins.draining ? <Badge tone="wa">{drainText(ins)}</Badge> : ins.ready ? <Badge tone="ok">{tr('준비됨 · 세대')} {ins.generation}</Badge> : <Badge tone="er">{ins.error ?? tr('준비 안 됨')}</Badge>}
              {ins.routes.some((r) => r.blocked) && <Badge tone="er">{tr('경로')} {ins.routes.filter((r) => r.blocked).length}{tr('개 차단 중')}</Badge>}
              {otherNodes.map((nd) => (
                <Link key={nd} style={{ fontSize: 13 }} to={`/shared/ingress/${encodeURIComponent(tenant)}/${encodeURIComponent(app)}?node=${encodeURIComponent(nd)}`} title={tr('같은 앱의 다른 노드')}>
                  {nd}  {tr('보기')}
                </Link>
              ))}
            </>
          )
        }
        actions={
          <>
            <Link className="btn" to={paths.app(tenant, app)}>
              
              {tr('앱 개요')}
            </Link>
            <Link className="btn" to={`${paths.app(tenant, app)}/edit`}>
              
              {tr('app.yaml에서 고치기')}
            </Link>
            <button type="button" className="btn" disabled={!canNet || !ins} title={canNet ? undefined : NEED_NET} onClick={() => setDrain(true)}>
              {ins?.draining ? tr('비우기 해제…') : tr('비우기 (drain)…')}
            </button>
            <button type="button" className="btn estop" disabled={!canNet || !vq.data} title={canNet ? undefined : NEED_NET} onClick={() => setBlock('app')}>
              
              {tr('⛔ 이 앱 전체 차단')}
            </button>
          </>
        }
      />
      <Load q={dq} rows={8} what={tr('이 앱의 인그레스를 읽지 못했습니다')}>
        {(d) => (
          <>
            {d.instance.observed === false && <div className="note">{tr('sfcd가 아직')} {d.instance.node}{tr('의 실행 상태를 보지 못했습니다. 요청 수·인증서·컨테이너 상태는 관찰된 뒤에 보입니다.')}</div>}
            <ListenersCard d={d} v={vq.data} tenant={tenant} />
            <RoutesCard d={d} blocks={blocks} canNet={canNet} onBlock={setBlock} onRelease={setRelease} />
            {d.instance.routes
              .filter((r) => r.balance)
              .map((r) => (
                <BalanceCard key={r.id} d={d} r={r} tenant={tenant} />
              ))}
            <RouteHooks d={d} tenant={tenant} app={app} canEdit={canNet} />
            <AppBlocks blocks={blocks} canNet={canNet} onRelease={setRelease} />
            <ErrorsCard d={d} canNet={canNet} onBlockSource={(src) => setBlock({ kind: 'source', tenant, app, sources: [src] })} />
          </>
        )}
      </Load>
      {block && vq.data && <BlockDialog v={vq.data} admin={admin} preset={block === 'app' ? { kind: 'app', tenant, app, node: ins?.node } : block} onClose={() => setBlock(undefined)} onDone={refresh} />}
      {release && <ReleaseDialog b={release} onClose={() => setRelease(undefined)} onDone={refresh} />}
      {drain && ins && <DrainDialog tenant={tenant} app={app} ins={ins} undo={!!ins.draining} onClose={() => setDrain(false)} onDone={refresh} />}
    </div>
  );
}

function ListenersCard({ d, v, tenant }: { d: RouteDetail; v?: IngressView; tenant: string }) {
  const ins = d.instance;
  const node = v?.nodes.find((x) => x.node === ins.node);
  const listeners = [...new Map(ins.routes.map((r) => [`${r.gateway}:${r.port}`, r])).values()];
  const gws = [...new Set(ins.routes.map((r) => r.gateway))];
  const m = d.metrics;
  return (
    <Card title={tr('수신 주소 · 호스트')}>
      <div className="gtbl">
        <div className="gr th" style={{ gridTemplateColumns: '1.3fr 0.8fr 2fr 0.8fr' }}>
          <span>{tr('게이트웨이 · 수신 주소')}</span>
          <span>{tr('프로토콜')}</span>
          <span>{tr('호스트 → 인증서')}</span>
          <span>{tr('상태')}</span>
        </div>
        {listeners.map((l) => {
          const g = node?.[l.gateway];
          const rs = ins.routes.filter((r) => r.gateway === l.gateway && r.port === l.port);
          const https = rs.some(hasRouteCert);
          return (
            <div key={`${l.gateway}:${l.port}`} className="gr" style={{ gridTemplateColumns: '1.3fr 0.8fr 2fr 0.8fr' }}>
              <span className="mono" style={l.gateway === 'local' ? { color: '#6E40C9' } : undefined}>
                {GW_NAME[l.gateway]} {g?.address ?? '…'}:{l.port}
              </span>
              <span className="mono small">{https ? 'h1 h2 h3' : 'h1'}</span>
              <span className="mono small">
                {https
                  ? [...new Map(rs.filter(hasRouteCert).map((r) => [r.host, r])).values()].map((r) => (
                      <span key={r.host} style={{ display: 'block' }}>
                        {r.host} → {routeCertText(r) || '—'}
                        {routeCertError(r) && <span style={{ color: 'var(--er)' }}> · {routeCertError(r)}</span>}
                      </span>
                    ))
                  : rs.some((r) => r.redirect)
                    ? tr('— (https로 넘김)')
                    : '—'}
              </span>
              <span>{!g ? <Badge tone="un">{tr('꺼짐')}</Badge> : g.state === 'listening' ? <Badge tone="ok">{tr('수신 중')}</Badge> : g.state === 'error' ? <Badge tone="er">{tr('오류')}</Badge> : <Badge tone="un">{tr('꺼짐')}</Badge>}</span>
            </div>
          );
        })}
      </div>
      <p className="small muted" style={{ margin: '10px 0 0' }}>
        
        {tr('이 앱의 규칙은 모두')} {gws.map((g) => GW_NAME[g]).join('·')}  {tr('게이트웨이로 노출됩니다(app.yaml')} <span className="mono">gateway: {gws.join(', ')}</span>
        {gws.includes('external') ? tr(', 테넌트 {tenant}에 외부망 {v}', { tenant: tenant, v: v?.tenants.find((t) => t.tenant === tenant)?.external === false ? tr('허용 안 됨') : tr('허용됨') }) : ''}{tr('). 같은')} {GW_NAME[gws[0] ?? 'external']} :{listeners[0]?.port ?? 443}{tr('을 다른 앱이 함께 쓸 수 있습니다. 이 앱을 차단·재배포해도 그 앱은 끊기지 않습니다. HTTP/HTTPS만 받습니다.')}
      </p>
      {ins.observed !== false && (
        <>
      <h3 style={{ margin: '16px 0 8px', fontSize: 13 }}>{tr('지금 (최근')} {m.windowSeconds && m.windowSeconds % 60 ? tr('{windowSeconds}초', { windowSeconds: m.windowSeconds }) : tr('{v}분', { v: (m.windowSeconds ?? 60) / 60 })})</h3>
      <div className="kv2" style={{ gridTemplateColumns: '110px minmax(0,1fr)', fontSize: 13 }}>
        <span className="muted">{tr('요청')}</span>
        <span className="mono">
          {n(m.rps)}/s{m.concurrent ? tr(' · 동시 {n} / {n2}', { n: n(m.concurrent[0]), n2: n(m.concurrent[1]) }) : ''}
        </span>
        <span className="muted">{tr('연결')}</span>
        <span className="mono">
          {n(m.connections[0])} / {n(m.connections[1])}
        </span>
        <span className="muted">{tr('응답')}</span>
        <span className="mono">{m.codes}</span>
        <span className="muted">{tr('지연')}</span>
        <span className="mono">{m.latency}</span>
        <span className="muted">{tr('프록시 실패')}</span>
        <span className="mono">{m.proxyFailures}</span>
        {m.probeFailures !== undefined && (
          <>
            <span className="muted">{tr('상태 검사 실패')}</span>
            <span className="mono">{m.probeFailures}</span>
          </>
        )}
        {m.budget && (
          <>
            <span className="muted">{tr('예산')}</span>
            <span className="mono">{m.budget}</span>
          </>
        )}
      </div>
        </>
      )}
    </Card>
  );
}

function RoutesCard({ d, blocks, canNet, onBlock, onRelease }: { d: RouteDetail; blocks: IngressBlock[]; canNet: boolean; onBlock: (s: BlockScope) => void; onRelease: (b: IngressBlock) => void }) {
  const ins = d.instance;
  const cols = '1.2fr 1.1fr 0.5fr 0.5fr 1.1fr 1.1fr 70px';
  const blockOf = (id?: string) => (id ? blocks.find((b) => b.id === id) : undefined);
  const health = (b: Backend) => (b.health.ok ? <Badge tone="ok">{tr('통과{v}', { v: b.health.at ? ` · ${ago(b.health.at)}` : '' })}</Badge> : <Badge tone="er">{tr('실패 · {v}', { v: b.health.error ?? tr('응답 없음') })}</Badge>);
  const pulled = ins.routes.flatMap((r) => r.backends).filter((b) => b.blocked);
  return (
    <Card
      title={
        <h2>
          
          {tr('경로 규칙 → 서비스 → 컨테이너')} <span className="small muted" style={{ fontWeight: 400 }}>{tr('규칙은 위에서부터 정확한 호스트 → 와일드카드 → 긴 경로 순')}</span>
        </h2>
      }
    >
      <div className="table-x">
        <div className="gtbl" style={{ minWidth: 860 }}>
          <div className="gr th" style={{ gridTemplateColumns: cols }}>
            <span>{tr('호스트 · 경로 → 서비스')}</span>
            <span>{tr('컨테이너')}</span>
            <span>{tr('가중치')}</span>
            <span>{tr('세대')}</span>
            <span>{tr('상태 검사')}</span>
            <span>{tr('요청 · 지연')}</span>
            <span />
          </div>
          {ins.routes
            .filter((r) => !r.redirect)
            .map((r) => {
              const rb = blockOf(r.blocked);
              return (
                <div key={r.id} style={{ display: 'contents' }}>
                  <div className={`gr grp ${rb ? 'blk' : ''}`} style={{ gridTemplateColumns: cols }}>
                    <span style={{ gridColumn: '1/-1', color: rb ? 'var(--er)' : undefined }}>
                      <span className="mono">{routeText(r)}</span> → {r.service} :{r.servicePort}
                      {r.network ? tr(' (망 {network})', { network: r.network }) : ''}
                      {rb && tr(' · ⛔ 긴급 차단 ({v}) · {by} · {since} · 이유: {reason}', { v: RESP_NAME[rb.response], by: rb.by, since: since(rb.at), reason: rb.reason })}
                    </span>
                  </div>
                  {r.backends.map((b) => {
                    const tb = blockOf(b.blocked);
                    return (
                      <div key={`${r.id}/${b.task}`} className={`gr ${tb ? 'blk' : ''}`} style={{ gridTemplateColumns: cols }}>
                        <span className="mono small">
                          {b.address}:{b.port}
                        </span>
                        <span>
                          <Link to={containerPath(ins.tenant, ins.app, r.service ?? '', b.task)}>{b.task}</Link> @ <NodeName id={b.node} />
                        </span>
                        <span className="mono">
                          {b.weight}
                          {tb ? ' → 0' : ''}
                        </span>
                        <span className="mono">{b.generation}</span>
                        <span>{health(b)}</span>
                        <span className="mono small">{rb ? tr('{n}/s (차단)', { n: n(b.rps) }) : `${n(b.rps)}/s${b.p95Ms ? ` · p95 ${b.p95Ms}ms` : ''}`}</span>
                        <span>
                          {tb ? (
                            <button type="button" className="btn sm" disabled={!canNet} title={canNet ? undefined : NEED_NET} onClick={() => onRelease(tb)}>
                              
                              {tr('해제')}
                            </button>
                          ) : rb ? (
                            <button type="button" className="btn sm" disabled={!canNet} title={canNet ? undefined : NEED_NET} onClick={() => onRelease(rb)}>
                              
                              {tr('해제')}
                            </button>
                          ) : (
                            <button type="button" className="btn stop" disabled={!canNet} title={canNet ? tr('이 컨테이너로 요청을 보내지 않습니다') : NEED_NET} onClick={() => onBlock({ kind: 'task', tenant: ins.tenant, app: ins.app, task: b.task })}>
                              
                              {tr('⛔ 차단')}
                            </button>
                          )}
                        </span>
                      </div>
                    );
                  })}
                </div>
              );
            })}
        </div>
      </div>
      {pulled.map((b) => {
        const tb = blockOf(b.blocked);
        return (
          tb && (
            <div key={b.task} className="note wa small" style={{ marginTop: 10 }}>
              {b.task}{tr('은')} {fmtTime(tb.at)} {tb.by}{tr('가 ‘이 컨테이너 빼기’로 긴급 차단했습니다(상태 검사 실패와 별개로 요청을 보내지 않음). 해제하면 상태 검사가 통과할 때 다시 받습니다.')}
            </div>
          )
        );
      })}
    </Card>
  );
}

const METHODS: [Balance['method'], string][] = [
  ['round-robin', tr('가중치 비율대로 차례로 돌림')],
  ['least-request', tr('처리 중인 요청 ÷ 가중치가 가장 적은 컨테이너')],
  ['hash', tr('출발지 IP · 쿠키 · 헤더 값으로 고정 (일관 해시)')],
  ['random', tr('상태가 같은 컨테이너가 많을 때')],
];

function BalanceCard({ d, r, tenant }: { d: RouteDetail; r: IngressRoute; tenant: string }) {
  const b = r.balance!;
  return (
    <Card
      title={
        <h2>
          
          {tr('분배 방식 ·')} <span className="mono">{routeText(r)}</span> → {r.service} :{r.servicePort}{' '}
          {r.balanceRevision ? <Badge tone="pr">{tr('관리 설정 적용 중 · r')}{r.balanceRevision}</Badge> : <Badge>{tr('app.yaml 선언 그대로')}</Badge>}
        </h2>
      }
    >
      <div className="grid" style={{ gridTemplateColumns: 'minmax(0,1fr) minmax(0,1fr)', gap: 16 }}>
        <div>
          <span className="small muted">{tr('기본 방식 (조건에 맞지 않는 요청)')}</span>
          <div style={{ display: 'grid', gap: 6, marginTop: 6 }}>
            {METHODS.map(([k, desc]) => (
              <div key={k} className={`opt ${b.method === k ? 'on' : ''}`} style={b.method === k ? { borderColor: 'var(--accent)', background: 'var(--accent-bg)' } : undefined}>
                <span>
                  <b>{BALANCE_NAME[k]}</b>
                  <small>
                    {desc}
                    {b.method === k ? tr(' · 지금 방식') : ''}
                    {k === 'hash' && b.method === k && b.hashKey ? tr(' · 키 {hashKey}', { hashKey: b.hashKey }) : ''}
                  </small>
                </span>
              </div>
            ))}
          </div>
        </div>
        <div className="kv2" style={{ gridTemplateColumns: '110px minmax(0,1fr)', fontSize: 13, alignContent: 'start' }}>
          <span className="muted">{tr('같은 노드 우선')}</span>
          <span>{b.locality ? tr('켬 · 게이트웨이와 같은 노드({node})의 컨테이너가 꽉 차거나 상태 검사에 실패할 때만 다른 노드로', { node: nodeName(d.instance.node) }) : tr('끔')}</span>
          <span className="muted">{tr('천천히 늘리기')}</span>
          <span>{b.slowStartSeconds ? tr('새 컨테이너는 {slowStartSeconds}초 동안 몫을 0 → 100%로 늘림', { slowStartSeconds: b.slowStartSeconds }) : tr('끔')}</span>
          <span className="muted">{tr('실패하면 다시')}</span>
          <span>{retryText(b.retry)}</span>
        </div>
      </div>
      <h3 style={{ margin: '16px 0 8px', fontSize: 13 }}>{tr('조건 (위에서부터 처음 맞는 것 하나)')}</h3>
      <div className="gtbl">
        <div className="gr th" style={{ gridTemplateColumns: '28px 1.5fr 1.3fr' }}>
          <span>#</span>
          <span>{tr('조건')}</span>
          <span>{tr('보낼 컨테이너 묶음')}</span>
        </div>
        {b.rules.map((x, k) => (
          <div key={k} className="gr" style={{ gridTemplateColumns: '28px 1.5fr 1.3fr' }}>
            <span className="mono">{k + 1}</span>
            <span className="mono" style={{ fontSize: 12 }}>{ruleText(x)}</span>
            <span>{x.group}</span>
          </div>
        ))}
        <div className="gr" style={{ gridTemplateColumns: '28px 1.5fr 1.3fr', color: 'var(--muted)' }}>
          <span>—</span>
          <span>{tr('그 밖의 요청')}</span>
          <span>{tr('전체 (')}{r.backends.map((x) => x.task).join(', ')})</span>
        </div>
      </div>
      <p className="small muted" style={{ margin: '10px 0 0' }}>
        
        {tr('조건으로 쓸 수 있는 것: 헤더 · 쿠키 · 쿼리 값(같음·접두사·있음), HTTP 메서드, 출발지 IP/CIDR, 비율(%). 컨테이너 묶음은 앱 정의의 서비스 레이블·버전으로 나눕니다. 묶음 안에서는 위의 기본 분배 방식을 그대로 씁니다(조건마다 방식을 따로 두지 않음). 묶음의 컨테이너가 모두 빠지면')} {b.fallback === '503' ? tr('503을 돌려줍니다') : tr('기본으로 넘깁니다')}.
      </p>
      {b.actual && <p className="small" style={{ margin: '6px 0 0' }}>{tr('지난 1분 실제 분배 ·')} {b.actual}</p>}
      <div className="note info small" style={{ marginTop: 10 }}>
        {r.balanceRevision ? <>{tr('지금 관리 설정(r')}{r.balanceRevision}{tr(')이 적용 중입니다.')} </> : <>{tr('지금은 앱 정의(app.yaml')} <span className="mono">routes[].balance</span>{tr(')의 선언 그대로입니다.')} </>}
        
        {tr('가중치는 이제')} <Link to={`/t/${encodeURIComponent(tenant)}/ingress`}>{tr('인그레스 트리')}</Link>{tr('의 slot 항목(weight)에서 정합니다. 이 화면은 보기만 합니다. 엔진은 지금 가중치 순환만 지원합니다.')}
      </div>
    </Card>
  );
}

const ROUTE_EVENTS: [string, string][] = [
  ['error-rate', tr('5xx 비율이 넘을 때')],
  ['latency', tr('지연 p95가 넘을 때')],
  ['no-backends', tr('받을 컨테이너 0개')],
  ['probe-failed', tr('상태 검사 실패')],
  ['cert', tr('인증서 없음/만료 임박')],
  ['blocked', tr('긴급 차단 걸림/풀림')],
  ['balance-fallback', tr('분배 조건 묶음이 비어 기본으로 넘김')],
];
const kindText = (w?: Webhook) => (!w ? '—' : w.kind === 'internal' ? tr('⌂ 클러스터 내부') : tr('↗ 외부 호출'));

function RouteHooks({ d, tenant, app, canEdit }: { d: RouteDetail; tenant: string; app: string; canEdit: boolean }) {
  const toast = useToast();
  const lq = usePoll((s) => webhookLinks({ point: 'ingress', tenant, app }, s), [tenant, app], 0, kindsLive('webhook-link'));
  const hq = usePoll((s) => webhooks(tenant, s), [tenant], 0, kindsLive('webhook'));
  const [add, setAdd] = useState(false);
  const [del, setDel] = useState<WebhookLink>();
  const rows = (lq.data?.items ?? []).filter((l) => l.scope.app === app && l.scope.tenant === tenant);
  const hookOf = (name: string) => hq.data?.items.find((w) => w.name === name);
  const routeOf = (id?: string) => d.instance.routes.find((r) => r.id === id);
  const cols = '1.8fr 1fr 0.9fr 1fr 40px';
  return (
    <Card
      title={tr('장애 시 웹훅 · 경로 규칙별')}
      actions={
        <button type="button" className="btn" disabled={!canEdit} title={canEdit ? undefined : tr('이 테넌트의 관리자 권한이 필요합니다')} onClick={() => setAdd(true)}>
          
          {tr('+ 웹훅 연결')}
        </button>
      }
    >
      <Load q={lq} rows={3} what={tr('웹훅 연결을 읽지 못했습니다')}>
        {() => (
          <div className="gtbl">
            <div className="gr th" style={{ gridTemplateColumns: cols }}>
              <span>{tr('언제 (경로 규칙 · 조건)')}</span>
              <span>{tr('부를 웹훅')}</span>
              <span>{tr('종류')}</span>
              <span>{tr('최근')}</span>
              <span />
            </div>
            {rows.length ? (
              rows.map((l) => {
                const r = routeOf(l.scope.route);
                return (
                  <div key={l.id} className="gr" style={{ gridTemplateColumns: cols }}>
                    <span>
                      <span className="mono">{r ? routeText(r) : tr('앱 전체')}</span> · {l.condition ?? l.events.map((e) => ROUTE_EVENTS.find((x) => x[0] === e)?.[1] ?? e).join(', ')}
                    </span>
                    <span>
                      <Link to={`/incidents/hooks?hook=${encodeURIComponent(l.webhook)}`}>{l.webhook}</Link>
                    </span>
                    <span className="small">{kindText(hookOf(l.webhook))}</span>
                    <span className="small">{l.last ? <Badge tone={l.last.status && l.last.status >= 200 && l.last.status < 300 ? 'ok' : 'er'} title={l.last.error}>{`${fmtTime(l.last.at)} · ${l.last.status ?? tr('실패')}`}</Badge> : <span className="muted">{tr('없음')}</span>}</span>
                    <Menu
                      label="⋯"
                      items={[
                        {
                          label: tr('시험 보내기'),
                          onSelect: async () => {
                            try {
                              const x = await testWebhook(l.webhook);
                              toast(tr('{webhook} 시험 전송 · {status}', { webhook: l.webhook, status: x.status }));
                            } catch (e) {
                              toast(tr('{webhook} 시험 전송 실패', { webhook: l.webhook }));
                              void e;
                            }
                          },
                        },
                        { label: '', sep: true },
                        { label: tr('연결 끊기…'), danger: true, onSelect: () => setDel(l), disabledReason: canEdit ? undefined : tr('이 테넌트의 관리자 권한이 필요합니다') },
                      ]}
                    />
                  </div>
                );
              })
            ) : (
              <div className="gr muted" style={{ gridTemplateColumns: '1fr' }}>
                
                {tr('연결된 웹훅이 없습니다.')}
              </div>
            )}
          </div>
        )}
      </Load>
      <p className="small muted" style={{ margin: '10px 0 0' }}>
        
        {tr('조건: 5xx 비율 · 지연 p95 · 받을 컨테이너 0개 · 상태 검사 실패 · 인증서 없음/만료 임박 · 긴급 차단 걸림/풀림 · 분배 조건 묶음이 비어 기본으로 넘김. 같은 조건은 풀릴 때 한 번 더(회복) 부르고, 10분 안에 같은 알림은 묶습니다. 웹훅 자체(주소·서명 비밀)는')} <Link to="/incidents/hooks">{tr('장애 대응 › 웹훅')}</Link>{tr('에 한 번 등록하고 여기서는 연결만 합니다.')}
      </p>
      {add && <RouteHookDialog d={d} tenant={tenant} app={app} hooks={hq.data?.items ?? []} onClose={() => setAdd(false)} onDone={lq.refresh} />}
      {del && <UnlinkDialog l={del} onClose={() => setDel(undefined)} onDone={lq.refresh} />}
    </Card>
  );
}

function RouteHookDialog({ d, tenant, app, hooks, onClose, onDone }: { d: RouteDetail; tenant: string; app: string; hooks: Webhook[]; onClose: () => void; onDone: () => void }) {
  const toast = useToast();
  const routes = d.instance.routes.filter((r) => !r.redirect);
  const [route, setRoute] = useState(routes[0]?.id ?? '');
  const [ev, setEv] = useState('error-rate');
  const [limit, setLimit] = useState(2);
  const [mins, setMins] = useState(1);
  const usable = hooks.filter((w) => !w.tenant || w.tenant === tenant);
  const [hook, setHook] = useState(usable[0]?.name ?? '');
  const [recover, setRecover] = useState(true);
  const [group, setGroup] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>();
  const r = routes.find((x) => x.id === route);
  const threshold = ev === 'error-rate' || ev === 'latency';
  const badLimit = threshold && (ev === 'error-rate' ? !(limit > 0 && limit <= 100) : !(limit > 0 && limit <= 60000));
  const badMins = threshold && !(Number.isInteger(mins) && mins >= 1 && mins <= 60);
  const w = hooks.find((x) => x.name === hook);
  const save = async () => {
    setBusy(true);
    setError(undefined);
    try {
      await createLink({ point: 'ingress', scope: { tenant, app, route }, events: [ev], webhook: hook, ...(threshold ? { threshold: limit, minutes: mins } : {}), recover, group });
      toast(tr('{hook}{eulReul} {v} 장애에 연결했습니다.', { hook: hook, eulReul: eulReul(hook), v: r ? routeText(r) : app }));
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
      title={tr('장애 시 웹훅 연결')}
      width={560}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose}>
            
            {tr('취소')}
          </button>
          <button type="button"
            className="btn"
            disabled={!hook}
            onClick={async () => {
              try {
                const x = await testWebhook(hook);
                toast(tr('{hook} 시험 전송 · {status}', { hook: hook, status: x.status }));
              } catch {
                toast(tr('{hook} 시험 전송 실패', { hook: hook }));
              }
            }}
          >
            
            {tr('시험 보내기')}
          </button>
          <button type="button" className="btn primary" disabled={busy || !hook || !route || badLimit || badMins} onClick={() => void save()}>
            
            {tr('연결')}
          </button>
        </>
      }
    >
      <Field label={tr('경로 규칙')}>
        <select value={route} onChange={(e) => setRoute(e.target.value)}>
          {routes.map((x) => (
            <option key={x.id} value={x.id}>
              {routeText(x)} → {x.service}
            </option>
          ))}
        </select>
      </Field>
      <Field label={tr('언제')}>
        <select value={ev} onChange={(e) => (setEv(e.target.value), setLimit(e.target.value === 'latency' ? 1000 : 2))}>
          {ROUTE_EVENTS.map(([k, l]) => (
            <option key={k} value={k}>
              {l}
            </option>
          ))}
        </select>
      </Field>
      {threshold && (
        <div className="grid" style={{ gridTemplateColumns: '1fr 1fr', gap: 12 }}>
          <Field label={tr('기준')} error={badLimit ? (ev === 'error-rate' ? tr('0보다 크고 100% 이하') : '1~60000ms') : undefined}>
            <span style={{ display: 'flex', gap: 6, alignItems: 'center' }}>
              <input type="number" value={limit} onChange={(e) => setLimit(Number(e.target.value))} style={{ width: 90 }} /> {ev === 'error-rate' ? '%' : 'ms'}
            </span>
          </Field>
          <Field label={tr('지속 시간')} error={badMins ? tr('1~60분') : undefined}>
            <span style={{ display: 'flex', gap: 6, alignItems: 'center' }}>
              <input type="number" value={mins} onChange={(e) => setMins(Number(e.target.value))} style={{ width: 70 }} />  {tr('분')}
            </span>
          </Field>
        </div>
      )}
      <Field label={tr('부를 웹훅')}>
        <select value={hook} onChange={(e) => setHook(e.target.value)}>
          {usable.map((x) => (
            <option key={x.name} value={x.name}>
              {x.name} · {kindText(x)}
            </option>
          ))}
        </select>
      </Field>
      <div style={{ display: 'grid', gap: 6, marginBottom: 10 }}>
        <label className="check">
          <input type="checkbox" checked={recover} onChange={(e) => setRecover(e.target.checked)} />  {tr('회복될 때도 부르기')}
        </label>
        <label className="check">
          <input type="checkbox" checked={group} onChange={(e) => setGroup(e.target.checked)} />  {tr('10분 안 같은 알림은 묶기')}
        </label>
      </div>
      {w?.kind === 'internal' && <div className="note wa small">{tr('클러스터 내부 웹훅은 이 경로와 같은 망 장애에 함께 막힐 수 있습니다. 외부 호출 웹훅도 하나 연결해 두세요.')}</div>}
      <p className="small muted">{tr('목록에 없는 웹훅은 장애 대응 › 웹훅에서 먼저 등록합니다. 테넌트 사용자는 자기 테넌트가 등록한 웹훅과 시스템 관리자가 공개한 웹훅만 고를 수 있습니다.')}</p>
      {error !== undefined && <ErrorBand error={error} what={tr('연결하지 못했습니다')} />}
    </Dialog>
  );
}

function AppBlocks({ blocks, canNet, onRelease }: { blocks: IngressBlock[]; canNet: boolean; onRelease: (b: IngressBlock) => void }) {
  const cols = '1.6fr 1fr 1fr 70px';
  return (
    <Card title={tr('이 앱에 걸린 차단')}>
      {blocks.length ? (
        <div className="gtbl">
          <div className="gr th" style={{ gridTemplateColumns: cols }}>
            <span>{tr('범위')}</span>
            <span>{tr('응답')}</span>
            <span>{tr('누가 · 언제')}</span>
            <span />
          </div>
          {blocks.map((b) => (
            <div key={b.id} className="gr blk" style={{ gridTemplateColumns: cols }}>
              <span>
                {b.scope.kind === 'route' ? (
                  <>
                    
                    {tr('경로')} <span className="mono">{b.scope.prefix}</span>
                  </>
                ) : b.scope.kind === 'task' ? (
                  <>
                    
                    {tr('컨테이너')} <span className="mono">{b.scope.task}</span>
                  </>
                ) : b.scope.kind === 'source' ? (
                  <>
                    
                    {tr('출발지')} <span className="mono">{(b.scope.sources ?? []).join(', ')}</span>
                  </>
                ) : b.scope.kind === 'app' ? (
                  tr('앱 전체')
                ) : (
                  <span className="mono">{b.scope.host}</span>
                )}
              </span>
              <span>{b.scope.kind === 'task' ? tr('요청 안 보냄') : RESP_NAME[b.response]}</span>
              <span>
                {b.by} · {b.scope.kind === 'route' ? since(b.at) : fmtTime(b.at)}
              </span>
              <span>
                <button type="button" className="btn sm" disabled={!canNet} title={canNet ? undefined : NEED_NET} onClick={() => onRelease(b)}>
                  
                  {tr('해제')}
                </button>
              </span>
            </div>
          ))}
        </div>
      ) : (
        <p className="muted small" style={{ margin: 0 }}>
          
          {tr('걸린 차단이 없습니다.')}
        </p>
      )}
    </Card>
  );
}

function ErrorsCard({ d, canNet, onBlockSource }: { d: RouteDetail; canNet: boolean; onBlockSource: (cidr: string) => void }) {
  const [pick, setPick] = useState<RouteDetail['errors'][number]>();
  const node = (task: string) => d.instance.routes.flatMap((r) => r.backends).find((b) => b.task === task)?.node;
  return (
    <Card title={tr('최근 오류 요청 (표본)')}>
      <div className="code dark" style={{ padding: 0 }}>
        {d.errors.length ? (
          d.errors.map((e, k) => (
            <div key={k} role="button" tabIndex={0} className="mono small" style={{ padding: '4px 12px', cursor: 'pointer', whiteSpace: 'pre' }} onClick={() => setPick(e)} onKeyDown={(x) => x.key === 'Enter' && setPick(e)}>
              {`${hhmmss(e.at)}  ${e.status}  ${e.method.padEnd(5)}${e.path.padEnd(16)}${e.task.padEnd(7)}${e.reason}${e.ms >= 1000 ? `  ${(e.ms / 1000).toFixed(1)}s` : ''}`}
            </div>
          ))
        ) : (
          <div className="mono small" style={{ padding: '8px 12px' }}>
            
            {tr('최근 오류 요청이 없습니다.')}
          </div>
        )}
      </div>
      <p className="small muted" style={{ margin: '8px 0 0' }}>
        
        {tr('오류 응답만 최근 200개를 노드가 보관합니다(요청 본문·쿠키 없음, 출발지 IP 끝자리 가림).')}
      </p>
      {pick && (
        <Drawer
          title={
            <>
              {hhmmss(pick.at)} {pick.method} {pick.path} → {pick.status}
            </>
          }
          onClose={() => setPick(undefined)}
        >
          <div className="kv2" style={{ gridTemplateColumns: '90px minmax(0,1fr)', fontSize: 13 }}>
            <span className="muted">{tr('컨테이너')}</span>
            <span>
              {pick.task} @ {node(pick.task) ? nodeName(node(pick.task)!) : '—'}
            </span>
            <span className="muted">{tr('실패')}</span>
            <span>
              {pick.reason}
              {pick.ms ? ` (${pick.ms >= 1000 ? tr('{v}초', { v: (pick.ms / 1000).toFixed(1) }) : `${pick.ms}ms`})` : ''}
            </span>
            <span className="muted">{tr('출발지')}</span>
            <span className="mono">{pick.source}</span>
            <span className="muted">{tr('헤더')}</span>
            <span>{tr('user-agent만 · 쿠키·본문 없음')}</span>
          </div>
          <div style={{ marginTop: 14 }}>
            <button type="button"
              className="btn stop"
              disabled={!canNet}
              title={canNet ? undefined : NEED_NET}
              onClick={() => {
                const src = cidr24(pick.source);
                setPick(undefined);
                onBlockSource(src);
              }}
            >
              
              {tr('이 출발지 차단…')}
            </button>
          </div>
        </Drawer>
      )}
    </Card>
  );
}

/** 비우는 중 배지 글: 남은 기다림 시간과 마지막 노드 여부 */
function drainText(ins: IngressInstance) {
  const left = ins.drainDeadline ? Math.ceil((Date.parse(ins.drainDeadline) - Date.now()) / 1000) : undefined;
  const t = left === undefined ? tr('비우는 중') : left > 0 ? tr('비우는 중 · {v} 뒤 남은 요청 끊음', { v: left >= 60 ? tr('{v}분', { v: Math.ceil(left / 60) }) : tr('{left}초', { left: left }) }) : tr('비움 · 남은 요청 끊음');
  return ins.lastMapping ? tr('{t} · 마지막 노드', { t: t }) : t;
}

function DrainDialog({ tenant, app, ins, undo, onClose, onDone }: { tenant: string; app: string; ins: IngressInstance; undo: boolean; onClose: () => void; onDone: () => void }) {
  const toast = useToast();
  const m = useMutation();
  const [secs, setSecs] = useState(30);
  const stale = m.op?.state === 'failed' && m.op.resultCode === 1;
  const badSecs = !undo && (!Number.isInteger(secs) || secs < 1 || secs > 3600);
  const applied = m.op?.state === 'applied';
  useEffect(() => {
    if (!applied) return;
    toast(undo ? tr('{app}의 비우기를 풀었습니다. 다시 새 연결을 받습니다.', { app: app }) : tr('{app}{eulReul} 비우는 중입니다. 작업 기록에서 진행을 봅니다.', { app: app, eulReul: eulReul(app) }));
    onDone();
    onClose();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [applied]);
  // revision은 이 앱 비우기 기록의 revision(처음은 0). 다른 사람이 먼저 바꾸면 거절된다.
  const body = { node: ins.node, revision: ins.drainRevision ?? 0, ...(undo ? {} : { drainSeconds: secs }) };
  return (
    <ConfirmDialog
      title={undo ? tr('{app} 비우기를 풀까요?', { app: app }) : tr('{app} 인그레스를 비울까요?', { app: app })}
      target={app}
      actionLabel={undo ? tr('비우기 해제') : tr('비우기')}
      busy={m.busy || badSecs}
      onClose={onClose}
      onConfirm={async () => {
        if (m.error || (m.op && m.op.state !== 'applied')) m.reset();
        await m.run(drainPath(tenant, app), body, undo ? 'DELETE' : 'POST');
      }}
    >
      {undo ? (
        <p><NodeName id={ins.node} />{tr('의 이 인스턴스가 같은 설정으로 다시 새 연결을 받습니다.')}</p>
      ) : (
        <>
          <p><NodeName id={ins.node} />{tr('에서 새 연결을 받지 않고, 열린 요청은 정한 시간까지 끝내게 둡니다. 시간이 되면 남은 요청을 끊습니다. 비우는 동안 이 인스턴스는 준비 안 됨으로 보입니다.')}</p>
          <Field label={tr('열린 요청을 기다릴 시간(초)')} hint={tr('기본 30초, 최대 3600초')}>
            <input className="input mono" type="number" min={1} max={3600} value={secs} onChange={(e) => setSecs(Number(e.target.value))} style={{ width: 120 }} />
          </Field>
          {ins.lastMapping && <div className="note wa small">{tr('이 앱이 외부에 노출된 마지막 노드입니다. 비우면 외부에서 이 앱에 닿을 곳이 없어집니다(앱과 설정은 지우지 않음).')}</div>}
        </>
      )}
      {stale && <div className="note wa small">{tr('그사이 이 앱의 비우기 설정이 바뀌었습니다. 창을 닫고 다시 열어 주세요.')}</div>}
      {m.op && m.op.state !== 'applied' && !stale && <OpPanel op={m.op} onChange={m.setOp} />}
      <MutationError error={m.error} />
    </ConfirmDialog>
  );
}
