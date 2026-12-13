// SPDX-License-Identifier: Apache-2.0

/** 화면이 보이는지와 그 바뀜 알림 (브라우저: document.visibilityState) */
export interface Visibility {
  visible(): boolean;
  /** 보임/숨김이 바뀔 때 부른다. 돌려주는 함수가 구독 취소 */
  watch(cb: () => void): () => void;
}

export const documentVisibility: Visibility = {
  visible: () => typeof document === 'undefined' || document.visibilityState !== 'hidden',
  watch: (cb) => {
    document.addEventListener('visibilitychange', cb);
    return () => document.removeEventListener('visibilitychange', cb);
  },
};

export interface Timers {
  set(fn: () => void, ms: number): unknown;
  clear(id: unknown): void;
}

const realTimers: Timers = { set: (fn, ms) => window.setTimeout(fn, ms), clear: (id) => window.clearTimeout(id as number) };

/**
 * 보일 때만 도는 한 번짜리 주기: ms 뒤에 fire를 부른다. 그 사이에 화면이 숨으면 시계를 멈추고,
 * 다시 보이는 순간 한 번 부른다(숨은 동안 낡았을 수 있다). 처음부터 숨어 있으면 보일 때 한 번 부른다.
 * 돌려주는 함수가 멈춘다. 주기는 부른 쪽이 읽기가 끝난 뒤 다시 시작한다.
 */
export function visibleTimer(ms: number, fire: () => void, vis: Visibility = documentVisibility, timers: Timers = realTimers): () => void {
  let id: unknown;
  let done = false;
  const finish = () => {
    if (done) return;
    done = true;
    off();
    if (id !== undefined) timers.clear(id);
    id = undefined;
    fire();
  };
  const arm = () => {
    if (id === undefined) id = timers.set(finish, ms);
  };
  const off = vis.watch(() => {
    if (done) return;
    if (vis.visible()) {
      // 숨어 있던 동안 낡았을 수 있으니, 보이는 순간 한 번 읽는다
      if (id === undefined) finish();
    } else if (id !== undefined) {
      timers.clear(id);
      id = undefined;
    }
  });
  if (vis.visible()) arm();
  else {
    // 처음부터 숨어 있다: 보일 때 한 번 읽는다(위 watch가 부른다)
  }
  return () => {
    done = true;
    off();
    if (id !== undefined) timers.clear(id);
    id = undefined;
  };
}

/** 보일 때만 되풀이해 부른다(화면 안에서만 바뀌는 경과 시간 같은 것). 돌려주는 함수가 멈춘다 */
export function visibleTick(ms: number, fire: () => void, vis: Visibility = documentVisibility, timers: Timers = realTimers): () => void {
  let stop = () => {};
  let done = false;
  const next = () => {
    if (done) return;
    stop = visibleTimer(ms, () => {
      fire();
      next();
    }, vis, timers);
  };
  next();
  return () => {
    done = true;
    stop();
  };
}
