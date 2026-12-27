// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import YAML from 'yaml';
import model from '../../../../../internal/deployment/compose_model.go?raw';
import forms from '../../../../../internal/deployment/app_yaml.go?raw';
import { portsEdit, SERVICE_FIELDS, unsplittable } from './appFields';
import { checkGraph, graphToYaml, nodeId, yamlToGraph, type AppGraph } from './appGraph';

const tags = (source: string, type: string) => {
  const body = source.slice(source.indexOf(`type ${type} struct {`));
  return [...body.slice(0, body.indexOf('\n}')).matchAll(/yaml:"([a-z_]+)/g)].map((m) => m[1]);
};

const SRC = `name: a
services:
  web:
    image: nginx # 앞단
    command: [nginx, -g, daemon off;]
    cpus: 0.5
    environment:
      A: "1" # 첫째
      B: two
      F: /run/secrets/pw
    secrets: [pw]
    healthcheck:
      test: ["CMD", "true"]
secrets:
  pw: { external: true }
`;

const changedLines = (a: string, b: string) => {
  const before = a.split('\n');
  const after = b.split('\n');
  return [...before.filter((l) => !after.includes(l)).map((l) => `-${l.trim()}`), ...after.filter((l) => !before.includes(l)).map((l) => `+${l.trim()}`)];
};
const web = (g: AppGraph) => g.nodes.find((n) => n.id === nodeId('service', 'web'))!;

describe('서비스 칸 목록', () => {
  it('파서가 받는 서비스 키가 모두 있다', () => {
    const have = new Set(SERVICE_FIELDS.map((f) => f.key.split('.').slice(0, f.key.startsWith('x-sfc.') ? 2 : 1).join('.')));
    const service = tags(model, 'ComposeService').filter((k) => k !== 'x');
    const extension = tags(forms, 'serviceExtensionYAML').map((k) => `x-sfc.${k}`);
    expect(service.length).toBeGreaterThan(20);
    expect([...service, ...extension].filter((k) => !have.has(k))).toEqual([]);
  });

  it('고치지 않으면 원문 그대로, 한 칸을 고치면 그 줄만 바뀐다', () => {
    const g = yamlToGraph(SRC);
    const plain = graphToYaml(g, SRC);
    expect(changedLines(SRC, plain)).toEqual([]);
    web(g).service!.fields!.cpus = '1';
    expect(changedLines(plain, graphToYaml(g, SRC))).toEqual(['-cpus: 0.5', '+cpus: "1"']);
  });

  it('환경 변수는 바뀐 키만 쓰고 비밀값 경로 변수는 남긴다', () => {
    const g = yamlToGraph(SRC);
    expect(web(g).service!.env).toEqual([
      ['A', '1'],
      ['B', 'two'],
    ]);
    web(g).service!.env = [
      ['A', '1'],
      ['B', 'three'],
    ];
    expect(changedLines(SRC, graphToYaml(g, SRC))).toEqual(['-B: two', '+B: three']);
  });

  it('지운 칸은 빈 묶음을 남기지 않는다', () => {
    const src = 'name: a\nservices:\n  web:\n    image: nginx\n    logging:\n      driver: local\n';
    const g = yamlToGraph(src);
    delete web(g).service!.fields!['logging.driver'];
    expect(graphToYaml(g, src)).toBe('name: a\nservices:\n  web:\n    image: nginx\n');
  });

  it('상태 검사처럼 화면에 없는 값은 파일에서 고치는 칸으로 보인다', () => {
    const src = SRC.replace('    image: nginx # 앞단\n', '    image: nginx # 앞단\n    x-sfc: { ready: healthcheck }\n');
    expect(web(yamlToGraph(src)).service!.fileOnly!.map((x) => x.key)).toEqual(['x-sfc.ready']);
  });

  it('상태 검사 칸은 healthcheck에 쓴다', () => {
    const g = yamlToGraph(SRC);
    web(g).service!.fields!['healthcheck.retries'] = 5;
    expect(changedLines(SRC, graphToYaml(g, SRC))).toEqual(['+retries: 5']);
  });

  it('파일의 deploy는 배포 전에 알린다', () => {
    const g = yamlToGraph('name: a\nservices:\n  web:\n    image: nginx\n    deploy: { replicas: 2 }\n');
    expect(checkGraph(g).some((i) => i.level === 'error' && i.text.includes('deploy'))).toBe(true);
  });

  it('괄호 안 띄어쓰기를 고친 값이 원문 줄로 되돌아가지 않는다', () => {
    const src = 'name: a\nservices:\n  web:\n    image: nginx\n    environment:\n      LIST: x[ a ]\n';
    const g = yamlToGraph(src);
    web(g).service!.env = [['LIST', 'x[a]']];
    expect(YAML.parse(graphToYaml(g, src)).services.web.environment.LIST).toBe('x[a]');
  });

  it('손대지 않은 포트 칸은 쓰지 않는다', () => {
    expect(portsEdit('80:80', '80:80')).toBeUndefined();
    expect(portsEdit('80:80', '80:80, 443')).toEqual(['80:80', '443']);
  });

  it('문자열 검사 명령은 고친 뒤에도 문자열이다', () => {
    const src = 'name: a\nservices:\n  web:\n    image: nginx\n    healthcheck:\n      test: curl -f http://localhost/\n';
    const g = yamlToGraph(src);
    web(g).service!.fields!['healthcheck.test'] = 'curl -f http://localhost/ok';
    expect(YAML.parse(graphToYaml(g, src)).services.web.healthcheck.test).toBe('curl -f http://localhost/ok');
  });

  it('여러 줄 인자가 있는 command는 파일에서만 고치고, 다른 칸을 고쳐도 그대로다', () => {
    const src = 'name: a\nservices:\n  web:\n    image: nginx\n    command:\n      - sh\n      - -c\n      - |\n        echo a\n        echo b\n';
    const g = yamlToGraph(src);
    const command = web(g).service!.fields!.command;
    expect(unsplittable(SERVICE_FIELDS.find((f) => f.key === 'command')!, command)).toBe(true);
    expect(web(g).service!.fileOnly!.map((x) => x.key)).toEqual(['command']);
    web(g).service!.fields!.cpus = '1';
    expect(YAML.parse(graphToYaml(g, src)).services.web.command).toEqual(command);
  });
});
