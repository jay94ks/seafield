// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { errorAt, recordId, recordOps, slotBody, slotError, slotId, ttlError } from './clusterRecords';

describe('ID 규칙 (web-api 71)', () => {
  it('문서의 예', () => {
    expect(recordId('www', 'host-v4')).toBe('www-a');
    expect(recordId('@', 'mx')).toBe('apex-mx');
    expect(recordId('_dmarc', 'txt')).toBe('dmarc-txt');
    expect(recordId('*.api', 'host-v6')).toBe('wildcard-api-aaaa');
    expect(recordId('*', 'host-v4')).toBe('wildcard-a');
  });
  it('겹치면 -2, -3, 32바이트 안', () => {
    expect(recordId('www', 'host-v4', ['www-a'])).toBe('www-a-2');
    expect(recordId('www', 'host-v4', ['www-a', 'www-a-2'])).toBe('www-a-3');
    const long = recordId('a-very-long-subdomain-name-for-testing', 'host-v6', []);
    expect(long.length).toBeLessThanOrEqual(32);
    expect(long.endsWith('-aaaa')).toBe(true);
    expect(recordId('a-very-long-subdomain-name-for-testing', 'host-v6', [long]).length).toBeLessThanOrEqual(32);
  });
  it('칸은 비어 있는 첫 s번호', () => {
    expect(slotId([])).toBe('s1');
    expect(slotId(['s1', 's3'])).toBe('s2');
  });
});

describe('칸 검사', () => {
  it('종류별 값', () => {
    expect(slotError('host-v4', { id: 's1', manual: true, sourceText: '203.0.113.10' })).toBeUndefined();
    expect(slotError('host-v4', { id: 's1', manual: true, sourceText: '2001:db8::1' })).toBe('v4');
    expect(slotError('host-v6', { id: 's1', manual: true, sourceText: '2001:db8::1' })).toBeUndefined();
    expect(slotError('host-v6', { id: 's1', manual: true, sourceText: '1.2.3.4' })).toBe('v6');
    expect(slotError('cname', { id: 's1', manual: true, sourceText: 'shop.example.com.' })).toBeUndefined();
    expect(slotError('cname', { id: 's1', manual: true, sourceText: 'not a host' })).toBe('host');
    expect(slotError('mx', { id: 's1', manual: true, sourceText: 'mx1.example.com' })).toBe('priority');
    expect(slotError('mx', { id: 's1', manual: true, sourceText: 'mx1.example.com', priority: 10 })).toBeUndefined();
    expect(slotError('txt', { id: 's1', manual: true, sourceText: 'x'.repeat(2049) })).toBe('txt-long');
  });
  it('노드 칸은 A/AAAA만, 노드가 있어야', () => {
    expect(slotError('host-v4', { id: 's1', manual: false })).toBe('node');
    expect(slotError('host-v4', { id: 's1', manual: false, sourceNode: 'jay2' })).toBeUndefined();
    expect(slotError('txt', { id: 's1', manual: false, sourceNode: 'jay2' })).toBe('node-kind');
  });
  it('보낼 모양과 TTL', () => {
    expect(slotBody({ id: 's1', manual: true, sourceText: ' 1.2.3.4 ', sourceNode: 'x' })).toEqual({ id: 's1', manual: true, sourceText: '1.2.3.4' });
    expect(slotBody({ id: 's2', manual: false, sourceText: 'x', sourceNode: 'jay2' })).toEqual({ id: 's2', manual: false, sourceNode: 'jay2' });
    expect(ttlError(4)).toBe('range');
    expect(ttlError(300)).toBeUndefined();
    expect(ttlError(3601)).toBe('range');
  });
});

describe('편집 delta', () => {
  const rec = { id: 'www-a', name: 'www', kind: 'host-v4' as const, ttl: 300, slots: [{ id: 's1', manual: true, sourceText: '1.1.1.1', resolved: ['1.1.1.1'] }, { id: 's2', manual: false, sourceNode: 'jay2', resolved: [] }] };
  it('새 레코드는 record-add 하나', () => {
    expect(recordOps(undefined, { id: 'www-a', name: 'www', kind: 'host-v4', ttl: 300, slots: [{ id: 's1', manual: true, sourceText: '1.1.1.1' }] })).toEqual([{ op: 'record-add', record: { id: 'www-a', name: 'www', kind: 'host-v4', ttl: 300, slots: [{ id: 's1', manual: true, sourceText: '1.1.1.1' }] } }]);
  });
  it('칸 바꿈·뺌·더함 뒤에 record-set(그때의 칸)', () => {
    const ops = recordOps(rec, { id: 'www-a', name: 'www', kind: 'host-v4', ttl: 60, slots: [{ id: 's1', manual: true, sourceText: '1.1.1.2' }, { id: 's3', manual: true, sourceText: '2.2.2.2' }] });
    expect(ops.map((o) => o.op)).toEqual(['slot-remove', 'slot-set', 'slot-add', 'record-set']);
    expect((ops[3] as { record: { slots: { id: string }[] } }).record.slots.map((x) => x.id)).toEqual(['s1', 's3']);
  });
  it('남는 칸이 없으면 더한 뒤 뺀다', () => {
    const ops = recordOps(rec, { id: 'www-a', name: 'www', kind: 'host-v4', ttl: 300, slots: [{ id: 's3', manual: true, sourceText: '2.2.2.2' }] });
    expect(ops.map((o) => o.op)).toEqual(['slot-add', 'slot-remove', 'slot-remove']);
    expect(recordOps(rec, { ...rec, slots: rec.slots })).toEqual([]);
  });
});

describe('거절 at', () => {
  it('본문 at 또는 문장 앞', () => {
    expect(errorAt({ body: { code: 'X', raw: { at: 'www-a/s2' } } })).toBe('www-a/s2');
    expect(errorAt({ body: { code: 'X', message: 'www-a/s2: node jay3 has no external address' } })).toBe('www-a/s2');
    expect(errorAt({ body: { code: 'X', message: 'expected revision is stale' } })).toBeUndefined();
  });
});
