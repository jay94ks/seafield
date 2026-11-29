// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from 'vitest';
import { checkUpstream, covers, entryState, joinEntry, keepHours, listDelta, nodeState, nodeUses, parseEntry, splitEntry, usesOf, type DnsStatus } from './dnsUpstreams';

describe('dnsUpstreams', () => {
  it('parses addresses, ports, v6 and CIDR', () => {
    expect(parseEntry('1.1.1.1')?.kind).toBe('addr');
    expect(splitEntry('1.1.1.1:53')).toEqual({ addr: '1.1.1.1', port: 53 });
    expect(splitEntry('[2606:4700:4700::1111]:53')).toEqual({ addr: '2606:4700:4700::1111', port: 53 });
    expect(parseEntry('::ffff:1.2.3.4')?.kind).toBe('addr');
    expect(parseEntry('192.168.0.0/16')?.kind).toBe('prefix');
    expect(parseEntry('server')?.kind).toBe('server');
    for (const bad of ['1.1.1.1:99999', '1.1.1', 'example.com', '1::2::3', '[1.1.1.1]:53', '10.0.0.0/33']) expect(parseEntry(bad)).toBeUndefined();
    expect(joinEntry('2606:4700:4700::1111', 53)).toBe('[2606:4700:4700::1111]:53');
  });

  it('a deny without port covers every port, CIDR covers its range, server only server', () => {
    expect(covers('8.8.8.8', '8.8.8.8:53')).toBe(true);
    expect(covers('8.8.8.8:5353', '8.8.8.8:53')).toBe(false);
    expect(covers('192.168.0.0/16', '192.168.1.53:53')).toBe(true);
    expect(covers('0.0.0.0/0', '[2606:4700:4700::1111]:53')).toBe(false);
    expect(covers('::/0', '[2606:4700:4700::1111]:53')).toBe(true);
    expect(covers('server', 'server')).toBe(true);
    expect(covers('0.0.0.0/0', 'server')).toBe(false);
  });

  it('private ranges only at the cluster level, reserved never', () => {
    expect(checkUpstream('192.168.1.53', 'cluster')).toBeUndefined();
    expect(checkUpstream('192.168.1.53', 'tenant')).toBe('PRIVATE_ENTRY');
    expect(checkUpstream('10.254.0.53', 'cluster')).toBe('RESERVED_ENTRY');
    expect(checkUpstream('server', 'tenant')).toBe('INVALID_ENTRY');
    expect(checkUpstream('1.1.1.1:99999', 'cluster')).toBe('INVALID_ENTRY');
  });

  it('sends only the change, with order when the kept order differs', () => {
    expect(listDelta(['a', 'b'], ['a', 'b'], true)).toBeUndefined();
    expect(listDelta(['a', 'b'], ['a', 'b', 'c'], true)).toEqual({ add: ['c'] });
    expect(listDelta(['a', 'b'], ['b'], true)).toEqual({ remove: ['a'] });
    expect(listDelta(['a', 'b'], ['b', 'a'], true)).toEqual({ order: ['b', 'a'] });
    expect(listDelta(['a', 'b'], ['c', 'b'], true)).toEqual({ add: ['c'], remove: ['a'], order: ['c', 'b'] });
    expect(listDelta(['a'], ['b'], false)).toEqual({ add: ['b'], remove: ['a'] });
  });

  it('reads the keep period', () => {
    expect(keepHours('7d')).toBe(168);
    expect(keepHours('48h')).toBe(48);
    expect(keepHours('7 days')).toBeUndefined();
    expect(keepHours('0d')).toBeUndefined();
  });
});

describe('upstream status', () => {
  const st: DnsStatus = {
    nodes: [
      {
        node: 'node-a',
        items: [
          { tenant: 'shop', app: 'api', upstream: '1.1.1.1:53', lastOK: '2026-11-29T05:00:00.000Z', rttMS: 9, failing: 0, answered: 10, failed: 0 },
          { tenant: 'shop', app: 'web', upstream: '1.1.1.1:53', lastOK: '2026-11-29T05:01:00.000Z', lastFailure: '2026-11-29T04:00:00.000Z', lastKind: 'timeout', rttMS: 14, failing: 0, answered: 5, failed: 1 },
          { app: 'sfc-web', upstream: '192.168.1.1:53', lastOK: '2026-11-29T05:01:00.000Z', rttMS: 3, failing: 0, answered: 2, failed: 0 },
        ],
      },
      { node: 'node-b', items: [{ tenant: 'shop', app: 'api', upstream: '1.1.1.1:53', lastFailure: '2026-11-29T05:02:00.000Z', lastKind: 'refused', rttMS: 0, failing: 3, answered: 0, failed: 3 }] },
    ],
    missing: [],
  };
  it('groups by node and upstream; unknown addresses are the node resolver', () => {
    const u = nodeUses(st, ['server', '1.1.1.1:53']);
    const a = u.find((x) => x.node === 'node-a' && x.upstream === '1.1.1.1:53')!;
    expect(a).toMatchObject({ self: false, answered: 15, failed: 1, rttMS: 14, lastKind: 'timeout', lastOK: '2026-11-29T05:01:00.000Z' });
    expect(usesOf(u, 'server').map((x) => x.upstream)).toEqual(['192.168.1.1:53']);
    expect(entryState(usesOf(u, '1.1.1.1')).text).toBe('일부 노드 실패 node-b 3회');
    expect(entryState(usesOf(u, '9.9.9.9:53')).text).toBe('아직 안 씀');
    expect(nodeState(u.find((x) => x.node === 'node-b'))).toEqual({ tone: 'er', text: '실패 중 · 연속 3회' });
    expect(nodeUses(st, [], (x) => x.tenant === 'shop').some((x) => x.upstream === '192.168.1.1:53')).toBe(false);
  });
});
