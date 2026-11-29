// SPDX-License-Identifier: Apache-2.0

import { useEffect, useState } from 'react';
import { reconnectLive, useLiveStatus, type LiveStatus } from '../lib/live';
import { refreshAll } from '../lib/usePoll';
import { locale } from '../i18n';
import { tr } from '../i18n';

const hhmmss = (d?: Date) => (d ? d.toLocaleTimeString(locale(), { hour12: false }) : '');

const dot = (color: string) => <i aria-hidden style={{ width: 8, height: 8, borderRadius: 4, background: color, display: 'block' }} />;

function tip(s: LiveStatus): string {
  const last = s.lastChange ? tr('{p0}에 마지막 변경 받음', { p0: hhmmss(s.lastChange) }) : tr('아직 받은 변경 없음');
  const head = s.state === 'live' ? tr('연결됨') : s.state === 'down' ? tr('연결 안 됨') : tr('다시 잇는 중');
  return tr('{head} · {last}\n끊기면 1·2·4·8초…최대 30초 간격으로 다시 잇습니다', { head, last });
}

/** 위 막대의 실시간 연결 표시 (캔버스 ㉟). 세션 만료 앞에 둔다. */
export function LiveIndicator() {
  const s = useLiveStatus();
  if (s.state === 'off') return null;
  if (s.state === 'live')
    return (
      <span className="meta" title={tip(s)} style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
        {dot('#3FB950')}{tr('실시간')}</span>
    );
  if (s.state === 'retrying')
    return (
      <span className="meta" title={tip(s)} role="status" style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
        {dot('#D29922')}{tr('실시간 연결 끊김 · 다시 잇는 중')}{s.retryIn ? tr(' ({retryIn}초 뒤)', { retryIn: s.retryIn }) : ''}
      </span>
    );
  return (
    <>
      <span className="meta" title={tip(s)} role="status" style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
        {dot('#F85149')}{tr('실시간 연결 안 됨')}</span>
      <button type="button" className="live-retry" onClick={reconnectLive}>
        {tr('다시 잇기')}</button>
    </>
  );
}

/** 10초 넘게 끊기면 화면 맨 위에 한 번 띄우는 띠 (캔버스 ㉟) */
export function LiveBand() {
  const s = useLiveStatus();
  const [, tick] = useState(0);
  const away = s.state === 'retrying' || s.state === 'down';
  useEffect(() => {
    if (!away) return;
    const t = window.setTimeout(() => tick((x) => x + 1), 10_500);
    return () => window.clearTimeout(t);
  }, [away, s.since]);
  if (!away || !s.since || Date.now() - s.since.getTime() < 10_000) return null;
  return (
    <div className="banner-live" role="alert">
      {tr('실시간 연결이 끊겨 {at} 이후 바뀐 것이 보이지 않을 수 있습니다. 다시 이으면 놓친 변경을 한 번에 다시 읽습니다.', { at: hhmmss(s.since) })}{' '}
      <button type="button" className="btn sm" onClick={refreshAll}>
        {tr('지금 다시 읽기')}</button>
    </div>
  );
}
