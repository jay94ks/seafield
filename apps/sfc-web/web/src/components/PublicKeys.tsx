// SPDX-License-Identifier: Apache-2.0

// 웹에서 생성한 공개 키 다시 보기 (web-api 64). 키 쌍을 생성기로 쓴 비밀값에만 있다.
// CLI로 바꾼 값은 웹이 알 수 없어 그 뒤의 공개 키는 맞지 않을 수 있다(sfcd가 값 리비전을 알려 줄 때까지 이 제목을 쓴다).
import { useState } from 'react';
import { vaultPublicKeys, type PublicKey } from '../api/appSecrets';
import { tr } from '../i18n';
import { dayTime } from '../lib/format';
import { usePoll } from '../lib/usePoll';
import { BOOK, bookLive } from '../lib/liveTopics';
import { Dialog } from './Dialog';

/** 그 비밀값의 공개 키. 없거나 읽지 못하면 빈 묶음(메뉴를 숨긴다) */
export function usePublicKeys(base: string, id: string | undefined, revision?: number) {
  const q = usePoll((s) => (id ? vaultPublicKeys(base, id, s).catch(() => ({}) as Record<string, PublicKey>) : Promise.resolve({} as Record<string, PublicKey>)), [base, id, revision], 0, bookLive(BOOK.vault));
  return q.data ?? {};
}

export function PublicKeyDialog({ name, keys, onClose }: { name: string; keys: Record<string, PublicKey>; onClose: () => void }) {
  const [copied, setCopied] = useState('');
  const latest = Object.values(keys).map((k) => k.at).sort().pop();
  return (
    <Dialog
      title={tr('웹에서 생성한 공개 키 · {at}', { at: dayTime(latest) })}
      width={560}
      onClose={onClose}
      footer={
        <button type="button" className="btn primary" onClick={onClose}>
          {tr('닫기')}
        </button>
      }
    >
      <span className="small muted">{tr('{name}에 생성기로 쓴 키 쌍의 공개 키입니다. CLI로 바꾼 값은 여기 나오지 않습니다.', { name })}</span>
      {Object.entries(keys).map(([k, v]) => (
        <div key={k} className="col" style={{ gap: 6 }}>
          <div className="row">
            <span className="mono">{k}</span>
            <span className="muted small">
              · {v.kind} · {dayTime(v.at)}
            </span>
            <span className="grow" />
            <button type="button" className="btn sm" onClick={() => void navigator.clipboard?.writeText(v.public).then(() => setCopied(k)).catch(() => setCopied(''))}>
              {copied === k ? tr('복사함') : tr('복사')}
            </button>
          </div>
          <pre className="once-v">{v.public}</pre>
        </div>
      ))}
    </Dialog>
  );
}
