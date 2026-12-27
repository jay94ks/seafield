// SPDX-License-Identifier: Apache-2.0

// 서버 재부팅 뒤 세 번 시작해도 멈춰 있는 컨테이너 (경보 start-gave-up). 장애 대응이 꺼져 있어도 앱 화면에서 종료 코드와 마지막 로그를 보인다.
import { Link } from 'react-router-dom';
import { containerPath, taskLogs, type TaskRef } from '../api/endpoints';
import { appAlerts, type OpsAlert } from '../api/opsAlerts';
import { tr } from '../i18n';
import { useToV2 } from '../layout/Scope';
import { dayTime } from '../lib/format';
import { appLive, opsAlertsLive } from '../lib/liveTopics';
import { usePoll } from '../lib/usePoll';

function GaveUp({ tenant, app, a }: { tenant: string; app: string; a: OpsAlert }) {
  const toV2 = useToV2();
  const [service = '', instance = ''] = (a.task ?? '').split('/');
  const ref: TaskRef = { tenant, app, service, instance };
  const logs = usePoll((s) => taskLogs(ref, undefined, 20, s), [tenant, app, a.task], 0, appLive(tenant, app));
  return (
    <div className="note er small col" role="status" style={{ gap: 6 }}>
      <span className="row between">
        <span>
          <b>{tr('{task} 컨테이너 시작을 포기했습니다', { task: a.task ?? '' })}</b> · {a.exitCode === undefined ? tr('종료 코드 모름') : tr('종료 코드 {code}', { code: a.exitCode })} · {dayTime(a.openedAt)}
          {a.node ? ` · ${a.node}` : ''}
        </span>
        <Link to={toV2(containerPath(tenant, app, service, instance))}>{tr('컨테이너 보기')}</Link>
      </span>
      {logs.data && logs.data.lines.length > 0 && <pre className="mono" style={{ margin: 0, maxHeight: 180, overflow: 'auto', whiteSpace: 'pre-wrap' }}>{logs.data.lines.map((l) => l.text).join('\n')}</pre>}
      {!!logs.error && <span className="muted">{tr('마지막 로그를 읽지 못했습니다')}</span>}
    </div>
  );
}

export function AppGaveUp({ tenant, app }: { tenant: string; app: string }) {
  const q = usePoll((s) => appAlerts(tenant, app, s), [tenant, app], 0, opsAlertsLive);
  return (
    <>
      {(q.data ?? []).filter((a) => a.kind === 'start-gave-up').map((a) => (
        <GaveUp key={a.key} tenant={tenant} app={app} a={a} />
      ))}
    </>
  );
}
