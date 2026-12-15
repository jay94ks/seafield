// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from 'vitest';
import { clusterItems, tenantItems } from '../layout/TopBar';
import { extraScreens, screenHits } from './screens';

describe('화면 결과', () => {
  it('메뉴 항목마다 화면 결과가 하나씩, 범위·묶음이 sub에 들어간다', () => {
    const items = clusterItems();
    const hits = screenHits(items, '클러스터');
    expect(hits).toHaveLength(items.length);
    expect(hits.every((h) => h.kind === '화면' && (h.sub ?? '').startsWith('클러스터'))).toBe(true);
    expect(hits.map((h) => h.to)).toEqual(items.map((i) => i.to));
  });
  it('테넌트 메뉴 주소는 v2(/t/…)다', () => {
    expect(screenHits(tenantItems('a'), 't').every((h) => h.to.startsWith('/t/a'))).toBe(true);
  });
  it('추가 화면은 v2 주소만 쓰고, 관리자가 아니면 클러스터 탭이 없다', () => {
    const all = extraScreens(true, 'a');
    expect(all.some((h) => h.to === '/c/settings/backup')).toBe(true);
    expect(all.some((h) => /^\/(c\/(backup|policy)|images|system)\b/.test(h.to))).toBe(false);
    const user = extraScreens(false, 'a');
    expect(user.some((h) => h.to.startsWith('/c/'))).toBe(false);
    expect(extraScreens(false, '').every((h) => !h.to.startsWith('/t/'))).toBe(true);
  });
});
