// SPDX-License-Identifier: Apache-2.0

// 화면 밝기(캔버스 v224 DarkTheme). 앱을 열 때 가장 먼저 부르므로 다른 모듈을 가져오지 않는다.

export type Theme = 'system' | 'light' | 'dark';
// 다음에 열 때 로그인 화면부터 깜박이지 않게 고른 밝기만 이 브라우저에 기억한다(비밀 아님)
const THEME_KEY = 'sfc.theme';
let themeMq: MediaQueryList | undefined;
const followSystem = () => {
  document.documentElement.dataset.theme = themeMq?.matches ? 'dark' : 'light';
};
/** 화면 테마를 적용한다. 'system'이면 운영 체제 설정이 바뀔 때도 따라간다 */
export function applyTheme(t: Theme | undefined) {
  try {
    const want: Theme = t === 'light' || t === 'dark' ? t : 'system';
    themeMq?.removeEventListener('change', followSystem);
    themeMq = undefined;
    if (want === 'system') {
      themeMq = window.matchMedia?.('(prefers-color-scheme: dark)');
      themeMq?.addEventListener('change', followSystem);
      followSystem();
    } else document.documentElement.dataset.theme = want;
    try {
      localStorage.setItem(THEME_KEY, want);
    } catch {
      // 저장소를 막은 브라우저
    }
  } catch {
    // 문서 없이 도는 테스트
  }
}
/** 앱을 열 때: 이 브라우저가 기억한 밝기(없으면 시스템 따름) */
export function applyStoredTheme() {
  let t: string | null = null;
  try {
    t = localStorage.getItem(THEME_KEY);
  } catch {
    t = null;
  }
  applyTheme(t === 'light' || t === 'dark' ? t : 'system');
}

/** 이 브라우저에 기억한 밝기 (계정 메뉴의 지금 값 표시용) */
export function storedTheme(): Theme {
  try {
    const t = localStorage.getItem(THEME_KEY);
    return t === 'light' || t === 'dark' ? t : 'system';
  } catch {
    return 'system';
  }
}
