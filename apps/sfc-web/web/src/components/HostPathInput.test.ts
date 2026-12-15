// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { joinDir, onSystemDisk, parentDir, startPlaces } from './HostPathInput';
import { devMounts } from '../pages/StorageRootAdd';
import type { DNodeDevices } from '../api/dto';

describe('host path picker helpers', () => {
  it('joins and climbs', () => {
    expect(joinDir('/', 'mnt')).toBe('/mnt');
    expect(joinDir('/mnt', 'disk2')).toBe('/mnt/disk2');
    expect(parentDir('/mnt/disk2')).toBe('/mnt');
    expect(parentDir('/mnt')).toBe('/');
    expect(parentDir('/')).toBe('/');
  });
  it('starts from the node mounts first, then the usual places, without duplicates', () => {
    expect(startPlaces(['/', '/boot/efi', '/mnt/media', '/srv', '/var/lib/docker'])).toEqual(['/mnt/media', '/srv', '/mnt', '/media']);
    expect(startPlaces()).toEqual(['/mnt', '/srv', '/media']);
  });
  it('knows a path on the system disk, and does not guess without the mount list', () => {
    const mounts = ['/', '/mnt/media', '/srv/sfc/data1'];
    expect(onSystemDisk('/srv/sfc/x', mounts)).toBe(true);
    expect(onSystemDisk('/mnt/media', mounts)).toBe(false);
    expect(onSystemDisk('/mnt/media/sfc', mounts)).toBe(false);
    expect(onSystemDisk('/mnt/media2/x', mounts)).toBe(true);
    expect(onSystemDisk('/anything', undefined)).toBe(false);
  });
  it('collects mounts of partitions and their holders', () => {
    const dev = { disks: [{ parts: [{ mounts: ['/'], holders: [{ mounts: ['/mnt/media'] }] }, { mounts: null }] }, { parts: null }] } as unknown as DNodeDevices;
    expect(devMounts(dev)).toEqual(['/', '/mnt/media']);
    expect(devMounts(undefined)).toBeUndefined();
  });
});
