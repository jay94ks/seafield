// SPDX-License-Identifier: Apache-2.0

import { prefTimeZone } from './uiPrefs';
import { locale, tr } from '../i18n';

export function fmtBytes(n: number | undefined): string {
  if (n === undefined || n === null || Number.isNaN(n)) return '—';
  const u = ['B', 'KiB', 'MiB', 'GiB', 'TiB'];
  let i = 0;
  let v = n;
  while (v >= 1024 && i < u.length - 1) {
    v /= 1024;
    i++;
  }
  return `${v >= 100 || i === 0 ? Math.round(v) : v.toFixed(1)} ${u[i]}`;
}

export function pct(used?: number, total?: number): number {
  if (!used || !total) return 0;
  return Math.max(0, Math.min(100, Math.round((used / total) * 100)));
}

export function hhmmss(d: Date | string | undefined): string {
  if (!d) return '—';
  const x = typeof d === 'string' ? new Date(d) : d;
  return x.toLocaleTimeString(locale(), { hour12: false, timeZone: prefTimeZone() });
}

/** 'HH:MM' (화면 설정 시간대) */
export function hhmm(d: Date | string | undefined): string {
  if (!d) return '—';
  const x = typeof d === 'string' ? new Date(d) : d;
  return x.toLocaleTimeString('en-GB', { hour: '2-digit', minute: '2-digit', hour12: false, timeZone: prefTimeZone() });
}

export function fmtTime(iso: string | undefined): string {
  if (!iso) return '—';
  const d = new Date(iso);
  const today = new Date();
  const tz = prefTimeZone();
  const day = (x: Date) => x.toLocaleDateString('en-CA', { timeZone: tz });
  if (day(d) === day(today)) return d.toLocaleTimeString(locale(), { hour: '2-digit', minute: '2-digit', hour12: false, timeZone: tz });
  return d.toLocaleString(locale(), { month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit', hour12: false, timeZone: tz });
}

/** 날짜만, 연도까지: '2026. 2. 25.' (화면 설정 시간대). 유효 기간·갱신 예정처럼 날짜가 중요한 곳 */
export function fmtDate(iso: string | undefined): string {
  if (!iso) return '—';
  return new Date(iso).toLocaleDateString(locale(), { year: 'numeric', month: 'numeric', day: 'numeric', timeZone: prefTimeZone() });
}

/** '오늘 07:12' · '어제 22:05' · '11월 25일 22:05' (화면 설정 시간대) */
export function dayTime(iso: string | undefined, now = new Date()): string {
  if (!iso) return '—';
  const d = new Date(iso);
  const tz = prefTimeZone();
  const day = (x: Date) => x.toLocaleDateString('en-CA', { timeZone: tz });
  const hm = d.toLocaleTimeString(locale(), { hour: '2-digit', minute: '2-digit', hour12: false, timeZone: tz });
  if (day(d) === day(now)) return tr('오늘 {hm}', { hm });
  if (day(d) === day(new Date(now.getTime() - 86_400_000))) return tr('어제 {hm}', { hm });
  return `${d.toLocaleDateString(locale(), { month: 'long', day: 'numeric', timeZone: tz })} ${hm}`;
}
export function ago(iso: string | undefined): string {
  if (!iso) return '—';
  const s = Math.round((Date.now() - Date.parse(iso)) / 1000);
  if (s < 0) return tr('방금');
  if (s < 60) return tr('{n}초 전', { n: s });
  if (s < 3600) return tr('{n}분 전', { n: Math.floor(s / 60) });
  if (s < 86400) return tr('{n}시간 전', { n: Math.floor(s / 3600) });
  return tr('{n}일 전', { n: Math.floor(s / 86400) });
}

export function until(iso: string | undefined): string {
  if (!iso) return '—';
  const s = Math.round((Date.parse(iso) - Date.now()) / 1000);
  if (s <= 0) return tr('만료됨');
  if (s < 60) return tr('{n}초 후', { n: s });
  return tr('{n}분 후', { n: Math.floor(s / 60) });
}

export function uptime(sec?: number): string {
  if (!sec) return '—';
  if (sec < 3600) return tr('{n}분', { n: Math.floor(sec / 60) });
  if (sec < 86400) return tr('{n}시간', { n: Math.floor(sec / 3600) });
  return tr('{n}일', { n: Math.floor(sec / 86400) });
}

/** 해시·ID 가운데 줄임 */
export function middle(s: string, head = 8, tail = 6): string {
  return s.length <= head + tail + 1 ? s : `${s.slice(0, head)}…${s.slice(-tail)}`;
}
