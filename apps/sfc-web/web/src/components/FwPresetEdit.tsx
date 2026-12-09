// SPDX-License-Identifier: Apache-2.0

// 내 방화벽 프리셋 만들기 · 고치기 · 지우기 (캔버스 FirewallPresets ④, web-api 66).
// 로그인한 계정 자신의 것이라 서명된 관리 변경이 아니다: 읽은 목록 revision + delta(프리셋 안 규칙도 delta)로 바로 저장한다.
import { useState } from 'react';
import { ApiError } from '../api/client';
import type { DFirewallRule } from '../api/dto';
import { changeFirewallPresets, rulesDelta, type MyPreset, type MyPresets, type PresetsDelta } from '../api/firewallPresets';
import { MAX_COMMENT, needsPorts, ruleErrors, ruleKey, ruleText } from '../lib/firewallRules';
import { ProtoField } from '../pages/NodeFirewall';
import { Dialog } from './Dialog';
import { ErrorBand } from './states';
import { useToast } from './Toast';
import { Badge, Field } from './ui';
import { tr } from '../i18n';

const blank = (): DFirewallRule => ({ action: 'allow', proto: 'tcp', ports: '', from: [], comment: '' });
/** 보낼 모양: 빈 칸 · 쓰지 않는 포트를 뺀다. 같은 규칙의 기준은 계약대로 required까지 */
export const tidyPresetRule = (r: DFirewallRule): DFirewallRule => ({
  ...(r.id ? { id: r.id } : {}),
  action: r.action,
  proto: r.proto,
  ...(needsPorts(r.proto) && r.ports?.trim() ? { ports: r.ports.trim() } : {}),
  from: r.from,
  ...(r.comment?.trim() ? { comment: r.comment.trim() } : {}),
  ...(r.required ? { required: true } : {}),
});
export const presetRuleKey = (r: DFirewallRule) => `${ruleKey(r)} ${r.required ? 'req' : ''}`;

/** 이름 검사(한 줄 1–64자, 앞뒤 공백 없음, 계정 안에서 겹치지 않음) */
export function presetNameError(name: string, list: MyPreset[], self?: string): string | undefined {
  const n = name.trim();
  if (!n) return tr('이름을 적으세요');
  if ([...n].length > 64) return tr('{max}자까지', { max: 64 });
  if (/[\u0000-\u001f\u007f]/.test(n)) return tr('한 줄로 적으세요');
  if (list.some((p) => p.id !== self && p.name === n)) return tr('같은 이름의 내 프리셋이 있습니다');
  return undefined;
}

const splitFrom = (s: string) => s.split(/[\s,]+/).map((x) => x.trim()).filter(Boolean);

function useSave(onDone: () => void, onClose: () => void) {
  const toast = useToast();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>();
  const save = async (d: PresetsDelta, okText: string) => {
    setBusy(true);
    setError(undefined);
    try {
      await changeFirewallPresets(d);
      toast(okText);
      onDone();
      onClose();
    } catch (e) {
      setError(e);
    } finally {
      setBusy(false);
    }
  };
  const stale = error instanceof ApiError && error.status === 409;
  return { busy, error, stale, save };
}

/** 만들기(preset 없음) · 고치기. init: 규칙 추가 창의 ‘＋ 내 프리셋’에서 지금 칸을 들고 온다 */
export function PresetDialog({ list, preset, init, onClose, onDone }: { list: MyPresets; preset?: MyPreset; init?: DFirewallRule[]; onClose: () => void; onDone: () => void }) {
  const [name, setName] = useState(preset?.name ?? '');
  const [rules, setRules] = useState<DFirewallRule[]>(() => (preset?.rules ?? init ?? []).map((r) => ({ ...r, from: [...r.from] })));
  const [edit, setEdit] = useState<number>(-1);
  const [r, setR] = useState<DFirewallRule>(blank);
  const [fromText, setFromText] = useState('');
  const [deleting, setDeleting] = useState(false);
  const { busy, error, stale, save } = useSave(onDone, onClose);

  const cur = tidyPresetRule({ ...r, from: splitFrom(fromText) });
  const curErrs = ruleErrors(cur);
  const curDup = rules.some((x, i) => i !== edit && presetRuleKey(x) === presetRuleKey(cur));
  const portsOff = !needsPorts(r.proto);
  const nameErr = presetNameError(name, list.presets, preset?.id);
  const full = rules.length >= list.maxRules && edit < 0;
  const delta = preset ? rulesDelta(preset.rules, rules.map(tidyPresetRule)) : undefined;
  const renamed = !!preset && name.trim() !== preset.name;
  const unchanged = !!preset && !renamed && !delta?.add && !delta?.update && !delta?.delete;
  const tooMany = !preset && list.presets.length >= list.maxPresets;

  const putRule = () => {
    setRules(edit < 0 ? [...rules, cur] : rules.map((x, i) => (i === edit ? { ...cur, ...(x.id ? { id: x.id } : {}) } : x)));
    setEdit(-1);
    setR(blank());
    setFromText('');
  };
  const pick = (i: number) => {
    const x = rules[i];
    setEdit(i);
    setR({ ...x, ports: x.ports ?? '', comment: x.comment ?? '' });
    setFromText(x.from.join(', '));
  };
  const submit = () =>
    void save(
      preset
        ? { revision: list.revision, update: [{ id: preset.id, ...(renamed ? { name: name.trim() } : {}), ...delta }] }
        : { revision: list.revision, add: [{ name: name.trim(), rules: rules.map((x) => tidyPresetRule({ ...x, id: undefined })) }] },
      preset ? tr('‘{name}’ 프리셋을 고쳤습니다', { name: name.trim() }) : tr('‘{name}’ 프리셋을 만들었습니다', { name: name.trim() }),
    );

  if (deleting && preset)
    return (
      <Dialog
        title={tr('‘{name}’ 프리셋을 지울까요?', { name: preset.name })}
        width={420}
        danger
        onClose={onClose}
        footer={
          <>
            <button type="button" className="btn" onClick={() => setDeleting(false)}>
              {tr('취소')}
            </button>
            <button type="button" className="btn danger" disabled={busy} onClick={() => void save({ revision: list.revision, delete: [preset.id] }, tr('‘{name}’ 프리셋을 지웠습니다', { name: preset.name }))}>
              {busy ? tr('보내는 중…') : tr('지우기')}
            </button>
          </>
        }
      >
        <span className="small">{tr('프리셋만 지웁니다. 이 프리셋으로 이미 더한 방화벽 규칙은 그대로 남습니다.')}</span>
        {error !== undefined && <ErrorBand error={error} what={stale ? tr('그사이 내 프리셋이 바뀌었습니다. 창을 닫고 다시 열어 주세요.') : tr('변경을 보내지 못했습니다')} />}
      </Dialog>
    );

  return (
    <Dialog
      title={preset ? tr('‘{name}’ 프리셋 고치기', { name: preset.name }) : tr('내 프리셋 만들기')}
      width={560}
      onClose={onClose}
      footer={
        <>
          {preset && (
            <button type="button" className="btn danger" onClick={() => setDeleting(true)}>
              {tr('지우기…')}
            </button>
          )}
          <span style={{ flex: 1 }} />
          <button type="button" className="btn" onClick={onClose}>
            {tr('취소')}
          </button>
          <button
            type="button"
            className="btn primary"
            disabled={busy || !!nameErr || !rules.length || unchanged || tooMany || edit >= 0}
            title={tooMany ? tr('내 프리셋은 {max}개까지', { max: list.maxPresets }) : edit >= 0 ? tr('고치던 줄을 먼저 마치세요') : !rules.length ? tr('규칙을 하나 이상 더하세요') : undefined}
            onClick={submit}
          >
            {busy ? tr('보내는 중…') : preset ? tr('저장') : tr('만들기')}
          </button>
        </>
      }
    >
      <Field label={tr('이름')} hint={tr('규칙 추가 창의 프리셋 줄에 이 이름으로 나옵니다')} error={name ? nameErr : undefined}>
        <input value={name} maxLength={64} placeholder={tr('예: 사내 관리 화면')} onChange={(e) => setName(e.target.value)} />
      </Field>
      <Field label={tr('규칙 {n}개', { n: rules.length })} group>
        {rules.length ? (
          <div className="col" style={{ gap: 4 }}>
            {rules.map((x, i) => (
              <div key={x.id ?? `n${i}`} className="row" style={{ gap: 8, alignItems: 'baseline' }}>
                <span className="mono small" style={{ flex: 1, fontWeight: i === edit ? 600 : undefined }}>
                  {ruleText(x)}
                  {x.comment ? <span className="muted"> · {x.comment}</span> : null}
                </span>
                {x.required && <Badge tone="wa">{tr('🔒 필수')}</Badge>}
                <button type="button" className="btn sm" disabled={edit >= 0} onClick={() => pick(i)}>
                  {tr('고치기')}
                </button>
                <button type="button" className="btn sm" disabled={edit >= 0} aria-label={tr('빼기')} onClick={() => setRules(rules.filter((_, j) => j !== i))}>
                  ✕
                </button>
              </div>
            ))}
          </div>
        ) : (
          <span className="small muted">{tr('아직 규칙이 없습니다. 아래에서 더하세요.')}</span>
        )}
      </Field>
      <div className="col" style={{ gap: 8, borderTop: '1px solid var(--line)', paddingTop: 10 }}>
        <b className="small">{edit >= 0 ? tr('줄 고치기') : tr('규칙 더하기')}</b>
        <div className="row" style={{ gap: 10, alignItems: 'flex-start', flexWrap: 'wrap' }}>
          <Field label={tr('동작')}>
            <select value={r.action} onChange={(e) => setR({ ...r, action: e.target.value as DFirewallRule['action'] })}>
              <option value="allow">{tr('허용')}</option>
              <option value="deny">{tr('막기')}</option>
            </select>
          </Field>
          <ProtoField r={r} setR={setR} />
          <Field label={tr('포트')} hint={tr('하나 또는 범위 (30000-30100). icmp·모두는 비움')} error={!portsOff && r.ports ? curErrs.ports : undefined}>
            <input className="mono" value={portsOff ? '' : (r.ports ?? '')} disabled={portsOff} placeholder={portsOff ? '' : '8443'} onChange={(e) => setR({ ...r, ports: e.target.value.trim() })} />
          </Field>
        </div>
        <Field label={tr('출처')} hint={tr('CIDR 또는 IP 주소, 쉼표로 여러 개. 비우면 모든 곳')} error={fromText.trim() ? curErrs.from : undefined}>
          <input className="mono" value={fromText} placeholder="203.0.113.10/32" onChange={(e) => setFromText(e.target.value)} />
        </Field>
        <Field label={tr('메모')} error={curErrs.comment}>
          <input value={r.comment ?? ''} maxLength={MAX_COMMENT} onChange={(e) => setR({ ...r, comment: e.target.value })} />
        </Field>
        <label className="check small">
          <input type="checkbox" checked={!!r.required} onChange={(e) => setR({ ...r, required: e.target.checked })} /> {tr('🔒 필수로 더하기')}
        </label>
        <span className="small muted" style={{ marginTop: -4 }}>
          {tr('클러스터 방화벽 기본값에 쓸 때만. 노드 규칙에는 일반 규칙으로 더합니다.')}
        </span>
        {curDup && <span className="small" style={{ color: 'var(--danger)' }}>{tr('같은 규칙이 이미 있습니다')}</span>}
        <span className="row" style={{ gap: 8 }}>
          <button type="button" className="btn sm" disabled={Object.keys(curErrs).length > 0 || curDup || full} title={full ? tr('프리셋 하나에 규칙은 {max}개까지', { max: list.maxRules }) : undefined} onClick={putRule}>
            {edit >= 0 ? tr('이 줄 바꾸기') : tr('＋ 규칙 더하기')}
          </button>
          {edit >= 0 && (
            <button
              type="button"
              className="btn sm"
              onClick={() => {
                setEdit(-1);
                setR(blank());
                setFromText('');
              }}
            >
              {tr('고치기 그만')}
            </button>
          )}
        </span>
      </div>
      <span className="small muted">{tr('내 프리셋은 이 계정에만 보입니다. 프리셋을 고쳐도 이미 더한 규칙은 바뀌지 않습니다.')}</span>
      {error !== undefined && <ErrorBand error={error} what={stale ? tr('그사이 내 프리셋이 바뀌었습니다. 창을 닫고 다시 열어 주세요.') : tr('변경을 보내지 못했습니다')} />}
    </Dialog>
  );
}
