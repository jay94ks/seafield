// SPDX-License-Identifier: Apache-2.0

import { beforeEach, describe, expect, it, vi } from 'vitest';

// 웹 데몬의 /prefs 답을 흉내 낸다: GET은 {prefs}, PUT은 204(본문 없음 → null)
const stored: { prefs: Record<string, unknown> | null } = { prefs: null };
vi.mock('../api/client', () => ({
  api: {
    get: vi.fn(async () => ({ prefs: stored.prefs ?? {} })),
    put: vi.fn(async (_p: string, body: { prefs: Record<string, unknown> }) => {
      stored.prefs = body.prefs;
      return null;
    }),
  },
}));

import { loadPrefs, savePrefs } from './uiPrefs';

describe('화면 설정 저장', () => {
  beforeEach(() => {
    stored.prefs = null;
  });
  it('저장한 적 없는 새 계정에서 PUT이 204로 답해도 저장한 값을 돌려준다', async () => {
    const saved = await savePrefs({ theme: 'dark', language: '' });
    expect(saved.theme).toBe('dark');
    expect(saved.language).toBe('');
    expect((await loadPrefs()).theme).toBe('dark');
  });
  it('다른 키는 지우지 않는다', async () => {
    stored.prefs = { other: 1, theme: 'light' };
    await savePrefs({ hideStart: true });
    expect(stored.prefs).toEqual({ other: 1, theme: 'light', hideStart: true });
  });
});
