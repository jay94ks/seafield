// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { firewallRowsLive, type FirewallRow } from './firewallRows';

const rows: FirewallRow[] = [{ id: 'a' }, { id: 'b' }, { id: 'c' }];

function run(refs: { kind: string; name: string }[]) {
  const read: string[] = [];
  const t = firewallRowsLive(
    async () => (read.push('all'), rows),
    async (id) => (read.push(id), { id, error: true }),
  );
  return t.patch!(rows, refs, new AbortController().signal).then((next) => ({ read, next }));
}

describe('firewall rows', () => {
  it('asks only the node that reported', async () => {
    const { read, next } = await run([{ kind: 'node-observation', name: 'b' }, { kind: 'node-report', name: 'b' }]);
    expect(read).toEqual(['b']);
    expect(next).toEqual([rows[0], { id: 'b', error: true }, rows[2]]);
  });

  it('reads the whole list when a node record changes', async () => {
    expect((await run([{ kind: 'node', name: 'd' }])).read).toEqual(['all']);
  });
});
