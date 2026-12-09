// SPDX-License-Identifier: Apache-2.0

// 방화벽 규칙 프리셋 줄 (캔버스 FirewallPresets ①). 클러스터 방화벽 기본값과 노드 방화벽의 규칙 추가 창이 함께 쓴다.
import type { DFirewallRule } from '../api/dto';
import { myFirewallPresets, type MyPresets } from '../api/firewallPresets';
import { ACTION_TEXT, FW_PRESETS, presetFromMine, presetRulesText, type FwPreset, type FwPresetRule } from '../lib/firewallRules';
import { usePoll } from '../lib/usePoll';
import { Badge, Field } from './ui';
import { tr } from '../i18n';

/** 규칙 추가 창 맨 위 프리셋 줄 (캔버스 FirewallPresets ①). 잠금 프리셋은 보이기만 한다 */
/** 내 프리셋(GET /me/firewall-presets)을 프리셋 줄 모양으로. 읽지 못하면 기본 제공만 */
export function useMyPresets(): { list: FwPreset[]; data?: MyPresets; reload: () => void } {
  const q = usePoll((s) => myFirewallPresets(s).catch(() => undefined), [], 0);
  return { list: (q.data?.presets ?? []).map(presetFromMine), data: q.data, reload: q.refresh };
}

/** 프리셋 규칙 한 줄을 창의 규칙에 겹친다: 내 프리셋은 동작 · 출처 · 메모 · 필수까지 담고, 기본 제공은 프로토콜 · 포트만 */
/**
 * 프리셋 한 줄을 칸에 채운다(캔버스 v53 FirewallPresets, qa4). 기본 제공 프리셋은 프로토콜·포트만 채우고
 * 출처는 절대 건드리지 않는다. 출처·동작은 그 값을 담은 내 프리셋일 때만 바뀐다.
 */
export function applyPresetRule(r: DFirewallRule, x: FwPresetRule, withRequired: boolean): DFirewallRule {
  return {
    ...r,
    proto: x.proto,
    ports: x.ports ?? '',
    ...(x.action ? { action: x.action } : {}),
    ...(x.from ? { from: [...x.from] } : {}),
    ...(x.comment ? { comment: x.comment } : {}),
    ...(withRequired && x.required !== undefined ? { required: x.required } : {}),
  };
}

/** 프리셋이 메모 칸에 채우는 값: 한 줄짜리는 그 줄의 메모, 없거나 여러 줄이면 프리셋 이름 */
export const presetMemo = (p: FwPreset) => (p.rules.length === 1 ? (p.rules[0].comment ?? p.name) : p.name);
/** 메모 칸은 비었거나 이전 프리셋이 채운 값 그대로일 때만 새 프리셋 값으로 바꾼다. 사람이 쓴 메모는 덮지 않는다 */
export const nextMemo = (cur: string | undefined, prev: FwPreset | undefined, next: FwPreset) => (!cur || (prev && cur === presetMemo(prev)) ? presetMemo(next) : cur);

/** onNew: 점선 ‘＋ 내 프리셋’(지금 칸으로 내 프리셋 만들기). 내 프리셋을 읽지 못했으면 주지 않는다 */
export function PresetChips({ preset, onPick, sfcpOpen, mine = [], onNew }: { preset?: FwPreset; onPick: (p: FwPreset) => void; sfcpOpen?: string; mine?: FwPreset[]; onNew?: () => void }) {
  return (
    // 입력 칸 아래에 구분선과 함께 둔다(캔버스 v53): 출처를 먼저 정하고 포트만 채우는 흐름
    <>
    <hr className="dlg-sep" />
    <Field label={tr('자주 쓰는 포트로 채우기')} hint={tr('누르면 위 프로토콜·포트 칸이 채워집니다. 출처는 바꾸지 않습니다(출처를 담은 내 프리셋만 예외). 여러 포트를 가진 프리셋은 규칙 여러 개를 한 번에 더합니다.')} group>
      <span className="row" style={{ gap: 6, flexWrap: 'wrap' }}>
        {[...FW_PRESETS, ...mine].map((p) => (
          <button key={p.id} type="button" className={`chip${preset?.id === p.id ? ' on' : ''}`} aria-pressed={preset?.id === p.id} disabled={p.locked} title={p.locked ? tr('잠금 규칙 · 노드가 자동으로 엽니다') : presetRulesText(p)} onClick={() => onPick(p)}>
            {p.mine && <span className="small" style={{ color: 'var(--accent)' }}>{tr('내 것')} · </span>}
            {p.name} <span className="muted small mono">{p.locked ? [p.id === 'sfcp' ? (sfcpOpen ?? '') : '', tr('잠금 · 자동')].filter(Boolean).join(' · ') : presetRulesText(p)}</span>
          </button>
        ))}
        {onNew && (
          <button type="button" className="chip" style={{ borderStyle: 'dashed' }} title={tr('지금 칸의 규칙으로 내 프리셋을 만듭니다')} onClick={onNew}>
            {tr('＋ 내 프리셋')}
          </button>
        )}
      </span>
    </Field>
    </>
  );
}

/** 여러 줄 프리셋(웹 = 3개)의 더할 규칙 목록. 이미 있는 줄은 체크를 끈 채 ‘이미 있음’ */
export function PresetBatch({ name, action, batch, setBatch, exists, count }: { name: string; action: DFirewallRule['action']; batch: { x: FwPresetRule; on: boolean }[]; setBatch: (b: { x: FwPresetRule; on: boolean }[]) => void; exists: (x: FwPresetRule) => boolean; count: number }) {
  return (
    <div className="col" style={{ gap: 4 }}>
      <span className="small">{tr('더할 규칙 {n} · {name}', { n: count, name })}</span>
      {batch.map((b, i) => {
        const had = exists(b.x);
        return (
          <label key={i} className="check small">
            <input type="checkbox" checked={b.on && !had} disabled={had} onChange={(e) => setBatch(batch.map((y, j) => (j === i ? { ...y, on: e.target.checked } : y)))} />{' '}
            <span className="mono">
              {ACTION_TEXT[b.x.action ?? action]} · {b.x.ports ? `${b.x.proto}/${b.x.ports}` : b.x.proto}
              {b.x.from?.length ? ` ← ${b.x.from.join(', ')}` : ''}
            </span>{' '}
            <span className="muted">{b.x.label}</span>
            {had && <Badge tone="un">{tr('이미 있음')}</Badge>}
          </label>
        );
      })}
    </div>
  );
}
