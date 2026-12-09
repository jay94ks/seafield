// SPDX-License-Identifier: Apache-2.0

// 운영 경보 띠 (캔버스 v2 공통 › OpsAlerts ①–④). 대시보드 맨 위에 열린 경보의 가장 새 것 한 줄.
// 시스템 관리자만 본다(그 밖에는 GET /ops-alerts가 403이라 읽지 않는다). 닫기 단추는 없다: 경보가 풀려야 사라진다.
import { useState } from 'react';
import { Link } from 'react-router-dom';
import { alertAppCount, alertAppsText, alertLink, alertTag, alertTone, opsAlerts, sortAlerts, type OpsAlert } from '../api/opsAlerts';
import { useSession } from '../auth/session';
import { tr } from '../i18n';
import { useToV2 } from '../layout/Scope';
import { ago, dayTime, uptime } from '../lib/format';
import { opsAlertsLive } from '../lib/liveTopics';
import { DEFAULT_POLL_MS, usePoll } from '../lib/usePoll';
import { Sheet } from '../mobile/Sheet';

/** 띠 둘째 칸: 언제 · 무엇이 걸렸는지 */
function subText(a: OpsAlert): string {
  if (a.kind === 'alerts-blind') return tr('{since}째 · 자동 작업 계정으로 이벤트를 읽지 못해 노드·디스크·인증서 경보가 오지 않습니다', { since: uptime(Math.max(60, Math.round((Date.now() - Date.parse(a.openedAt)) / 1000))) });
  const n = alertAppCount(a);
  return n ? tr('{ago} · 앱 {n}개가 이 노드에서 돎', { ago: ago(a.openedAt), n }) : ago(a.openedAt);
}

/** 열린 경보 (시스템 관리자만). 다른 사람·실패면 아무것도 주지 않는다 */
export function useOpsAlerts(): OpsAlert[] {
  const session = useSession();
  const admin = session.user.systemAdmin;
  const q = usePoll((s) => (admin ? opsAlerts(s) : Promise.resolve({ items: [] })), [admin], admin ? DEFAULT_POLL_MS : 0, opsAlertsLive);
  return sortAlerts(q.data?.items ?? []);
}

function Row({ a, onGo }: { a: OpsAlert; onGo?: () => void }) {
  const toV2 = useToV2();
  const l = alertLink(a);
  const apps = alertAppsText(a);
  return (
    <div className="oa-row">
      <span>
        <span className={`badge ${alertTone(a)}`}>{alertTag(a)}</span>
      </span>
      <span className="break-any">
        {a.title}
        {apps && <span className="muted"> · {apps}</span>}
      </span>
      <span className="muted small">{dayTime(a.openedAt)}</span>
      {l ? (
        <Link to={toV2(l.to)} onClick={onGo}>
          {l.label}
        </Link>
      ) : (
        <span />
      )}
    </div>
  );
}

/** PC 대시보드 맨 위 (①②③) */
export function OpsAlertBand() {
  const items = useOpsAlerts();
  const [open, setOpen] = useState(false);
  const toV2 = useToV2();
  const top = items[0];
  if (!top) return null;
  const l = alertLink(top);
  const more = items.length - 1;
  return (
    <div className="col" style={{ gap: 8 }}>
      <div className={`oa ${alertTone(top)}`} role="status">
        <span className="ic" aria-hidden>
          !
        </span>
        <span className="tx">
          <b>{top.title}</b>
          <span className="sub">· {subText(top)}</span>
        </span>
        {l && <Link to={toV2(l.to)}>{l.label} →</Link>}
        {more > 0 && (
          <>
            <span aria-hidden>·</span>
            <button type="button" className="linkbtn oa-more" aria-expanded={open} onClick={() => setOpen(!open)}>
              {open ? tr('접기') : tr('외 {n}건', { n: more })}
            </button>
          </>
        )}
      </div>
      {open && more > 0 && (
        <div className="oal" role="list" aria-label={tr('열린 운영 경보')}>
          {items.map((a) => (
            <Row key={a.key} a={a} />
          ))}
        </div>
      )}
    </div>
  );
}

/** 휴대폰 대시보드 위 (④): 두 줄까지, 누르면 목록 시트 */
export function MOpsAlertBand() {
  const items = useOpsAlerts();
  const [sheet, setSheet] = useState(false);
  const top = items[0];
  if (!top) return null;
  const more = items.length - 1;
  return (
    <>
      <button type="button" className={`oa m ${alertTone(top)}`} onClick={() => setSheet(true)}>
        <span className="ic" aria-hidden>
          !
        </span>
        <span className="tx">
          <b>{top.title}</b>
          <span className="sub">
            {ago(top.openedAt)}
            {more > 0 ? ` · ${tr('외 {n}건', { n: more })}` : ''}
          </span>
        </span>
        <span className="go">{tr('보기 →')}</span>
      </button>
      {sheet && (
        <Sheet title={tr('운영 경보 {n}건', { n: items.length })} onClose={() => setSheet(false)} closeText>
          <div className="oal m" role="list">
            {items.map((a) => (
              <Row key={a.key} a={a} onGo={() => setSheet(false)} />
            ))}
          </div>
        </Sheet>
      )}
    </>
  );
}
