// SPDX-License-Identifier: Apache-2.0

import { useCallback, useEffect, useRef, useState } from 'react';
import { markBackground, readLiveAt } from '../api/client';
import { liveAvailable, subscribeLive, type LiveRef } from './live';
import { useNodeName } from './nodeNames';
import { visibleTimer } from './visibleTimer';

export const DEFAULT_POLL_MS = 30_000;
/** 휴대폰 틀에서 끌어 내리기·다시 열기·다시 연결 때 보이는 모든 조회를 바로 다시 읽게 하는 신호 (UI-M7) */
export const REFRESH_ALL = 'sfc:refresh-all';
export const refreshAll = () => window.dispatchEvent(new Event(REFRESH_ALL));

/**
 * 실시간 반영 주제 (lib/live.ts). 주면 시계로 다시 읽지 않고, 맞는 참조가 올 때만 고친다.
 * patch가 있으면 바뀐 항목만 읽어 지금 값에 끼워 넣고(목록), 없으면 그 조회를 한 번 다시 읽는다(항목 하나짜리 조회).
 */
export interface LiveTopic<T> {
  match: (r: LiveRef) => boolean;
  /**
   * 값에 노드가 그때그때 잰 수치(요청 수·지연·적용 상태)가 섞여 있다. 그 수치는 바뀜 알림이 없어
   * 주기도 그대로 두고, 기록이 바뀌면 주기를 기다리지 않고 바로 다시 읽는다.
   */
  measured?: boolean;
  patch?(data: T, refs: LiveRef[], signal: AbortSignal): Promise<T>;
  /** 끼워 넣기도 자동 다시 읽기처럼 AUTO_RELOAD_MIN_MS에 한 번만 한다(그사이 온 참조는 모은다) */
  spaced?: boolean;
}

/** 번호 at에서 시작한 조회가 실시간 시작점 since 때의 값을 담고 있는지 */
export const currentAt = (at: number, since: number) => at > 0 && at >= since;

export interface Loaded<T> {
  data: T | undefined;
  error: unknown;
  loading: boolean;
  /** 마지막으로 성공한 읽기 시각 */
  asOf: Date | undefined;
  /** 즉시 다시 읽고 간격 시계를 다시 센다(조용히: 진행 막대 없음) */
  refresh: () => void;
  /** 사람이 새로고침·다시 시도를 눌렀을 때. 그 읽기 동안 manual이 참이라 진행 막대를 보인다 */
  refreshByUser: () => void;
  /** 사람이 누른 다시 읽기가 진행 중. 주기·실시간·변경 뒤 자동 다시 읽기에는 진행 막대를 보이지 않는다(Jay 2026-11-28) */
  manual: boolean;
  interval: number;
  setInterval: (ms: number) => void;
  /** 실시간 주제로 고쳐지는 조회(주기 없음). 카드 머리가 '실시간 · 기준'으로 보인다 */
  live: boolean;
}

/**
 * 조회 + 주기 감시. interval 0이면 한 번만 읽는다(감시 없음).
 * 다시 읽는 동안 이전 내용을 유지한다(내용 유지 + 진행 표시).
 */
/**
 * 자동 다시 읽기(실시간 참조·resync·주기·변경 뒤 refresh) 사이의 최소 간격. 바뀜 알림이 끊이지 않아도
 * 화면 하나는 이 간격에 한 번만 다시 읽는다(Jay: 알림은 모아서 처리).
 */
export const AUTO_RELOAD_MIN_MS = 1_500;

export function usePoll<T>(load: (signal: AbortSignal) => Promise<T>, deps: unknown[], initialInterval = 0, live?: LiveTopic<T>): Loaded<T> {
  // 실시간 주제가 있으면 주기는 없다(목업 계층에는 소켓이 없어 예전처럼 주기로 읽는다)
  if (live && !live.measured && liveAvailable()) initialInterval = 0;
  useNodeName(); // 노드 이름이 늦게 알려져도 글 속 이름(nodeName)이 바뀌어 다시 그린다
  const [data, setData] = useState<T>();
  const [error, setError] = useState<unknown>();
  const [loading, setLoading] = useState(true);
  const [manual, setManual] = useState(false);
  const [asOf, setAsOf] = useState<Date>();
  const [interval, setIntervalMs] = useState(initialInterval);
  // 주기 시계를 다시 세게 하는 값(읽기가 끝날 때마다 바뀐다)
  const [cycle, setCycle] = useState(0);
  const loadRef = useRef(load);
  loadRef.current = load;
  const depKey = JSON.stringify(deps);
  const lastKey = useRef(depKey);

  // 지금 진행 중인 읽기. 자동 다시 읽기는 이것을 취소하지 않는다: 끝날 때까지 기다렸다가 한 번만 다시 읽는다.
  const inFlight = useRef<AbortController>();
  const dirty = useRef(false);
  const dirtyBackground = useRef(true);
  const lastStart = useRef(0);
  const softTimer = useRef<number>();
  // 지금 값을 만든 조회가 시작할 때의 실시간 번호(0: 모름), 그리고 읽는 중에 온 실시간 시작점
  const dataAt = useRef(0);
  const startPoint = useRef<number>();
  const startRef = useRef<(opts: { background: boolean; manual: boolean }) => void>(() => {});

  const clearSoftTimer = () => {
    if (softTimer.current !== undefined) window.clearTimeout(softTimer.current);
    softTimer.current = undefined;
  };

  /** 자동 다시 읽기 요청: 읽는 중이면 표시만, 아니면 최소 간격을 지켜 한 번 읽는다. */
  const requestSoft = useCallback((background: boolean) => {
    if (!background) dirtyBackground.current = false;
    if (inFlight.current) {
      dirty.current = true;
      return;
    }
    if (softTimer.current !== undefined) return; // 이미 예약됨: 모아서 한 번
    const wait = Math.max(0, lastStart.current + AUTO_RELOAD_MIN_MS - Date.now());
    const bg = dirtyBackground.current;
    softTimer.current = window.setTimeout(() => {
      softTimer.current = undefined;
      dirtyBackground.current = true;
      startRef.current({ background: bg, manual: false });
    }, wait);
  }, []);

  useEffect(() => {
    let alive = true;
    const start = ({ background, manual: m }: { background: boolean; manual: boolean }) => {
      if (!alive) return;
      clearSoftTimer();
      inFlight.current?.abort();
      const ctl = new AbortController();
      inFlight.current = ctl;
      dirty.current = false;
      lastStart.current = Date.now();
      setLoading(true);
      setManual(m);
      if (background) markBackground(ctl.signal);
      loadRef
        .current(ctl.signal)
        .then((d) => {
          if (ctl.signal.aborted) return;
          dataAt.current = readLiveAt(ctl.signal);
          setData(d);
          setError(undefined);
          setAsOf(new Date());
        })
        .catch((e: unknown) => {
          if (ctl.signal.aborted || (e as Error)?.name === 'AbortError') return;
          dataAt.current = 0;
          setError(e);
        })
        .finally(() => {
          if (ctl.signal.aborted) return;
          inFlight.current = undefined;
          setLoading(false);
          setManual(false);
          setCycle((x) => x + 1);
          if (startPoint.current !== undefined && !currentAt(dataAt.current, startPoint.current)) dirty.current = true;
          startPoint.current = undefined;
          if (dirty.current) {
            dirty.current = false;
            requestSoft(dirtyBackground.current);
          }
        });
    };
    startRef.current = start;
    // 의존 값이 바뀌면 이전 대상의 읽기는 취소하고 내용도 버린다.
    if (lastKey.current !== depKey) {
      lastKey.current = depKey;
      dataAt.current = 0;
      setData(undefined);
      setError(undefined);
    }
    start({ background: false, manual: false });
    return () => {
      alive = false;
      clearSoftTimer();
      inFlight.current?.abort();
      inFlight.current = undefined;
      dirty.current = false;
    };
  }, [depKey, requestSoft]);

  // 보일 때만 도는 주기: 숨은 탭은 읽지 않고, 다시 보이면 한 번 읽는다 (visibleTimer)
  useEffect(() => {
    if (!interval) return;
    return visibleTimer(interval, () => requestSoft(true));
  }, [interval, cycle, requestSoft]);

  // 변경 뒤 다시 읽기: 진행 중인 읽기는 두고, 끝나면 한 번 더 읽는다(그 읽기는 변경 전에 시작했을 수 있다).
  const refresh = useCallback(() => requestSoft(false), [requestSoft]);
  // 사람이 누른 새로고침은 지금 읽기를 끊고 바로 다시 읽는다.
  const refreshByUser = useCallback(() => startRef.current({ background: false, manual: true }), []);

  // 실시간: 맞는 참조가 오면 바뀐 항목만 읽어 고친다. 이어 받을 수 없으면(resync) 한 번 다시 읽는다.
  const liveRef = useRef(live);
  liveRef.current = live;
  const dataRef = useRef(data);
  dataRef.current = data;
  const hasLive = !!live && liveAvailable();
  useEffect(() => {
    if (!hasLive) return;
    const ctl = new AbortController();
    const reload = () => requestSoft(true);
    // 끼워 넣기는 한 번에 하나씩: 하는 중에 온 참조는 끝난 뒤 이어서 한다(뒤의 값이 앞의 값을 덮지 않게)
    let busy = false;
    let queued: LiveRef[] = [];
    let wait: number | undefined;
    const patchNext = () => {
      const patch = liveRef.current?.patch;
      const gap = liveRef.current?.spaced ? lastStart.current + AUTO_RELOAD_MIN_MS - Date.now() : 0;
      if (gap > 0 && queued.length) {
        busy = true;
        wait = window.setTimeout(() => {
          busy = false;
          patchNext();
        }, gap);
        return;
      }
      const cur = dataRef.current;
      const refs = queued;
      queued = [];
      if (!refs.length) return;
      // 첫 읽기가 아직 안 끝났거나 끼워 넣을 수 없으면 전체 다시 읽기를 요청한다(진행 중이면 끝난 뒤 한 번).
      if (!patch || cur === undefined || inFlight.current) return reload();
      busy = true;
      lastStart.current = Date.now();
      markBackground(ctl.signal);
      patch(cur, refs, ctl.signal)
        .then((d) => {
          if (ctl.signal.aborted) return;
          dataRef.current = d;
          setData(d);
          setError(undefined);
          setAsOf(new Date());
        })
        .catch((e: unknown) => {
          if (ctl.signal.aborted || (e as Error)?.name === 'AbortError') return;
          queued = [];
          reload();
        })
        .finally(() => {
          busy = false;
          if (!ctl.signal.aborted) patchNext();
        });
    };
    const off = subscribeLive({
      match: (r) => liveRef.current?.match(r) ?? false,
      onResync: (since) => {
        if (since !== undefined) {
          // 시작점: 읽는 중이면 끝난 뒤에 번호를 보고, 이미 읽은 값이 그 번호 이후면 둔다
          if (inFlight.current) startPoint.current = since;
          else if (!currentAt(dataAt.current, since)) reload();
          return;
        }
        queued = [];
        reload();
      },
      onRefs: (refs) => {
        queued = queued.concat(refs);
        if (!busy) patchNext();
      },
    });
    return () => {
      off();
      window.clearTimeout(wait);
      ctl.abort();
    };
  }, [hasLive, depKey, requestSoft]);
  useEffect(() => {
    window.addEventListener(REFRESH_ALL, refresh);
    return () => window.removeEventListener(REFRESH_ALL, refresh);
  }, [refresh]);
  return { data, error, loading, asOf, refresh, refreshByUser, manual, interval, setInterval: setIntervalMs, live: hasLive && !live?.measured };
}
