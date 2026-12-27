// SPDX-License-Identifier: Apache-2.0

// 다시 시작을 기다리는 컨테이너(wait_for, 종료 검사)와 종료 검사가 멈춰 둔 컨테이너.
import type { DStartTry } from '../api/dto';
import type { TaskView } from '../api/types';
import { tr } from '../i18n';
import { ago, fmtTime } from '../lib/format';

/** 보일 줄만: 기다리는 것과 멈춰 둔 것. 시작 횟수만 있는 줄은 컨테이너 목록이 보입니다 */
export const heldStarts = (rows: DStartTry[] | undefined) => (rows ?? []).filter((r) => r.waitingSince || r.stopped);

export function AppStartWaits({ rows, tasks }: { rows?: DStartTry[]; tasks?: TaskView[] }) {
  return (
    <>
      {heldStarts(rows).map((r) => {
        const t = tasks?.find((x) => x.instance === r.task);
        const task = t ? `${t.service}/${t.instance}` : r.task;
        return (
          <div key={`${r.node}/${r.task}`} className="note wa small col" role="status" style={{ gap: 4 }}>
            <b>{r.stopped ? tr('{task} 컨테이너는 멈춰 둡니다', { task }) : tr('{task} 컨테이너가 시작을 기다립니다', { task })}</b>
            {!!r.waits?.length && <span>{tr('기다리는 서비스: {list}', { list: r.waits.join(', ') })}</span>}
            {r.why && <span>{r.why}</span>}
            <span className="muted">
              {!r.stopped && r.waitingSince ? `${tr('기다리기 시작')} ${ago(new Date(r.waitingSince * 1000).toISOString())} · ` : ''}
              {tr('시작 {n}/3번', { n: r.tries })}
              {!r.stopped && r.next ? ` · ${tr('다음 시각')} ${fmtTime(new Date(r.next * 1000).toISOString())}` : ''}
            </span>
          </div>
        );
      })}
    </>
  );
}
