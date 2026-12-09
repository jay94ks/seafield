// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import YAML from 'yaml';
import { aliasKey, linkSecret, LinkError, serviceNames, unlinkSecret } from './secretLink';
import { secretBindings } from './secretRefs';

const base = `# 주석은 남는다
services:
  web:
    image: shop:1
    secrets:
      - source: db
        target: db-password
  worker:
    image: shop:1
secrets:
  db:
    x-sfc: {key: password}
`;

describe('linkSecret', () => {
  it('환경 변수 연결은 env 줄과 별칭을 더한다', () => {
    const out = linkSecret(base, { service: 'web', source: 'signing-key', way: 'env', key: 'value', name: 'APP_SIGNING_KEY' });
    expect(out).toContain('# 주석은 남는다');
    const d = YAML.parse(out);
    expect(d.services.web['x-sfc'].secrets.env).toEqual([{ source: 'signing-key', name: 'APP_SIGNING_KEY' }]);
    expect(d.secrets['signing-key']).toEqual({ 'x-sfc': { key: 'value' } });
    expect(secretBindings(out).map((b) => `${b.service}:${b.way}:${b.source}`)).toContain('web:env:signing-key');
  });
  it('파일 연결은 같은 별칭이 있으면 그 키를 그대로 둔다', () => {
    const out = linkSecret(base, { service: 'worker', source: 'db', way: 'file', key: 'other', target: '/etc/db', mode: '0400' });
    const d = YAML.parse(out);
    expect(d.services.worker.secrets).toEqual([{ source: 'db', target: '/etc/db', mode: '0400' }]);
    expect(d.secrets.db['x-sfc'].key).toBe('password');
  });
  it('소켓은 이름만 더하고 별칭은 만들지 않는다', () => {
    const d = YAML.parse(linkSecret(base, { service: 'web', source: 'tenant/group/runtime', way: 'socket' }));
    expect(d.services.web['x-sfc'].secrets.socket).toEqual(['tenant/group/runtime']);
    expect(Object.keys(d.secrets)).toEqual(['db']);
  });
  it('없는 서비스 · 겹치는 환경 변수 이름은 막는다', () => {
    expect(() => linkSecret(base, { service: 'nope', source: 'x', way: 'socket' })).toThrow(LinkError);
    const one = linkSecret(base, { service: 'web', source: 'a', way: 'env', name: 'A' });
    expect(() => linkSecret(one, { service: 'web', source: 'b', way: 'env', name: 'A' })).toThrow(LinkError);
  });
});

describe('unlinkSecret', () => {
  it('마지막 쓰는 곳을 빼면 별칭과 빈 목록도 지운다', () => {
    const [b] = secretBindings(base);
    const out = unlinkSecret(base, b);
    const d = YAML.parse(out);
    expect(d.services.web.secrets).toBeUndefined();
    expect(d.secrets).toBeUndefined();
    expect(out).toContain('# 주석은 남는다');
  });
  it('다른 서비스가 같은 별칭을 쓰면 별칭은 남긴다', () => {
    const two = linkSecret(base, { service: 'worker', source: 'db', way: 'env', name: 'DB' });
    const b = secretBindings(two).find((x) => x.service === 'web')!;
    const d = YAML.parse(unlinkSecret(two, b));
    expect(d.secrets.db).toBeDefined();
    expect(d.services.worker['x-sfc'].secrets.env).toEqual([{ source: 'db', name: 'DB' }]);
  });
  it('소켓 연결 빼기', () => {
    const s = linkSecret(base, { service: 'web', source: 'rt', way: 'socket' });
    const b = secretBindings(s).find((x) => x.way === 'socket')!;
    expect(YAML.parse(unlinkSecret(s, b)).services.web['x-sfc']).toBeUndefined();
  });
});

describe('helpers', () => {
  it('서비스 이름 · 별칭 키', () => {
    expect(serviceNames(base)).toEqual(['web', 'worker']);
    expect(aliasKey(base, 'db')).toBe('password');
    expect(aliasKey(base, 'none')).toBeUndefined();
  });
});
