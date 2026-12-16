// SPDX-License-Identifier: Apache-2.0

// 본인 비밀번호 설정·관리자 재설정 (docs/reference/web-api/65-recovery-cards.md).
// 비밀번호는 이 요청에만 싣고 저장소·로그·URL·초안에 두지 않는다.
export const MIN_PASSWORD = 6;

/** 새 비밀번호 credential 이름: password-YYYYMMDDHHMMSS (UTC). sfcd가 같은 모양만 받는다 */
export function newPasswordName(now = new Date()): string {
  const p = (n: number, w = 2) => String(n).padStart(w, '0');
  return `password-${p(now.getUTCFullYear(), 4)}${p(now.getUTCMonth() + 1)}${p(now.getUTCDate())}${p(now.getUTCHours())}${p(now.getUTCMinutes())}${p(now.getUTCSeconds())}`;
}

/** 글자(코드 포인트) 수로 센다: sfcd와 같다 */
export const passwordLength = (s: string) => [...s].length;
export const passwordOk = (s: string) => passwordLength(s) >= MIN_PASSWORD;
