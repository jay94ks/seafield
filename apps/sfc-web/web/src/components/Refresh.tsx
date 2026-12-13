// SPDX-License-Identifier: Apache-2.0

import type { Loaded } from '../lib/usePoll';
import { hhmmss } from '../lib/format';
import { tr } from '../i18n';

/**
 * 카드 옆: 'HH:MM:SS 기준' · ↻ 새로고침.
 * 실시간 주제로 고쳐지는 조회는 '실시간 · HH:MM:SS 기준 · ↻ 새로고침'이고 (캔버스 ㉟ v234).
 */
export function Refresh({ q }: { q: Loaded<unknown> }) {
  const at = q.asOf ? tr('{p0} 기준', { p0: hhmmss(q.asOf) }) : tr('읽는 중');
  return (
    <span className="refresh">
      <span aria-live="polite">{q.live ? tr('실시간 · {at}', { at }) : at}</span>
      <button type="button" className="btn sm" onClick={q.refreshByUser} disabled={q.manual}>
        {tr('↻ 새로고침')}</button>
    </span>
  );
}
