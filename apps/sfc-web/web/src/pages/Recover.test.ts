// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from 'vitest';
import { answerReady, lastLogin } from './Recover';
import { cardStatus, serialHead } from '../api/recovery';
import { mockFetch, MOCK_BOB_CARD, recoveryAllows } from '../api/mock/router';
import type { UserCredential } from '../api/types';

const c = (id: string, kind: UserCredential['kind'], enabled = true): UserCredential => ({ id, kind, enabled });

describe('복구 화면', () => {
  it('10칸과 일련번호가 다 차야 확인', () => {
    const full = Array(10).fill('a0');
    expect(answerReady('t72t-068y', full)).toBe(true);
    expect(answerReady('T72T-068', full)).toBe(false);
    expect(answerReady('T72T068Y', [...full.slice(1), 'G'])).toBe(false);
  });
  it('마지막 키·비밀번호는 끌 수 없음, 토큰·카드는 셈하지 않음', () => {
    const list = [c('pw', 'password'), c('tok', 'token'), c('card', 'card'), c('k', 'key', false)];
    expect(lastLogin(list, list[0])).toBe(true);
    expect(lastLogin(list, list[1])).toBe(false);
    expect(lastLogin([...list, c('k2', 'key')], list[0])).toBe(false);
  });
  it('카드 줄 표시', () => {
    expect(serialHead('t72t')).toBe('T72T-…');
    expect(cardStatus(true, { serialPrefix: 'T72T', issuedAt: '', failures: 1, locked: false })).toBe('ok');
    expect(cardStatus(false, undefined)).toBe('off');
    expect(cardStatus(true, { serialPrefix: 'K4QZ', issuedAt: '', failures: 3, locked: true })).toBe('locked');
  });
  it('복구 로그인이 쓸 수 있는 요청', () => {
    expect(recoveryAllows('GET', '/me/credentials', {})).toBe(true);
    expect(recoveryAllows('POST', '/ops', { action: 'disable-credential' })).toBe(true);
    expect(recoveryAllows('POST', '/ops', { action: 'put-user' })).toBe(false);
    expect(recoveryAllows('GET', '/users', {})).toBe(false);
  });
  it('목업: 없는 사용자·잠긴 카드는 denied, 맞으면 새 카드와 복구 로그인', async () => {
    expect((await mockFetch('POST', '/auth/recovery/challenge', { username: 'nobody' })).status).toBe(403);
    expect((await mockFetch('POST', '/auth/recovery/challenge', { username: 'carol' })).status).toBe(403);
    const ch = (await mockFetch('POST', '/auth/recovery/challenge', { username: 'bob' })).json as { ticketId: string; cells: number[] };
    expect(ch.cells).toHaveLength(10);
    const r = (await mockFetch('POST', '/auth/recovery/answer', { ticketId: ch.ticketId, serial: MOCK_BOB_CARD.serial, answers: ch.cells.map((n) => MOCK_BOB_CARD.values[n]) })).json as { matched: boolean; card: { values: number[] } };
    expect(r.matched).toBe(true);
    expect(r.card.values).toHaveLength(100);
    // 쓴 질문표는 다시 못 쓴다
    expect((await mockFetch('POST', '/auth/recovery/answer', { ticketId: ch.ticketId, serial: 'x', answers: [] })).status).toBe(401);
    // 카드가 바뀌었으니 옛 일련번호는 denied (실패로 세지 않음)
    const ch2 = (await mockFetch('POST', '/auth/recovery/challenge', { username: 'bob' })).json as { ticketId: string };
    expect((await mockFetch('POST', '/auth/recovery/answer', { ticketId: ch2.ticketId, serial: MOCK_BOB_CARD.serial, answers: Array(10).fill(0) })).status).toBe(403);
  });
});

describe('카드 줄 읽기', () => {
  it('/users/{u}의 serial 전체·Unix 초도 앞 4자·ISO로', async () => {
    const { toUser } = await import('../api/endpoints');
    const u = toUser({ id: 'u', username: 'bob', enabled: true, systemAdmin: false, revision: 1, credentials: [{ id: 'card-1', method: 'recovery-card', enabled: true, recovery: { serial: 'T72T068Y', issuedAt: 1796029272, failures: 1, locked: false } }] });
    expect(u.credentials[0]).toMatchObject({ kind: 'card', recovery: { serialPrefix: 'T72T', issuedAt: new Date(1796029272000).toISOString(), failures: 1, locked: false } });
  });
});
