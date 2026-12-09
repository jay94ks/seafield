// SPDX-License-Identifier: Apache-2.0

// 백업 저장소 화면 (UI-C2): 경로 확인과 설정 바꾸기 본문(revision + 바꾼 칸만)
import { describe, expect, it } from 'vitest';
import type { DBackupStore } from '../api/dto';
import { storeDelta, storePathError } from './ClusterBackup';

const disk2: DBackupStore = { id: 'node-a/disk2', node: 'node-a', name: 'disk2', kind: 'node-path', path: '/mnt/disk2/b', default: false, recorded: true, allTenants: false, tenants: ['blog', 'shop'], keep: 10, backups: 3, bytes: 1, revision: 3, users: [] };

describe('backup store path', () => {
  it('takes a clean absolute directory outside system directories', () => {
    expect(storePathError('/mnt/disk2/sfc-backups')).toBeUndefined();
    expect(storePathError('')).toBeUndefined();
  });
  it('refuses relative, unclean and reserved paths', () => {
    for (const p of ['mnt/b', '/', '/mnt/b/', '/mnt/../b', '/mnt//b']) expect(storePathError(p)).toBeTruthy();
    for (const p of ['/etc/backups', '/var/lib/sfc/x', '/var', '/usr']) expect(storePathError(p)).toBeTruthy();
    expect(storePathError('/var/lib/sfc-backups')).toBeUndefined();
  });
});

describe('backup store set body', () => {
  it('sends only what changed', () => {
    expect(storeDelta(disk2, false, ['blog', 'shop'], 10)).toBeUndefined();
    expect(storeDelta(disk2, false, ['shop', 'acme'], 10)).toEqual({ node: 'node-a', name: 'disk2', addTenants: ['acme'], removeTenants: ['blog'] });
    expect(storeDelta(disk2, true, ['blog', 'shop'], 0)).toEqual({ node: 'node-a', name: 'disk2', allTenants: true, keep: 0 });
  });
});
