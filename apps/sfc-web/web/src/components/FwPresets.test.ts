// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from 'vitest';
import { applyPresetRule, nextMemo } from './FwPresets';
import { FW_PRESETS } from '../lib/firewallRules';
import type { DFirewallRule } from '../api/dto';

describe('방화벽 프리셋 채우기 (캔버스 v53, qa4)', () => {
  const r: DFirewallRule = { action: 'allow', proto: 'udp', ports: '9', from: ['10.0.0.0/8'], comment: '' };
  it('기본 제공 프리셋은 프로토콜·포트만 바꾸고 출처·동작은 그대로 둔다', () => {
    for (const p of FW_PRESETS.filter((x) => !x.locked))
      for (const x of p.rules) {
        const n = applyPresetRule(r, x, true);
        expect(n.from).toEqual(['10.0.0.0/8']);
        expect(n.action).toBe('allow');
      }
    expect(applyPresetRule(r, { proto: 'tcp', ports: '22' }, false)).toMatchObject({ proto: 'tcp', ports: '22' });
  });
  it('출처를 담은 내 프리셋만 출처를 바꾼다', () => {
    expect(applyPresetRule(r, { proto: 'tcp', ports: '22', from: ['203.0.113.7/32'] }, false).from).toEqual(['203.0.113.7/32']);
  });
  it('메모는 비었거나 이전 프리셋 값일 때만 채우고, 사람이 쓴 메모는 덮지 않는다', () => {
    const ssh = FW_PRESETS.find((p) => p.id === 'ssh')!;
    const web = FW_PRESETS.find((p) => p.id === 'web')!;
    expect(nextMemo('', undefined, ssh)).toBe('SSH');
    expect(nextMemo('SSH', ssh, web)).toBe(web.name);
    expect(nextMemo('운영자 접속', ssh, web)).toBe('운영자 접속');
    expect(nextMemo('운영자 접속', undefined, ssh)).toBe('운영자 접속');
  });
});
