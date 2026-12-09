// SPDX-License-Identifier: Apache-2.0

// 다른 화면에서 "이 항목의 확인 창을 열어 달라"고 링크로 보낼 때 쓴다(테넌트 종료 진행 카드의 할 일 칸, 캔버스 v28 Sync1130Apps ⑤).
// ?param=이름 이 목록의 항목과 맞으면 한 번 열고, 맞든 안 맞든 주소에서 지운다(새로 고침해도 다시 열리지 않게).
import { useEffect } from 'react';
import { useSearchParams } from 'react-router-dom';

export function useOpenFromQuery<T>(param: string, items: T[] | undefined, nameOf: (x: T) => string, open: (x: T) => void) {
  const [sp, setSp] = useSearchParams();
  const want = sp.get(param);
  useEffect(() => {
    if (!want || !items) return;
    const x = items.find((i) => nameOf(i) === want);
    if (x) open(x);
    const next = new URLSearchParams(sp);
    next.delete(param);
    setSp(next, { replace: true });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [want, items]);
}
