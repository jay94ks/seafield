// SPDX-License-Identifier: Apache-2.0

/** 데이터 저장소를 다른 노드에서 쓰기: 지금 방식과 바꾸기 (set-volume-remote). */
import { useState } from 'react';
import { volumePath } from '../api/endpoints';
import type { VolumeView } from '../api/types';
import { Dialog } from '../components/Dialog';
import { MutationError, OpPanel, useMutation } from '../components/OpPanel';
import { tr } from '../i18n';

const MODES = [
  ['off', tr('사용 안 함'), tr('저장소가 있는 노드에서만 씁니다.')],
  ['single-writer', tr('쓰기 하나'), tr('노드 하나가 쓰고, 다른 노드는 읽기만 합니다.')],
  ['shared', tr('함께 쓰기'), tr('여러 노드가 함께 씁니다.')],
] as const;

/** 목록·개요에 보이는 방식. 모르면 "—" */
export function remoteModeText(v: Pick<VolumeView, 'mode' | 'shareRevision'>): string {
  if (v.shareRevision === undefined) return '—';
  return MODES.find((m) => m[0] === (v.mode || 'off'))?.[1] ?? v.mode!;
}

export function RemoteModeDialog({ tenant, v, onClose, onDone }: { tenant: string; v: VolumeView; onClose: () => void; onDone: () => void }) {
  const m = useMutation();
  const now = v.mode || 'off';
  const [mode, setMode] = useState(now);
  const send = async () => {
    if (m.op || m.error) m.reset();
    const o = await m.run(`${volumePath(tenant, v.name)}/remote`, { ...(v.app ? { app: v.app } : {}), mode, expected: v.shareRevision });
    if (o?.state === 'applied') onDone();
  };
  return (
    <Dialog
      title={tr('다른 노드에서 쓰기')}
      width={420}
      onClose={onClose}
      footer={
        m.op?.state === 'applied' ? (
          <button type="button" className="btn primary" onClick={onClose}>
            {tr('닫기')}
          </button>
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              {tr('취소')}
            </button>
            <button type="button" className="btn primary" disabled={m.busy || mode === now} onClick={() => void send()}>
              {m.busy ? tr('보내는 중…') : tr('바꾸기')}
            </button>
          </>
        )
      }
    >
      <div className="col" style={{ gap: 10 }}>
        {MODES.map(([value, label, hint]) => (
          <label key={value} className={`choice${mode === value ? ' on' : ''}`}>
            <input type="radio" name="remote-mode" checked={mode === value} onChange={() => setMode(value)} />
            <b>{label}</b>
            <span className="small muted">{hint}</span>
          </label>
        ))}
        <MutationError error={m.error} />
        {m.op && <OpPanel op={m.op} onChange={(o) => (m.setOp(o), o.state === 'applied' && onDone())} />}
      </div>
    </Dialog>
  );
}
