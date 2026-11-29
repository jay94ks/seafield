// SPDX-License-Identifier: Apache-2.0

import type { Loaded } from '../lib/usePoll';
import { POLL_CHOICES } from '../lib/usePoll';
import { hhmmss } from '../lib/format';
import { pollText } from '../lib/uiPrefs';
import { tr } from '../i18n';

/**
 * 카드 옆: 'HH:MM:SS 기준' · 간격 고르기 · ↻ 새로고침(즉시 읽고 간격 시계를 다시 셈).
 * 실시간 주제로 고쳐지는 조회는 '실시간 · HH:MM:SS 기준 · ↻ 새로고침'이고 간격 고르기가 없다 (캔버스 ㉟ v234).
 */
export function Refresh({ q, poll = true }: { q: Loaded<unknown>; poll?: boolean }) {
  const at = q.asOf ? tr('{p0} 기준', { p0: hhmmss(q.asOf) }) : tr('읽는 중');
  return (
    <span className="refresh">
      <span aria-live="polite">{q.live ? tr('실시간 · {at}', { at }) : at}</span>
      {poll && !q.live && (
        <label className="row" style={{ gap: 4 }}>
          <span className="sr-only">{tr('자동 갱신 간격')}</span>
          <select value={q.interval} onChange={(e) => q.setInterval(Number(e.target.value))} aria-label={tr('자동 갱신 간격')}>
            {POLL_CHOICES.map((c) => (
              <option key={c.ms} value={c.ms}>
                {c.ms ? tr('{label}마다', { label: pollText(c.ms / 1000) }) : pollText(0)}
              </option>
            ))}
          </select>
        </label>
      )}
      <button type="button" className="btn sm" onClick={q.refreshByUser} disabled={q.manual}>
        {tr('↻ 새로고침')}</button>
    </span>
  );
}
