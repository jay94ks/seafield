// SPDX-License-Identifier: Apache-2.0

// 복구 카드 보기 · 저장 (캔버스 v2 공통 › RecoveryCards ③⑥).
// 카드 값은 이 창의 props에만 있다. 저장소·로그·URL·초안에 남기지 않는다. 창을 떠나면 다시 볼 수 없다.
import { useEffect, useState } from 'react';
import { tr } from '../i18n';
import { Badge } from './ui';
import { cardStatus, RECOVERY_TRIES, type RecoveryState } from '../api/recovery';
import { cardFileName, cardMarkdown, cellNo, drawCard, hex2, issuedDay, serialText, type RecoveryCardSheet } from '../lib/recoveryCard';

function saveBlob(name: string, blob: Blob) {
  const url = URL.createObjectURL(blob);
  const a = document.createElement('a');
  a.href = url;
  a.download = name;
  a.click();
  setTimeout(() => URL.revokeObjectURL(url), 0);
}

export function saveCardPng(s: RecoveryCardSheet) {
  const c = document.createElement('canvas');
  drawCard(c, s);
  c.toBlob((b) => b && saveBlob(cardFileName(s, 'png'), b), 'image/png');
}
export function saveCardMd(s: RecoveryCardSheet) {
  saveBlob(cardFileName(s, 'md'), new Blob([cardMarkdown(s)], { type: 'text/markdown' }));
}

/** 인쇄: 숨긴 iframe에 카드만 그려 인쇄 창을 연다(새 창은 막힐 수 있어 쓰지 않는다) */
export function printCard(s: RecoveryCardSheet) {
  const f = document.createElement('iframe');
  f.setAttribute('aria-hidden', 'true');
  f.style.cssText = 'position:fixed;right:0;bottom:0;width:0;height:0;border:0';
  document.body.appendChild(f);
  const d = f.contentDocument;
  if (!d) return f.remove();
  const rows = [...Array(10).keys()].map((r) => `<tr><th>${r}_</th>${[...Array(10).keys()].map((c) => `<td>${hex2(s.values[r * 10 + c])}</td>`).join('')}</tr>`).join('');
  d.open();
  d.write(
    `<!doctype html><meta charset="utf-8"><title>${cardFileName(s, 'md').replace(/\.md$/, '')}</title><style>body{font:14px ui-monospace,Menlo,Consolas,monospace;margin:24px;color:#111}h1{font-size:20px;margin:0 0 6px}table{border-collapse:collapse;margin:14px 0}td{border:1px solid #999;padding:6px 10px;font-size:18px;font-weight:700;text-align:center}th{color:#777;font-weight:400;padding:4px 8px}p{color:#555;font-size:12px}</style>` +
      `<h1>SEAFIELD CLUSTER RECOVERY CARD</h1><div>SERIAL ${serialText(s.serial)} &nbsp; ISSUED ${issuedDay(s.issuedAt)}</div>` +
      `<table><thead><tr><th></th>${[...Array(10).keys()].map((c) => `<th>${c}</th>`).join('')}</tr></thead><tbody>${rows}</tbody></table>` +
      `<p>CELL = ROW + COLUMN &nbsp; EXAMPLE: CELL 37 = ROW 3_ COLUMN 7</p>`,
  );
  d.close();
  const w = f.contentWindow;
  setTimeout(() => {
    w?.focus();
    w?.print();
    setTimeout(() => f.remove(), 1000);
  }, 50);
}

/** 카드 그림 (화면용 표) */
export function CardSheet({ s }: { s: RecoveryCardSheet }) {
  return (
    <div className="rc-card" aria-label={tr('복구 카드 {serial}', { serial: serialText(s.serial) })}>
      <div className="rc-h">
        <b>Seafield Cluster {tr('복구 카드')}</b>
        <span className="mono">
          {serialText(s.serial)} · {issuedDay(s.issuedAt)}
        </span>
      </div>
      <table className="rc-grid">
        <thead>
          <tr>
            <th />
            {[...Array(10).keys()].map((c) => (
              <th key={c}>{c}</th>
            ))}
          </tr>
        </thead>
        <tbody>
          {[...Array(10).keys()].map((r) => (
            <tr key={r}>
              <th>{r}_</th>
              {[...Array(10).keys()].map((c) => (
                <td key={c} title={tr('{n}번 칸', { n: cellNo(r * 10 + c) })}>
                  {hex2(s.values[r * 10 + c])}
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
      <span className="small muted">{tr('칸 번호 = 행 + 열 (37번 칸 = 3_ 행의 7 열). 로그인 수단을 모두 잃었을 때 한 번 쓰는 복구 수단입니다. 복구에 쓰면 새 카드가 나오고 이 카드는 못 씁니다.')}</span>
    </div>
  );
}

/** 저장 단추 셋과 '저장했습니다' 체크. 단추 하나를 눌러야 체크할 수 있다. 저장 전에 창을 떠나려 하면 브라우저가 묻는다 */
export function CardSave({ s, saved, onSaved, label = tr('새 카드를 안전한 곳에 저장했습니다'), print = true }: { s: RecoveryCardSheet; saved: boolean; onSaved: (v: boolean) => void; label?: string; print?: boolean }) {
  const [took, setTook] = useState(false);
  useEffect(() => {
    if (saved) return;
    const f = (e: BeforeUnloadEvent) => {
      e.preventDefault();
      e.returnValue = '';
    };
    window.addEventListener('beforeunload', f);
    return () => window.removeEventListener('beforeunload', f);
  }, [saved]);
  const did = (f: () => void) => () => (f(), setTook(true));
  return (
    <div className="col" style={{ gap: 8 }}>
      <div className="row" style={{ gap: 8, flexWrap: 'wrap' }}>
        <button type="button" className="btn" onClick={did(() => saveCardPng(s))}>
          {tr('PNG로 저장')}
        </button>
        <button type="button" className="btn" onClick={did(() => saveCardMd(s))}>
          {tr('MD로 저장')}
        </button>
        {print && (
          <button type="button" className="btn" onClick={did(() => printCard(s))}>
            {tr('인쇄')}
          </button>
        )}
      </div>
      <label className="row small" style={{ gap: 6 }} title={took ? undefined : tr('먼저 저장 단추 하나를 누르세요')}>
        <input type="checkbox" disabled={!took} checked={saved} onChange={(e) => onSaved(e.target.checked)} />
        {label}
      </label>
    </div>
  );
}

/** ② 일련번호와 물은 10칸. 두 글자를 넣으면 다음 칸으로 넘어간다 */
export function CardAnswer({ question, serial, answers, disabled, onSerial, onAnswers }: { question: number[]; serial: string; answers: string[]; disabled?: boolean; onSerial: (v: string) => void; onAnswers: (v: string[]) => void }) {
  const set = (i: number, v: string) => {
    const t = v.replace(/[^0-9a-fA-F]/g, '').slice(0, 2).toUpperCase();
    const next = answers.slice();
    next[i] = t;
    onAnswers(next);
    if (t.length === 2) (document.getElementById(`rc-cell-${i + 1}`) as HTMLInputElement | null)?.focus();
  };
  return (
    <div className="col" style={{ gap: 10 }}>
      <label className="col" style={{ gap: 4 }}>
        <span className="small">{tr('일련번호')}</span>
        <input className="mono" value={serial} disabled={disabled} placeholder="XXXX-XXXX" autoComplete="off" spellCheck={false} onChange={(e) => onSerial(e.target.value.toUpperCase())} style={{ width: 180 }} />
      </label>
      <div className="rc-ask">
        {question.map((n, i) => (
          <label key={i} className="rc-q">
            <span className="small muted">{tr('{n}번', { n: cellNo(n) })}</span>
            <input id={`rc-cell-${i}`} className="mono" value={answers[i] ?? ''} disabled={disabled} maxLength={2} autoComplete="off" spellCheck={false} aria-label={tr('{n}번 칸 값', { n: cellNo(n) })} onChange={(e) => set(i, e.target.value)} />
          </label>
        ))}
      </div>
      <span className="small muted">{tr('대소문자 구분 없음. 칸마다 두 글자를 넣으면 다음 칸으로 넘어갑니다.')}</span>
    </div>
  );
}

/** ⑤ 복구할 수 없음 · 잠김 · 카드 분실: root 승인 명령 한 줄 */
export function RecoveryBlocked({ user }: { user: string }) {
  const cmd = `sfcli recovery approve ${user || '<user>'}`;
  const [copied, setCopied] = useState(false);
  return (
    <div className="col" style={{ gap: 10 }}>
      <span>{tr('이 계정은 지금 복구 카드로 복구할 수 없습니다. 카드를 잃었거나 잠겼다면 클러스터 관리자에게 아래 일을 부탁하세요.')}</span>
      <div className="note small">
        {tr('투표 노드 과반의 root 셸에서')} <code>{cmd}</code> {tr('승인이 모이면 새 카드가 발급되고, 관리자가 그 카드를 전해 줍니다.')}{' '}
        <button
          type="button"
          className="btn sm"
          onClick={() =>
            void navigator.clipboard
              ?.writeText(cmd)
              .then(() => setCopied(true))
              .catch(() => setCopied(false))
          }
        >
          {copied ? tr('복사함') : tr('복사')}
        </button>
      </div>
    </div>
  );
}

/** ⑦ 카드 줄 상태: 정상 · 정지 · 잠김, 틀린 횟수 (예: 정상 · 1/3) */
export function CardStatusBadge({ enabled, r }: { enabled: boolean; r?: RecoveryState }) {
  const st = cardStatus(enabled, r);
  const n = r && (r.failures > 0 || r.locked) ? ` · ${Math.min(r.failures, RECOVERY_TRIES)}/${RECOVERY_TRIES}` : '';
  return <Badge tone={st === 'ok' ? 'ok' : st === 'locked' ? 'er' : 'un'}>{(st === 'ok' ? tr('정상') : st === 'locked' ? tr('잠김') : tr('정지')) + n}</Badge>;
}

/** ⑦ 카드가 없거나 잠겼을 때 한 줄: root 승인 명령 (웹에서는 할 수 없음) */
export function CardApproveNote({ user, locked }: { user: string; locked: boolean }) {
  return (
    <div className={locked ? 'note wa small' : 'small muted'}>
      {locked ? tr('이 카드는 잠겼습니다.') : tr('복구 카드가 없습니다.')} {tr('새 카드는 투표 노드 과반의 root 셸에서')} <code>sfcli recovery approve {user}</code> {tr('로 발급합니다. 웹에서는 할 수 없습니다.')}
    </div>
  );
}
