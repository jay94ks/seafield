// SPDX-License-Identifier: Apache-2.0

// 긴급 차단 창의 기본 선택. 사람이 고르지 않은 값이 창이 열린 동안 다른 것으로 옮겨 가면 안 된다.

/** 처음 받은 값을 끝까지 쓴다: 창은 처음 받은 인그레스 목록으로 고른다. 사라진 선택은 서버가 거절한다 */
export const keepFirst = <T>(kept: T | undefined, next: T | undefined): T | undefined => kept ?? next;

/** 경로의 기본값: 그 호스트에서 막히지 않은 첫 규칙 */
export const defaultPrefix = (routes: { r: { prefix: string; blocked?: unknown } }[]): string =>
  routes.find((f) => !f.r.blocked)?.r.prefix ?? routes[0]?.r.prefix ?? '/';

/** 출발지 차단의 테넌트 후보. 목록 없이 연 창은 세션의 테넌트를 목록이 온 뒤에도 후보에 둔다 */
export const sourceTenants = (current: string | undefined, listed: string[], atOpen: string[]): string[] => [...new Set([...(current ? [current] : []), ...listed, ...atOpen])];
