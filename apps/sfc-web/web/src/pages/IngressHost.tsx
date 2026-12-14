// SPDX-License-Identifier: Apache-2.0

import { useMemo } from 'react';
import { Link, useParams } from 'react-router-dom';
import { ingress, routeCertError, routeCertText, type IngressRoute } from '../api/ingress';
import { Badge, Card, KV, PageHeader } from '../components/ui';
import { Load } from '../components/states';
import { Refresh } from '../components/Refresh';
import { RelatedStrip } from '../components/RelatedStrip';
import { paths } from '../lib/paths';
import { ingressHostRelations } from '../lib/relations';
import { useNodeName } from '../lib/nodeNames';
import { usePoll } from '../lib/usePoll';
import { usePhone } from '../lib/viewport';
import { ingressLive } from '../lib/liveTopics';
import { tr } from '../i18n';
import { NoTenant } from './Deploy';

/** 인그레스 호스트 하나의 허브 (UI 개편 P3 3/4): 머리 · 관련 줄 · 받는 노드별 규칙과 backend. 이미 읽는 인그레스 보기만 쓴다 */
export function IngressHostPage() {
  const { tenant = '', app = '', host = '' } = useParams();
  const phone = usePhone();
  const nodeLabelOf = useNodeName();
  const q = usePoll((s) => ingress({ tenant }, s), [tenant], 0, ingressLive(tenant));
  const instances = q.data?.instances;
  const mine = useMemo(() => (instances ?? []).filter((i) => i.tenant === tenant && i.app === app), [instances, tenant, app]);
  const rules = useMemo(() => mine.flatMap((i) => i.routes.filter((r) => r.host === host).map((r) => ({ node: i.node, ready: i.ready, draining: i.draining, r }))), [mine, host]);
  const relations = useMemo(() => ingressHostRelations(tenant, app, host, instances ?? [], nodeLabelOf), [tenant, app, host, instances, nodeLabelOf]);
  if (!tenant) return <NoTenant />;
  const blocked = rules.some((x) => x.r.blocked);
  const down = rules.some((x) => !x.ready);
  return (
    <>
      <PageHeader
        crumbs={
          <>
            <Link to={paths.ingress(tenant)}>{tr('인그레스')}</Link> › <Link to={paths.ingressApp(tenant, app)}>{app}</Link> › {host}
          </>
        }
        title={
          <span className="row">
            {host} {rules.length > 0 && (blocked ? <Badge tone="er">{tr('차단됨')}</Badge> : down ? <Badge tone="wa">{tr('준비 안 됨')}</Badge> : <Badge tone="ok">{tr('활성')}</Badge>)}
          </span>
        }
        sub={app}
        actions={
          <>
            <Refresh q={q} />
            <Link className="btn" to={paths.ingressApp(tenant, app)}>
              {tr('앱의 경로 규칙')}
            </Link>
          </>
        }
      />
      {!phone && <RelatedStrip relations={relations} />}
      <Load q={q} what={tr('인그레스를 불러오지 못했습니다')}>
        {() =>
          rules.length === 0 ? (
            <Card title={tr('이 호스트')}>
              <span className="small muted">
                {tr('아직 이 호스트의 규칙을 읽지 못했거나 지워졌습니다. 노드가 보고하면 이 화면이 바뀝니다.')} <Link to={paths.ingressApp(tenant, app)}>{tr('앱의 경로 규칙')}</Link>
              </span>
            </Card>
          ) : (
            <>
              {rules.map(({ node, r }) => (
                <HostRule key={`${node}/${r.id}`} node={node} label={nodeLabelOf(node)} r={r} />
              ))}
            </>
          )
        }
      </Load>
    </>
  );
}

function HostRule({ node, label, r }: { node: string; label: string; r: IngressRoute }) {
  const certError = routeCertError(r);
  return (
    <Card title={`${label} · ${r.prefix || '/'}`}>
      <KV
        items={[
          [tr('노드'), <Link to={paths.node(node)}>{label}</Link>],
          [tr('받는 포트'), String(r.port)],
          [tr('서비스'), r.service ? `${r.service}${r.servicePort ? `:${r.servicePort}` : ''}` : r.redirect ? `→ ${r.redirect}` : '—'],
          [tr('인증서'), certError ? <Badge tone="er">{certError}</Badge> : routeCertText(r) || '—'],
          [tr('초당 요청'), String(r.rps)],
        ]}
      />
      {r.backends.length > 0 && (
        <div className="table-wrap">
          <table className="tbl">
            <thead>
              <tr>
                <th>{tr('작업')}</th>
                <th>{tr('노드')}</th>
                <th>{tr('주소')}</th>
                <th>{tr('상태')}</th>
              </tr>
            </thead>
            <tbody>
              {r.backends.map((b) => (
                <tr key={b.id ?? `${b.task}/${b.address}:${b.port}`}>
                  <td>{b.task}</td>
                  <td>{b.node}</td>
                  <td className="mono">
                    {b.address}:{b.port}
                  </td>
                  <td>{b.blocked ? <Badge tone="er">{tr('차단됨')}</Badge> : b.health.ok ? <Badge tone="ok">{tr('정상')}</Badge> : <Badge tone="er">{b.health.error || tr('이상')}</Badge>}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </Card>
  );
}
