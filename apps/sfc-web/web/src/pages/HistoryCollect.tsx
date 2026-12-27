// SPDX-License-Identifier: Apache-2.0

// 내린 앱의 "오래된 기록 회수"(rotate-app-history). 지금 할 수 없으면 그 이유를 함께 보인다.

import { useState } from 'react';
import { api, newOpId } from '../api/client';
import type { DOp } from '../api/dto';
import { toOp } from '../api/endpoints';
import { ConfirmDialog } from '../components/Dialog';
import { useToast } from '../components/Toast';
import { tr } from '../i18n';
import { usePoll } from '../lib/usePoll';
import { errorLine } from '../components/states';
import { collectBlocked, type HistoryStatus } from './historyText';

export function HistoryCollect({ tenant, app, canDeploy }: { tenant: string; app: string; canDeploy: boolean }) {
  const toast = useToast();
  const q = usePoll((s) => api.get<HistoryStatus>(`/t/${encodeURIComponent(tenant)}/apps/${encodeURIComponent(app)}/history-status`, s).catch((): HistoryStatus => ({ supported: false })), [tenant, app], 0);
  const [ask, setAsk] = useState(false);
  const [busy, setBusy] = useState(false);
  const st = q.data;
  if (!st?.supported) return null;
  const why = !canDeploy ? tr('배포 권한이 필요합니다') : collectBlocked(st.blocked);
  const send = async () => {
    setBusy(true);
    try {
      const r = await api.post<{ op: DOp }>('/ops', { opId: newOpId(), action: 'rotate-app-history', expected: st.revision, payload: { Tenant: tenant, App: app }, tenant });
      const op = toOp(r.op);
      toast(op.state === 'applied' ? tr('{app}의 오래된 기록을 회수했습니다.', { app }) : tr('회수가 적용되지 않았습니다. 작업 기록에서 이유를 보세요.'));
    } catch (e) {
      toast(tr('회수하지 못했습니다: {p0}', { p0: errorLine(e) }));
    }
    setBusy(false);
    setAsk(false);
    q.refresh();
  };
  return (
    <div className="col" style={{ gap: 2 }}>
      <div className="row" style={{ gap: 8, flexWrap: 'wrap' }}>
        <button type="button" className="btn sm" disabled={!!why} title={why} onClick={() => setAsk(true)}>
          {tr('오래된 기록 회수…')}
        </button>
        {why && <span className="small muted">{why}</span>}
      </div>
      <span className="small muted">{tr('회수하지 않아도 쌓이지 않습니다. 앱마다 최신 128개 버전만 남고, 앱을 지우면 모두 지워집니다.')}</span>
      {ask && (
        <ConfirmDialog title={tr('{app}의 오래된 기록 회수', { app })} target={app} actionLabel={tr('회수')} busy={busy} onConfirm={() => void send()} onClose={() => setAsk(false)}>
          <p className="small">{tr('끝난 작업 기록과 보존한 버전 원문을 지웁니다. 되돌릴 수 없습니다.')}</p>
        </ConfirmDialog>
      )}
    </div>
  );
}
