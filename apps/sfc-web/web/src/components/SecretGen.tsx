// SPDX-License-Identifier: Apache-2.0

// 비밀값 생성기 칸과 '한 번만 보기' 결과 창 (캔버스 v2 TenantAppSecrets ⑥–⑨).
// 생성한 값은 이 창의 상태에만 있고, 창을 닫으면 사라진다. 다시 받는 API는 없다.
import { useState } from 'react';
import { tr } from '../i18n';
import { ASYM_CHOICES, choiceOf, DEFAULT_SPEC, fileName, GROUPS, groupOf, specProblem, specText, SYM_CHOICES, type GenSpec, type GenValue } from '../lib/secretGen';
import { Dialog } from './Dialog';
import { Field, Segmented } from './ui';

const num = (v: string) => (v.trim() === '' ? NaN : Number(v));

/** 생성기를 쓰는 쓰기 창에 한 번 붙이는 안내 */
export const GenNote = () => <div className="note ok small">{tr('값은 웹 데몬(sfc-web)이 만들어 바로 보관함에 씁니다. 브라우저는 게시가 끝난 뒤 결과로 한 번만 받아 보여 줍니다.')}</div>;

/** 생성 규칙 고르기 */
export function GenEditor({ value, onChange, disabled }: { value: GenSpec; onChange: (s: GenSpec) => void; disabled?: boolean }) {
  const g = groupOf(value.kind);
  const problem = specProblem(value);
  return (
    <div className="col gen-ed" style={{ gap: 10 }}>
      <Field label={tr('종류')}>
        <Segmented label={tr('생성기 종류')} value={g} options={GROUPS} onChange={(x) => onChange(DEFAULT_SPEC[x])} disabled={disabled ? Object.fromEntries(GROUPS.map(([k]) => [k, tr('보내는 중')])) : undefined} />
      </Field>
      {g === 'hex' && (
        <Field label={tr('길이')} error={problem} hint={Number.isFinite(value.bytes) ? tr('{n}바이트 → hex {m}자', { n: value.bytes ?? 0, m: (value.bytes ?? 0) * 2 }) : undefined}>
          <input type="number" min={1} max={1024} disabled={disabled} value={Number.isFinite(value.bytes) ? value.bytes : ''} onChange={(e) => onChange({ ...value, bytes: num(e.target.value) })} style={{ width: 120 }} aria-label={tr('바이트 수')} />
        </Field>
      )}
      {g === 'string' && (
        <>
          <Field label={tr('길이')} error={problem}>
            <input type="number" min={1} max={4096} disabled={disabled} value={Number.isFinite(value.length) ? value.length : ''} onChange={(e) => onChange({ ...value, length: num(e.target.value) })} style={{ width: 120 }} aria-label={tr('글자 수')} />
          </Field>
          <Field label={tr('문자 집합')}>
            <Segmented
              label={tr('문자 집합')}
              value={value.alphabet ?? 'alnum'}
              onChange={(a) => onChange({ ...value, alphabet: a })}
              options={[
                ['alnum', tr('영숫자')],
                ['alpha', tr('영문자')],
                ['digits', tr('숫자')],
                ['base64url', 'base64url'],
              ]}
            />
          </Field>
        </>
      )}
      {g === 'password' && (
        <>
          <Field label={tr('길이')} error={problem} hint={tr('대문자 · 소문자 · 숫자가 하나씩은 들어갑니다')}>
            <input type="number" min={8} max={256} disabled={disabled} value={Number.isFinite(value.length) ? value.length : ''} onChange={(e) => onChange({ ...value, length: num(e.target.value) })} style={{ width: 120 }} aria-label={tr('글자 수')} />
          </Field>
          <label className="row small" style={{ gap: 6 }}>
            <input type="checkbox" disabled={disabled} checked={value.symbols !== false} onChange={(e) => onChange({ ...value, symbols: e.target.checked })} />
            {tr('기호 넣기')}
          </label>
        </>
      )}
      {g === 'sym' && (
        <>
          <Field label={tr('알고리즘')}>
            <select aria-label={tr('암호화 키 알고리즘')} disabled={disabled} value={choiceOf(value, SYM_CHOICES)} onChange={(e) => onChange(SYM_CHOICES.find(([x]) => x === e.target.value)![2])} style={{ width: 200 }}>
              {SYM_CHOICES.map(([k, l]) => (
                <option key={k} value={k}>
                  {l}
                </option>
              ))}
            </select>
          </Field>
          {value.kind === 'hmac-key' && (
            <Field label={tr('길이')} error={problem}>
              <input type="number" min={16} max={128} disabled={disabled} value={Number.isFinite(value.bytes) ? value.bytes : ''} onChange={(e) => onChange({ ...value, bytes: num(e.target.value) })} style={{ width: 120 }} aria-label={tr('바이트 수')} />
            </Field>
          )}
          <span className="small muted">{tr('값은 base64로 넣습니다.')}</span>
        </>
      )}
      {g === 'asym' && (
        <>
          <Field label={tr('알고리즘')}>
            <select aria-label={tr('비대칭 키 알고리즘')} disabled={disabled} value={choiceOf(value, ASYM_CHOICES)} onChange={(e) => onChange(ASYM_CHOICES.find(([x]) => x === e.target.value)![2])} style={{ width: 200 }}>
              {ASYM_CHOICES.map(([k, l]) => (
                <option key={k} value={k}>
                  {l}
                </option>
              ))}
            </select>
          </Field>
          <span className="small muted">{tr('개인 키(PKCS#8 PEM)를 이 키에 넣습니다. 공개 키(PKIX PEM)는 결과 창에서 한 번 보여 줍니다.')}</span>
        </>
      )}
    </div>
  );
}

function download(name: string, text: string) {
  const url = URL.createObjectURL(new Blob([text], { type: 'application/octet-stream' }));
  const a = document.createElement('a');
  a.href = url;
  a.download = name;
  a.click();
  setTimeout(() => URL.revokeObjectURL(url), 0);
}

/** 한 번만 보기: 게시한 뒤 생성한 값을 보여 준다. 보거나 복사하지 않고 닫으면 한 번 더 묻는다 */
export function OnceDialog({ secret, revision, values, specs, after, onClose }: { secret: string; revision?: number; values: Record<string, GenValue>; specs: Record<string, GenSpec>; after?: string; onClose: () => void }) {
  const [shown, setShown] = useState<Record<string, boolean>>({});
  const [took, setTook] = useState(false);
  const [saved, setSaved] = useState(false);
  const [ask, setAsk] = useState(false);
  const [copied, setCopied] = useState('');
  const copy = (id: string, text: string) =>
    void navigator.clipboard
      ?.writeText(text)
      .then(() => {
        setTook(true);
        setCopied(id);
      })
      .catch(() => setCopied(''));
  const close = () => (took || saved ? onClose() : setAsk(true));
  if (ask)
    return (
      <Dialog
        title={tr('닫을까요?')}
        width={420}
        onClose={() => setAsk(false)}
        footer={
          <>
            <button type="button" className="btn" onClick={() => setAsk(false)}>
              {tr('돌아가기')}
            </button>
            <button type="button" className="btn danger" onClick={onClose}>
              {tr('그래도 닫기')}
            </button>
          </>
        }
      >
        <div className="note wa small">{tr('생성한 값을 아직 보거나 복사하지 않았습니다. 닫으면 이 값은 다시 볼 수 없습니다(보관함에는 들어 있음).')}</div>
      </Dialog>
    );
  return (
    <Dialog
      title={revision ? tr('{name} rev {rev}를 게시했습니다', { name: secret, rev: revision }) : tr('{name}에 새 값을 게시했습니다', { name: secret })}
      width={560}
      onClose={close}
      footer={
        <button type="button" className="btn primary" onClick={close}>
          {tr('닫기')}
        </button>
      }
    >
      <div className="once">
        <div>
          <b>{tr('이 값은 지금 한 번만 볼 수 있습니다.')}</b> <span className="muted">{tr('창을 닫으면 다시 볼 수 없고, 다시 필요하면 새 값을 써야 합니다.')}</span>
        </div>
        {Object.entries(values).map(([k, v]) => (
          <div key={k} className="col" style={{ gap: 6 }}>
            <div className="row">
              <span className="mono">{k}</span>
              <span className="muted small">· {specs[k] ? specText(specs[k]) : ''}</span>
              <span className="grow" />
              <button type="button" className="btn sm" aria-pressed={!!shown[k]} onClick={() => (setShown((x) => ({ ...x, [k]: !x[k] })), setTook(true))}>
                {shown[k] ? tr('가리기') : tr('보기')}
              </button>
              <button type="button" className="btn sm" onClick={() => copy(k, v.value)}>
                {copied === k ? tr('복사함') : tr('복사')}
              </button>
              <button type="button" className="btn sm" onClick={() => (download(fileName(secret, k, specs[k]), v.value), setTook(true))}>
                {tr('파일로 받기')}
              </button>
            </div>
            <pre className="once-v">{shown[k] ? v.value : '•'.repeat(Math.min(48, v.value.length))}</pre>
            {v.public && (
              <>
                <div className="row">
                  <span className="mono">{tr('{k} · 공개 키', { k })}</span>
                  <span className="grow" />
                  <button type="button" className="btn sm" onClick={() => copy(`${k}.pub`, v.public!)}>
                    {copied === `${k}.pub` ? tr('복사함') : tr('복사')}
                  </button>
                  <button type="button" className="btn sm" onClick={() => download(fileName(secret, k, specs[k], true), v.public!)}>
                    {tr('파일로 받기')}
                  </button>
                </div>
                <pre className="once-v">{v.public}</pre>
                <span className="small muted">{tr('공개 키는 보관함 키로 넣지 않고 웹이 따로 둡니다. 비밀값의 ‘공개 키 보기’로 다시 볼 수 있습니다.')}</span>
              </>
            )}
          </div>
        ))}
        <label className="row small" style={{ gap: 6 }}>
          <input type="checkbox" checked={saved} onChange={(e) => setSaved(e.target.checked)} />
          {tr('값을 안전한 곳에 옮겨 두었습니다')}
        </label>
      </div>
      {after && <div className="note ok small">{after}</div>}
    </Dialog>
  );
}
