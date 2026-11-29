// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from 'vitest';
import { authorityParts, bytesText, formOf, msText, parseBytes, parseMS, readForm, type RouteLimits } from './registryIngress';

const D: RouteLimits = { timeoutMS: 30_000, idleMS: 60_000, responseMS: 10_000, bodyBytes: 8 << 20, requests: 64 };

describe('registry ingress limits', () => {
  it('reads and writes durations and sizes', () => {
    expect(parseMS('6h')).toBe(21_600_000);
    expect(parseMS('1h30m')).toBe(5_400_000);
    expect(parseMS('500ms')).toBe(500);
    expect(parseMS('60')).toBe(60_000);
    expect(parseMS('6x')).toBeUndefined();
    expect(msText(21_600_000)).toBe('6h');
    expect(msText(90_000)).toBe('90s');
    expect(msText(1500)).toBe('1500ms');
    expect(parseBytes('8MiB')).toBe(8 << 20);
    expect(parseBytes('1 GiB')).toBe(1 << 30);
    expect(parseBytes('12q')).toBeUndefined();
    expect(bytesText(16 << 20)).toBe('16MiB');
  });
  it('blank fields take the defaults; caps match the daemon', () => {
    expect(formOf(undefined, D).timeoutMS).toBe('');
    expect(formOf(D, D).timeoutMS).toBe('30s');
    expect(formOf(D, D, ['bodyBytes']).bodyBytes).toBe('');
    expect(formOf({ ...D, timeoutMS: 21_600_000 }, D).timeoutMS).toBe('6h');
    const ok = readForm({ timeoutMS: '10h', idleMS: '', responseMS: '', bodyBytes: '16MiB', requests: '' }, D);
    expect(ok.errors).toEqual({});
    expect(ok.value).toEqual({ ...D, timeoutMS: 36_000_000, bodyBytes: 16 << 20 });
    expect(readForm({ timeoutMS: '25h', idleMS: '5s', responseMS: '', bodyBytes: '', requests: '100' }, D, 64).errors).toEqual({ timeoutMS: '1ms~24h', idleMS: '응답 대기 이상이어야 합니다', requests: '1~64' });
  });
  it('splits the authority', () => {
    expect(authorityParts('registry-shop.sfc:5000')).toEqual({ host: 'registry-shop.sfc', port: 5000, explicit: true });
    expect(authorityParts('reg.example')).toEqual({ host: 'reg.example', port: 443, explicit: false });
  });
});
