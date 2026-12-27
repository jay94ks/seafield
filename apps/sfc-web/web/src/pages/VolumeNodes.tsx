// SPDX-License-Identifier: Apache-2.0
import { Link } from 'react-router-dom';
import { volumeMounts, type VolumeMountRow } from '../api/endpoints';
import { Badge, Card, type Tone } from '../components/ui';
import { Refresh } from '../components/Refresh';
import { ApiError, noEndpoint } from '../api/client';
import { ErrorBand, FailedCard } from '../components/states';
import { useNodeName } from '../lib/nodeNames';
import { paths } from '../lib/paths';
import { usePoll } from '../lib/usePoll';
import { tr } from '../i18n';

/** 아직 안 붙은 것은 실패가 아닙니다. 까닭(error)이 있을 때만 주의로 보입니다 */
export function mountState(r: Pick<VolumeMountRow, 'state' | 'error'>): { tone: Tone; text: string } {
  if (r.state === 'attached') return { tone: 'ok', text: tr('연결됨') };
  if (r.state === 'detached') return { tone: r.error ? 'wa' : 'un', text: tr('연결 안 됨') };
  if (r.state === 'no-answer') return { tone: 'wa', text: tr('응답 없음') };
  return { tone: 'un', text: tr('알 수 없음') };
}

/** 저장소가 없어졌거나(404) 웹 데몬에 이 읽기가 없으면 카드를 숨깁니다. 그 밖의 실패는 보입니다 */
export const mountsGone = (e: unknown) => noEndpoint(e) || (e instanceof ApiError && e.status === 404);

/**
 * 다른 노드에서 이 저장소를 쓰는 노드. 화면을 열 때와 새로 고칠 때만 묻습니다.
 * 그런 노드가 없거나 서버가 알려 주지 못하면 카드를 내지 않습니다.
 */
export function VolumeNodes({ tenant, name, app }: { tenant: string; name: string; app?: string }) {
  const q = usePoll((s) => volumeMounts(tenant, name, app, s), [tenant, name, app], 0);
  const nodeLabelOf = useNodeName();
  const nodes = q.data?.nodes ?? [];
  const failed = !!q.error && !mountsGone(q.error);
  if (!nodes.length) return failed ? <FailedCard title={tr('연결된 노드')} error={q.error} onRetry={q.refreshByUser} /> : null;
  return (
    <Card title={tr('연결된 노드')} actions={<Refresh q={q} />}>
      {failed && <ErrorBand error={q.error} what={tr('읽지 못했습니다')} onRetry={q.refreshByUser} />}
      <table className="t">
        <thead>
          <tr>
            <th>{tr('노드')}</th>
            <th>{tr('쓰는 컨테이너')}</th>
            <th>{tr('상태')}</th>
          </tr>
        </thead>
        <tbody>
          {nodes.map((r) => {
            const st = mountState(r);
            return (
              <tr key={r.node}>
                <td>
                  <Link to={paths.node(r.node)}>{nodeLabelOf(r.node)}</Link>
                </td>
                <td>
                  {r.consumers}
                  {!r.writable && <span className="muted small"> {tr('(읽기만)')}</span>}
                </td>
                <td>
                  <Badge tone={st.tone}>{st.text}</Badge>
                  {r.error && <div className="small muted">{r.error}</div>}
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </Card>
  );
}
