// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { opObject } from './objectLink';

describe('opObject', () => {
  it('reads the prefixed targets the web daemon writes', () => {
    expect(opObject({ action: 'cordon-node', target: 'node/n1' })).toEqual({ kind: 'node', to: '/c/nodes/n1' });
    expect(opObject({ action: 'restart-task', tenant: 'shop', target: 'app/web' })).toEqual({ kind: 'app', to: '/t/shop/apps/web' });
    expect(opObject({ action: 'begin-volume-backup', tenant: 'shop', target: 'volume/data' })?.to).toBe('/t/shop/data');
  });
  it('reads a bare target only for node actions', () => {
    expect(opObject({ action: 'drain-node', target: 'n1' })?.to).toBe('/c/nodes/n1');
    expect(opObject({ action: 'put-user', target: 'bob' })).toBeUndefined();
    expect(opObject({ action: 'set-membership', tenant: 'shop', target: 'bob' })).toBeUndefined();
  });
  it('gives no link when the target is unclear or needs a tenant it lacks', () => {
    expect(opObject({ action: 'x' })).toBeUndefined();
    expect(opObject({ action: 'restart-task', target: 'app/web' })).toBeUndefined();
    expect(opObject({ action: 'restart-task', tenant: 'shop', target: 'standalone/web' })).toBeUndefined();
    expect(opObject({ action: 'drain-node', target: 'a b' })).toBeUndefined();
    expect(opObject({ action: 'x', target: 'node/a/b' })).toBeUndefined();
  });
});
