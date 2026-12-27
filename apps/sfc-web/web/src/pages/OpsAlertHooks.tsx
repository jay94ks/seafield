// SPDX-License-Identifier: Apache-2.0

// 웹훅 연결점 alerts (X14, web-api 63 · 캔버스 v2 OpsAlerts 규칙): 자동화 › 웹훅 화면에 연결점 하나로 둔다.
// 알림 웹훅만 걸 수 있고 events는 경보 이름이다. 여기서는 범위 없는 연결(시스템 관리자, 모든 경보)만 만든다.
import { useState } from 'react';
import { createLink, type Webhook, type WebhookLink } from '../api/webhooks';
import { Dialog } from '../components/Dialog';
import { Menu } from '../components/Menu';
import { useToast } from '../components/Toast';
import { ErrorBand } from '../components/states';
import { Card, Field } from '../components/ui';
import { tr } from '../i18n';
import { eulReul } from '../lib/josa';
import { lastBadge } from './IncidentHooks';
import { UnlinkDialog } from './Ingress';

export const ALERT_EVENTS: [string, string][] = [
  ['node-down', tr('노드 끊김')],
  ['quorum-degraded', tr('합의 불안정')],
  ['disk-low', tr('디스크 부족')],
  ['memory-low', tr('메모리 부족')],
  ['certificate-expiring', tr('인증서 만료 임박')],
  ['certificate-expired', tr('인증서 만료')],
  ['start-gave-up', tr('컨테이너 시작 포기')],
  ['start-waiting', tr('컨테이너 시작 대기')],
  ['alerts-blind', tr('경보를 받을 수 없음')],
  ['automation-denied', tr('자동 작업 거절')],
];
const ALERT_NAME = Object.fromEntries(ALERT_EVENTS);

export function OpsAlertHooksCard({ hooks, links, admin, onChange }: { hooks: Webhook[]; links: WebhookLink[]; admin: boolean; onChange: () => void }) {
  const [add, setAdd] = useState(false);
  const [del, setDel] = useState<WebhookLink>();
  const rows = links.filter((l) => l.point === 'alerts');
  const hookOf = (name: string) => hooks.find((w) => w.name === name);
  return (
    <Card
      title={tr('운영 경보 웹훅')}
      actions={
        <button type="button" className="btn" disabled={!admin} title={admin ? undefined : tr('운영 경보 웹훅은 시스템 관리자만 연결합니다')} onClick={() => setAdd(true)}>
          {tr('+ 웹훅 연결')}
        </button>
      }
    >
      {rows.length ? (
        <div className="gtbl">
          <div className="gr th" style={{ gridTemplateColumns: '1fr 2.4fr 1fr 0.8fr 40px' }}>
            <span>{tr('범위')}</span>
            <span>{tr('경보')}</span>
            <span>{tr('부를 웹훅')}</span>
            <span>{tr('최근')}</span>
            <span />
          </div>
          {rows.map((l) => {
            const w = hookOf(l.webhook);
            return (
              <div key={l.id} className="gr" style={{ gridTemplateColumns: '1fr 2.4fr 1fr 0.8fr 40px' }}>
                <span>{l.scope.app ? `${l.scope.tenant}/${l.scope.app}` : l.scope.tenant ? tr('테넌트 {t}', { t: l.scope.tenant }) : tr('클러스터 전체')}</span>
                <span>{l.events.map((e) => ALERT_NAME[e] ?? e).join(' · ')}</span>
                <span>{l.webhook}</span>
                <span>{w ? lastBadge(w) : '—'}</span>
                <Menu label={tr('{webhook} 연결', { webhook: l.webhook })} button="⋯" items={[{ label: tr('연결 끊기…'), danger: true, onSelect: () => setDel(l), disabledReason: admin ? undefined : tr('시스템 관리자만 바꿉니다') }]} />
              </div>
            );
          })}
        </div>
      ) : (
        <span className="muted small">{tr('연결된 웹훅이 없습니다.')}</span>
      )}
      <span className="small muted">{tr('노드 끊김·디스크 부족·인증서 만료 같은 운영 경보를 화면 밖(슬랙·디스코드·문자 중계 등)으로 보냅니다. 경보 종류와 문턱은 고정입니다. 열릴 때와 풀릴 때 모두 보냅니다. 인그레스 연결로 같은 인증서 만료를 이미 받는 웹훅에는 한 번만 갑니다.')}</span>
      {add && <AlertHookDialog hooks={hooks} onClose={() => setAdd(false)} onDone={onChange} />}
      {del && <UnlinkDialog l={del} onClose={() => setDel(undefined)} onDone={onChange} />}
    </Card>
  );
}

function AlertHookDialog({ hooks, onClose, onDone }: { hooks: Webhook[]; onClose: () => void; onDone: () => void }) {
  const toast = useToast();
  const [events, setEvents] = useState<string[]>(ALERT_EVENTS.map(([k]) => k));
  // 범위 없는 연결이라 클러스터 알림 웹훅만
  const usable = hooks.filter((w) => w.role === 'notify' && !w.tenant);
  const [hook, setHook] = useState(usable[0]?.name ?? '');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>();
  const save = async () => {
    setBusy(true);
    setError(undefined);
    try {
      await createLink({ point: 'alerts', scope: {}, events, webhook: hook });
      toast(tr('{hook}{eulReul} 운영 경보에 연결했습니다.', { hook, eulReul: eulReul(hook) }));
      onDone();
      onClose();
    } catch (e) {
      setError(e);
    } finally {
      setBusy(false);
    }
  };
  return (
    <Dialog
      title={tr('운영 경보 웹훅')}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose}>
            {tr('취소')}
          </button>
          <button type="button" className="btn primary" disabled={busy || !hook || !events.length} onClick={() => void save()}>
            {tr('연결')}
          </button>
        </>
      }
    >
      <Field label={tr('경보')} error={!events.length ? tr('하나 이상 고르세요') : undefined}>
        <span className="row" style={{ gap: 6, flexWrap: 'wrap' }}>
          {ALERT_EVENTS.map(([k, l]) => {
            const on = events.includes(k);
            return (
              <button key={k} type="button" className={`chip ${on ? 'on' : ''}`} aria-pressed={on} onClick={() => setEvents(on ? events.filter((x) => x !== k) : [...events, k])}>
                {on ? '✓ ' : ''}
                {l}
              </button>
            );
          })}
        </span>
      </Field>
      <Field label={tr('부를 웹훅')} error={!usable.length ? tr('클러스터 알림 웹훅이 없습니다. 먼저 위에서 웹훅을 등록하세요.') : undefined}>
        <select value={hook} onChange={(e) => setHook(e.target.value)}>
          {usable.map((x) => (
            <option key={x.name} value={x.name}>
              {x.name} · {x.kind === 'internal' ? tr('⌂ 클러스터 내부') : tr('↗ 외부 호출')}
            </option>
          ))}
        </select>
      </Field>
      {!events.includes('alerts-blind') && <div className="note wa small">{tr('‘경보를 받을 수 없음’을 빼면 감시가 멈춰도 이 웹훅은 모릅니다.')}</div>}
      {error !== undefined && <ErrorBand error={error} what={tr('연결하지 못했습니다')} />}
    </Dialog>
  );
}
