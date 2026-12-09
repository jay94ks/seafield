// SPDX-License-Identifier: Apache-2.0

// 화면을 그리다 멈췄을 때(캔버스 v2 '공통 · 오류 화면' ④). 라우터의 errorElement로 쓴다.
// 오류 번호를 만들어 콘솔에도 남기고, '오류 정보 복사'로 번호·화면·시각·웹 버전을 넘긴다.
import { useEffect, useMemo, useState } from 'react';
import { useLocation, useRouteError } from 'react-router-dom';
import { version } from '../../package.json';
import { tr } from '../i18n';
import { ErrorScreen } from './ErrorScreen';
import http500 from '../assets/brand/http/500.webp';

/** 오류 번호: err- 뒤 16진수 6자리 */
export function errorId(): string {
  const b = new Uint8Array(3);
  globalThis.crypto.getRandomValues(b);
  return 'err-' + Array.from(b, (x) => x.toString(16).padStart(2, '0')).join('');
}

/** 복사할 오류 정보. 스택은 넣지 않는다(개발자용은 '자세히'에서 본다) */
export function crashReport(id: string, screen: string, message: string, at: Date): string {
  return [`${id}`, `screen: ${screen}`, `time: ${at.toISOString()}`, `web: ${version}`, `error: ${message}`].join('\n');
}

export function CrashScreen() {
  const err = useRouteError();
  const loc = useLocation();
  const [id] = useState(errorId);
  const [at] = useState(() => new Date());
  const [copied, setCopied] = useState(false);
  const { message, stack } = useMemo(() => {
    if (err instanceof Error) return { message: err.message, stack: (err.stack ?? '').split('\n').slice(0, 2).join('\n') };
    return { message: String(err), stack: '' };
  }, [err]);
  useEffect(() => {
    console.error(`[sfc-web] ${id} ${loc.pathname}`, err);
  }, [id, loc.pathname, err]);
  const copy = () => {
    void navigator.clipboard?.writeText(crashReport(id, loc.pathname, message, at)).then(() => setCopied(true), () => undefined);
  };
  return (
    <ErrorScreen
      full
      code={tr('오류')}
      image={http500}
      title={tr('화면을 그리다 멈췄어요')}
      why={`${id} · ${loc.pathname}`}
      details={{ summary: tr('자세히 (개발자용)'), body: <pre>{stack || message}</pre> }}
      actions={
        <>
          <button type="button" className="btn primary" onClick={() => window.location.reload()}>
            {tr('다시 불러오기')}
          </button>
          <button type="button" className="btn" onClick={() => window.location.assign('/')}>
            {tr('대시보드로')}
          </button>
          <button type="button" className="btn" onClick={copy}>
            {copied ? tr('복사했어요') : tr('오류 정보 복사')}
          </button>
        </>
      }
    >
      {tr('이 화면에서 예상하지 못한 오류가 났습니다. 다시 불러오면 대부분 돌아옵니다. 계속되면 오류 번호를 알려 주세요.')}
    </ErrorScreen>
  );
}
