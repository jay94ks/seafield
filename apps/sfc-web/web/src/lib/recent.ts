// SPDX-License-Identifier: Apache-2.0
import type { Hit } from './search';

// 전체 찾기에서 최근에 연 것(UI P4). 이름과 경로만 이 브라우저에 남기고(사용자·테넌트별) 값·상태는 남기지 않는다.
// 저장소가 막혀 있어도(시크릿 창·정책) 읽기는 빈 목록, 쓰기는 조용히 건너뛴다.

export const RECENT_MAX = 8;
export type RecentHit = Pick<Hit, 'kind' | 'label' | 'sub' | 'to' | 'tenant'>;

const key = (user: string, tenant: string) => `sfc.recent.${user}.${tenant || '-'}`;

/** 같은 곳(종류·이름·경로)은 맨 앞 하나로 하고 최대 RECENT_MAX개만 */
export function addRecent(list: RecentHit[], h: RecentHit, max = RECENT_MAX): RecentHit[] {
  const one: RecentHit = { kind: h.kind, label: h.label, to: h.to, ...(h.sub ? { sub: h.sub } : {}), ...(h.tenant ? { tenant: h.tenant } : {}) };
  return [one, ...list.filter((x) => !(x.kind === one.kind && x.label === one.label && x.to === one.to))].slice(0, max);
}

/** 저장된 글이 깨졌거나 모양이 다르면 그 항목만 버린다 */
export function parseRecent(raw: string | null): RecentHit[] {
  if (!raw) return [];
  try {
    const v: unknown = JSON.parse(raw);
    if (!Array.isArray(v)) return [];
    return v
      .filter((x): x is RecentHit => !!x && typeof x === 'object' && typeof x.kind === 'string' && typeof x.label === 'string' && typeof x.to === 'string' && x.to.startsWith('/'))
      .map((x) => ({ kind: x.kind, label: x.label, to: x.to, ...(typeof x.sub === 'string' ? { sub: x.sub } : {}), ...(typeof x.tenant === 'string' ? { tenant: x.tenant } : {}) }))
      .slice(0, RECENT_MAX);
  } catch {
    return [];
  }
}

export function loadRecent(user: string, tenant: string): RecentHit[] {
  try {
    return parseRecent(localStorage.getItem(key(user, tenant)));
  } catch {
    return [];
  }
}

export function saveRecent(user: string, tenant: string, h: RecentHit): void {
  try {
    localStorage.setItem(key(user, tenant), JSON.stringify(addRecent(loadRecent(user, tenant), h)));
  } catch {
    /* 저장소가 막혔다: 최근 목록 없이 쓴다 */
  }
}
