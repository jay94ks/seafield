// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from 'vitest';
import { secretBindings, secretRefs } from './secretRefs';

describe('app.yaml 비밀값 참조', () => {
  it('범위 없는 이름만, group/은 묶음', () => {
    const y = `
services:
  web:
    secrets: [db-password, {source: tls, target: /run/tls}]
    x-sfc:
      secrets:
        from: [tenant-defaults, group/common, cluster/shared]
        env: [{source: signing-key, name: KEY}]
        socket: [group/payments]
secrets:
  db-password: {external: true}
  app/only-here: {external: true}
`;
    expect(secretRefs(y)).toEqual([
      { name: 'common', group: true },
      { name: 'db-password', group: false },
      { name: 'payments', group: true },
      { name: 'signing-key', group: false },
      { name: 'tenant-defaults', group: false },
      { name: 'tls', group: false },
    ]);
  });
  it('틀린 yaml은 빈 목록', () => {
    expect(secretRefs('a: [')).toEqual([]);
    expect(secretRefs(undefined)).toEqual([]);
  });
});

describe('secretBindings', () => {
  it('서비스마다 파일 · 환경 변수 · from · 소켓 줄', () => {
    const y = `services:
  web:
    secrets:
      - db-password
      - source: signing-key
        target: /etc/app/key.pem
    x-sfc:
      secrets:
        env:
          - source: tenant/api-key
            name: API_KEY
        socket: [web-runtime]
  worker:
    x-sfc:
      secrets:
        from: [group/payments]
`;
    expect(secretBindings(y).map((b) => [b.service, b.way, b.as ?? '', b.source, b.ref ? `${b.ref.group ? 'g' : 's'}:${b.ref.name}` : ''])).toEqual([
      ['web', 'file', '/run/secrets/db-password', 'db-password', 's:db-password'],
      ['web', 'file', '/etc/app/key.pem', 'signing-key', 's:signing-key'],
      ['web', 'env', 'API_KEY', 'tenant/api-key', ''],
      ['web', 'socket', '', 'web-runtime', 's:web-runtime'],
      ['worker', 'from', '', 'group/payments', 'g:payments'],
    ]);
  });
  it('깨진 yaml은 빈 목록', () => expect(secretBindings('a: [')).toEqual([]));
});
