// SPDX-License-Identifier: Apache-2.0
import ORIGINAL from '../../../../../lifecycle/v1/lifecycle.d.ts?raw';
import COPY from '../assets/lifecycle.d.ts.txt?raw';
import { describe, expect, it } from 'vitest';
import { importLine, policyBody, TEMPLATES, trialParams } from './Lifecycle';

const pol = { tenant: 'shop', revision: 3, enabled: true, sourceBytes: 256 << 10, execution: { maxConcurrent: 4, timeoutMS: 30000, memoryBytes: 32 << 20, outputBytes: 64 << 10, probeBytes: 64 << 10, capabilities: ['connect', 'healthz'] } };
const form = { enabled: true, source: '256', concurrent: '8', timeout: '30', memory: '32', output: '64', probe: '64', caps: ['healthz', 'exec', 'connect'] };

describe('상태 검사 스크립트 (JS)', () => {
  it('lifecycle.d.ts 사본이 원본과 같다', () => {
    expect(COPY).toBe(ORIGINAL);
  });
  it('시작 틀은 모두 default export check로 시작하고 import가 없다', () => {
    for (const s of Object.values(TEMPLATES)) {
      expect(s).toContain('export default async function check(req, probe)');
      expect(importLine(s)).toBe(0);
    }
    expect(importLine('// x\nimport redis from "sfc:redis";\n')).toBe(2);
  });
  it('정책 본문은 범위를 지키고 probe를 정렬한다', () => {
    const r = policyBody(pol, form);
    expect(r.bad).toBeUndefined();
    expect(r.body).toEqual({ enabled: true, sourceBytes: 256 << 10, expected: 3, execution: { maxConcurrent: 8, timeoutMS: 30000, memoryBytes: 32 << 20, outputBytes: 64 << 10, probeBytes: 64 << 10, capabilities: ['connect', 'exec', 'healthz'] } });
    expect(policyBody(pol, { ...form, source: '300' }).bad).toBeTruthy();
    expect(policyBody(pol, { ...form, memory: '8' }).bad).toBeTruthy();
    expect(policyBody(pol, { ...form, caps: [] }).bad).toBeTruthy();
  });
});

describe('시험 실행 매개변수 (36-ui-90-91 trial parameters)', () => {
  it('한 줄에 이름=값, 빈 줄은 건너뛴다', () => {
    expect(trialParams('a=1\n\n b = x=y \n')).toEqual({ value: { a: '1', b: 'x=y' } });
  });
  it('= 없는 줄과 64개 초과는 오류', () => {
    expect(trialParams('a=1\nbad').error).toBeTruthy();
    expect(trialParams(Array.from({ length: 65 }, (_, i) => `k${i}=v`).join('\n')).error).toBeTruthy();
  });
});
