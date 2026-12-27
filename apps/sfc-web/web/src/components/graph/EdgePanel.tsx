// SPDX-License-Identifier: Apache-2.0

/** 선(서비스의 연결·인그레스 경로) 하나의 칸. 그래프와 앱 편집 폼이 같이 쓴다. */
import { tr } from '../../i18n';
import type { AppGraph, EdgeKind, GEdge, GNode } from '../../lib/appGraph';
import { NODE_KIND, idItems } from '../../lib/pickSources';
import { Pick } from '../Selector';
import { Field } from '../ui';

export const EDGE_LABEL: Record<EdgeKind, string> = { network: tr('망 연결'), volume: tr('마운트'), secret: tr('비밀값 공급'), depends: tr('시작 순서'), route: tr('인그레스 경로') };

export const defaultProps = (kind: EdgeKind, to: GNode): GEdge['props'] => {
  switch (kind) {
    case 'volume':
      return { target: `/data/${to.name}`, readOnly: false };
    case 'secret':
      return { mode: 'file', envName: '' };
    case 'route':
      return { path: '/', port: to.service?.ports[0]?.split(':').pop()?.split('/')[0] ?? '', node: to.service?.node ?? '', gateway: 'external' };
    case 'network':
      return { alias: '' };
    default:
      return {};
  }
};

export function EdgePanel({ e, graph, nodes, readOnly, onChange }: { e: GEdge; graph: AppGraph; nodes: string[]; readOnly: boolean; onChange: (p: GEdge['props']) => void }) {
  const from = graph.nodes.find((n) => n.id === e.from)!;
  const to = graph.nodes.find((n) => n.id === e.to)!;
  const p = e.props;
  return (
    <div className="form" style={{ gap: 10 }}>
      <b>
        {EDGE_LABEL[e.kind]}: {from.name} → {to.name}
      </b>
      {e.kind === 'network' && (
        <Field label={tr('별칭')} hint={tr('이 망에서 이 서비스를 부를 다른 이름. 비우면 서비스 이름만')}>
          <input value={p.alias ?? ''} disabled={readOnly} onChange={(x) => onChange({ alias: x.target.value })} />
        </Field>
      )}
      {e.kind === 'volume' && (
        <>
          <Field label={tr('마운트 경로')}>
            <input value={p.target ?? ''} disabled={readOnly} onChange={(x) => onChange({ target: x.target.value })} />
          </Field>
          <label className="row small">
            <input type="checkbox" checked={!!p.readOnly} disabled={readOnly} onChange={(x) => onChange({ readOnly: x.target.checked })} />  {tr('읽기 전용')}
          </label>
        </>
      )}
      {e.kind === 'secret' && (
        <>
          <Field label={tr('공급 방식')}>
            <select value={p.mode ?? 'file'} disabled={readOnly} onChange={(x) => onChange({ mode: x.target.value as 'file' | 'file+env', envName: x.target.value === 'file+env' ? p.envName || `${to.name.replace(/[^A-Za-z0-9]/g, '_').toUpperCase()}_FILE` : '' })}>
              <option value="file">{tr('파일로 넣기')}</option>
              <option value="file+env">{tr('파일 + 경로 변수')}</option>
              <option value="env" disabled>
                
                {tr('환경 변수 값으로 넣기')}
              </option>
              <option value="path" disabled>
                
                {tr('지정 경로에 파일')}
              </option>
            </select>
          </Field>
          <Field label={tr('파일 이름')} hint={tr('비우면 /run/secrets/{name}', { name: to.name })}>
            <input value={p.target ?? ''} disabled={readOnly} onChange={(x) => onChange({ target: x.target.value || undefined })} />
          </Field>
          {p.mode === 'file+env' && (
            <Field label={tr('경로 변수 이름')} hint={tr('이 환경 변수에 파일 경로가 들어갑니다')}>
              <input value={p.envName ?? ''} disabled={readOnly} onChange={(x) => onChange({ envName: x.target.value })} />
            </Field>
          )}
        </>
      )}
      {e.kind === 'route' && (
        <>
          <Field label={tr('경로(앞부분)')}>
            <input value={p.path ?? '/'} disabled={readOnly} onChange={(x) => onChange({ path: x.target.value })} />
          </Field>
          <Field label={tr('서비스 포트')}>
            <input value={p.port ?? ''} disabled={readOnly} onChange={(x) => onChange({ port: x.target.value })} style={{ width: 100 }} />
          </Field>
          <Field label={tr('여는 노드')} hint={tr('이 경로를 받는 게이트웨이가 있는 노드')}>
            <Pick kind={NODE_KIND} items={idItems([...new Set([...nodes, ...(p.node ? [p.node] : [])])])} value={p.node ?? ''} readOnly={readOnly} onChange={(node) => onChange({ node })} where={tr('그래프 › 여는 노드')} />
          </Field>
          <Field label={tr('게이트웨이')}>
            <select value={p.gateway ?? 'external'} disabled={readOnly} onChange={(x) => onChange({ gateway: x.target.value as 'local' | 'external' })}>
              <option value="external">{tr('외부망')}</option>
              <option value="local">{tr('로컬망')}</option>
            </select>
          </Field>
        </>
      )}
      {e.kind === 'depends' && <p className="small muted" style={{ margin: 0 }}>{to.name}{tr('을 먼저 띄운 뒤')} {from.name}{tr('을 띄웁니다.')}</p>}
    </div>
  );
}
