// SPDX-License-Identifier: Apache-2.0

// 클러스터 › 설정 › 접근 수명 (캔버스 AccountDeleteCompat ⑦, sfcd #1423).
// 로그인한 누구나 보고, 바꾸기는 시스템 관리자만(관리 변경 set-access-policy, 바꾼 칸만).
import { useState } from 'react';
import { accessDelta, accessPolicy, accessPolicyError, splitSeconds, UNIT_SECONDS, type AccessPolicy, type LifeUnit, type Lifetimes } from '../api/accessPolicy';
import { clusterFeatures } from '../api/endpoints';
import { useSession } from '../auth/session';
import { Dialog } from '../components/Dialog';
import { Menu } from '../components/Menu';
import { casFailed, MutationError, OpPanel, useMutation } from '../components/OpPanel';
import { Refresh } from '../components/Refresh';
import { Load } from '../components/states';
import { useToast } from '../components/Toast';
import { Card, Field, PageHeader } from '../components/ui';
import { usePoll } from '../lib/usePoll';
import { SettingsTabs } from './AiSettings';
import { tr } from '../i18n';
import { serversLive } from '../lib/liveTopics';

/** set-access-policy를 받는 기능 (X10 /cluster/features의 cluster 목록, 0.1.0 기본 기능 v1) */
export const ACCESS_POLICY_FEATURE = 'account-compat-credentials-v1';

const UNIT_TEXT: Record<LifeUnit, string> = { m: tr('분'), h: tr('시간'), d: tr('일') };
/** 사람이 읽는 수명: 딱 나누어떨어지는 가장 큰 단위 */
export function lifeText(s: number): string {
  const { n, unit } = splitSeconds(s);
  return unit === 'm' ? tr('{n}분', { n }) : unit === 'h' ? tr('{n}시간', { n }) : tr('{n}일', { n });
}

type Key = 'accessTokenSeconds' | 'refreshTokenSeconds';
const ROWS: { key: Key; label: string; lim: 'access' | 'refresh' }[] = [
  { key: 'accessTokenSeconds', label: tr('access 토큰 · JWT'), lim: 'access' },
  { key: 'refreshTokenSeconds', label: tr('refresh 토큰'), lim: 'refresh' },
];

export function AccessPolicyPage() {
  const q = usePoll((s) => accessPolicy(s), [], 0);
  const session = useSession();
  const admin = session.user.systemAdmin;
  const fq = usePoll((s) => (admin ? clusterFeatures(s).catch(() => undefined) : Promise.resolve(undefined)), [admin], 0, serversLive);
  // 읽지 못하면 막지 않고 sfcd 판정에 맡긴다
  const ready = fq.data ? fq.data.cluster.includes(ACCESS_POLICY_FEATURE) : true;
  const [editing, setEditing] = useState(false);
  return (
    <>
      <PageHeader title={tr('설정')} actions={<Refresh q={q} />} />
      <SettingsTabs />
      <Load q={q} what={tr('접근 수명을 읽지 못했습니다')}>
        {(p) => (
          <Card
            title={tr('접근 수명 (AccessPolicy)')}
            actions={
              admin && p.supported ? (
                <button type="button" className="btn" disabled={!ready} title={ready ? undefined : tr('모든 노드가 새 기능을 켜기 전에는 바꿀 수 없습니다.')} onClick={() => setEditing(true)}>
                  {tr('바꾸기…')}
                </button>
              ) : undefined
            }
          >
            {!p.supported ? (
              <span className="small muted">
                {tr('이 클러스터의 sfcd가 아직 접근 수명 설정을 모릅니다. 기본값(access {a}, refresh {r})으로 동작합니다.', { a: lifeText(p.defaults.accessTokenSeconds), r: lifeText(p.defaults.refreshTokenSeconds) })}
              </span>
            ) : (
              <>
                {admin && !ready && <div className="note wa small">{tr('모든 노드가 새 기능을 켜기 전에는 바꿀 수 없습니다.')}</div>}
                <div className="table-wrap">
                  <table className="tbl">
                    <thead>
                      <tr>
                        <th>{tr('토큰')}</th>
                        <th>{tr('지금 수명')}</th>
                        <th>{tr('설정')}</th>
                        {admin && <th />}
                      </tr>
                    </thead>
                    <tbody>
                      {ROWS.map((r) => (
                        <tr key={r.key}>
                          <td>{r.label}</td>
                          <td className="mono">{lifeText(p.effective[r.key])}</td>
                          <td>{p[r.key] ? tr('{v} (기본 {d})', { v: lifeText(p[r.key]), d: lifeText(p.defaults[r.key]) }) : <span className="muted">{tr('기본값 쓰는 중')}</span>}</td>
                          {admin && (
                            <td>
                              <Menu label={tr('{t} 작업', { t: r.label })} items={[{ label: tr('바꾸기…'), disabledReason: ready ? undefined : tr('모든 노드가 새 기능을 켜기 전에는 바꿀 수 없습니다.'), onSelect: () => setEditing(true) }]} />
                            </td>
                          )}
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
                <span className="small muted">{tr('바꾸면 그 뒤에 새로 나가는 토큰부터 적용됩니다. 이미 나간 토큰은 원래 만료 시각까지 그대로입니다. pair 토큰은 갱신할 때마다 도구가 다음 refresh를 새로 만들어 씁니다.')}</span>
                <span className="small muted mono">revision {p.revision}</span>
              </>
            )}
            {editing && <EditDialog p={p} onClose={() => setEditing(false)} onDone={q.refresh} />}
          </Card>
        )}
      </Load>
    </>
  );
}

function LifeField({ label, value, def, lim, onChange }: { label: string; value: number; def: number; lim: { min: number; max: number }; onChange: (s: number) => void }) {
  const init = splitSeconds(value || def);
  const [n, setN] = useState(String(init.n));
  const [unit, setUnit] = useState<LifeUnit>(init.unit);
  const set = (nn: string, u: LifeUnit) => {
    setN(nn);
    setUnit(u);
    const v = Number(nn);
    onChange(Number.isFinite(v) && v > 0 ? Math.round(v * UNIT_SECONDS[u]) : -1);
  };
  const reset = () => {
    const d = splitSeconds(def);
    setN(String(d.n));
    setUnit(d.unit);
    onChange(0);
  };
  return (
    <Field label={label} group>
      <span className="col" style={{ gap: 4 }}>
        <span className="row" style={{ gap: 6 }}>
          <input type="number" min={1} value={n} style={{ width: 90 }} onChange={(e) => set(e.target.value, unit)} aria-label={label} />
          <select value={unit} onChange={(e) => set(n, e.target.value as LifeUnit)} aria-label={tr('단위')}>
            {(['m', 'h', 'd'] as LifeUnit[]).map((u) => (
              <option key={u} value={u}>
                {UNIT_TEXT[u]}
              </option>
            ))}
          </select>
        </span>
        <span className="small muted">
          {tr('{min} ~ {max} · 기본 {d}', { min: lifeText(lim.min), max: lifeText(lim.max), d: lifeText(def) })}
          {' · '}
          {value === 0 ? (
            tr('지금 기본값')
          ) : (
            <button type="button" className="linkish" onClick={reset}>
              {tr('기본으로 되돌리기')}
            </button>
          )}
        </span>
      </span>
    </Field>
  );
}

function EditDialog({ p, onClose, onDone }: { p: AccessPolicy; onClose: () => void; onDone: () => void }) {
  const m = useMutation();
  const toast = useToast();
  const cur: Lifetimes = { accessTokenSeconds: p.accessTokenSeconds, refreshTokenSeconds: p.refreshTokenSeconds };
  const [next, setNext] = useState<Lifetimes>(cur);
  const bad = next.accessTokenSeconds < 0 || next.refreshTokenSeconds < 0;
  const err = bad ? undefined : accessPolicyError(p, next);
  const delta = bad ? undefined : accessDelta(cur, next);
  const send = async () => {
    if (!delta) return;
    const op = await m.submit({ action: 'set-access-policy', expected: p.revision, target: tr('접근 수명'), payload: delta });
    if (op?.state === 'applied') {
      toast(tr('접근 수명을 바꿨습니다. 새로 나가는 토큰부터 적용됩니다'));
      onDone();
      onClose();
    }
  };
  const lim = (k: 'access' | 'refresh') => p.limits[k];
  const rangeText = (k: 'access' | 'refresh') => tr('{min} ~ {max} 안에서 고르세요', { min: lifeText(lim(k).min), max: lifeText(lim(k).max) });
  return (
    <Dialog
      title={tr('접근 수명 바꾸기')}
      width={560}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose}>
            {tr('취소')}
          </button>
          <button type="button" className="btn primary" disabled={m.busy || bad || !!err || !delta} onClick={() => void send()}>
            {m.busy ? tr('보내는 중…') : tr('변경 검토 (set-access-policy)')}
          </button>
        </>
      }
    >
      <LifeField label={tr('access 토큰 · JWT')} value={next.accessTokenSeconds} def={p.defaults.accessTokenSeconds} lim={lim('access')} onChange={(s) => setNext({ ...next, accessTokenSeconds: s })} />
      {(err === 'range-access' || next.accessTokenSeconds < 0) && <div className="small" style={{ color: 'var(--er)' }}>{rangeText('access')}</div>}
      <LifeField label={tr('refresh 토큰')} value={next.refreshTokenSeconds} def={p.defaults.refreshTokenSeconds} lim={lim('refresh')} onChange={(s) => setNext({ ...next, refreshTokenSeconds: s })} />
      {(err === 'range-refresh' || next.refreshTokenSeconds < 0) && <div className="small" style={{ color: 'var(--er)' }}>{rangeText('refresh')}</div>}
      {err === 'order' && <div className="small" style={{ color: 'var(--er)' }}>{tr('refresh 토큰은 access 토큰보다 짧을 수 없습니다.')}</div>}
      <span className="small muted">{tr('바꾼 칸만 보냅니다. 기본으로 되돌리면 0을 보냅니다(기본값을 따라감).')}</span>
      {casFailed(m.op) && <div className="note wa small">{tr('그사이 접근 수명이 바뀌었습니다. 창을 닫고 다시 열어 주세요.')}</div>}
      <MutationError error={m.error} />
      {m.op && m.op.state !== 'applied' && <OpPanel op={m.op} onChange={m.setOp} />}
    </Dialog>
  );
}
