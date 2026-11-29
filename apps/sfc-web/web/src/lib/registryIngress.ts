// SPDX-License-Identifier: Apache-2.0

// 저장소 인그레스 카드(UI-80I)의 한도 칸: 시간은 6h · 2m · 60s · 500ms, 크기는 8MiB · 1GiB · 바이트 숫자.
// 계약: docs/reference/web-api/08-ui-80.md 인그레스 맵핑. 상한 검사는 데몬(registry_ingress.go routeLimitsOf)과 같다.

export interface RouteLimits {
  timeoutMS: number;
  idleMS: number;
  responseMS: number;
  bodyBytes: number;
  requests: number;
}
export type LimitKey = keyof RouteLimits;
export const LIMIT_KEYS: LimitKey[] = ['timeoutMS', 'idleMS', 'responseMS', 'bodyBytes', 'requests'];
export const LIMIT_TEXT: Record<LimitKey, string> = { timeoutMS: '전체 시간', idleMS: '멈춤 허용', responseMS: '응답 대기', bodyBytes: 'body 크기', requests: '동시 요청' };

const UNIT_MS: Record<string, number> = { ms: 1, s: 1000, m: 60_000, h: 3_600_000, d: 86_400_000 };
/** "6h", "2m", "1h30m", "60s", "500ms" → ms. 숫자만이면 초. 못 읽으면 undefined */
export function parseMS(s: string): number | undefined {
  const t = s.trim().toLowerCase();
  if (!t) return undefined;
  if (/^\d+$/.test(t)) return Number(t) * 1000;
  const re = /(\d+(?:\.\d+)?)(ms|s|m|h|d)/g;
  let total = 0;
  let used = 0;
  for (let m = re.exec(t); m; m = re.exec(t)) {
    total += Number(m[1]) * UNIT_MS[m[2]];
    used += m[0].length;
  }
  return used === t.length && total > 0 ? Math.round(total) : undefined;
}
/** ms → 가장 큰 딱 떨어지는 단위: 21600000 → "6h", 90000 → "90s", 1500 → "1500ms" */
export function msText(ms: number): string {
  for (const [u, n] of [['h', 3_600_000], ['m', 60_000], ['s', 1000]] as const) if (ms % n === 0 && ms >= n) return `${ms / n}${u}`;
  return `${ms}ms`;
}
const UNIT_B: Record<string, number> = { b: 1, k: 1024, kb: 1024, kib: 1024, m: 1024 ** 2, mb: 1024 ** 2, mib: 1024 ** 2, g: 1024 ** 3, gb: 1024 ** 3, gib: 1024 ** 3 };
/** "8MiB", "1 GiB", "512k", "1048576" → 바이트(2의 거듭제곱 단위). 못 읽으면 undefined */
export function parseBytes(s: string): number | undefined {
  const m = /^(\d+(?:\.\d+)?)\s*([a-z]*)$/i.exec(s.trim());
  if (!m) return undefined;
  const u = UNIT_B[(m[2] || 'b').toLowerCase()];
  return u === undefined ? undefined : Math.round(Number(m[1]) * u);
}
export function bytesText(n: number): string {
  for (const [u, k] of [['GiB', 1024 ** 3], ['MiB', 1024 ** 2], ['KiB', 1024]] as const) if (n % k === 0 && n >= k) return `${n / k}${u}`;
  return String(n);
}
export const limitText = (k: LimitKey, v: number) => (k === 'bodyBytes' ? bytesText(v) : k === 'requests' ? String(v) : msText(v));
export const parseLimit = (k: LimitKey, s: string) => (k === 'bodyBytes' ? parseBytes(s) : k === 'requests' ? (/^\d+$/.test(s.trim()) ? Number(s.trim()) : undefined) : parseMS(s));

/** 인그레스 상한(데몬 routeLimitsOf). requests는 테넌트 route 한도(routeRequests)가 있으면 그것까지 */
export const ROUTE_MIN: RouteLimits = { timeoutMS: 1, idleMS: 1000, responseMS: 1, bodyBytes: 1, requests: 1 };
export const ROUTE_MAX: RouteLimits = { timeoutMS: 24 * 3_600_000, idleMS: 3_600_000, responseMS: 600_000, bodyBytes: 64 * 1024 ** 3, requests: 1024 };

export type LimitForm = Record<LimitKey, string>;
export const emptyForm = (): LimitForm => ({ timeoutMS: '', idleMS: '', responseMS: '', bodyBytes: '', requests: '' });
/** 지금 값 → 칸(맵핑이 없으면 빈 칸). blank에 든 칸은 처음 값과 같으면 비워 둔다(비우면 처음 값을 쓴다) */
export const formOf = (l: RouteLimits | undefined, d: RouteLimits, blank: LimitKey[] = []): LimitForm =>
  Object.fromEntries(LIMIT_KEYS.map((k) => [k, !l || (blank.includes(k) && l[k] === d[k]) ? '' : limitText(k, l[k])])) as LimitForm;

/** 칸 → 보낼 한도(빈 칸은 처음 값)와 칸별 문제 */
export function readForm(f: LimitForm, d: RouteLimits, maxRequests?: number): { value: RouteLimits; errors: Partial<Record<LimitKey, string>> } {
  const value = { ...d };
  const errors: Partial<Record<LimitKey, string>> = {};
  for (const k of LIMIT_KEYS) {
    if (!f[k].trim()) continue;
    const v = parseLimit(k, f[k]);
    if (v === undefined) errors[k] = k === 'bodyBytes' ? '8MiB처럼 적어 주세요' : k === 'requests' ? '숫자로 적어 주세요' : '60s, 2m, 6h처럼 적어 주세요';
    else value[k] = v;
  }
  const max = { ...ROUTE_MAX, requests: Math.min(ROUTE_MAX.requests, maxRequests ?? ROUTE_MAX.requests) };
  for (const k of LIMIT_KEYS) {
    if (errors[k]) continue;
    if (value[k] < ROUTE_MIN[k] || value[k] > max[k]) errors[k] = `${limitText(k, ROUTE_MIN[k])}~${limitText(k, max[k])}`;
  }
  if (!errors.idleMS && !errors.responseMS && value.idleMS < value.responseMS) errors.idleMS = '응답 대기 이상이어야 합니다';
  return { value, errors };
}
export const sameLimits = (a: RouteLimits, b: RouteLimits) => LIMIT_KEYS.every((k) => a[k] === b[k]);

/** 접속 주소(authority)의 호스트와 포트(없으면 443) */
export function authorityParts(a: string): { host: string; port: number; explicit: boolean } {
  const m = /^(\[[^\]]+\]|[^:]+)(?::(\d+))?$/.exec(a.trim());
  if (!m) return { host: a, port: 443, explicit: false };
  return { host: m[1], port: m[2] ? Number(m[2]) : 443, explicit: !!m[2] };
}
