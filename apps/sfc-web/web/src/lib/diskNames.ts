// SPDX-License-Identifier: Apache-2.0

/**
 * 저장 경로를 "<디스크>:/하위경로"로 적는 이름(storage-disk-names). sfcd가 관리하는 마운트의
 * 묶음 이름, 없으면 파티션 이름이다(sfcd nodestorage.ValidDiskName과 같은 글자). 그 밖의 디스크는 이름이 없어 절대 경로를 쓴다.
 */
export const validDiskName = (s: string) => /^[a-z0-9_-]{1,64}$/.test(s);

/** 관리 마운트 자리의 이름: 묶음이면 묶음 이름, 아니면 파티션 이름. 이름 모양이 아니면 undefined */
export function diskNameOf(disk: { kind?: string; bundle?: string }, part: { name: string }): string | undefined {
  const n = disk.kind === 'bundle' && disk.bundle ? disk.bundle : part.name;
  return validDiskName(n) ? n : undefined;
}

/** "<디스크>:/하위경로"(하위 경로가 없으면 "<디스크>:") */
export const diskRootPath = (name: string, sub: string) => (sub ? `${name}:/${sub.replace(/^\/+/, '')}` : `${name}:`);
