// SPDX-License-Identifier: Apache-2.0

// 노드 방화벽 규칙 검사와 글 (UI-1G, #740 internal/firewall/rules.go와 같은 규칙).
// 화면은 보내기 전에 같은 오류를 미리 보여 줄 뿐이고, 판정은 노드가 한다.
import type { DFirewallRule } from '../api/dto';
import { tr } from '../i18n';

export const MAX_SOURCES = 32;
export const MAX_COMMENT = 120;

/** "443" 또는 "30000-30100". 맞으면 undefined */
export function portsError(s: string): string | undefined {
  const m = /^(\d+)(?:-(\d+))?$/.exec(s);
  if (!m) return tr('1-65535 사이 수 하나 또는 범위 (30000-30100)');
  const canon = (x: string) => String(Number(x)) === x;
  const a = Number(m[1]);
  const b = m[2] === undefined ? a : Number(m[2]);
  if (!canon(m[1]) || (m[2] !== undefined && !canon(m[2])) || a < 1 || a > 65535 || b > 65535) return tr('1-65535 사이 수 하나 또는 범위 (30000-30100)');
  if (b < a) return tr('범위는 작은 수부터: {b}-{a}', { b: b, a: a });
  return undefined;
}

function v4(s: string): number[] | undefined {
  const p = s.split('.');
  if (p.length !== 4) return undefined;
  const out: number[] = [];
  for (const x of p) {
    if (!/^\d{1,3}$/.test(x) || String(Number(x)) !== x || Number(x) > 255) return undefined;
    out.push(Number(x));
  }
  return out;
}

/** IPv6 주소를 16바이트로. 영역(%)·IPv4 꼬리는 받지 않는다 */
function v6(s: string): number[] | undefined {
  if (!/^[0-9a-fA-F:]+$/.test(s)) return undefined;
  const halves = s.split('::');
  if (halves.length > 2) return undefined;
  const part = (h: string) => (h === '' ? [] : h.split(':'));
  const head = part(halves[0]);
  const tail = halves.length === 2 ? part(halves[1]) : [];
  if ([...head, ...tail].some((g) => !/^[0-9a-fA-F]{1,4}$/.test(g))) return undefined;
  const fill = 8 - head.length - tail.length;
  if (halves.length === 2 ? fill < 1 : fill !== 0) return undefined;
  const groups = [...head, ...Array(halves.length === 2 ? fill : 0).fill('0'), ...tail].map((g) => parseInt(g, 16));
  return groups.flatMap((g) => [g >> 8, g & 255]);
}

/** 출처 prefix 하나 (호스트 비트 없이). 맞으면 undefined */
export function prefixError(s: string): string | undefined {
  const bad = tr('올바른 CIDR가 아닙니다');
  const m = /^([^/]+)\/(\d{1,3})$/.exec(s);
  if (!m || String(Number(m[2])) !== m[2]) return bad;
  const bytes = m[1].includes(':') ? v6(m[1]) : v4(m[1]);
  const bits = Number(m[2]);
  if (!bytes || bits > bytes.length * 8) return bad;
  for (let i = bits; i < bytes.length * 8; i++) if (bytes[i >> 3] & (0x80 >> (i & 7))) return tr('호스트 비트가 있습니다. 망 주소로 적으세요 (예: 203.0.113.0/24)');
  return undefined;
}

export const needsPorts = (proto: DFirewallRule['proto']) => proto === 'tcp' || proto === 'udp';

/** 규칙 한 줄 전체 검사. 칸별 오류 */
export function ruleErrors(r: DFirewallRule): { ports?: string; from?: string; comment?: string } {
  const e: { ports?: string; from?: string; comment?: string } = {};
  const pe = needsPorts(r.proto) ? (r.ports ? portsError(r.ports) : tr('{proto}는 포트가 필요합니다', { proto: r.proto })) : undefined;
  if (pe) e.ports = pe;
  else if (!needsPorts(r.proto) && r.ports) e.ports = tr('{v}는 포트를 비웁니다', { v: r.proto === 'any' ? tr('모두') : r.proto });
  if (r.from.length > MAX_SOURCES) e.from = tr('출처는 {MAX_SOURCES}개까지', { MAX_SOURCES: MAX_SOURCES });
  else if (new Set(r.from).size !== r.from.length) e.from = tr('같은 출처가 두 번 있습니다');
  else
    for (const f of r.from) {
      const pe = prefixError(f);
      if (pe) {
        e.from = `${f}: ${pe}`;
        break;
      }
    }
  const c = r.comment ?? '';
  if ([...c].length > MAX_COMMENT) e.comment = tr('{MAX_COMMENT}자까지', { MAX_COMMENT: MAX_COMMENT });
  else if (/[\u0000-\u001f\u007f]/.test(c)) e.comment = tr('한 줄로 적으세요');
  return e;
}

/** 같은 규칙인지 가르는 열쇠(ID·메모 빼고, 출처 순서 무시) */
export const ruleKey = (r: DFirewallRule) => `${r.action} ${r.proto} ${r.ports ?? ''} ${[...r.from].sort().join(',')}`;

export const ACTION_TEXT: Record<DFirewallRule['action'], string> = { allow: tr('허용'), deny: tr('막기') };
export const PROTO_TEXT: Record<DFirewallRule['proto'], string> = { tcp: 'tcp', udp: 'udp', icmp: 'icmp', any: tr('모두') };

/** "허용 tcp/443 ← 10.0.0.0/8, fd00::/8" · 출처가 없으면 "모든 곳" */
export function ruleText(r: DFirewallRule, withFrom = true): string {
  const what = `${ACTION_TEXT[r.action]} ${PROTO_TEXT[r.proto]}${r.ports ? `/${r.ports}` : ''}`;
  if (!withFrom) return what;
  return `${what} ${r.from.length ? `← ${r.from.join(', ')}` : tr('모든 곳')}`;
}

/** 변경 기록 한 줄: 무엇을 더하고 고치고 지웠는지 */
export function deltaText(d: { add?: DFirewallRule[]; update?: DFirewallRule[]; delete?: string[]; policy?: string }, added?: string[]): string {
  const out: string[] = [];
  (d.add ?? []).forEach((r, i) => out.push(tr('{v}{ruleText} 추가', { v: added?.[i] ? `${added[i]} ` : '', ruleText: ruleText(r) })));
  for (const r of d.update ?? []) out.push(tr('{id} 수정 → {ruleText}', { id: r.id, ruleText: ruleText(r) }));
  for (const id of d.delete ?? []) out.push(tr('{id} 지움', { id: id }));
  if (d.policy) out.push(tr('기본 정책 {v}', { v: d.policy === 'drop' ? tr('막기') : d.policy === 'inherit' ? tr('클러스터 값 따름') : tr('원래 규칙으로 넘김') }));
  return out.join(' · ') || '—';
}

/** 방화벽 규칙 프리셋(캔버스 FirewallPresets). 칸을 채우는 도구일 뿐 규칙에 묶이지 않는다 */
export interface FwPresetRule {
  proto: DFirewallRule['proto'];
  ports?: string;
  /** 여러 포트 프리셋에서 이 줄의 이름(HTTP · HTTPS …) */
  label?: string;
  /** 내 프리셋(web-api 66)만: 동작 · 출처 · 메모 · 필수까지 담는다. 없으면 창의 값을 쓴다 */
  action?: DFirewallRule['action'];
  from?: string[];
  comment?: string;
  required?: boolean;
}
export interface FwPreset {
  id: string;
  name: string;
  rules: FwPresetRule[];
  /** 잠금 규칙: 보이기만 하고 고를 수 없다 */
  locked?: boolean;
  /** 내 프리셋(로그인한 계정 것, GET /me/firewall-presets) */
  mine?: boolean;
}

/** 내 프리셋을 프리셋 줄 모양으로 */
export const presetFromMine = (p: { id: string; name: string; rules: DFirewallRule[] }): FwPreset => ({
  id: `mine:${p.id}`,
  name: p.name,
  mine: true,
  rules: p.rules.map((r) => ({ proto: r.proto, ...(r.ports ? { ports: r.ports } : {}), action: r.action, from: [...r.from], ...(r.comment ? { comment: r.comment, label: r.comment } : {}), ...(r.required ? { required: true } : {}) })),
});
export const FW_PRESETS: FwPreset[] = [
  { id: 'web', name: tr('웹'), rules: [{ proto: 'tcp', ports: '80', label: 'HTTP' }, { proto: 'tcp', ports: '443', label: 'HTTPS' }, { proto: 'udp', ports: '443', label: 'HTTP/3' }] },
  { id: 'http', name: 'HTTP', rules: [{ proto: 'tcp', ports: '80' }] },
  { id: 'https', name: 'HTTPS', rules: [{ proto: 'tcp', ports: '443' }] },
  { id: 'http3', name: 'HTTP/3', rules: [{ proto: 'udp', ports: '443' }] },
  { id: 'ssh', name: 'SSH', rules: [{ proto: 'tcp', ports: '22' }] },
  { id: 'dns', name: 'DNS', rules: [{ proto: 'tcp', ports: '53', label: 'DNS tcp' }, { proto: 'udp', ports: '53', label: 'DNS udp' }] },
  { id: 'ping', name: 'ping', rules: [{ proto: 'icmp' }] },
  { id: 'smtp-in', name: tr('메일 받기'), rules: [{ proto: 'tcp', ports: '25', label: 'SMTP' }, { proto: 'tcp', ports: '465', label: 'SMTPS' }] },
  { id: 'smtp-out', name: tr('메일 보내기'), rules: [{ proto: 'tcp', ports: '587' }] },
  { id: 'imaps', name: 'IMAPS', rules: [{ proto: 'tcp', ports: '993' }] },
  { id: 'postgres', name: 'PostgreSQL', rules: [{ proto: 'tcp', ports: '5432' }] },
  { id: 'mysql', name: 'MySQL', rules: [{ proto: 'tcp', ports: '3306' }] },
  { id: 'redis', name: 'Redis', rules: [{ proto: 'tcp', ports: '6379' }] },
  { id: 'node-exporter', name: tr('노드 감시'), rules: [{ proto: 'tcp', ports: '9100' }] },
  // 포트는 노드마다 node.yaml node.listen을 따른다: 숫자를 박지 않고 방화벽 보기의 잠금 규칙에서 읽는다
  { id: 'sfcp', name: tr('Seafield 노드 간 연결'), rules: [], locked: true },
];
export const presetRulesText = (p: FwPreset) => p.rules.map((r) => `${r.action === 'deny' ? '⊘ ' : ''}${r.ports ? `${r.proto}/${r.ports}` : r.proto === 'icmp' ? 'icmp echo' : r.proto}${r.from?.length ? ` ← ${r.from.length > 1 ? `${r.from[0]} +${r.from.length - 1}` : r.from[0]}` : ''}`).join(' · ');

/** 규칙의 프로토콜·포트와 같은 한 줄짜리 프리셋 이름(규칙 표의 이름표). 다르면 undefined */
export function presetTag(r: Pick<DFirewallRule, 'proto' | 'ports'>): string | undefined {
  const p = FW_PRESETS.find((x) => !x.locked && x.rules.length === 1 && x.rules[0].proto === r.proto && (x.rules[0].ports ?? '') === (r.ports ?? ''));
  if (p) return p.name;
  // 여러 줄 프리셋 안의 이름(DNS tcp 등)
  for (const x of FW_PRESETS) if (!x.locked) for (const y of x.rules) if (y.proto === r.proto && (y.ports ?? '') === (r.ports ?? '') && y.label) return y.label;
  return undefined;
}

/** 이 프리셋과 프로토콜·포트가 같은 규칙 수(프리셋 관리 카드의 ‘쓰는 규칙’). 잠금 프리셋은 세지 않는다 */
export function presetUses(p: FwPreset, rules: Pick<DFirewallRule, 'proto' | 'ports'>[]): number {
  if (p.locked) return 0;
  return rules.filter((r) => p.rules.some((x) => x.proto === r.proto && (x.ports ?? '') === (r.ports ?? ''))).length;
}
