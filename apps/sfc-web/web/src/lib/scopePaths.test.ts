// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { scopeOf, switchTenantPath, toV1, toV2 } from './scopePaths';

const user = { tenant: 'shop', admin: false };
const admin = { tenant: 'shop', admin: true };

describe('v2 범위 주소', () => {
  it('v1 주소를 v2로', () => {
    expect(toV2('/servers', admin)).toBe('/c/nodes');
    expect(toV2('/servers/n1/disks', admin)).toBe('/c/nodes/n1/disks');
    expect(toV2('/deploy', user)).toBe('/t/shop/apps');
    expect(toV2('/deploy/apps/blog/web/config', user)).toBe('/t/blog/apps/web/config');
    expect(toV2('/deploy/new/yaml?x=1', user)).toBe('/t/shop/apps/-/new/yaml?x=1');
    expect(toV2('/standalone/new', user)).toBe('/t/shop/containers/-/new');
    expect(toV2('/shared/ingress', user)).toBe('/t/shop/ingress');
    expect(toV2('/shared/ingress', admin)).toBe('/c/ingress');
    expect(toV2('/shared/ingress/blog/web', admin)).toBe('/t/blog/ingress/web');
    expect(toV2('/system/tenants', user)).toBe('/');
    expect(toV2('/system/tenants', admin)).toBe('/c/tenants');
    expect(toV2('/system/tenants/blog/members', admin)).toBe('/t/blog/settings/members');
    expect(toV2('/system/ops', admin)).toBe('/t/shop/log');
    expect(toV2('/system/ops/web', admin)).toBe('/c/log/web');
    expect(toV2('/system/ops/web', user)).toBe('/t/shop/log/web');
    expect(toV2('/system/ops/cluster', admin)).toBe('/c/log/changes');
    expect(toV2('/system/ai/mcp', admin)).toBe('/c/settings/ai/mcp');
    expect(toV2('/account', user)).toBe('/account');
    expect(toV2('/node-shell', user)).toBe('/c/nodes');
    expect(toV2('/deploy', { tenant: '', admin: true })).toBeUndefined();
  });

  it('v2 주소를 같은 화면의 v1 주소로', () => {
    expect(toV1('/c/nodes/n1/shell')).toBe('/servers/n1/shell');
    expect(toV1('/t/shop/apps')).toBe('/deploy');
    expect(toV1('/t/shop/apps/-/new/yaml')).toBe('/deploy/new/yaml');
    expect(toV1('/t/shop/apps/-/archived')).toBe('/deploy/archived');
    expect(toV1('/t/shop/apps/web/c/api/1/logs')).toBe('/deploy/apps/shop/web/c/api/1/logs');
    expect(toV1('/t/shop/images/builds/')).toBe('/images/builds');
    expect(toV1('/t/shop/settings/members')).toBe('/system/tenants/shop/members');
    expect(toV1('/c/ingress')).toBe('/shared/ingress');
    expect(toV1('/t/shop/ingress/web')).toBe('/shared/ingress/shop/web');
    expect(toV1('/c/log/web')).toBe('/system/ops/web');
    expect(toV1('/c/log/changes')).toBe('/system/ops/changes');
    expect(toV1('/t/shop/log')).toBe('/system/ops');
    expect(toV1('/c')).toBe('/');
    expect(toV1('/t/shop')).toBe('/');
    expect(toV1('/c/settings/ai/mcp')).toBe('/system/ai/mcp');
    expect(toV1('/account')).toBe('/account');
  });

  it('범위와 테넌트 바꾸기', () => {
    expect(scopeOf('/c/nodes')).toEqual({ kind: 'cluster' });
    expect(scopeOf('/t/shop/apps')).toEqual({ kind: 'tenant', tenant: 'shop' });
    expect(scopeOf('/')).toBeUndefined();
    expect(switchTenantPath('/t/shop/apps/web/config', 'blog')).toBe('/t/blog/apps');
    expect(switchTenantPath('/c/nodes', 'blog')).toBe('/t/blog');
  });
});
