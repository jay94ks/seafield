// SPDX-License-Identifier: Apache-2.0

/** 다시 연결 간격(ms): 시도마다 늘려 10초 → 20초 → 40초, 최대 60초 */
export function retryDelay(tries: number): number {
  return Math.min(10_000 * 2 ** Math.max(0, tries), 60_000);
}
