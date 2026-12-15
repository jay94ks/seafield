// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, it, vi } from 'vitest';
import { addRecent, loadRecent, parseRecent, RECENT_MAX, saveRecent, type RecentHit } from './recent';

const hit = (n: number): RecentHit => ({ kind: '앱', label: `app${n}`, to: `/t/a/apps/app${n}`, sub: 'x', tenant: 'a' });

describe('recent', () => {
  afterEach(() => vi.unstubAllGlobals());
  it('keeps the newest first, one per place, at most 8', () => {
    let l: RecentHit[] = [];
    for (let i = 0; i < 12; i++) l = addRecent(l, hit(i));
    expect(l).toHaveLength(RECENT_MAX);
    expect(l[0].label).toBe('app11');
    l = addRecent(l, hit(8));
    expect(l[0].label).toBe('app8');
    expect(l.filter((x) => x.label === 'app8')).toHaveLength(1);
  });
  it('stores names and paths only', () => {
    const l = addRecent([], { ...hit(1), keys: 'secret words' } as RecentHit);
    expect(Object.keys(l[0]).sort()).toEqual(['kind', 'label', 'sub', 'tenant', 'to']);
  });
  it('drops broken or foreign entries and unsafe targets', () => {
    expect(parseRecent(null)).toEqual([]);
    expect(parseRecent('not json')).toEqual([]);
    expect(parseRecent('{"a":1}')).toEqual([]);
    expect(parseRecent(JSON.stringify([hit(1), { kind: 1 }, { kind: '앱', label: 'x', to: 'https://evil.example/' }]))).toHaveLength(1);
  });
  it('works empty when the storage is blocked', () => {
    vi.stubGlobal('localStorage', {
      getItem: () => {
        throw new Error('blocked');
      },
      setItem: () => {
        throw new Error('blocked');
      },
    });
    expect(loadRecent('u', 't')).toEqual([]);
    expect(() => saveRecent('u', 't', hit(1))).not.toThrow();
  });
  it('is kept per user and tenant', () => {
    const mem = new Map<string, string>();
    vi.stubGlobal('localStorage', { getItem: (k: string) => mem.get(k) ?? null, setItem: (k: string, v: string) => void mem.set(k, v) });
    saveRecent('u', 't', hit(1));
    expect(loadRecent('u', 't')).toHaveLength(1);
    expect(loadRecent('u', 'other')).toHaveLength(0);
    expect(loadRecent('v', 't')).toHaveLength(0);
  });
});
