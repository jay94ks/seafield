// SPDX-License-Identifier: Apache-2.0

// 화면 설정 (내 계정 › 화면 설정, 캔버스 v215): 계정별로 웹 앱 데이터(GET/PUT /prefs)에 저장해 다른 브라우저에서도 같다.
// /prefs는 계정별 JSON 하나라, 다른 키를 지우지 않게 읽은 값에 덮어 쓴다(revision 없음, 마지막에 쓴 값이 이김).
import { api } from '../api/client';
import { applyAccountLang, type LangChoice } from '../i18n';

export interface UiPrefs {
  /** IANA 시간대. 비면 브라우저 시간대 */
  timeZone?: string;
  /** 화면 테마(캔버스 v224 DarkTheme). 기본은 시스템 설정 따름 */
  theme?: 'system' | 'light' | 'dark';
  /** 자동 갱신 기본 주기(초). 0 = 멈춤 */
  pollSeconds?: number;
  density?: 'normal' | 'compact';
  /** 대시보드 시작하기 카드를 숨김(캔버스 v224 StartSearch) */
  hideStart?: boolean;
  /** 내 계정의 기본 언어(웹 데몬이 읽는 유일한 키). ''는 정하지 않음 */
  language?: LangChoice;
}

export const DEFAULT_PREFS: Required<Omit<UiPrefs, 'timeZone'>> & { timeZone: string } = { timeZone: '', theme: 'system', pollSeconds: 30, density: 'normal', hideStart: false, language: '' };
export const POLL_SECONDS = [30, 60, 300, 0];
export const pollText = (s: number) => (s === 0 ? tr('멈춤') : s < 60 ? tr('{s}초', { s }) : tr('{p0}분', { p0: s / 60 }));

let current: UiPrefs = {};
/** 지금 적용된 시간대(없으면 undefined = 브라우저 시간대) */
export const prefTimeZone = () => current.timeZone || undefined;
/** 화면이 기본 주기(30초)로 감시할 때 대신 쓸 주기(ms) */
/** 대시보드 시작하기 카드를 숨겼는지 */
export const prefHideStart = () => current.hideStart === true;
export const prefPollMs = () => (current.pollSeconds === undefined ? undefined : current.pollSeconds * 1000);

import { applyTheme } from './theme';
import { tr } from '../i18n';
export { applyTheme, applyStoredTheme } from './theme';

/** 받은 값을 화면에 적용한다: 시간대·기본 갱신 주기는 다음 그리기부터, 표 줄 간격·밝기는 바로 */
export function applyPrefs(p: UiPrefs) {
  current = { ...p, timeZone: validTimeZone(p.timeZone) };
  try {
    document.documentElement.dataset.density = p.density === 'compact' ? 'compact' : 'normal';
  } catch {
    // 문서 없이 도는 테스트
  }
  applyTheme(p.theme);
  applyAccountLang(p.language ?? '');
}

type Stored = { prefs?: Record<string, unknown> | null };
/** 이 브라우저가 아는 IANA 시간대만 받는다. 모르는 이름이면 시각을 그릴 때마다 RangeError가 나니 버린다 */
export function validTimeZone(tz: unknown): string | undefined {
  if (typeof tz !== 'string' || !tz) return undefined;
  try {
    new Intl.DateTimeFormat('en-US', { timeZone: tz });
    return tz;
  } catch {
    return undefined;
  }
}
const pick = (raw: Record<string, unknown>): UiPrefs => ({
  timeZone: validTimeZone(raw.timeZone),
  theme: raw.theme === 'light' || raw.theme === 'dark' || raw.theme === 'system' ? raw.theme : undefined,
  pollSeconds: typeof raw.pollSeconds === 'number' && POLL_SECONDS.includes(raw.pollSeconds) ? raw.pollSeconds : undefined,
  density: raw.density === 'compact' || raw.density === 'normal' ? raw.density : undefined,
  hideStart: typeof raw.hideStart === 'boolean' ? raw.hideStart : undefined,
  language: raw.language === 'ko' || raw.language === 'en' || raw.language === '' ? raw.language : undefined,
});

export async function loadPrefs(signal?: AbortSignal): Promise<UiPrefs> {
  const r = await api.get<Stored | null>('/prefs', signal);
  return pick(r?.prefs ?? {});
}

/** 다른 키는 그대로 두고 화면 설정만 바꿔 저장한다 */
export async function savePrefs(p: UiPrefs): Promise<UiPrefs> {
  const r = await api.get<Stored | null>('/prefs');
  const next = { ...(r?.prefs ?? {}), ...p };
  // 웹 데몬은 PUT /prefs에 204(본문 없음)로 답하니, 답에 값이 없으면 보낸 값을 쓴다
  const w = await api.put<Stored | null>('/prefs', { prefs: next });
  return pick(w?.prefs ?? next);
}

/** 이 브라우저가 아는 시간대 목록(없으면 자주 쓰는 몇 개) */
export function timeZones(): string[] {
  const own = Intl.DateTimeFormat().resolvedOptions().timeZone;
  let all: string[] = [];
  try {
    all = (Intl as unknown as { supportedValuesOf?: (k: string) => string[] }).supportedValuesOf?.('timeZone') ?? [];
  } catch {
    all = [];
  }
  if (!all.length) all = ['Asia/Seoul', 'UTC', 'Asia/Tokyo', 'Europe/London', 'America/New_York', 'America/Los_Angeles'];
  return [...new Set([own, ...all])];
}

/** 'Asia/Seoul (UTC+9)' */
export function tzLabel(tz: string): string {
  try {
    const part = new Intl.DateTimeFormat('en-US', { timeZone: tz, timeZoneName: 'shortOffset' }).formatToParts(new Date()).find((x) => x.type === 'timeZoneName')?.value ?? '';
    return `${tz} (${part.replace('GMT', 'UTC') || 'UTC'})`;
  } catch {
    return tz;
  }
}
