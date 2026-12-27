// SPDX-License-Identifier: Apache-2.0

import { TENANT_KIND } from '../lib/pickSources';
import { Pick, type SelItem } from '../components/Selector';
import { useState } from 'react';
import { useV1Path } from '../layout/Scope';
import { OpsHeader } from './OpsTabs';
import { auditLog } from '../api/endpoints';
import type { DAudit } from '../api/dto';
import { useSession } from '../auth/session';
import { Badge, Card, HelpBox, PageHeader } from '../components/ui';
import { ErrorBand, Load } from '../components/states';
import { Refresh } from '../components/Refresh';
import { DataTable } from '../components/DataTable';
import { usePoll } from '../lib/usePoll';
import { fmtTime } from '../lib/format';
import { auditLive } from '../lib/liveTopics';
import { AUDIT_AREA, auditAction, auditChange } from './auditText';
import { tr } from '../i18n';

export { auditChange };

export function AuditPage() {
  const session = useSession();
  const [tenant, setTenant] = useState('');
  const first = usePoll((s) => auditLog(tenant || undefined, undefined, s), [tenant], 0, auditLive(tenant || undefined));
  const [more, setMore] = useState<{ items: DAudit[]; next: string }>();
  const [moreError, setMoreError] = useState<unknown>();
  // 첫 쪽이 다시 읽히면 이어 받은 쪽은 버린다(같은 기준으로 다시 이어 받는다).
  const [moreFor, setMoreFor] = useState<Date>();
  const extra = more && moreFor === first.asOf ? more : undefined;
  const rows = [...(first.data?.items ?? []), ...(extra?.items ?? [])];
  const next = extra ? extra.next : first.data?.next;
  const loadMore = async () => {
    if (!next) return;
    setMoreError(undefined);
    try {
      const r = await auditLog(tenant || undefined, next);
      setMore({ items: [...(extra?.items ?? []), ...r.items], next: r.next });
      setMoreFor(first.asOf);
    } catch (e) {
      setMoreError(e);
    }
  };
  // 작업 기록의 '웹 설정 변경' 탭 (UI-A3)
  const inOps = useV1Path().startsWith('/system/ops');
  return (
    <>
      {inOps ? <OpsHeader actions={<Refresh q={first} />} /> : <PageHeader title={tr('설정 변경 기록')} ids="UI-A3" actions={<Refresh q={first} />} />}
      {!inOps && (
        <HelpBox terms={tr('설정 변경 기록 (audit log)')}>
          <b>{tr('이 화면은')}</b>  {tr('웹 앱에서 누가 언제 무엇을 바꿨는지 보여 줍니다. 지울 수 없고 보관 기간(기본 1년)이 지나면 사라집니다. 비밀값은 바뀐 사실만 남습니다.')}
          {!session.user.systemAdmin && tr(' 내가 속한 테넌트의 기록만 보입니다.')}  {tr('클러스터에 보낸 변경은 작업 기록에 있습니다.')}
        </HelpBox>
      )}
      <Card>
        <Load q={first}>
          {() => (
            <DataTable
              rows={rows}
              rowKey={(r) => r.id}
              emptyTitle={tr('기록이 없습니다')}
              toolbar={
                <span className="row small">
                  
                  {tr('테넌트')}
                  <Pick kind={TENANT_KIND} items={session.tenants.map((t): SelItem => ({ id: t.id }))} value={tenant} onChange={setTenant} none={tr('전체')} where={tr('웹 감사 기록 › 테넌트')} />
                </span>
              }
              pageInfo={next ? { next, revision: 0, asOf: first.asOf?.toISOString() ?? '' } : undefined}
              onMore={next ? () => void loadMore() : undefined}
              columns={[
                { key: 'at', header: tr('시각'), width: '130px', value: (r) => r.at, render: (r) => fmtTime(r.at) },
                { key: 'who', header: tr('누가'), width: '110px', value: (r) => r.username, render: (r) => r.username || r.user },
                { key: 'area', header: tr('어디'), width: '120px', value: (r) => r.area, render: (r) => <Badge>{AUDIT_AREA[r.area] ?? r.area}</Badge> },
                { key: 'action', header: tr('무엇을'), value: (r) => `${r.action} ${r.target ?? ''}`, render: (r) => <span title={r.action}>{auditAction(r.area, r.action)}{r.target && <> <code>{r.target}</code></>}</span> },
                { key: 'tenant', header: tr('테넌트'), width: '110px', value: (r) => r.tenant ?? '', render: (r) => r.tenant ? <>{r.tenant}{r.earlierTenant && <> <Badge>{tr('이전 테넌트')}</Badge></>}</> : <span className="muted">{tr('시스템')}</span> },
                {
                  key: 'change',
                  header: tr('바뀐 내용'),
                  wrap: true,
                  render: (r) => {
                    const lines = auditChange(r.before, r.after);
                    return lines.length ? (
                      <div className="small">
                        {lines.map((l, i) => (
                          <div key={i}>{l}</div>
                        ))}
                      </div>
                    ) : (
                      <span className="muted">-</span>
                    );
                  },
                },
              ]}
            />
          )}
        </Load>
        {moreError !== undefined && <ErrorBand error={moreError} what={tr('다음 쪽을 불러오지 못했습니다')} />}
      </Card>
    </>
  );
}
