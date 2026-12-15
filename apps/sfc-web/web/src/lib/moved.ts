// SPDX-License-Identifier: Apache-2.0

// 옛 주소 아래 어디든 같은 화면의 새 주소로 보낸다(UI P5). 뒤의 경로·?쿼리·#조각은 그대로 남긴다.
// pathname이 from이거나 from/로 시작하지 않으면 undefined.
export function movedTo(pathname: string, search: string, hash: string, from: string, to: string): string | undefined {
  if (pathname !== from && !pathname.startsWith(`${from}/`)) return undefined;
  return `${to}${pathname.slice(from.length)}${search}${hash}`;
}

/** 클러스터 설정으로 접은 옛 주소 (옛 → 새) */
export const SETTINGS_MOVES: [string, string][] = [
  ['/c/backup', '/c/settings/backup'],
  ['/c/policy', '/c/settings/policy'],
];
