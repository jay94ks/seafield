// SPDX-License-Identifier: Apache-2.0

// 앱 상세 '기록' 탭과 단독 컨테이너 기록 (web-api 04 #1137, 캔버스 v2 앱 탭 마지막 '기록').
// 누가 하든 그 대상에 한 일(최신순). 웹 작업은 모든 사용자의 것이고, CLI·자동 배포로 바뀐 앱 revision은 sfcd 줄로 온다.
// 서명 원본·입력값은 없다. 다른 사람의 웹 작업은 /ops/{id}로 열리지 않아 내 작업만 작업 기록으로 잇는다.
import { nodeName } from '../lib/nodeNames';
import { useEffect, useState } from 'react';
import { Link } from 'react-router-dom';
import { historyOps } from '../api/endpoints';
import type { DHistoryOp } from '../api/dto';
import { useSession } from '../auth/session';
import { Badge, Card, type Tone } from '../components/ui';
import { ErrorBand, Load } from '../components/states';
import { Refresh } from '../components/Refresh';
import { usePoll } from '../lib/usePoll';
import { fmtTime } from '../lib/format';
import type { LiveTopic } from '../lib/usePoll';
import { titleOf } from './OpsActions';
import { tr } from '../i18n';

const STATE: Record<string, [Tone, string]> = {
  applied: ['ok', tr('확정')],
  succeeded: ['ok', tr('완료')],
  unknown: ['un', tr('불명')],
  rejected: ['er', tr('거부')],
  failed: ['er', tr('적용 안 됨')],
  pending: ['pr', tr('진행 중')],
  running: ['pr', tr('진행 중')],
  superseded: ['un', tr('새 버전에 밀림')],
};
export const historyState = (s: string): [Tone, string] => STATE[s] ?? ['un', s];

type Src = '' | 'web' | 'sfcd';

/** base = appBasePath 또는 standaloneBasePath. versions가 있으면 버전 번호를 그 탭으로 잇는다 */
export function HistoryOps({ base, live, versionsTo }: { base: string; live: LiveTopic<never>; versionsTo?: string }) {
  const me = useSession().user.username;
  const q = usePoll((s) => historyOps(base, undefined, s), [base], 0, live);
  // 첫 쪽이 다시 읽히면 '더 보기'로 붙인 쪽은 버린다(앞이 바뀌면 커서가 어긋난다)
  const [more, setMore] = useState<{ items: DHistoryOp[]; next?: string }>();
  const [busy, setBusy] = useState(false);
  const [moreErr, setMoreErr] = useState<unknown>();
  const [src, setSrc] = useState<Src>('');
  useEffect(() => setMore(undefined), [q.data]);
  const loadMore = async (cursor: string) => {
    setBusy(true);
    setMoreErr(undefined);
    try {
      const p = await historyOps(base, cursor);
      setMore((m) => ({ items: [...(m?.items ?? []), ...p.items], next: p.next }));
    } catch (e) {
      setMoreErr(e);
    } finally {
      setBusy(false);
    }
  };
  const chip = (k: Src, label: string) => (
    <button key={k || 'all'} type="button" className={`chip${src === k ? ' on' : ''}`} aria-pressed={src === k} onClick={() => setSrc(k)}>
      {label}
    </button>
  );
  return (
    <Card
      title={tr('기록')}
      actions={
        <span className="row" style={{ gap: 8 }}>
          {chip('', tr('전체'))}
          {chip('web', tr('웹'))}
          {chip('sfcd', tr('CLI · 자동 배포'))}
          <Refresh q={q} />
        </span>
      }
    >
      <span className="small muted">{tr('누가 하든 여기에 한 일을 최신순으로 보입니다. 웹으로 보낸 작업은 모든 사용자의 것이고, CLI·자동 배포로 바뀐 버전은 클러스터 기록에서 옵니다. 서명 원본과 입력값은 보이지 않습니다.')}</span>
      <Load q={q} what={tr('기록을 읽지 못했습니다')}>
        {(first) => {
          const all = [...first.items, ...(more?.items ?? [])];
          const rows = all.filter((r) => !src || r.source === src);
          const next = more ? more.next : first.next;
          return (
            <>
              <div className="table-wrap">
                <table className="tbl">
                  <thead>
                    <tr>
                      <th>{tr('언제')}</th>
                      <th>{tr('무엇')}</th>
                      <th>{tr('누가')}</th>
                      <th>{tr('어디서')}</th>
                      <th>{tr('결과')}</th>
                      <th>{tr('버전')}</th>
                      <th>{tr('작업')}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {rows.map((r) => {
                      const [tone, label] = historyState(r.state);
                      return (
                        <tr key={`${r.source}/${r.id}/${r.version ?? ''}`}>
                          <td className="small">{fmtTime(r.submittedAt)}</td>
                          <td>
                            <span title={r.target ? `${r.action} · ${nodeName(r.target)}` : r.action}>{r.source === 'sfcd' ? tr('배포') : titleOf(r)}</span>
                            {r.earlierTenant && <> <Badge>{tr('이전 테넌트')}</Badge></>}
                          </td>
                          <td>{r.submitter || <span className="muted">—</span>}</td>
                          <td className="small">{r.source === 'web' ? tr('웹') : tr('CLI · 자동 배포')}</td>
                          <td>
                            <Badge tone={tone}>{label}</Badge>
                            {r.result?.code && r.result.code !== '0' && <span className="small muted"> {tr('코드 {code}', { code: r.result.code })}</span>}
                          </td>
                          <td className="mono small">{r.version ? versionsTo ? <Link to={versionsTo}>{r.version}</Link> : r.version : '—'}</td>
                          <td className="mono small">
                            {r.source === 'web' && r.submitter === me ? <Link to={`/system/ops?focus=${encodeURIComponent(r.id)}`}>{r.id.slice(0, 8)}</Link> : <span title={r.id}>{r.id ? r.id.slice(0, 8) : '—'}</span>}
                          </td>
                        </tr>
                      );
                    })}
                    {!rows.length && (
                      <tr>
                        <td colSpan={7} className="muted">
                          {all.length ? tr('고른 출처의 기록이 없습니다.') : tr('아직 기록이 없습니다.')}</td>
                      </tr>
                    )}
                  </tbody>
                </table>
              </div>
              {moreErr !== undefined && <ErrorBand error={moreErr} what={tr('기록을 더 읽지 못했습니다')} onRetry={() => next && void loadMore(next)} />}
              {next && (
                <div className="row" style={{ justifyContent: 'center' }}>
                  <button type="button" className="btn" disabled={busy} onClick={() => void loadMore(next)}>
                    {busy ? tr('읽는 중…') : tr('더 보기')}
                  </button>
                </div>
              )}
            </>
          );
        }}
      </Load>
    </Card>
  );
}
