// SPDX-License-Identifier: Apache-2.0

// 작업 기록 › 관리 변경 (캔버스 v198 OperationsChanges, UI-A1).
// 변경 만들기·묶음은 OpsActions.tsx(계약 docs/reference/web-api/46-management-change.md). 보낸 요청은 /ops를 batch로 묶는다.
import { OpTarget } from '../components/ObjectLink';
import { useState } from 'react';
import { ApiError } from '../api/client';
import { opActions, opsList } from '../api/endpoints';
import { ChangeBatch, ChangeBuilder, type BatchItem } from './OpsActions';
import type { OpView } from '../api/types';
import { Badge, Card, Segmented, type Tone } from '../components/ui';
import { DataTable } from '../components/DataTable';
import { Load } from '../components/states';
import { OpPanel } from '../components/OpPanel';
import { Refresh } from '../components/Refresh';
import { usePoll, DEFAULT_POLL_MS } from '../lib/usePoll';
import { fmtTime } from '../lib/format';
import { OpsHeader } from './OpsTabs';
import { opsLive } from '../lib/liveTopics';
import { tr } from '../i18n';

/** 보낸 요청 하나: 같은 batch로 보낸 변경들(위치 순) */
export interface SentRequest {
  id: string;
  tenant?: string;
  ops: OpView[];
  submittedAt: string;
}
type Filter = 'all' | 'progress' | 'unknown' | 'applied' | 'rejected';

/** 작업을 batch로 묶는다. batch가 없으면 작업 하나가 요청 하나(requestId는 작업마다 따로라 묶는 데 쓰지 않는다) */
export function groupRequests(ops: OpView[]): SentRequest[] {
  const by = new Map<string, OpView[]>();
  for (const o of ops) {
    const k = o.batch || o.id;
    by.set(k, [...(by.get(k) ?? []), o]);
  }
  return [...by.entries()]
    .map(([id, xs]) => {
      // 보낸 순서(제출 시각). 같은 초면 원장 위치 순
      const sorted = [...xs].sort((a, b) => a.submittedAt.localeCompare(b.submittedAt) || (a.index ?? 0) - (b.index ?? 0));
      return { id, tenant: sorted[0].tenant, ops: sorted, submittedAt: sorted.reduce((m, o) => (o.submittedAt < m ? o.submittedAt : m), sorted[0].submittedAt) };
    })
    .sort((a, b) => b.submittedAt.localeCompare(a.submittedAt));
}

/** 요청 상태: 거부·불명·진행이 먼저 나온 변경의 순번과 함께 */
export function requestState(r: SentRequest): { key: Exclude<Filter, 'all'>; tone: Tone; label: string } {
  const at = (pred: (o: OpView) => boolean) => r.ops.findIndex(pred) + 1;
  const nth = (n: number) => (r.ops.length > 1 ? tr(' · {n}번째', { n: n }) : '');
  const rej = at((o) => o.state === 'rejected' || o.state === 'failed');
  if (rej) return { key: 'rejected', tone: 'er', label: tr('거부{nth}', { nth: nth(rej) }) };
  const unk = at((o) => o.state === 'unknown');
  if (unk) return { key: 'unknown', tone: 'un', label: tr('불명{nth}', { nth: nth(unk) }) };
  // 배포는 sfcd가 받은 뒤에도 앱 작업이 이어진다(web-api 06): 앱 작업 실패는 거부 쪽, 적용 중은 진행 쪽
  const rollFail = at((o) => o.state === 'applied' && o.rollout?.state === 'failed');
  if (rollFail) return { key: 'rejected', tone: 'er', label: tr('배포 실패{nth}', { nth: nth(rollFail) }) };
  const run = at((o) => o.state === 'pending' || o.state === 'running');
  if (run) return { key: 'progress', tone: 'pr', label: tr('진행 중{nth}', { nth: nth(run) }) };
  const roll = at((o) => o.state === 'applied' && o.rollout?.state === 'applying');
  if (roll) return { key: 'progress', tone: 'pr', label: tr('적용 중{nth}', { nth: nth(roll) }) };
  return { key: 'applied', tone: 'ok', label: tr('완료') };
}

/** UUID는 앞 8자리만 보인다(전체는 title) */
export const shortId = (id: string) => (/^[0-9a-f]{8}-[0-9a-f]{4}-/.test(id) ? id.slice(0, 8) : id);

const CHANGE: Record<OpView['state'], [Tone, string]> = {
  applied: ['ok', tr('확정')],
  unknown: ['un', tr('불명')],
  rejected: ['er', tr('거부')],
  failed: ['er', tr('적용 안 됨')],
  pending: ['pr', tr('진행 중')],
  running: ['pr', tr('진행 중')],
};

export function OpsChangesPage() {
  const list = usePoll((s) => opsList(undefined, s), [], DEFAULT_POLL_MS, opsLive);
  const acts = usePoll((s) => opActions(s), [], 0);
  const [batch, setBatchState] = useState<BatchItem[]>([]);
  const setBatch = (f: (x: BatchItem[]) => BatchItem[]) => setBatchState(f);
  const [editing, setEditing] = useState<BatchItem>();
  const [filter, setFilter] = useState<Filter>('all');
  const [sel, setSel] = useState<string>();
  const [override, setOverride] = useState<Record<string, OpView>>({});
  const reqs = groupRequests((list.data ?? []).map((o) => override[o.id] ?? o));
  const rows = filter === 'all' ? reqs : reqs.filter((r) => requestState(r).key === filter);
  const cur = reqs.find((r) => r.id === sel);
  const stuck = cur?.ops.find((o) => o.state === 'unknown');
  return (
    <>
      <OpsHeader actions={<Refresh q={list} />} />
      <Card title={tr('변경 만들기')}>
        {acts.error instanceof ApiError && acts.error.status === 404 ? (
          <div className="note un small">
            
            {tr('이 웹 서버에는 아직 동작 목록이 없어 화면에서 변경을 만들 수 없습니다. 지금은 CLI의')} <code>sfcli manage apply</code>{tr('로 보내고, 보낸 요청과 결과는 아래에서 봅니다.')}
          </div>
        ) : (
          <Load q={acts} what={tr('동작 목록을 불러오지 못했습니다')} rows={3}>
            {(xs) => <ChangeBuilder actions={xs} editing={editing} onAdd={(it) => (setBatch((b) => [...b, it]), setEditing(undefined))} />}
          </Load>
        )}
      </Card>
      <ChangeBatch items={batch} setItems={setBatch} actions={acts.data ?? []} onEdit={setEditing} onSent={() => void list.refresh()} />
      <Card title={tr('보낸 요청')}>
        <div>
        <Segmented
          label={tr('상태')}
          value={filter}
          onChange={setFilter}
          options={[
            ['all', tr('전체')],
            ['progress', tr('진행 중')],
            ['unknown', tr('불명')],
            ['applied', tr('완료')],
            ['rejected', tr('거부')],
          ]}
        />
        </div>
        <Load q={list} what={tr('보낸 요청을 불러오지 못했습니다')}>
          {() => (
            <DataTable
              rows={rows}
              rowKey={(r) => r.id}
              selectedKey={sel}
              onRowClick={(r) => setSel(r.id)}
              emptyTitle={tr('보낸 요청이 없습니다')}
              columns={[
                { key: 'id', header: tr('요청'), value: (r) => r.id, render: (r) => <code title={r.id}>{shortId(r.id)}</code>, m: 'title' },
                { key: 't', header: tr('테넌트'), value: (r) => r.tenant ?? '', render: (r) => r.tenant ?? '—' },
                { key: 'n', header: tr('변경'), value: (r) => r.ops.length, render: (r) => tr('{length}개', { length: r.ops.length }) },
                { key: 'at', header: tr('제출'), value: (r) => r.submittedAt, render: (r) => fmtTime(r.submittedAt) },
                {
                  key: 'st',
                  header: tr('상태'),
                  value: (r) => requestState(r).label,
                  render: (r) => {
                    const s = requestState(r);
                    return <Badge tone={s.tone}>{s.label}</Badge>;
                  },
                  m: 'badge',
                },
              ]}
            />
          )}
        </Load>
        <span className="small muted">{tr('변경 묶음을 보내면 요청 하나가 생깁니다. 고른 요청의 변경별 결과는 아래에 나옵니다.')}</span>
      </Card>
      {cur && (
        <Card title={tr('{shortId} · 변경별 결과', { shortId: shortId(cur.id) })}>
          <span className="small muted">
            
            {tr('요청')} <span className="mono">{cur.id}</span>
            {cur.tenant ? tr(' · 테넌트 {tenant}', { tenant: cur.tenant }) : ''}  {tr('· 변경')} {cur.ops.length}{tr('개')}
          </span>
          <div style={{ overflowX: 'auto' }}>
            <table className="tbl">
              <thead>
                <tr>
                  <th>#</th>
                  <th>{tr('변경')}</th>
                  <th>{tr('결과')}</th>
                </tr>
              </thead>
              <tbody>
                {cur.ops.map((o, i) => {
                  const [tone, label] = o.state === 'applied' && o.rollout?.state === 'applying' ? (['pr', tr('적용 중')] as [Tone, string]) : o.state === 'applied' && o.rollout?.state === 'failed' ? (['er', tr('배포 실패')] as [Tone, string]) : (CHANGE[o.state] ?? ['un', o.state]);
                  return (
                    <tr key={o.id}>
                      <td>{i + 1}</td>
                      <td className="mono">
                        {o.action}
                        {o.target ? <> <OpTarget op={o} className="mono" /></> : ''}
                      </td>
                      <td>
                        <Badge tone={tone}>{label}</Badge>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
          <span className="small muted">{tr('확정된 앞 단계는 되돌린 것처럼 표시하지 않습니다. 누락한 객체는 유지되며 삭제되지 않습니다.')}</span>
          {stuck && <OpPanel op={stuck} onChange={(o) => (setOverride((x) => ({ ...x, [o.id]: o })), void list.refresh())} />}
        </Card>
      )}
    </>
  );
}
