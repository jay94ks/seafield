// SPDX-License-Identifier: Apache-2.0
import { useCallback } from 'react';
import { useSearchParams } from 'react-router-dom';

// 버전 기록의 비교 선택을 주소(?from=N&to=M)에 둔다(UI P6 ①). 새로 고침·공유·다른 화면의 링크가 같은 비교를 연다.
// 고른 것이 하나면 from만, 둘이면 작은 쪽이 from이다. 잘못된 값은 없는 것으로 본다.

const num = (s: string | null) => {
  if (s === null || !/^\d+$/.test(s)) return undefined;
  const n = Number(s);
  return Number.isSafeInteger(n) && n > 0 ? n : undefined;
};

/** 쿼리 문자열 → 고른 버전들(작은 것부터, 최대 2개, 중복 없음) */
export function parseCompare(search: string): number[] {
  const sp = new URLSearchParams(search);
  const xs = [num(sp.get('from')), num(sp.get('to'))].filter((x): x is number => x !== undefined);
  return [...new Set(xs)].sort((a, b) => a - b);
}

/** 고른 버전들 → 쿼리 문자열(앞의 ? 없음). 다른 쿼리는 건드리지 않는다 */
export function withCompare(search: string, pick: number[]): string {
  const sp = new URLSearchParams(search);
  sp.delete('from');
  sp.delete('to');
  const [lo, hi] = [...new Set(pick)].sort((a, b) => a - b).slice(-2);
  if (lo !== undefined) sp.set('from', String(lo));
  if (hi !== undefined) sp.set('to', String(hi));
  return sp.toString();
}

/** 비교 선택 ↔ 주소. 바꿀 때 기록을 쌓지 않는다(replace) */
export function useComparePick(): [number[], (next: number[] | ((p: number[]) => number[])) => void] {
  const [sp, setSp] = useSearchParams();
  const pick = parseCompare(sp.toString());
  const set = useCallback(
    (next: number[] | ((p: number[]) => number[])) =>
      setSp(
        (cur) => {
          const prev = parseCompare(cur.toString());
          return new URLSearchParams(withCompare(cur.toString(), typeof next === 'function' ? next(prev) : next));
        },
        { replace: true },
      ),
    [setSp],
  );
  return [pick, set];
}
