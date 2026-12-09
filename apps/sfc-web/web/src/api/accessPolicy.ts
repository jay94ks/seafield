// SPDX-License-Identifier: Apache-2.0

// 접근 수명(AccessPolicy, web-api 68 · 캔버스 AccountDeleteCompat ⑦).
// 읽기 GET /system/access-policy(로그인한 누구나), 바꾸기는 POST /ops set-access-policy(시스템 관리자, expected = revision, 바꾼 칸만).
// payload 칸은 snake_case 그대로. 0은 기본값으로 되돌림.
import { api } from './client';

export const ACCESS_POLICY_PATH = '/system/access-policy';

export interface Lifetimes {
  accessTokenSeconds: number;
  refreshTokenSeconds: number;
}
export interface AccessPolicy extends Lifetimes {
  /** false: sfcd가 아직 이 정책을 모름 → 기본값 한 줄만 */
  supported: boolean;
  /** 0 = 한 번도 바꾸지 않음 */
  revision: number;
  effective: Lifetimes;
  defaults: Lifetimes;
  limits: { access: { min: number; max: number }; refresh: { min: number; max: number } };
}

export const DEFAULT_LIFETIMES: Lifetimes = { accessTokenSeconds: 3600, refreshTokenSeconds: 86400 };
export const DEFAULT_LIMITS: AccessPolicy['limits'] = { access: { min: 300, max: 86400 }, refresh: { min: 3600, max: 2592000 } };

const num = (v: unknown, d: number) => (typeof v === 'number' && Number.isFinite(v) && v >= 0 ? v : d);
export function normAccessPolicy(r: Partial<AccessPolicy> | undefined): AccessPolicy {
  const defaults = { accessTokenSeconds: num(r?.defaults?.accessTokenSeconds, DEFAULT_LIFETIMES.accessTokenSeconds), refreshTokenSeconds: num(r?.defaults?.refreshTokenSeconds, DEFAULT_LIFETIMES.refreshTokenSeconds) };
  const access = num(r?.accessTokenSeconds, 0);
  const refresh = num(r?.refreshTokenSeconds, 0);
  return {
    supported: r?.supported !== false,
    revision: num(r?.revision, 0),
    accessTokenSeconds: access,
    refreshTokenSeconds: refresh,
    defaults,
    effective: { accessTokenSeconds: num(r?.effective?.accessTokenSeconds, access || defaults.accessTokenSeconds), refreshTokenSeconds: num(r?.effective?.refreshTokenSeconds, refresh || defaults.refreshTokenSeconds) },
    limits: { access: { ...DEFAULT_LIMITS.access, ...r?.limits?.access }, refresh: { ...DEFAULT_LIMITS.refresh, ...r?.limits?.refresh } },
  };
}
export const accessPolicy = async (signal?: AbortSignal) => normAccessPolicy(await api.get<Partial<AccessPolicy>>(ACCESS_POLICY_PATH, signal));

export type LifeUnit = 'm' | 'h' | 'd';
export const UNIT_SECONDS: Record<LifeUnit, number> = { m: 60, h: 3600, d: 86400 };

/** 딱 나누어떨어지는 가장 큰 단위 */
export function splitSeconds(s: number): { n: number; unit: LifeUnit } {
  if (s > 0 && s % 86400 === 0) return { n: s / 86400, unit: 'd' };
  if (s > 0 && s % 3600 === 0) return { n: s / 3600, unit: 'h' };
  return { n: Math.round(s / 60), unit: 'm' };
}

/** 바꾼 칸만 담은 payload. undefined면 보낼 것이 없음 */
export function accessDelta(cur: Lifetimes, next: Lifetimes): { access_token_seconds?: number; refresh_token_seconds?: number } | undefined {
  const d: { access_token_seconds?: number; refresh_token_seconds?: number } = {};
  if (next.accessTokenSeconds !== cur.accessTokenSeconds) d.access_token_seconds = next.accessTokenSeconds;
  if (next.refreshTokenSeconds !== cur.refreshTokenSeconds) d.refresh_token_seconds = next.refreshTokenSeconds;
  return Object.keys(d).length ? d : undefined;
}

/** 칸 검사: 'range-access' · 'range-refresh' · 'order'(refresh < access). 0(기본값)은 기본값으로 따진다 */
export function accessPolicyError(p: Pick<AccessPolicy, 'defaults' | 'limits'>, next: Lifetimes): 'range-access' | 'range-refresh' | 'order' | undefined {
  const a = next.accessTokenSeconds || p.defaults.accessTokenSeconds;
  const r = next.refreshTokenSeconds || p.defaults.refreshTokenSeconds;
  if (next.accessTokenSeconds && (a < p.limits.access.min || a > p.limits.access.max)) return 'range-access';
  if (next.refreshTokenSeconds && (r < p.limits.refresh.min || r > p.limits.refresh.max)) return 'range-refresh';
  if (r < a) return 'order';
  return undefined;
}
