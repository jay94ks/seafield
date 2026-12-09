// SPDX-License-Identifier: Apache-2.0

// 내 방화벽 프리셋 (docs/reference/web-api/66-firewall-presets.md). 로그인한 계정 자신의 규칙 묶음이고 sfc-web bbolt에만 있다.
// 변경은 읽은 목록 revision + delta(add · update · delete, 프리셋 안 규칙도 delta). 적용 끝점은 없다: 화면이 규칙을 방화벽 변경의 add로 보낸다.
import { api } from './client';
import type { DFirewallRule } from './dto';

export const FIREWALL_PRESETS_PATH = '/me/firewall-presets';

export interface MyPreset {
  id: string;
  name: string;
  rules: DFirewallRule[];
  updatedAt?: string | number;
  revision: number;
}
export interface MyPresets {
  revision: number;
  presets: MyPreset[];
  maxPresets: number;
  maxRules: number;
}
export interface PresetUpdate {
  id: string;
  name?: string;
  add?: DFirewallRule[];
  update?: DFirewallRule[];
  delete?: string[];
}
export interface PresetsDelta {
  revision: number;
  add?: { name: string; rules?: DFirewallRule[] }[];
  update?: PresetUpdate[];
  delete?: string[];
}

const norm = (r: Partial<MyPresets> & { presets?: MyPreset[] | null }): MyPresets => ({
  revision: r.revision ?? 0,
  presets: (r.presets ?? []).map((p) => ({ ...p, rules: (p.rules ?? []).map((x) => ({ ...x, from: x.from ?? [] })) })),
  maxPresets: r.maxPresets ?? 32,
  maxRules: r.maxRules ?? 256,
});

export const myFirewallPresets = async (signal?: AbortSignal) => norm(await api.get<MyPresets>(FIREWALL_PRESETS_PATH, signal));
export const changeFirewallPresets = async (d: PresetsDelta) => {
  const r = await api.post<MyPresets & { added?: string[] }>(FIREWALL_PRESETS_PATH, d);
  return { ...norm(r), added: r.added ?? [] };
};

/** 고친 규칙 목록을 원래 것과 비교해 프리셋 하나의 규칙 delta로. id 없는 줄은 새 줄 */
export function rulesDelta(before: DFirewallRule[], after: DFirewallRule[]): Pick<PresetUpdate, 'add' | 'update' | 'delete'> {
  const strip = (r: DFirewallRule) => JSON.stringify({ a: r.action, p: r.proto, o: r.ports ?? '', f: r.from, c: r.comment ?? '', q: !!r.required });
  const keep = new Set(after.filter((r) => r.id).map((r) => r.id));
  const del = before.filter((r) => r.id && !keep.has(r.id)).map((r) => r.id!);
  const upd = after.filter((r) => r.id && before.some((b) => b.id === r.id && strip(b) !== strip(r)));
  const add = after.filter((r) => !r.id);
  return { ...(add.length ? { add } : {}), ...(upd.length ? { update: upd } : {}), ...(del.length ? { delete: del } : {}) };
}
