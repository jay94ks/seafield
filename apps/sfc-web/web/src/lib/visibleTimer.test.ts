// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { visibleTick, visibleTimer, type Timers, type Visibility } from './visibleTimer';

// 가짜 시계와 가짜 화면 상태
function fixture(initiallyVisible = true) {
  let now = 0;
  let nextId = 1;
  const pending = new Map<number, { at: number; fn: () => void }>();
  const timers: Timers = {
    set: (fn, ms) => {
      const id = nextId++;
      pending.set(id, { at: now + ms, fn });
      return id;
    },
    clear: (id) => void pending.delete(id as number),
  };
  let visible = initiallyVisible;
  const listeners = new Set<() => void>();
  const vis: Visibility = {
    visible: () => visible,
    watch: (cb) => {
      listeners.add(cb);
      return () => listeners.delete(cb);
    },
  };
  return {
    timers,
    vis,
    pending: () => pending.size,
    listeners: () => listeners.size,
    advance: (ms: number) => {
      now += ms;
      for (const [id, t] of [...pending]) {
        if (t.at <= now) {
          pending.delete(id);
          t.fn();
        }
      }
    },
    show: (v: boolean) => {
      visible = v;
      listeners.forEach((l) => l());
    },
  };
}

describe('visibleTimer', () => {
  it('fires once after the interval while visible', () => {
    const f = fixture();
    let n = 0;
    visibleTimer(1000, () => n++, f.vis, f.timers);
    f.advance(999);
    expect(n).toBe(0);
    f.advance(1);
    expect(n).toBe(1);
    f.advance(5000);
    expect(n).toBe(1); // one-shot: the reader restarts it after its read
    expect(f.listeners()).toBe(0);
  });

  it('stops while hidden and reads once when shown again', () => {
    const f = fixture();
    let n = 0;
    visibleTimer(1000, () => n++, f.vis, f.timers);
    f.advance(500);
    f.show(false);
    expect(f.pending()).toBe(0); // no timer runs in a hidden tab
    f.advance(60_000);
    expect(n).toBe(0);
    f.show(true);
    expect(n).toBe(1); // one read on return, then the reader restarts the clock
  });

  it('a tab that starts hidden reads once when it becomes visible', () => {
    const f = fixture(false);
    let n = 0;
    visibleTimer(1000, () => n++, f.vis, f.timers);
    expect(f.pending()).toBe(0);
    f.advance(10_000);
    expect(n).toBe(0);
    f.show(true);
    expect(n).toBe(1);
  });

  it('stop cancels the timer and the subscription, and never fires', () => {
    const f = fixture();
    let n = 0;
    const stop = visibleTimer(1000, () => n++, f.vis, f.timers);
    stop();
    expect(f.pending()).toBe(0);
    expect(f.listeners()).toBe(0);
    f.advance(5000);
    f.show(false);
    f.show(true);
    expect(n).toBe(0);
  });
});

describe('visibleTick', () => {
  it('repeats only while visible and stops when cancelled', () => {
    const f = fixture();
    let n = 0;
    const stop = visibleTick(1000, () => n++, f.vis, f.timers);
    f.advance(1000);
    f.advance(1000);
    expect(n).toBe(2);
    f.show(false);
    f.advance(60_000);
    expect(n).toBe(2);
    stop();
    f.show(true);
    expect(n).toBe(2);
    expect(f.pending()).toBe(0);
  });
});
