// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import YAML from 'yaml';
import { attachableNodes, checkStandalone, emptyStandalone, pickStandaloneNode, importAppService, parseDur, quickShell, standaloneFromYaml, standaloneToObject, standaloneToYaml, standaloneRoot, rootNodes, rootBlocked, intersectNodes } from './standalone';

describe('단독 컨테이너 정의', () => {
  it('고정: 평평한 원문(name·lifetime·restart·mode + 서비스 칸 + x-sfc)', () => {
    const f = { ...emptyStandalone(), name: 'report-cron', image: 'registry.local/shop/report:2.1', node: 'node-b', command: '/app/report --every 1h', networks: [{ name: 'shop-back', alias: '' }], volumes: [{ name: 'reports', target: '/data/reports', readOnly: false }], cpus: '0.5', memory: '256 MiB' };
    const o = standaloneToObject(f);
    expect(o).toMatchObject({ name: 'report-cron', lifetime: 'fixed', restart: 'on-failure', mode: 'entrypoint', image: 'registry.local/shop/report:2.1', command: ['/app/report', '--every', '1h'], networks: { 'shop-back': {} }, volumes: ['reports:/data/reports'], cpus: '0.5', mem_limit: '256M', 'x-sfc': { node: 'node-b' } });
    expect(o).not.toHaveProperty('deploy');
    expect(o).not.toHaveProperty('ttl');
  });

  it('임시 쉘: ttl·grace, TTY+stdin, 기본 /bin/sh', () => {
    const o = standaloneToObject(quickShell('docker.io/library/busybox:1.36', 'shop-net', ''));
    expect(o).toMatchObject({ lifetime: 'temp', ttl: '1h', grace: '10m', mode: 'shell', command: ['/bin/sh'], tty: true, stdin_open: true, networks: { 'shop-net': {} } });
    expect(o).not.toHaveProperty('restart');
    expect(String(o.name)).toMatch(/^temp-[0-9a-f]{4}$/);
  });

  it('원문 → 폼 → 원문이 같다(폼에 있는 칸)', () => {
    const f = { ...emptyStandalone(), name: 'adminer', restart: 'always' as const, image: 'adminer:4.8', ports: [{ port: '8080', proto: 'tcp' as const, expose: false, host: '', publish: '' }, { port: '53', proto: 'udp' as const, expose: true, host: '127.0.0.1', publish: '15353' }], routes: [{ node: 'node-b', host: 'adminer.shop.example', path: '/', port: '8080', gateway: 'local' as const }], env: [{ key: 'A', value: '1' }], secrets: [{ name: 'db-password', target: '/run/secrets/db', mode: '0400' }], health: 'cmd' as const, healthCmd: 'wget -q localhost', healthInterval: '30s' };
    const y = standaloneToYaml(f);
    const back = standaloneFromYaml(y);
    if (!('form' in back)) throw new Error('parse');
    expect(back.lost).toEqual([]);
    expect(standaloneToYaml(back.form)).toBe(y);
  });

  it('정의 고치기: 바뀐 칸만 바꾸고 나머지 원문 모양은 그대로', () => {
    const orig = 'name: report-cron\nlifetime: fixed\nrestart: on-failure\nmode: entrypoint\nimage: shop/worker:v5\ncommand: [/app/report, --every, 1h]\nnetworks: {shop-net: {}}\nhealthcheck: {test: [CMD, /app/report, --ping], interval: 30s}\n';
    const r = standaloneFromYaml(orig);
    if (!('form' in r)) throw new Error('parse');
    expect(standaloneToYaml(r.form, orig)).toBe(orig);
    const next = standaloneToYaml({ ...r.form, command: '/app/report --every 30m' }, orig);
    expect(next).toBe(orig.replace('--every, 1h]', '--every, 30m]'));
  });

  it('폼에 없는 칸은 lost, 문법 오류는 줄 번호', () => {
    const r = standaloneFromYaml('name: a\nlifetime: fixed\nimage: x\ncap_add: [NET_ADMIN]\n');
    expect('form' in r && r.lost).toEqual(['cap_add']);
    const e = standaloneFromYaml('name: [a\n');
    expect('error' in e && e.error).toBeTruthy();
  });

  it('검사: 고정은 이름 필수, 임시 수명은 24시간까지', () => {
    expect(checkStandalone({ ...emptyStandalone(), image: 'x' })).toContain('고정 컨테이너는 이름이 있어야 합니다.');
    expect(checkStandalone({ ...emptyStandalone(), name: 't', lifetime: 'temp', ttl: '25h', image: 'x' })).toContain('임시 수명은 1분~24시간입니다.');
    expect(parseDur('1h30m')).toBe(5400);
    expect(parseDur('abc')).toBeUndefined();
  });

  it('앱 서비스 가져오기: 저장소는 읽기 전용, 인그레스는 고를 때만', () => {
    const app = YAML.stringify({ name: 'php-shop', services: { web: { image: 'shop/web:v14', command: ['php-fpm'], depends_on: ['db'], networks: { 'shop-net': {} }, volumes: ['uploads:/srv/uploads'], ports: ['8080'], deploy: { replicas: 2 } } }, 'x-sfc': { ingress: [{ node: 'node-a', host: 'shop.example', service: 'web', port: 8080 }] } });
    const f = importAppService(emptyStandalone(), app, 'php-shop', 'web', { imageCmd: true, netEnv: true, volumes: true, secrets: true, ingress: false });
    expect(f).toMatchObject({ image: 'shop/web:v14', command: 'php-fpm', networks: [{ name: 'shop-net', alias: '' }], volumes: [{ name: 'uploads', target: '/srv/uploads', readOnly: true }], ports: [], routes: [], importedFrom: { app: 'php-shop', service: 'web', items: ['imageCmd', 'netEnv', 'volumes', 'secrets'] } });
    const g = importAppService(emptyStandalone(), app, 'php-shop', 'web', { imageCmd: true, netEnv: false, volumes: false, secrets: false, ingress: true });
    expect(g.routes).toEqual([{ node: 'node-a', host: 'shop.example', path: '/', port: '8080', gateway: 'external' }]);
    expect(standaloneToObject({ ...g, name: 'w' })).not.toHaveProperty('depends_on');
  });

  it('CPU·메모리: deploy 절 대신 cpus·mem_limit, 단위 없는 메모리는 MiB, 예전 deploy 초안도 읽는다', () => {
    const o = standaloneToObject({ ...emptyStandalone(), name: 't', image: 'ubuntu:latest', cpus: '1', memory: '64' });
    expect(o).toMatchObject({ cpus: '1', mem_limit: '64M' });
    expect(o).not.toHaveProperty('deploy');
    const r = standaloneFromYaml('name: t\nlifetime: fixed\nimage: ubuntu:latest\ndeploy: {resources: {limits: {cpus: "1", memory: 256M}}}\n');
    if (!('form' in r)) throw new Error('parse');
    expect([r.form.cpus, r.form.memory]).toEqual(['1', '256 MiB']);
    expect(standaloneToObject(r.form)).toMatchObject({ cpus: '1', mem_limit: '256M' });
  });

  it("'서버가 고름': 작업을 받는 서버 가운데 가장 여유 있는 서버, 고른 망을 붙일 수 있는 서버만", () => {
    const nodes = [
      { id: 'jay2', cpuPercent: 60, memory: { used: 1, total: 10 } },
      { id: 'jay3', cpuPercent: 10, memory: { used: 8, total: 10 } },
      { id: 'jay4', cpuPercent: 20, memory: { used: 2, total: 10 } },
      { id: 'vps1', cpuPercent: 1, cordoned: true },
    ];
    expect(pickStandaloneNode(nodes)).toBe('jay4');
    const nets = [
      { name: 'vt-jay2', nodes: ['jay2'], members: [{ node: 'jay2', draining: false }] },
      { name: 'shared', nodes: ['jay2', 'jay3'], members: [{ node: 'jay2', draining: false }, { node: 'jay3', draining: true }] },
    ];
    expect(attachableNodes([], nets)).toBeUndefined();
    expect([...attachableNodes(['shared'], nets)!]).toEqual(['jay2']);
    expect(pickStandaloneNode(nodes, attachableNodes(['vt-jay2'], nets))).toBe('jay2');
    expect(pickStandaloneNode(nodes, attachableNodes(['vt-jay2', 'missing'], nets))).toBe('');
  });
});

describe('root 모드 노드 고르기', () => {
  const nodes = [
    { id: 'a', root: { allowed: true, granted: true }, cpuPercent: 50 },
    { id: 'b', root: { allowed: true, granted: false }, cpuPercent: 1 },
    { id: 'c', root: { allowed: false, granted: true }, cpuPercent: 1 },
    { id: 'd', cpuPercent: 0 },
  ];
  it('root 또는 0:0이면 root 모드', () => {
    expect(standaloneRoot({ user: 'root' })).toBe(true);
    expect(standaloneRoot({ user: '0:0' })).toBe(true);
    expect(standaloneRoot({ user: '1000:1000' })).toBe(false);
  });
  it('node.yaml 허용과 관리자 허가가 둘 다 있는 노드만 고른다', () => {
    const on = rootNodes(nodes);
    expect([...on]).toEqual(['a']);
    expect(pickStandaloneNode(nodes, intersectNodes(undefined, on))).toBe('a');
    expect(rootBlocked(nodes[0])).toBeUndefined();
    expect(rootBlocked(nodes[1])).toContain('관리자 허가 없음');
    expect(rootBlocked(nodes[2])).toContain('node.yaml');
    expect(intersectNodes(new Set(['a', 'b']), new Set(['b', 'c']))).toEqual(new Set(['b']));
  });
});

describe('init 프로세스 (compose init, #1233)', () => {
  it('켜면 init: true, 끄면 칸이 없다', () => {
    const f = { ...emptyStandalone(), name: 'x', image: 'alpine' };
    expect(standaloneToObject(f).init).toBeUndefined();
    expect(standaloneToObject({ ...f, init: true }).init).toBe(true);
  });
  it('원문의 init을 읽고 잃은 칸으로 세지 않는다', () => {
    const r = standaloneFromYaml('name: x\nimage: alpine\ninit: true\n');
    if ('error' in r) throw new Error(r.error);
    expect(r.form.init).toBe(true);
    expect(r.lost).not.toContain('init');
  });
});
