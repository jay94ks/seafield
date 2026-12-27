// SPDX-License-Identifier: Apache-2.0

/**
 * 배포된 앱을 폼으로 고친다. 원문은 app.yaml이고 폼은 그 값을 읽어 보인다. 칸을 고치면 그 자리만 바꾼다
 * (lib/appGraph). 서비스 칸은 그래프의 속성 칸과 같다.
 */
import { useMemo, useState } from 'react';
import { tr } from '../i18n';
import { checkGraph, edgeId, graphToYaml, nodeId, yamlToGraph, type AppGraph, type EdgeKind, type GNode } from '../lib/appGraph';
import { addLink, edgeKey, removeEdge, removeService } from '../lib/appEdit';
import { defaultProps, EDGE_LABEL, EdgePanel } from './graph/EdgePanel';
import { useGraphChoices } from './graph/GraphView';
import { ServiceInspector } from './graph/ServiceInspector';
import { Card } from './ui';

const LINKS: [Exclude<EdgeKind, 'route'>, string][] = [
  ['network', tr('망 연결')],
  ['volume', tr('저장소 연결')],
  ['secret', tr('비밀값 연결')],
  ['depends', tr('먼저 띄울 서비스')],
];

function AddSelect({ label, options, onPick }: { label: string; options: string[]; onPick: (v: string) => void }) {
  if (!options.length) return null;
  return (
    <select value="" aria-label={label} onChange={(e) => e.target.value && onPick(e.target.value)}>
      <option value="">＋ {label}</option>
      {options.map((o) => (
        <option key={o} value={o}>
          {o}
        </option>
      ))}
    </select>
  );
}

export function AppEditForm({ tenant, yaml, onChange }: { tenant: string; yaml: string; onChange: (y: string) => void }) {
  const choices = useGraphChoices(tenant);
  const parsed = useMemo(() => {
    try {
      return { graph: yamlToGraph(yaml) };
    } catch (e) {
      return { error: e instanceof Error ? e.message : String(e) };
    }
  }, [yaml]);
  const [name, setName] = useState('');
  const g = parsed.graph;
  if (!g)
    return (
      <div className="note er small">
        {tr('app.yaml을 읽지 못해 그래프를 바꾸지 않았습니다:')} {parsed.error}
      </div>
    );
  const commit = (next: AppGraph) => onChange(graphToYaml(next, yaml));
  const services = g.nodes.filter((n) => n.kind === 'service');
  const hosts = g.nodes.filter((n) => n.kind === 'ingress');
  const patch = (id: string, p: Partial<NonNullable<GNode['service']>>) => commit({ ...g, nodes: g.nodes.map((n) => (n.id === id ? { ...n, service: { ...n.service!, ...p } } : n)) });
  const edge = (id: string) => (p: object) => commit({ ...g, edges: g.edges.map((e) => (e.id === id ? { ...e, props: { ...e.props, ...p } } : e)) });
  const edgeRow = (e: AppGraph['edges'][number]) => (
    <div key={edgeKey(g, e)} className="col" style={{ gap: 6, borderTop: '1px solid var(--line)', paddingTop: 8 }}>
      <EdgePanel e={e} graph={g} nodes={choices.nodes} readOnly={false} onChange={edge(e.id)} />
      <button type="button" className="btn ghost sm" style={{ alignSelf: 'flex-start' }} onClick={() => commit(removeEdge(g, e.id))}>
        {tr('연결 빼기')}
      </button>
    </div>
  );
  const pool = (k: EdgeKind, from: GNode) => {
    const used = new Set(g.edges.filter((e) => e.from === from.id && e.kind === k).map((e) => g.nodes.find((n) => n.id === e.to)!.name));
    const all = k === 'network' ? choices.networks : k === 'volume' ? choices.volumes : k === 'secret' ? choices.secrets : services.map((n) => n.name).filter((n) => n !== from.name);
    return all.filter((n) => !used.has(n));
  };
  const addService = () => {
    const n = name.trim();
    if (!n || services.some((s) => s.name === n)) return;
    commit({ ...g, nodes: [...g.nodes, { id: nodeId('service', n), kind: 'service', name: n, service: { image: '', replicas: 1, ports: [], node: '' } }] });
    setName('');
  };
  const issues = checkGraph(g, choices.networks.length ? choices : undefined);
  return (
    <div className="col" style={{ gap: 16 }}>
      {services.map((n) => (
        <Card
          key={n.id}
          title={tr('서비스 {p0}', { p0: n.name })}
          actions={
            services.length > 1 && (
              <button type="button" className="btn sm danger" onClick={() => commit(removeService(g, n.id))}>
                {tr('서비스 빼기')}
              </button>
            )
          }
        >
          <div className="grid-2">
            <div className="col" style={{ gap: 10 }}>
              <ServiceInspector s={n.service!} nodes={choices.nodes} readOnly={false} onChange={(p) => patch(n.id, p)} />
            </div>
            <div className="col" style={{ gap: 10 }}>
              {g.edges.filter((e) => e.from === n.id).map(edgeRow)}
              <div className="row">
                {LINKS.map(([k]) => (
                  <AddSelect key={k} label={EDGE_LABEL[k]} options={pool(k, n)} onPick={(to) => commit(addLink(g, k, n.id, to, edgeId(), defaultProps))} />
                ))}
              </div>
            </div>
          </div>
        </Card>
      ))}
      <div className="row">
        <input value={name} placeholder={tr('서비스 이름')} aria-label={tr('서비스 이름')} onChange={(e) => setName(e.target.value)} />
        <button type="button" className="btn sm" disabled={!name.trim()} onClick={addService}>
          {tr('＋ 서비스 추가')}
        </button>
      </div>
      {!!hosts.length && (
        <Card title={tr('인그레스 · 경로 규칙')}>
          {hosts.map((h) => (
            <div key={h.id} className="col" style={{ gap: 8 }}>
              <b className="mono">{h.name}</b>
              {g.edges.filter((e) => e.from === h.id).map(edgeRow)}
            </div>
          ))}
        </Card>
      )}
      {!!issues.length && (
        <ul className="small" style={{ margin: 0, paddingLeft: 18 }}>
          {issues.map((i, k) => (
            <li key={k} style={{ color: i.level === 'error' ? 'var(--er)' : 'var(--wa)' }}>
              {i.text}
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}
