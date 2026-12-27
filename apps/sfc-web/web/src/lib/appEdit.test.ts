// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import YAML from 'yaml';
import { addLink, edgeKey, removeEdge, removeService } from './appEdit';
import { graphToYaml, yamlToGraph } from './appGraph';

const SRC = `name: a
services:
  web:
    image: nginx # 앞단
    networks: [front]
  worker:
    image: php
    networks: [front]
networks:
  front: { external: true }
`;

describe('앱 편집 폼', () => {
  it('저장소를 이으면 그 서비스와 선언만 늘고 주석은 남는다', () => {
    const g = yamlToGraph(SRC);
    const out = graphToYaml(addLink(g, 'volume', 'service:web', 'data', 'x1', () => ({ target: '/data' })), SRC);
    const doc = YAML.parse(out);
    expect(doc.services.web.volumes).toEqual(['data:/data']);
    expect(doc.volumes).toEqual({ data: { external: true } });
    expect(out).toContain('image: nginx # 앞단');
  });

  it('마지막 연결을 빼면 선언도 빠지고, 남은 연결이 있으면 둔다', () => {
    const g = yamlToGraph(SRC);
    const [first, second] = g.edges;
    const one = removeEdge(g, first.id);
    expect(YAML.parse(graphToYaml(one, SRC)).networks).toEqual({ front: { external: true } });
    expect(YAML.parse(graphToYaml(removeEdge(one, second.id), SRC)).networks).toBeUndefined();
  });

  it('서비스를 빼면 다른 서비스는 그대로다', () => {
    const out = graphToYaml(removeService(yamlToGraph(SRC), 'service:worker'), SRC);
    expect(Object.keys(YAML.parse(out).services)).toEqual(['web']);
    expect(out).toContain('image: nginx # 앞단');
  });

  it('마운트 경로에 두 글자를 쳐도 그 줄의 키는 같다', () => {
    let yaml = graphToYaml(addLink(yamlToGraph(SRC), 'volume', 'service:web', 'data', 'x1', () => ({ target: '/d' })), SRC);
    const keys: string[] = [];
    for (const target of ['/d', '/da', '/dat']) {
      const g = yamlToGraph(yaml);
      const next = { ...g, edges: g.edges.map((e) => (e.kind === 'volume' ? { ...e, props: { ...e.props, target } } : e)) };
      yaml = graphToYaml(next, yaml);
      const read = yamlToGraph(yaml);
      keys.push(edgeKey(read, read.edges.find((e) => e.kind === 'volume')!));
    }
    expect(new Set(keys).size).toBe(1);
  });
});
