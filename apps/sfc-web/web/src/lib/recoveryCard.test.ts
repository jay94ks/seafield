// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from 'vitest';
import { cardFileName, cardMarkdown, normSerial, parseCell, serialText, sheetOk, type RecoveryCardSheet } from './recoveryCard';

const sheet: RecoveryCardSheet = { serial: 'T72T068Y', issuedAt: '2026-11-30T03:00:00Z', values: [...Array(100).keys()].map((i) => (i * 37) & 0xff) };

describe('복구 카드', () => {
  it('일련번호', () => {
    expect(serialText('t72t068y')).toBe('T72T-068Y');
    expect(normSerial(' t72t-068y ')).toBe('T72T068Y');
  });
  it('칸 값은 두 글자 16진만, 대소문자 구분 없음', () => {
    expect(parseCell('a0')).toBe(0xa0);
    expect(parseCell('FF')).toBe(255);
    expect(parseCell('F')).toBeUndefined();
    expect(parseCell('G1')).toBeUndefined();
  });
  it('MD는 견본 배치 (10×10, 대문자 16진, 사용자 이름 없음)', () => {
    const md = cardMarkdown(sheet);
    expect(md).toContain('일련번호: T72T-068Y');
    expect(md).toContain('| 0_ | 00 | 25 | 4A |');
    expect(md.split('\n').filter((l) => /^\| \d_ \|/.test(l))).toHaveLength(10);
    expect(cardFileName(sheet, 'md')).toBe('seafield-recovery-T72T-068Y.md');
  });
  it('시트 검사', () => {
    expect(sheetOk(sheet)).toBe(true);
    expect(sheetOk({ ...sheet, values: [1, 2] })).toBe(false);
    expect(sheetOk({ ...sheet, values: [...sheet.values.slice(1), 256] })).toBe(false);
  });
});
