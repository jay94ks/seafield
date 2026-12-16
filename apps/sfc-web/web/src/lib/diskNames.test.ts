// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { diskNameOf, diskRootPath, validDiskName } from './diskNames';

describe('disk names', () => {
  it('names a bundle by its bundle name and a partition by its own name', () => {
    expect(diskNameOf({ kind: 'bundle', bundle: 'backup' }, { name: 'dm-9' })).toBe('backup');
    expect(diskNameOf({}, { name: 'sdb1' })).toBe('sdb1');
    expect(diskNameOf({ kind: 'bundle' }, { name: 'dm-9' })).toBe('dm-9');
    expect(diskNameOf({}, { name: 'My Disk' })).toBeUndefined();
  });
  it('accepts only the shape sfcd accepts', () => {
    for (const n of ['sdb1', 'nvme0n1p1', 'data-2', 'a_b']) expect(validDiskName(n)).toBe(true);
    for (const n of ['', 'Disk', 'a:b', 'a/b', 'x'.repeat(65)]) expect(validDiskName(n)).toBe(false);
  });
  it('writes <disk>:/sub or <disk>: for the whole mount', () => {
    expect(diskRootPath('sdb1', 'data/db')).toBe('sdb1:/data/db');
    expect(diskRootPath('sdb1', '')).toBe('sdb1:');
  });
});
