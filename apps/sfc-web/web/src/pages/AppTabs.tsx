// SPDX-License-Identifier: Apache-2.0

// 앱 상세 v2의 새 탭: 인그레스 · 바깥 연결 (캔버스 v2 TenantAppIngress, Map '앱 상세 탭').
import { useState } from 'react';
import { Link, useNavigate } from 'react-router-dom';
import { ingress, GW_NAME, routeCertError, type IngressInstance, type IngressRoute } from '../api/ingress';
import { EGRESS, egress } from '../api/egress';
import type { AppView } from '../api/types';
import { Badge, Card } from '../components/ui';
import { DataTable, type Column } from '../components/DataTable';
import { Load } from '../components/states';
import { Menu } from '../components/Menu';
import { usePoll } from '../lib/usePoll';
import { ingressLive } from '../lib/liveTopics';
import { TargetSlotsCard } from './IngressTree';
import { AppEgressBody } from './NetworkEgress';
import { tr } from '../i18n';
import { NodeName } from '../lib/nodeNames';

const enc = encodeURIComponent;

interface Row {
  key: string;
  inst: IngressInstance;
  r: IngressRoute;
  state: 'ok' | 'cert' | 'blocked' | 'down' | 'unknown';
}

const STATE: Record<Row['state'], [string, string]> = {
  ok: ['ok', tr('서비스 중')],
  cert: ['wa', tr('인증서 기다림')],
  blocked: ['er', tr('차단됨')],
  down: ['er', tr('받는 컨테이너 없음')],
  unknown: ['un', tr('확인 불가')],
};

function rowState(inst: IngressInstance, r: IngressRoute): Row['state'] {
  if (inst.observed === false) return 'unknown';
  if (r.blocked) return 'blocked';
  if (routeCertError(r)) return 'cert';
  if (r.backends.length > 0 && !r.backends.some((b) => b.health.ok && !b.blocked)) return 'down';
  return 'ok';
}

const pct = (x?: number) => (x === undefined ? '' : ` · ${tr('오류')} ${(x * 100).toFixed(x < 0.01 ? 1 : 0)}%`);
const rate = (x: number) => (x >= 10 ? x.toFixed(0) : x.toFixed(1));

/** 앱 상세 › 인그레스: 이 앱으로 들어오는 경로와 받는 컨테이너 */
export function AppIngressTab({ a }: { a: AppView }) {
  const navigate = useNavigate();
  const q = usePoll((s) => ingress({ tenant: a.tenant }, s), [a.tenant], 30_000, ingressLive(a.tenant));
  const [chip, setChip] = useState<'' | 'external' | 'local' | 'problem'>('');
  const detail = (inst: IngressInstance) => `/shared/ingress/${enc(a.tenant)}/${enc(a.app)}?node=${enc(inst.node)}`;
  return (
    <Load q={q} what={tr('인그레스 경로를 불러오지 못했습니다')}>
      {(v) => {
        const insts = v.instances.filter((i) => i.tenant === a.tenant && i.app === a.app);
        const rows: Row[] = insts.flatMap((inst) => inst.routes.map((r) => ({ key: `${inst.node}/${r.id}`, inst, r, state: rowState(inst, r) })));
        const count = { external: rows.filter((x) => x.r.gateway === 'external').length, local: rows.filter((x) => x.r.gateway === 'local').length, problem: rows.filter((x) => x.state !== 'ok').length };
        const shown = rows.filter((x) => (chip === '' ? true : chip === 'problem' ? x.state !== 'ok' : x.r.gateway === chip));
        const chipBtn = (k: typeof chip, label: string, n: number) => (
          <button key={k || 'all'} type="button" className={`chip${chip === k ? ' on' : ''}`} aria-pressed={chip === k} onClick={() => setChip(k)}>
            {label} {n}
          </button>
        );
        const cols: Column<Row>[] = [
          { key: 'host', header: tr('host · 경로'), value: (x) => `${x.r.host}${x.r.prefix}`, render: (x) => <span className="mono">{x.r.host} {x.r.prefix || '/'}</span> },
          { key: 'svc', header: tr('서비스 · 포트'), value: (x) => x.r.service ?? '', render: (x) => (x.r.redirect ? <span className="muted">→ {x.r.redirect}</span> : <span className="mono">{x.r.service ?? '—'}{x.r.servicePort ? ` :${x.r.servicePort}` : ''}</span>) },
          { key: 'gw', header: tr('게이트웨이'), value: (x) => x.r.gateway, render: (x) => <span title={GW_NAME[x.r.gateway]}>{x.r.gateway} · <NodeName id={x.inst.node} /></span> },
          {
            key: 'state',
            header: tr('상태'),
            value: (x) => x.state,
            m: 'badge',
            render: (x) => (
              <Badge tone={STATE[x.state][0] as 'ok'} title={x.state === 'cert' ? routeCertError(x.r) : undefined}>
                {STATE[x.state][1]}
              </Badge>
            ),
          },
          { key: 'rps', header: tr('최근 1분'), value: (x) => x.r.rps, render: (x) => (x.inst.observed === false ? '—' : `${rate(x.r.rps)}/s${pct(x.r.err5xx)}`) },
          {
            key: 'backends',
            header: tr('받는 컨테이너'),
            value: (x) => x.r.backends.length,
            render: (x) => {
              const ok = x.r.backends.filter((b) => b.health.ok && !b.blocked).length;
              if (!x.r.backends.length) return '—';
              return (
                <span>
                  {x.r.backends.map((b) => b.task).join(', ') || '—'} <span className="muted">({ok}/{x.r.backends.length})</span>
                </span>
              );
            },
          },
          {
            key: 'menu',
            header: '',
            width: '48px',
            render: (x) => <Menu label={tr('경로 메뉴')} items={[{ label: tr('경로 상세'), onSelect: () => navigate(detail(x.inst)) }]} />,
          },
        ];
        // 받는 컨테이너: 경로마다 같은 컨테이너가 겹치므로 한 번씩
        const backends = new Map<string, { task: string; node: string; ok: boolean; blocked?: string; error?: string }>();
        for (const x of rows)
          for (const b of x.r.backends) {
            const cur = backends.get(b.task);
            backends.set(b.task, { task: b.task, node: b.node, ok: (cur?.ok ?? true) && b.health.ok, blocked: cur?.blocked ?? b.blocked, error: cur?.error ?? b.health.error });
          }
        return (
          <>
            <TargetSlotsCard tenant={a.tenant} kind="app" name={a.app} editTo={`/t/${enc(a.tenant)}/apps/${enc(a.app)}/edit`} />
            <span className="small muted">{tr('이 앱으로 들어오는 인그레스 경로입니다. 경로는 앱 정의(app.yaml)의 x-sfc.ingress에 저장되고, 더하거나 고치면 새 버전으로 배포됩니다.')}</span>
            <div className="row" style={{ gap: 8, flexWrap: 'wrap' }}>
              {chipBtn('', tr('전체'), rows.length)}
              {chipBtn('external', 'external', count.external)}
              {chipBtn('local', 'local', count.local)}
              {chipBtn('problem', tr('문제 있음'), count.problem)}
            </div>
            <Card title={tr('경로 ({n})', { n: shown.length })} flush>
              <DataTable rows={shown} columns={cols} rowKey={(x) => x.key} onRowClick={(x) => navigate(detail(x.inst))} emptyTitle={tr('이 앱으로 들어오는 경로가 없습니다')} />
            </Card>
            <span className="small muted">{tr('줄을 누르면 경로 상세(요청 수 · 오류 이유 · 차단 기록)가 열립니다.')}</span>
            {backends.size > 0 && (
              <Card title={tr('받는 컨테이너')}>
                <table className="tbl">
                  <thead>
                    <tr>
                      <th>{tr('컨테이너')}</th>
                      <th>{tr('노드')}</th>
                      <th>{tr('게이트웨이가 보는 상태')}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {[...backends.values()].map((b) => (
                      <tr key={b.task}>
                        <td className="mono">{b.task}</td>
                        <td><NodeName id={b.node} /></td>
                        <td>{b.blocked ? <Badge tone="er">{tr('차단됨')}</Badge> : b.ok ? <Badge tone="ok">{tr('받음')}</Badge> : <Badge tone="wa" title={b.error}>{tr('빠짐 · 상태 검사 실패')}</Badge>}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
                <span className="small muted">{tr('상태 검사를 통과한 컨테이너만 받습니다. 컨테이너별 경로는 컨테이너 상세 › 인그레스에서 봅니다.')}</span>
              </Card>
            )}
            <div className="else">
              <span>{tr('테넌트의 모든 경로는 테넌트 › 인그레스에서 한눈에 봅니다')}</span>
              <Link to={`/t/${enc(a.tenant)}/ingress`}>{tr('테넌트 › 인그레스 →')}</Link>
            </div>
          </>
        );
      }}
    </Load>
  );
}

/** 앱 상세 › 바깥 연결: 앱 단계 목록과 실제로 열린 대상 (앱 정의에서 바꾼다) */
export function AppEgressTab({ a }: { a: AppView }) {
  const q = usePoll((s) => egress(EGRESS.app(a.tenant, a.app), s), [a.tenant, a.app], 0);
  return (
    <Load q={q} what={tr('바깥 연결을 불러오지 못했습니다')}>
      {(v) => (
        <Card title={tr('바깥 연결')}>
          <AppEgressBody tenant={a.tenant} app={a.app} v={v} />
        </Card>
      )}
    </Load>
  );
}
