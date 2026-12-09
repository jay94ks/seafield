// SPDX-License-Identifier: Apache-2.0

// sfcd 연결이 30초 넘게 끊겼을 때 덮는 전체 화면(캔버스 v2 '공통 · 오류 화면' ⑤).
// 그보다 짧은 끊김은 위쪽 주황 띠만 보인다. 다시 이어지면 저절로 닫힌다.
import { useEffect, useState } from 'react';
import { useAuth } from '../auth/session';
import { tr } from '../i18n';
import { ErrorScreen } from './ErrorScreen';
import http503 from '../assets/brand/http/503.webp';

/** 끊긴 뒤 전체 화면으로 덮기까지 기다리는 시간 */
export const DISCONNECTED_OVERLAY_MS = 30_000;

export function DisconnectedScreen() {
  const { disconnected, retries, clearDisconnected } = useAuth();
  const [long, setLong] = useState(false);
  useEffect(() => {
    setLong(false);
    if (!disconnected) return;
    const t = setTimeout(() => setLong(true), DISCONNECTED_OVERLAY_MS);
    return () => clearTimeout(t);
  }, [disconnected]);
  if (!disconnected || !long) return null;
  return (
    <ErrorScreen
      full
      code="503"
      image={http503}
      title={tr('클러스터에 닿지 않아요')}
      why={tr('sfcd unreachable · {n}번째 다시 연결 중', { n: retries + 1 })}
      actions={
        <button type="button" className="btn primary" onClick={clearDisconnected}>
          {tr('지금 다시 시도')}
        </button>
      }
    >
      {tr('웹 서비스는 켜져 있지만 sfcd와 연결이 끊겼습니다. 다시 연결되면 저절로 돌아옵니다.')}
    </ErrorScreen>
  );
}
