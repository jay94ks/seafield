// SPDX-License-Identifier: Apache-2.0

// 화면 언어 (한국어·영어, devel/design/web-i18n.md, 캔버스 v283).
// 한국어 문구가 원본이자 키다: tr('서버')는 한국어 화면에서 그대로, 영어 화면에서는 영어 묶음(lang-en.ts)의 값이다.
// 영어 묶음은 따로 나뉜 파일 하나(dist/assets/lang-en-<hash>.js)라 한국어 화면은 받지 않는다. 묶음에 없는 키는 한국어로 보인다.
// 첫 언어는 sfc-web이 index에 넣어 준 <html lang>(CSP 때문에 인라인 값을 쓰지 않음)이고, 없으면(개발 서버) 같은 순서로 직접 정한다.

export type Lang = 'ko' | 'en';
/** 언어 설정 값: ''는 정하지 않음(다음 순서로 넘김) */
export type LangChoice = '' | Lang;
/** 지금 화면 언어가 어디서 왔나 */
export type LangSource = 'account' | 'browser' | 'system';

export const LANG_NAME: Record<Lang, string> = { ko: '한국어', en: 'English' };

const USER_COOKIE = 'sfc_lang_user';
const BROWSER_COOKIE = 'sfc_lang';

const isLang = (v: unknown): v is Lang => v === 'ko' || v === 'en';

let lang: Lang = 'ko';
let source: LangSource = 'system';
let dict: Record<string, string> | undefined;
/** 로그인한 계정의 기본 언어(정하지 않았으면 '') */
let accountChoice: LangChoice = '';

function readCookie(name: string): string | undefined {
  try {
    for (const part of document.cookie.split(';')) {
      const [k, ...v] = part.trim().split('=');
      if (k === name) return decodeURIComponent(v.join('='));
    }
  } catch {
    // 문서 없이 도는 테스트
  }
  return undefined;
}
function writeCookie(name: string, value: string | undefined, maxAge?: number) {
  try {
    document.cookie = value ? `${name}=${encodeURIComponent(value)}; Path=/; SameSite=Lax${maxAge ? `; Max-Age=${maxAge}` : ''}` : `${name}=; Path=/; SameSite=Lax; Max-Age=0`;
  } catch {
    // 문서 없이 도는 테스트
  }
}

/** 브라우저 언어 설정: 처음 맞는 ko* → 한국어, en* → 영어, 없으면 영어 */
export function systemLang(langs: readonly string[] | undefined = typeof navigator === 'undefined' ? undefined : navigator.languages): Lang {
  for (const l of langs ?? []) {
    const p = l.toLowerCase().split('-')[0];
    if (isLang(p)) return p;
  }
  return 'en';
}

/** 이 브라우저의 언어(sfc_lang). 없으면 '' */
export function browserChoice(): LangChoice {
  const v = readCookie(BROWSER_COOKIE);
  return isLang(v) ? v : '';
}

/** 로그인 전 순서: 이 브라우저의 언어 → 브라우저 설정 → 영어 */
function anonymous(): [Lang, LangSource] {
  const b = browserChoice();
  return b ? [b, 'browser'] : [systemLang(), 'system'];
}

function htmlLang(l: Lang) {
  try {
    document.documentElement.lang = l;
  } catch {
    // 문서 없이 도는 테스트
  }
}

async function load(l: Lang) {
  if (l === 'en' && !dict) dict = (await import('./lang-en')).default;
}

// 모듈 맨 위에서 만든 글(배지 이름표 등)도 있어 실행 중에는 언어를 바꾸지 않고 페이지를 다시 연다.
// 다시 열면 sfc-web이 쿠키로 정한 언어로 내 준다.
let reloading = false;
function switchTo(l: Lang, s: LangSource) {
  if (l === lang) {
    source = s;
    return;
  }
  if (reloading) return;
  reloading = true;
  try {
    window.location.reload();
  } catch {
    // 문서 없이 도는 테스트
  }
}

const PREVIEW_KEY = 'sfc.langPreview';
/** 내 계정 › 화면 설정에서 저장하기 전에 고른 언어(비밀 아님). 그 화면에서 다시 열 때만 쓴다 */
export function langPreview(): { account: LangChoice; browser: LangChoice } | undefined {
  try {
    const v = JSON.parse(sessionStorage.getItem(PREVIEW_KEY) ?? 'null') as { account?: unknown; browser?: unknown } | null;
    if (!v) return undefined;
    const c = (x: unknown): LangChoice => (isLang(x) ? x : '');
    return { account: c(v.account), browser: c(v.browser) };
  } catch {
    return undefined;
  }
}
function setPreview(v: { account: LangChoice; browser: LangChoice } | undefined) {
  try {
    if (v) sessionStorage.setItem(PREVIEW_KEY, JSON.stringify(v));
    else sessionStorage.removeItem(PREVIEW_KEY);
  } catch {
    // 저장소를 막은 브라우저: 미리 보기 없이 저장한 뒤에 바뀐다
  }
}
const onAccountPage = () => {
  try {
    return window.location.pathname.startsWith('/account');
  } catch {
    return false;
  }
};

/** 앱을 열 때: sfc-web이 넣어 준 <html lang>, 없으면 쿠키·브라우저 설정. 영어면 묶음을 받은 뒤 그린다 */
export async function initLang(): Promise<void> {
  let first: Lang | undefined;
  try {
    const v = document.documentElement.lang;
    if (isLang(v)) first = v;
  } catch {
    first = undefined;
  }
  const userCookie = readCookie(USER_COOKIE);
  const [anon, anonSource] = anonymous();
  let l: Lang = isLang(userCookie) ? userCookie : anon;
  let s: LangSource = isLang(userCookie) ? 'account' : anonSource;
  // 개발 서버의 index에는 언어를 넣어 주는 쪽이 없어 lang="ko" 그대로다. sfc-web이 낸 값은 쿠키와 같다
  if (first && import.meta.env.PROD) l = first;
  const pv = onAccountPage() ? langPreview() : undefined;
  if (!pv) setPreview(undefined);
  else {
    l = pv.account || pv.browser || systemLang();
    s = pv.account ? 'account' : pv.browser ? 'browser' : 'system';
  }
  try {
    await load(l);
  } catch {
    // 묶음을 받지 못하면 한국어로 연다
    l = 'ko';
  }
  lang = l;
  source = s;
  htmlLang(l);
}

/** 로그인한 계정의 기본 언어를 적용하고 다음 페이지 로드를 위해 sfc_lang_user에 적어 둔다(세션 동안) */
export function applyAccountLang(choice: LangChoice) {
  accountChoice = choice;
  writeCookie(USER_COOKIE, choice || undefined);
  // 미리 보는 동안에는 그 값을 둔다
  if (langPreview()) return;
  if (choice) return switchTo(choice, 'account');
  const [l, s] = anonymous();
  switchTo(l, s);
}

/** 로그아웃: 계정 언어를 지우고 로그인 전 순서로 돌아간다 */
export function clearAccountLang() {
  accountChoice = '';
  setPreview(undefined);
  writeCookie(USER_COOKIE, undefined);
  const [l, s] = anonymous();
  switchTo(l, s);
}

/** 이 브라우저의 언어를 저장한다(1년). ''면 지워 브라우저 설정을 따른다. 계정 언어가 정해져 있으면 그쪽이 화면을 정한다 */
export function setBrowserLang(choice: LangChoice) {
  writeCookie(BROWSER_COOKIE, choice || undefined, 365 * 86400);
  setPreview(undefined);
  if (accountChoice) return switchTo(accountChoice, 'account');
  const [l, s] = anonymous();
  switchTo(l, s);
}

/** 계정 언어를 저장한 뒤: 미리 보기를 끝내고 저장한 값으로 맞춘다 */
export function savedAccountLang(choice: LangChoice) {
  setPreview(undefined);
  applyAccountLang(choice);
}

/** 화면 설정을 저장한 뒤: 이 브라우저의 언어를 적고 미리 보기를 끝낸 다음 저장한 값으로 맞춘다 */
export function commitLang(account: LangChoice, browser: LangChoice) {
  writeCookie(BROWSER_COOKIE, browser || undefined, 365 * 86400);
  setPreview(undefined);
  applyAccountLang(account);
}

/** 저장하기 전에 미리 보기: 고른 값으로 화면만 바꾼다(다시 열어도 이 화면에서는 유지). 쿠키·계정 설정은 그대로 */
export function previewLang(account: LangChoice, browser: LangChoice) {
  setPreview({ account, browser });
  const l = account || browser || systemLang();
  switchTo(l, account ? 'account' : browser ? 'browser' : 'system');
}

/** 미리 보기를 버리고 저장된 설정으로 돌아간다(화면을 떠날 때) */
export function restoreLang() {
  if (!langPreview()) return;
  setPreview(undefined);
  if (accountChoice) return switchTo(accountChoice, 'account');
  const [l, s] = anonymous();
  switchTo(l, s);
}

/** 계정 언어(로그인한 동안)·이 브라우저 언어 */
export const accountLang = (): LangChoice => accountChoice;

export const currentLang = (): Lang => lang;
export const langSource = (): LangSource => source;
/** 날짜·숫자 표기에 쓰는 지역 이름 */
export const locale = (): string => (lang === 'en' ? 'en-US' : 'ko-KR');

/**
 * 화면 글. 한국어 원문을 키로 쓰고 {name} 자리에 값을 넣는다.
 * 영어 묶음에 없는 키는 한국어 그대로(빌드 검사 scripts/check-i18n.mjs가 빠진 키를 막는다).
 */
export function tr(ko: string, vars?: Record<string, string | number | boolean | null | undefined>): string {
  const s = (lang === 'en' && dict?.[ko]) || ko;
  return vars ? s.replace(/\{(\w+)\}/g, (m, k: string) => (k in vars ? String(vars[k] ?? '') : m)) : s;
}

/** 시험용: 묶음을 직접 넣고 언어를 바꾼다 */
export function setLangForTest(l: Lang, d?: Record<string, string>) {
  lang = l;
  dict = d ?? dict;
}
