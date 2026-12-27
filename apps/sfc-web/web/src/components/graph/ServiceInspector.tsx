// SPDX-License-Identifier: Apache-2.0

/** 그래프에서 고른 서비스의 칸. 칸 목록은 lib/appFields. */
import { useState } from 'react';
import YAML from 'yaml';
import { tr } from '../../i18n';
import { editableFields, portsEdit, unsplittable, type AppField, type FieldGroup } from '../../lib/appFields';
import type { ServiceProps } from '../../lib/appGraph';
import { NODE_KIND, idItems } from '../../lib/pickSources';
import { PortsField } from '../PortsField';
import { Pick } from '../Selector';
import { Field } from '../ui';

const GROUPS: [FieldGroup, string][] = [
  ['run', tr('실행')],
  ['limits', tr('자원')],
  ['net', 'DNS'],
  ['health', tr('상태 검사')],
  ['log', tr('로그')],
];
const SECRETISH = /(PASSWORD|SECRET|TOKEN|KEY)/i;

type Pairs = [string, string][];
const lines = (v: string) => v.split('\n').map((l) => l.trim()).filter(Boolean);
const pairsOf = (v: unknown): Pairs =>
  Array.isArray(v) ? v.map((l) => [String(l).split('=')[0], String(l).slice(String(l).indexOf('=') + 1)]) : Object.entries((v ?? {}) as Record<string, unknown>).map(([k, x]) => [k, String(x ?? '')]);

/** 입력 중인 글은 칸이 갖고, 벗어날 때 넣는다 */
function Draft({ text, multi, disabled, placeholder, label, onCommit }: { text: string; multi?: boolean; disabled: boolean; placeholder?: string; label: string; onCommit: (v: string) => void }) {
  const [v, setV] = useState(text);
  const props = { className: 'mono', value: v, disabled, placeholder, 'aria-label': label, onBlur: () => v !== text && onCommit(v) };
  return multi ? <textarea {...props} rows={Math.max(2, v.split('\n').length)} onChange={(e) => setV(e.target.value)} /> : <input {...props} onChange={(e) => setV(e.target.value)} />;
}

/** 원문이 바뀌면 key로 다시 만든다 */
function PortsDraft({ shown, readOnly, onCommit }: { shown: string; readOnly: boolean; onCommit: (ports: string[]) => void }) {
  const [text, setText] = useState(shown);
  const commit = () => {
    const ports = portsEdit(shown, text);
    if (ports) onCommit(ports);
  };
  return <PortsField value={text} disabled={readOnly} onChange={setText} onBlur={commit} />;
}

function PairTable({ label, rows, readOnly, onChange }: { label: string; rows: Pairs; readOnly: boolean; onChange: (r: Pairs) => void }) {
  const [adding, setAdding] = useState('');
  const set = (i: number, row: [string, string]) => onChange(rows.map((r, j) => (j === i ? row : r)));
  const add = (text: string) => {
    const more: Pairs = lines(text)
      .filter((l) => !l.startsWith('#'))
      .map((l) => (l.includes('=') ? [l.slice(0, l.indexOf('=')).trim(), l.slice(l.indexOf('=') + 1)] : [l, '']));
    const names = new Set(more.map(([k]) => k));
    onChange([...rows.filter(([k]) => !names.has(k)), ...more]);
    setAdding('');
  };
  return (
    <div className="col" style={{ gap: 6 }}>
      <b className="small">
        {label} · {rows.length}
        {tr('개')}
      </b>
      {rows.map(([k, v], i) => (
        <div key={`${k}=${v}`} className="row" style={{ flexWrap: 'nowrap', gap: 6 }}>
          <span className="mono small" style={{ width: 100, overflowWrap: 'anywhere' }}>
            {k}
          </span>
          <input className="mono grow" type={SECRETISH.test(k) ? 'password' : 'text'} aria-label={k} defaultValue={v} disabled={readOnly} onBlur={(e) => e.target.value !== v && set(i, [k, e.target.value])} />
          <button type="button" className="btn ghost sm" aria-label={tr('행 지우기')} disabled={readOnly} onClick={() => onChange(rows.filter((_, j) => j !== i))}>
            ✕
          </button>
        </div>
      ))}
      {!readOnly && (
        <>
          <textarea className="mono" rows={2} value={adding} placeholder="KEY=value" aria-label={tr('{label} 더하기', { label })} onChange={(e) => setAdding(e.target.value)} />
          <button type="button" className="btn sm" style={{ alignSelf: 'flex-start' }} disabled={!adding.trim()} onClick={() => add(adding)}>
            {tr('＋ 더하기')}
          </button>
        </>
      )}
    </div>
  );
}

function FieldInput({ f, value, readOnly, onChange }: { f: AppField; value: unknown; readOnly: boolean; onChange: (v: unknown) => void }) {
  if (f.input === 'bool')
    return (
      <label className="check small">
        <input type="checkbox" checked={value === true} disabled={readOnly} onChange={(e) => onChange(e.target.checked || undefined)} /> {f.label}
      </label>
    );
  if (f.input === 'pairs') return <PairTable label={f.label} rows={pairsOf(value)} readOnly={readOnly} onChange={(r) => onChange(r.length ? Object.fromEntries(r) : undefined)} />;
  if (f.input === 'tri' || f.input === 'select') {
    const options = f.input === 'tri' ? ['true', 'false'] : (f.options ?? []);
    const text = value === undefined ? '' : String(value);
    return (
      <Field label={f.label}>
        <select value={text} disabled={readOnly} onChange={(e) => onChange(e.target.value === '' ? undefined : f.input === 'tri' ? e.target.value === 'true' : e.target.value)}>
          <option value="">{tr('기본값')}</option>
          {options.map((o) => (
            <option key={o} value={o}>
              {o === 'true' ? tr('켬') : o === 'false' ? tr('끔') : o}
            </option>
          ))}
        </select>
      </Field>
    );
  }
  const list = f.input === 'lines' || (f.input === 'args' && typeof value !== 'string');
  const text = Array.isArray(value) ? value.join('\n') : String(value ?? '');
  const error = f.check?.(text);
  return (
    <Field label={f.label} hint={list ? tr('한 줄에 하나') : f.hint}>
      <Draft key={text} text={text} multi={list} label={f.label} disabled={readOnly} placeholder={f.placeholder} onCommit={(v) => onChange(list ? (lines(v).length ? lines(v) : undefined) : f.input === 'number' && /^\d+$/.test(v.trim()) ? Number(v.trim()) : v.trim() || undefined)} />
      {error && <span className="small" style={{ color: 'var(--er)' }}>{error}</span>}
    </Field>
  );
}

export function ServiceInspector({ s, nodes, readOnly, onChange }: { s: ServiceProps; nodes: string[]; readOnly: boolean; onChange: (patch: Partial<ServiceProps>) => void }) {
  const fields = s.fields ?? {};
  const set = (key: string, v: unknown) => {
    const next = { ...fields };
    if (v === undefined) delete next[key];
    else next[key] = v;
    onChange({ fields: next });
  };
  const group = (g: FieldGroup) => editableFields.filter((f) => f.group === g).map((f) => <FieldInput key={f.key} f={f} value={fields[f.key]} readOnly={readOnly || unsplittable(f, fields[f.key])} onChange={(v) => set(f.key, v)} />);
  return (
    <>
      <Field label={tr('이미지')} hint={tr('저장소/이름:태그. 컨테이너를 만들 때 digest가 정해집니다')}>
        <input value={s.image} disabled={readOnly} onChange={(e) => onChange({ image: e.target.value })} />
      </Field>
      <Field label={tr('노드')}>
        <Pick kind={NODE_KIND} items={idItems([...new Set([...nodes, ...(s.node ? [s.node] : [])])])} value={s.node} readOnly={readOnly} onChange={(node) => onChange({ node })} none={tr('자동')} where={tr('그래프 › 서비스 노드')} />
      </Field>
      <PortsDraft key={s.ports.join(', ')} shown={s.ports.join(', ')} readOnly={readOnly} onCommit={(ports) => onChange({ ports })} />
      {group('basic')}
      <PairTable label={tr('환경 변수')} rows={s.env ?? []} readOnly={readOnly} onChange={(env) => onChange({ env })} />
      {GROUPS.map(([g, label]) => (
        <details key={g}>
          <summary className="small">{label}</summary>
          <div className="col" style={{ gap: 8, marginTop: 8 }}>
            {group(g)}
          </div>
        </details>
      ))}
      {!!s.fileOnly?.length && (
        <div className="col" style={{ gap: 6 }}>
          <b className="small">{tr('파일에서 고치기')}</b>
          {s.fileOnly.map((x) => (
            <div key={x.key}>
              <span className="small muted">
                {x.label} <code>{x.key}</code>
              </span>
              <pre className="mono small" style={{ margin: 0, whiteSpace: 'pre-wrap', overflowWrap: 'anywhere' }}>
                {YAML.stringify(x.value).trimEnd()}
              </pre>
            </div>
          ))}
        </div>
      )}
    </>
  );
}
