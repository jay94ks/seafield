// SPDX-License-Identifier: Apache-2.0
// 앱 › 버전 기록 (넓은 화면, 캔버스 TenantAppRevisions): 버전 표, 두 버전 비교, 고른 버전의 상세와 되돌리기.

import { useState } from 'react';
import { Link, useNavigate } from 'react-router-dom';
import { appPath, appRevisions, appSource } from '../api/endpoints';
import type { AppRevision, AppView } from '../api/types';
import { useTenantRole } from '../auth/session';
import { DeployFlow } from '../pages/DeployFlow';
import { CdPauseDialog } from '../pages/AppCd';
import { useComparePick } from '../lib/compareQuery';
import { lineDiff } from '../lib/diff';
import { fmtTime } from '../lib/format';
import { appLive } from '../lib/liveTopics';
import { paths } from '../lib/paths';
import { changeLine, dayTime, ORIGIN_CHIPS, originOf, useSources, whoOf, type Source } from '../lib/revisions';
import { usePoll } from '../lib/usePoll';
import { useUserNames } from '../lib/userNames';
import { tr } from '../i18n';
import { CodeView, DiffView, SideDiffView } from './Code';
import { DataTable } from './DataTable';
import { Dialog } from './Dialog';
import { Refresh } from './Refresh';
import { Load } from './states';
import { Badge, Card, HelpBox, Segmented } from './ui';

type Mode = 'changed' | 'full' | 'side';

export function AppVersions({ a }: { a: AppView }) {
  const who = useUserNames(a.tenant);
  const list = usePoll((s) => appRevisions(a.tenant, a.app, s), [a.tenant, a.app], 0, appLive(a.tenant, a.app));
  const [pick, setPick] = useComparePick();
  const [chip, setChip] = useState('');
  const [focus, setFocus] = useState<number>();
  const all = list.data?.items ?? [];
  const match = ORIGIN_CHIPS.find(([k]) => k === chip)?.[1];
  // 바뀐 점은 바로 앞 버전 원문과 견줘 만든다
  const prevOf = (v: number) => all.find((r) => r.version < v)?.version;
  const src = useSources(a, [...new Set([...all.flatMap((r) => [r.version, prevOf(r.version)]), ...pick, a.revision].filter((x): x is number => x !== undefined))]);
  const toggle = (v: number) => {
    setPick((p) => (p.includes(v) ? p.filter((x) => x !== v) : [...p, v].slice(-2)));
    setFocus(v);
  };
  const changed = (r: AppRevision) => {
    const cur = src(r.version);
    const prev = prevOf(r.version);
    const before = prev === undefined ? undefined : src(prev);
    if (cur === null) return tr('원문이 이력 정리로 회수됐습니다');
    if (before === null) return tr('앞 버전 원문이 없어 바뀐 점을 모릅니다');
    if (cur === false || before === false) return tr('원문을 읽지 못했습니다');
    // 목록이 잘렸으면 그 쪽의 가장 오래된 버전은 첫 버전이 아닐 수 있다
    if (prev === undefined && list.data?.next) return tr('앞 버전이 이 목록에 없어 바뀐 점을 모릅니다');
    if (cur === undefined || (prev !== undefined && before === undefined)) return '…';
    return changeLine(before, cur);
  };
  const tone = (r: AppRevision): [string, 'ok' | 'er' | 'pr' | 'un'] =>
    r.version === a.revision ? [tr('실행 중'), 'ok'] : r.status === 'failed' ? [tr('실패'), 'er'] : r.status === 'running' || r.status === 'pending' ? [tr('진행 중'), 'pr'] : [tr('이전'), 'un'];
  const by = (r: AppRevision) => (originOf(r) === 'user' ? (who(r.submitter) ?? r.submitter) : whoOf(r));
  const shown = focus ?? pick[pick.length - 1];
  return (
    <>
      <HelpBox terms={tr('버전 (app version) · 원문 digest')}>
        <b>{tr('이 탭은')}</b> {' '}{tr('이 앱에 올렸던 버전마다 누가 언제 무엇을 올렸고 어떻게 됐는지 보여 줍니다. 두 버전을 골라 비교하고, 지난 버전으로 되돌릴 수 있습니다. 되돌리기는 그 원문으로 새 버전을 만들어 올리므로 기록은 지워지지 않습니다.')}</HelpBox>
      <Card
        title={tr('버전 기록')}
        actions={
          <span className="row" style={{ gap: 8 }}>
            <Segmented label={tr('올린 곳')} value={chip} onChange={setChip} options={[['', tr('전체')], ...ORIGIN_CHIPS.map(([k]) => [k, k] as [string, string])]} />
            <Refresh q={list} />
          </span>
        }
      >
        <Load q={list}>
          {(p) => (
            <DataTable
              rows={match ? p.items.filter(match) : p.items}
              rowKey={(r) => String(r.version)}
              pageInfo={p}
              onRowClick={(r) => setFocus(r.version)}
              emptyTitle={p.items.length ? tr('고른 조건에 맞는 버전이 없습니다.') : tr('기록된 버전이 없습니다')}
              columns={[
                { key: 'pick', header: tr('비교'), render: (r) => <input type="checkbox" checked={pick.includes(r.version)} onChange={() => toggle(r.version)} aria-label={tr('버전 {version} 비교에 넣기', { version: r.version })} onClick={(e) => e.stopPropagation()} /> },
                { key: 'v', header: tr('버전'), value: (r) => r.version, render: (r) => <b>{r.version}</b> },
                { key: 'st', header: tr('결과'), value: (r) => r.status, render: (r) => <Badge tone={tone(r)[1]}>{tone(r)[0]}</Badge> },
                { key: 'at', header: tr('언제'), value: (r) => r.at, render: (r) => <span title={fmtTime(r.at)}>{dayTime(r.at)}</span> },
                { key: 'by', header: tr('누가'), value: (r) => by(r), render: (r) => by(r) },
                { key: 'ch', header: tr('바뀐 점'), render: (r) => <span className="el">{changed(r)}</span> },
                { key: 'op', header: tr('작업'), render: (r) => (r.operation ? <Link to={paths.log(a.tenant, r.operation)} className="mono small" onClick={(e) => e.stopPropagation()}>{r.operation.slice(0, 12)}</Link> : '—') },
              ]}
            />
          )}
        </Load>
      </Card>
      <div className="grid-2">
        {pick.length === 2 && <Compare from={pick[0]} to={pick[1]} src={src} retry={src.retry} />}
        {shown !== undefined && <Detail a={a} r={all.find((x) => x.version === shown)} version={shown} src={src} retry={src.retry} by={by} tone={tone} />}
      </div>
    </>
  );
}

function Unread({ retry }: { retry: () => void }) {
  return (
    <div className="note er small row" style={{ justifyContent: 'space-between', gap: 8 }}>
      <span>{tr('원문을 읽지 못했습니다')}</span>
      <button type="button" className="btn sm" onClick={retry}>
        {tr('다시 읽기')}
      </button>
    </div>
  );
}

function Compare({ from, to, src, retry }: { from: number; to: number; src: (v: number) => Source; retry: () => void }) {
  const [mode, setMode] = useState<Mode>('changed');
  const left = src(from);
  const right = src(to);
  const lines = typeof left === 'string' && typeof right === 'string' ? lineDiff(left, right) : undefined;
  const add = lines?.filter((l) => l.op === '+').length ?? 0;
  const del = lines?.filter((l) => l.op === '-').length ?? 0;
  return (
    <Card
      title={tr('버전 {from} → {to} 차이', { from, to })}
      actions={
        <Segmented<Mode>
          label={tr('비교 보기')}
          value={mode}
          onChange={setMode}
          options={[
            ['changed', tr('바뀐 줄만')],
            ['full', tr('전체 원문')],
            ['side', tr('나란히')],
          ]}
        />
      }
    >
      {left === null || right === null ? (
        <div className="note un small">{tr('원문이 이력 정리로 회수돼 비교할 수 없습니다.')}</div>
      ) : left === false || right === false ? (
        <Unread retry={retry} />
      ) : !lines ? (
        <span className="small muted">{tr('원문을 읽는 중…')}</span>
      ) : (
        <>
          <span className="row" style={{ gap: 6 }}>
            <Badge tone="ok">{tr('추가 {add}줄', { add })}</Badge>
            <Badge tone="er">{tr('삭제 {del}줄', { del })}</Badge>
          </span>
          {mode === 'side' ? <SideDiffView lines={lines} /> : <DiffView lines={lines} compact={mode === 'changed'} />}
        </>
      )}
    </Card>
  );
}

function download(app: string, version: number, text: string) {
  const url = URL.createObjectURL(new Blob([text], { type: 'text/yaml' }));
  const el = document.createElement('a');
  el.href = url;
  el.download = `${app}-v${version}.yaml`;
  el.click();
  URL.revokeObjectURL(url);
}

function Detail({ a, r, version, src, retry, by, tone }: { a: AppView; r?: AppRevision; version: number; src: (v: number) => Source; retry: () => void; by: (r: AppRevision) => string; tone: (r: AppRevision) => [string, 'ok' | 'er' | 'pr' | 'un'] }) {
  const navigate = useNavigate();
  const { canDeploy } = useTenantRole();
  const [raw, setRaw] = useState(false);
  const [reverting, setReverting] = useState(false);
  const text = src(version);
  const running = version === a.revision;
  return (
    <Card title={tr('버전 {p0}', { p0: version })}>
      <dl className="mkv">
        <dt>{tr('올린 시각')}</dt>
        <dd>{r ? fmtTime(r.at) : '—'}</dd>
        <dt>{tr('누가')}</dt>
        <dd>{r ? by(r) : '—'}</dd>
        <dt>{tr('결과')}</dt>
        <dd>{r ? <Badge tone={tone(r)[1]}>{tone(r)[0]}</Badge> : '—'}</dd>
        <dt>{tr('작업 기록')}</dt>
        <dd>{r?.operation ? <Link to={paths.log(a.tenant, r.operation)} className="mono">{r.operation}</Link> : '—'}</dd>
        <dt>{tr('원문 지문')}</dt>
        <dd className="mono">{r?.digest || '—'}</dd>
      </dl>
      {text === null && <div className="note un small">{tr('이 버전의 원문은 이력 정리로 회수돼 볼 수 없습니다.')}</div>}
      {text === false && <Unread retry={retry} />}
      <span className="row" style={{ gap: 8 }}>
        {!running && (
          <button type="button" className="btn primary" disabled={typeof text !== 'string' || !canDeploy} title={canDeploy ? undefined : tr('이 테넌트의 배포 권한이 필요합니다')} onClick={() => setReverting(true)}>
            {tr('이 버전으로 되돌리기…')}
          </button>
        )}
        <button type="button" className="btn" disabled={typeof text !== 'string'} onClick={() => setRaw(!raw)}>
          {raw ? tr('원문 닫기') : tr('원문 보기')}
        </button>
        <button type="button" className="btn" disabled={typeof text !== 'string'} onClick={() => typeof text === 'string' && download(a.app, version, text)}>
          {tr('원문 내려받기')}
        </button>
        <button type="button" className="btn" disabled={typeof text !== 'string'} onClick={() => navigate(`${appPath(a.tenant, a.app)}/edit`, { state: { yaml: text, from: tr('버전 {version}', { version }) } })}>
          {tr('이 버전으로 편집')}
        </button>
      </span>
      {raw && typeof text === 'string' && <CodeView text={text} />}
      {reverting && typeof text === 'string' && <RevertVersion a={a} version={version} yaml={text} onClose={() => setReverting(false)} />}
    </Card>
  );
}

/** 지난 원문으로 새 버전을 올린다: 지금과의 차이를 보이고, 새 앱 배포와 같은 검사·미리보기·제출을 거친다 */
function RevertVersion({ a, version, yaml, onClose }: { a: AppView; version: number; yaml: string; onClose: () => void }) {
  const { canDeploy } = useTenantRole();
  const [pausing, setPausing] = useState(false);
  const current = usePoll((s) => appSource(a.tenant, a.app, a.revision, s), [a.tenant, a.app, a.revision], 0);
  return (
    <Dialog title={tr('버전 {version} 원문으로 되돌리기', { version })} width={720} onClose={onClose}>
      <div className="col" style={{ gap: 12 }}>
        {a.cd && !a.cd.paused && (
          <div className="note wa small row" style={{ justifyContent: 'space-between', gap: 8 }}>
            <span>{tr('자동 배포 앱입니다. 켜 둔 채로 되돌리면 다음 커밋이 다시 덮어씁니다.')}</span>
            <button type="button" className="btn sm" disabled={!canDeploy} onClick={() => setPausing(true)}>
              {tr('자동 배포 일시정지')}
            </button>
          </div>
        )}
        <Load q={current} what={tr('실행 중 app.yaml을 읽지 못했습니다')}>
          {(now) => (
            <>
              <b className="small">{tr('지금 버전 {p0}에서 바뀌는 점', { p0: a.revision })}</b>
              <DiffView lines={lineDiff(now.yaml, yaml)} />
              <DeployFlow tenant={a.tenant} yaml={yaml} canDeploy={canDeploy} deployment={a.deployment} currentVersion={a.revision} gitWarning={!!a.cd} before={now.yaml} />
            </>
          )}
        </Load>
      </div>
      {pausing && <CdPauseDialog a={a} onClose={() => setPausing(false)} />}
    </Dialog>
  );
}
