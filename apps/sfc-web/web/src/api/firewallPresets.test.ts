// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import type { DFirewallRule } from './dto';
import { rulesDelta } from './firewallPresets';
import { presetFromMine, presetRulesText } from '../lib/firewallRules';
import { presetNameError, tidyPresetRule } from '../components/FwPresetEdit';
import { applyPresetRule } from '../components/FwPresets';

const r = (x: Partial<DFirewallRule>): DFirewallRule => ({ action: 'allow', proto: 'tcp', ports: '22', from: [], ...x });

describe('내 방화벽 프리셋 (web-api 66)', () => {
  it('규칙 delta: 지운 것 · 바뀐 것 · id 없는 새 줄만', () => {
    const before = [r({ id: 'c1' }), r({ id: 'c2', ports: '80' }), r({ id: 'c3', ports: '443' })];
    const after = [r({ id: 'c1' }), r({ id: 'c2', ports: '8080' }), r({ ports: '9100' })];
    expect(rulesDelta(before, after)).toEqual({ add: [r({ ports: '9100' })], update: [r({ id: 'c2', ports: '8080' })], delete: ['c3'] });
    expect(rulesDelta(before, before)).toEqual({});
  });
  it('프리셋 줄 모양: id는 mine: 접두어, 동작 · 출처 · 필수를 담는다', () => {
    const p = presetFromMine({ id: 'p1', name: '사내', rules: [r({ id: 'c1', ports: '8443', from: ['203.0.113.10/32'], comment: '관리', required: true }), r({ id: 'c2', action: 'deny', proto: 'icmp', ports: undefined })] });
    expect(p.id).toBe('mine:p1');
    expect(p.mine).toBe(true);
    expect(presetRulesText(p)).toBe('tcp/8443 ← 203.0.113.10/32 · ⊘ icmp echo');
    // 노드에 쓸 때는 필수를 빼고, 클러스터에 쓸 때만 넣는다
    expect(applyPresetRule(r({ from: [] }), p.rules[0], false).required).toBeUndefined();
    expect(applyPresetRule(r({ from: [] }), p.rules[0], true)).toMatchObject({ ports: '8443', from: ['203.0.113.10/32'], comment: '관리', required: true });
  });
  it('이름: 한 줄 1–64자, 계정 안에서 겹치지 않음(자기 자신은 빼고)', () => {
    const list = [{ id: 'p1', name: '웹', rules: [], revision: 1 }];
    expect(presetNameError('', list)).toBeTruthy();
    expect(presetNameError('a'.repeat(65), list)).toBeTruthy();
    expect(presetNameError('웹', list)).toBeTruthy();
    expect(presetNameError('웹', list, 'p1')).toBeUndefined();
    expect(presetNameError('관리 화면', list)).toBeUndefined();
  });
  it('보낼 모양: icmp는 포트를 빼고 빈 메모 · 거짓 필수는 보내지 않는다', () => {
    expect(tidyPresetRule(r({ proto: 'icmp', ports: '22', comment: ' ', required: false }))).toEqual({ action: 'allow', proto: 'icmp', from: [] });
  });
});
