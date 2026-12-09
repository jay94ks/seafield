// SPDX-License-Identifier: Apache-2.0

// 로그인 연장 띠 (웹 화면 설계 스레드 2026-11-30 · 사용자 계정 공통 계약의 세션 연장).
// 세션이 끝나기 5분 전부터 위쪽 막대 바로 아래에 화면 너비로 한 줄. 남은 시간은 1초마다 줄어든다.
// ✕로 닫아도 남은 1분이 되면 다시 띄운다. [연장]은 같은 자격(비밀번호·개인키)으로 로그인을 다시 받는다:
// sfcd에 새 method는 없고, 새 세션을 받으면 실시간 연결·셸이 새 세션으로 옮겨 간다.
import { useEffect, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import { useAuth } from '../auth/session';
import { tr } from '../i18n';
import { ReloginDialog } from '../pages/Login';
import { useToast } from './Toast';

/** 띠를 띄우는 남은 시간 */
export const SOON_SEC = 5 * 60;
/** ✕로 닫았어도 다시 띄우는 남은 시간 */
export const LAST_SEC = 60;

/** 남은 초 → m:ss */
export const mmss = (sec: number) => `${Math.floor(sec / 60)}:${String(sec % 60).padStart(2, '0')}`;

/** 띠를 보일지: 남은 초와 ✕로 닫았는지 */
export const bandVisible = (left: number, dismissed: boolean) => left > 0 && left <= SOON_SEC && (!dismissed || left <= LAST_SEC);

function useLeft(expiresAt: string | undefined): number {
  const calc = () => (expiresAt ? Math.max(0, Math.ceil((Date.parse(expiresAt) - Date.now()) / 1000)) : 0);
  const [left, setLeft] = useState(calc);
  useEffect(() => {
    setLeft(calc());
    if (!expiresAt) return;
    // 멀면 30초마다, 5분 안이면 1초마다 다시 센다
    let t: ReturnType<typeof setTimeout>;
    const tick = () => {
      const l = calc();
      setLeft(l);
      if (l > 0) t = setTimeout(tick, l > SOON_SEC + 30 ? 30_000 : 1000);
    };
    tick();
    return () => clearTimeout(t);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [expiresAt]);
  return left;
}

export function SessionBand({ phone = false }: { phone?: boolean }) {
  const { session, expired } = useAuth();
  const toast = useToast();
  const navigate = useNavigate();
  const left = useLeft(session?.expiresAt);
  const [dismissed, setDismissed] = useState(false);
  const [extending, setExtending] = useState(false);
  // 새 세션을 받으면(이 탭이든 다른 탭이든) 닫은 표시를 지운다
  useEffect(() => setDismissed(false), [session?.expiresAt]);
  if (!session) return null;
  const show = !expired && bandVisible(left, dismissed);
  return (
    <>
      {show && (
        <div className={phone ? 'sess-band m' : 'sess-band'} role="status">
          <span className="grow">
            {tr('로그인이 {left} 뒤 끝납니다. 저장하지 않은 내용은 잃을 수 있어요.', { left: mmss(left) })}
          </span>
          <button type="button" className="btn sm primary" disabled={extending} onClick={() => setExtending(true)}>
            {extending ? tr('연장 중…') : tr('연장')}
          </button>
          <button type="button" className="sess-x" aria-label={tr('띠 닫기')} onClick={() => setDismissed(true)}>
            ✕
          </button>
        </div>
      )}
      {extending && !expired && (
        <ReloginDialog
          title={tr('로그인을 연장할까요?')}
          extend
          note={tr('같은 계정으로 로그인을 한 번 더 받습니다. 보던 화면과 입력은 그대로입니다. 개인키로 로그인했으면 키 잠금만 풀면 됩니다.')}
          onLoggedOut={() => navigate('/login')}
          onClose={() => setExtending(false)}
          onDone={() => {
            setExtending(false);
            toast(tr('로그인을 연장했어요'));
          }}
        />
      )}
    </>
  );
}
