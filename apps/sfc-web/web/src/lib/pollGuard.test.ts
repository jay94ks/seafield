// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';

// Vite reads the sources as text (no node types in this project).
const sources = (import.meta as unknown as { glob: (p: string[], o: { query: string; import: string; eager: true }) => Record<string, string> }).glob(
  ['../**/*.ts', '../**/*.tsx', '!../**/*.test.ts', '!../**/*.test.tsx', '!../lib/usePoll.ts'],
  { query: '?raw', import: 'default', eager: true },
);

// Jay's rule: the web runs on events, not periodic polling (UI 개편 계획 4.5). A usePoll with a timer
// and no live topic polls on a clock. New ones are refused here; the ones below are what is left and each
// either reads a measured value (visible-only) or waits for its topic. When a read gets a topic, lower its count.
const TIMER_ONLY: Record<string, number> = {
  'pages/AppContainer.tsx': 5,
  'pages/ClusterRegistries.tsx': 2,
  'pages/IngressTree.tsx': 1,
  'pages/NodeShell.tsx': 1,
  'pages/ProviderLog.tsx': 2,
  'pages/ServerDetail.tsx': 2,
  'pages/Tenants.tsx': 1,
};

/** usePoll( … ) calls of a source: the arguments split at top level */
export function pollCalls(src: string): string[][] {
  const out: string[][] = [];
  const re = /usePoll(?:<[^>(]*>)?\(/g;
  for (let m = re.exec(src); m; m = re.exec(src)) {
    let i = m.index + m[0].length;
    let depth = 1;
    let quote = '';
    const args: string[] = [];
    let cur = '';
    for (; i < src.length && depth > 0; i++) {
      const c = src[i];
      if (quote) {
        cur += c;
        if (c === '\\') cur += src[++i];
        else if (c === quote) quote = '';
        continue;
      }
      if (c === '"' || c === "'" || c === '`') quote = c;
      if ('([{'.includes(c)) depth++;
      if (')]}'.includes(c)) depth--;
      if (depth === 0) break;
      if (c === ',' && depth === 1) {
        args.push(cur.trim());
        cur = '';
      } else cur += c;
    }
    args.push(cur.trim());
    out.push(args);
  }
  return out;
}

const timerOnly = (a: string[]) => a.length === 3 && a[2] !== '0';

describe('usePoll timers need a live topic', () => {
  it('finds timer-only calls', () => {
    expect(pollCalls("usePoll((s) => f(s), [a], 5000)").map(timerOnly)).toEqual([true]);
    expect(pollCalls("usePoll((s) => f(s), [a], 0, topic)").map(timerOnly)).toEqual([false]);
    expect(pollCalls("usePoll((s) => f(s, [1, 2]), [a])").map(timerOnly)).toEqual([false]);
    expect(pollCalls("usePoll<X>((s) => g('a,b'), [], 0)").map(timerOnly)).toEqual([false]);
  });
  it('adds no new timer-only call', () => {
    expect(Object.keys(sources).length, 'the glob found the sources').toBeGreaterThan(100);
    const found: Record<string, number> = {};
    for (const [f, src] of Object.entries(sources)) {
      const n = pollCalls(src).filter(timerOnly).length;
      if (n) found[f.replace(/^\.\.\//, '')] = n;
    }
    const worse = Object.entries(found).filter(([f, n]) => n > (TIMER_ONLY[f] ?? 0)).map(([f, n]) => `${f}: ${n} (allowed ${TIMER_ONLY[f] ?? 0})`);
    expect(worse, 'usePoll with a timer and no live topic: give it a topic (lib/liveTopics.ts) or measure it').toEqual([]);
  });
});
