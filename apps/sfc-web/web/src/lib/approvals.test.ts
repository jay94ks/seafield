// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from 'vitest';
import { approvalLeft, canDeny, decidable, decideBody, decidePath, decidersText, denyBody, inScope, myTurn } from './approvals';

describe('승인 공통 계약 화면 계산', () => {
  it('만료가 지나면 결정할 수 없다', () => {
    expect(decidable({ state: 'pending', canDecide: true, expiresAt: 0 }, 1000)).toBe(true);
    expect(decidable({ state: 'pending', canDecide: true, expiresAt: 900 }, 1000)).toBe(false);
    expect(decidable({ state: 'pending', canDecide: false, expiresAt: 0 }, 1000)).toBe(false);
    expect(decidable({ state: 'approved', canDecide: true, expiresAt: 0 }, 1000)).toBe(false);
  });
  it('남은 시간', () => {
    expect(approvalLeft(0, 0)).toBeUndefined();
    expect(approvalLeft(30 * 60_000, 0)).toBe('30분 남음');
    expect(approvalLeft(5 * 3600_000, 0)).toBe('5시간 남음');
    expect(approvalLeft(-1, 0)).toBe('만료됨');
  });
  it('비밀값 묶음은 거절이 없다', () => {
    expect(canDeny({ kind: 'secret-group' })).toBe(false);
    expect(canDeny({ kind: 'cd-candidate' })).toBe(true);
  });
  it('결정 본문: 이유 300자, 빈 비밀번호 칸은 뺀다', () => {
    expect(decideBody({ revision: 7 }, 'op1', ' ')).toEqual({ opId: 'op1', expected: 7 });
    expect(decideBody({ revision: 7 }, 'op1', 'x'.repeat(400)).reason).toHaveLength(300);
    expect(decideBody({ revision: 7 }, 'op1', undefined, { 'db/main': 'pw' })).toEqual({ opId: 'op1', expected: 7, passwords: { 'db/main': 'pw' } });
  });
  it('결정하는 사람', () => {
    expect(decidersText({ deciders: [{ role: 'tenant-admin', tenant: 'shop' }, { role: 'system-admin' }] })).toBe('shop 테넌트 관리자, 시스템 관리자');
  });
});

describe('승인 대기 범위 · 결정 경로', () => {
  const base = { scope: { level: 'tenant' as const, tenant: 'shop' }, deciders: [{ role: 'tenant-admin', tenant: 'shop' }] };
  it('클러스터 화면은 클러스터 항목과 시스템 관리자가 결정하는 항목', () => {
    expect(inScope(base, { kind: 'tenant', tenant: 'shop' })).toBe(true);
    expect(inScope(base, { kind: 'cluster' })).toBe(false);
    expect(inScope({ ...base, deciders: [{ role: 'system-admin' }] }, { kind: 'cluster' })).toBe(true);
    expect(inScope({ scope: { level: 'cluster' }, deciders: [] }, { kind: 'cluster' })).toBe(true);
  });
  it('id의 /는 경로에서 감싼다', () => {
    expect(decidePath({ kind: 'cd-candidate', id: 'shop/php-shop/b77d' }, 'approve')).toBe('/approvals/cd-candidate/shop%2Fphp-shop%2Fb77d/approve');
  });
  it('거절 본문에는 opId가 없고, 승인 본문은 이름 확인을 싣는다', () => {
    expect(denyBody({ revision: 7 }, '  ')).toEqual({ expected: 7 });
    expect(decideBody({ revision: 7 }, 'x', undefined, undefined, 'shop-cache')).toEqual({ opId: 'x', expected: 7, confirmName: 'shop-cache' });
  });
  it('결과 확인 중은 내 차례에서 뺀다', () => {
    const a = { ...base, kind: 'cd-candidate', id: '1', subject: '', effect: '', requestedBy: '', requestedAt: 0, expiresAt: 0, state: 'pending', proof: 'none' as const, canDecide: true, revision: 1 };
    expect(myTurn([a, { ...a, id: '2', waiting: [{ kind: 'op', op: 'o' }] }], 0).map((x) => x.id)).toEqual(['1']);
  });
});
