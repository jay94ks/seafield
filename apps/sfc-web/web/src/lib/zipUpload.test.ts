// SPDX-License-Identifier: Apache-2.0

import { beforeEach, describe, expect, it, vi } from 'vitest';

const server = vi.hoisted(() => ({ held: 0, busy: 0, finishLost: 0, offsets: [] as number[], finishIds: [] as string[] }));
vi.mock('../api/client', () => {
  class ApiError extends Error {
    constructor(
      public status: number,
      public code: string,
    ) {
      super(code);
    }
  }
  let n = 0;
  return {
    ApiError,
    newOpId: () => `op-${++n}`,
    api: {
      post: async (_path: string, body: { opId: string }) => {
        server.finishIds.push(body.opId);
        if (server.finishLost-- > 0) throw new TypeError('connection lost');
        return { op: { state: 'applied' } };
      },
    },
  };
});
vi.mock('../api/endpoints', async () => {
  const { ApiError } = await import('../api/client');
  const view = (length: number) => ({ upload: 'web-x', length, held: server.held, chunkBytes: 8 << 20 });
  return {
    zipUploadsPath: () => '/zip-uploads',
    zipUpload: async (_t: string, _c: string, id: { length: number }) => view(id.length),
    putZipRange: async (_t: string, _c: string, id: { length: number }, offset: number, data: Blob) => {
      if (server.busy-- > 0) throw new (ApiError as unknown as new (s: number, c: string) => Error)(409, 'busy');
      server.offsets.push(offset);
      server.held = offset + data.size;
      return view(id.length);
    },
  };
});

import { chunkedZip, hashFile, loadZipSaved, ZipPaused } from './zipUpload';

const MiB = 1 << 20;
const file = (size: number) => new File([new Uint8Array(size)], 'src.zip', { lastModified: 1 });
const send = (f: File, stop: () => boolean = () => false) => chunkedZip({ tenant: 't', ctx: 'c', file: f, opId: 'a', stop, onProgress: () => {} });

describe('zip upload', () => {
  beforeEach(() => {
    Object.assign(server, { held: 0, busy: 0, finishLost: 0, offsets: [], finishIds: [] });
    const kept = new Map<string, string>();
    vi.stubGlobal('localStorage', {
      getItem: (k: string) => kept.get(k) ?? null,
      setItem: (k: string, v: string) => kept.set(k, v),
      removeItem: (k: string) => kept.delete(k),
    });
  });

  it('stops while hashing', async () => {
    let calls = 0;
    await expect(hashFile(file(9 * MiB), () => ++calls > 1)).rejects.toBeInstanceOf(ZipPaused);
  });

  it('continues from what the builder holds after a reload', async () => {
    let stop = false;
    const f = file(20 * MiB);
    await expect(
      chunkedZip({ tenant: 't', ctx: 'c', file: f, opId: 'a', stop: () => stop, onProgress: (p) => (stop = p.phase === 'send' && p.sent > 0) }),
    ).rejects.toBeInstanceOf(ZipPaused);
    expect(loadZipSaved('t', 'c')?.sent).toBe(8 * MiB);
    server.offsets = [];
    await send(f);
    expect(server.offsets).toEqual([8 * MiB, 16 * MiB]);
    expect(loadZipSaved('t', 'c')).toBeUndefined();
  });

  it('asks again under the same operation ID after a lost finish answer', async () => {
    server.finishLost = 1;
    const f = file(MiB);
    await expect(send(f)).rejects.toThrow('connection lost');
    await send(f);
    expect(server.finishIds).toHaveLength(2);
    expect(server.finishIds[1]).toBe(server.finishIds[0]);
  });

  it('says another tab is sending when the upload stays busy', async () => {
    server.busy = 10;
    await expect(send(file(MiB))).rejects.toThrow('다른 곳');
  }, 20_000);
});
