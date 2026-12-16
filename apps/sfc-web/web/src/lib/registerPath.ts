// SPDX-License-Identifier: Apache-2.0

import { tr } from '../i18n';

/**
 * 고정 데이터 저장소 등록의 경로(이 테넌트 폴더 <저장 경로>/tenants/<테넌트>/ 아래의 상대 경로).
 * sfcd nodestorage.ValidRegisterRel과 같은 규칙: 정리된 경로, .. 없음, 8단까지, 단마다 영문·숫자·.·_·- 64자까지.
 * 빈 값은 맞다(데이터 저장소 이름을 쓴다).
 */
export function registerPathError(p: string): string | undefined {
  if (!p) return undefined;
  if (p.startsWith('/')) return tr('상대 경로로 적습니다(이 테넌트 폴더 아래)');
  const parts = p.split('/');
  if (p.length > 255 || parts.length > 8 || parts.some((x) => !x || x.length > 64 || x === '.' || x === '..' || !/^[A-Za-z0-9._-]+$/.test(x))) {
    return tr('영문·숫자·.·-·_ 이름을 /로 이어 8단까지 씁니다(.. 안 됨)');
  }
  return undefined;
}

/** 등록하면 만들어질 위치(미리보기). 저장 경로가 <디스크>:/경로 모양이어도 글자 그대로 잇는다 */
export function registerPlace(rootPath: string, tenant: string, path: string, name: string): string {
  return `${rootPath.replace(/\/$/, '')}/tenants/${tenant}/${path || name || '…'}`;
}
