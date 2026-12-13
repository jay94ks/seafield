// SPDX-License-Identifier: Apache-2.0

// 클러스터 › 인그레스 › 도메인 (캔버스 v2 IngressR2Domains ① ②), 테넌트 › 인그레스의 ‘내 host 요청’(③).
// R2(#1244) 뒤로 도메인 끝점은 없고 모두 트리 op다: domain-add · domain-remove · delegate(주인 바꾸기) ·
// domain-request · domain-approve/reject (web-api 61). sfcli ingress domain add·remove·assign·request와 같은 일.
import { useState } from 'react';
import { Link, useNavigate } from 'react-router-dom';
import { CLUSTER_SCOPE, ingressTree, type IngressTreeView, type TMappable, type TOwner, type TreeOp } from '../api/ingressTree';
import { tenantList } from '../api/endpoints';
import { useSession } from '../auth/session';
import { Dialog } from '../components/Dialog';
import { Menu } from '../components/Menu';
import { Load } from '../components/states';
import { Badge, Card, Field } from '../components/ui';
import { tr } from '../i18n';
import { ingressTreeLive, kindsLive } from '../lib/liveTopics';
import { usePoll } from '../lib/usePoll';
import { delegateOp, OpResult, PlanView, SentFooter, usePlanned } from './IngressTree';

const under = (h: string, d: string) => h === d || h.endsWith(`.${d}`);

export interface DomainRow {
  host: string;
  m?: TMappable;
  owner: TOwner;
  /** 그 도메인 아래 승인 대기 host */
  pending: number;
  certs: number;
}

/** 트리 읽기의 domains(최상위 host → mappable)에서 도메인 표 줄을 만든다 */
export function domainRows(v: IngressTreeView): DomainRow[] {
  const ms = new Map(v.mappables.map((m) => [m.id, m]));
  const pend = v.mappables.filter((m) => m.point?.pending);
  return Object.entries(v.domains)
    .map(([host, id]) => {
      const m = ms.get(id);
      return {
        host,
        m,
        owner: m?.point?.owner ?? { kind: 'cluster' },
        pending: pend.filter((x) => under(x.address.host, host) && x.address.host !== host).length,
        certs: m?.point?.certificates?.length ?? 0,
      };
    })
    .sort((a, b) => a.host.localeCompare(b.host));
}

export const ownerText = (o: TOwner) => (o.kind === 'cluster' ? tr('클러스터 도메인') : o.kind === 'app' ? tr('앱 {t}/{a}', { t: o.tenant ?? '', a: o.app ?? '' }) : tr('테넌트 {t}', { t: o.tenant ?? '' }));

type Dlg = { kind: 'add' } | { kind: 'owner'; d: DomainRow } | { kind: 'remove'; d: DomainRow };

export function IngressDomainsTab() {
  const session = useSession();
  const admin = !!session.user.systemAdmin;
  const q = usePoll((s) => ingressTree(CLUSTER_SCOPE, s), [], 0, ingressTreeLive);
  const [dlg, setDlg] = useState<Dlg>();
  const navigate = useNavigate();
  const need = admin ? undefined : tr('시스템 관리자만 바꿉니다');
  const done = () => (setDlg(undefined), void q.refresh());
  return (
    <Load q={q} what={tr('인그레스 도메인을 읽지 못했습니다')}>
      {(v) => {
        const rows = domainRows(v);
        return (
          <>
            <Card
              title={tr('도메인 ({n})', { n: rows.length })}
              flush
              actions={
                <button type="button" className="btn sm primary" disabled={!!need} title={need} onClick={() => setDlg({ kind: 'add' })}>
                  {tr('도메인 추가…')}
                </button>
              }
            >
              <table className="tbl">
                <thead>
                  <tr>
                    <th>{tr('도메인')}</th>
                    <th>{tr('주인')}</th>
                    <th>{tr('승인 대기 host')}</th>
                    <th>{tr('인증서')}</th>
                    <th />
                  </tr>
                </thead>
                <tbody>
                  {rows.length === 0 && (
                    <tr>
                      <td colSpan={5} className="muted small">
                        {tr('등록한 도메인이 없습니다. 도메인을 더해야 그 아래 주소가 서비스됩니다.')}
                      </td>
                    </tr>
                  )}
                  {rows.map((d) => (
                    <tr key={d.host}>
                      <td className="mono">{d.host}</td>
                      <td>{d.owner.kind === 'cluster' ? <Badge tone="un">{ownerText(d.owner)}</Badge> : ownerText(d.owner)}</td>
                      <td>
                        {d.pending > 0 ? (
                          <Link to="/c/approvals">
                            <Badge tone="wa">{d.pending}</Badge>
                          </Link>
                        ) : (
                          <span className="muted">—</span>
                        )}
                      </td>
                      <td className={d.certs ? undefined : 'muted'}>{d.certs || '—'}</td>
                      <td style={{ textAlign: 'right' }}>
                        <Menu
                          label={tr('{d} 더보기', { d: d.host })}
                          items={[
                            { label: tr('주인 바꾸기…'), onSelect: () => setDlg({ kind: 'owner', d }), disabledReason: need },
                            { label: tr('인증서 보기'), onSelect: () => navigate('/c/domains/certs') },
                            { label: tr('트리에서 지우기…'), danger: true, onSelect: () => setDlg({ kind: 'remove', d }), disabledReason: need },
                          ]}
                        />
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </Card>
            <span className="small muted">{tr('테넌트 도메인은 그 테넌트 앱이 바로 씁니다. 클러스터 도메인 아래 host는 테넌트가 요청하고 시스템 관리자가 승인합니다(승인 대기 메뉴). DNS 공급자 연결은 설정 › 외부 공급자에서 합니다.')}</span>
            {dlg?.kind === 'add' && <AddDomainDialog v={v} onClose={() => setDlg(undefined)} onDone={done} />}
            {dlg?.kind === 'owner' && <OwnerDialog v={v} d={dlg.d} onClose={() => setDlg(undefined)} onDone={done} />}
            {dlg?.kind === 'remove' && <RemoveDomainDialog v={v} d={dlg.d} onClose={() => setDlg(undefined)} onDone={done} />}
          </>
        );
      }}
    </Load>
  );
}

/** 주인 고르기: 테넌트 하나 또는 클러스터 */
function OwnerPick({ tenant, setTenant, toCluster, setToCluster }: { tenant: string; setTenant: (t: string) => void; toCluster: boolean; setToCluster: (c: boolean) => void }) {
  const tq = usePoll((s) => tenantList(s), [], 0, kindsLive('tenant'));
  const names = (tq.data ?? []).map((t) => t.id).sort();
  return (
    <Field label={tr('주인')}>
      <div className="col" style={{ gap: 6 }}>
        <label className="row" style={{ gap: 8 }}>
          <input type="radio" name="owner" aria-label={tr('테넌트에게 주기')} checked={!toCluster} onChange={() => setToCluster(false)} />
          {tr('테넌트에게 주기')}
          <select value={tenant} disabled={toCluster} onChange={(e) => setTenant(e.target.value)} aria-label={tr('테넌트')} style={{ height: 30 }}>
            <option value="">{tr('테넌트 고르기')}</option>
            {names.map((n) => (
              <option key={n} value={n}>
                {n}
              </option>
            ))}
          </select>
        </label>
        <label className="row" style={{ gap: 8 }}>
          <input type="radio" name="owner" aria-label={tr('클러스터 도메인 (테넌트 host는 승인 필요)')} checked={toCluster} onChange={() => setToCluster(true)} />
          {tr('클러스터 도메인 (테넌트 host는 승인 필요)')}
        </label>
      </div>
    </Field>
  );
}

function AddDomainDialog({ v, onClose, onDone }: { v: IngressTreeView; onClose: () => void; onDone: () => void }) {
  const p = usePlanned(CLUSTER_SCOPE, v);
  const [host, setHost] = useState('');
  const [tenant, setTenant] = useState('');
  const [toCluster, setToCluster] = useState(true);
  const h = host.trim().toLowerCase();
  const hostOk = /^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$/.test(h);
  const ok = hostOk && (toCluster || !!tenant);
  const ops: TreeOp[] = ok ? [{ op: 'domain-add', address: h, value: toCluster ? {} : { owner: { kind: 'tenant', tenant } } }] : [];
  const reset = () => p.setPlan(undefined);
  return (
    <Dialog
      title={tr('도메인 추가')}
      width={560}
      onClose={onClose}
      footer={
        p.m.op ? (
          <SentFooter m={p.m} onClose={onClose} onDone={onDone} />
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              {tr('취소')}
            </button>
            <button type="button" className="btn" disabled={!ok || p.busy} onClick={() => void p.preview(ops)}>
              {tr('미리 보기')}
            </button>
            <button type="button" className="btn primary" disabled={!ok || !p.plan || !!p.plan.code || p.m.busy} onClick={() => void p.send(ops, v.root)}>
              {tr('추가')}
            </button>
          </>
        )
      }
    >
      <Field label={tr('도메인')} error={host && !hostOk ? tr('포트 · 경로 · 패턴 없이 도메인 이름만 적습니다.') : undefined}>
        <input className="mono" value={host} placeholder="shop.example.com" onChange={(e) => (setHost(e.target.value), reset())} autoFocus />
      </Field>
      <OwnerPick tenant={tenant} setTenant={(t) => (setTenant(t), reset())} toCluster={toCluster} setToCluster={(c) => (setToCluster(c), reset())} />
      <span className="small muted">{tr('app.yaml의 x-sfc.ingress 줄은 트리 도메인 아래에서만 자리(slot)가 됩니다.')}</span>
      <PlanView plan={p.plan} v={v} />
      <OpResult m={p.m} />
    </Dialog>
  );
}

function OwnerDialog({ v, d, onClose, onDone }: { v: IngressTreeView; d: DomainRow; onClose: () => void; onDone: () => void }) {
  const p = usePlanned(CLUSTER_SCOPE, v);
  const [tenant, setTenant] = useState(d.owner.kind === 'tenant' ? (d.owner.tenant ?? '') : '');
  const [toCluster, setToCluster] = useState(d.owner.kind === 'cluster');
  const next: TOwner = toCluster ? { kind: 'cluster' } : { kind: 'tenant', tenant };
  const same = next.kind === d.owner.kind && (next.kind === 'cluster' || next.tenant === d.owner.tenant);
  const ok = !same && (toCluster || !!tenant);
  const ops: TreeOp[] = ok ? [delegateOp(d.host, next)] : [];
  const reset = () => p.setPlan(undefined);
  return (
    <Dialog
      title={tr('주인 바꾸기 · {d}', { d: d.host })}
      width={560}
      onClose={onClose}
      footer={
        p.m.op ? (
          <SentFooter m={p.m} onClose={onClose} onDone={onDone} />
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              {tr('취소')}
            </button>
            <button type="button" className="btn" disabled={!ok || p.busy} onClick={() => void p.preview(ops)}>
              {tr('미리 보기')}
            </button>
            <button type="button" className="btn primary" disabled={!ok || !p.plan || !!p.plan.code || p.m.busy} onClick={() => void p.send(ops, v.root)}>
              {tr('바꾸기')}
            </button>
          </>
        )
      }
    >
      <span className="small muted">{tr('지금 주인: {o}', { o: ownerText(d.owner) })}</span>
      <OwnerPick tenant={tenant} setTenant={(t) => (setTenant(t), reset())} toCluster={toCluster} setToCluster={(c) => (setToCluster(c), reset())} />
      {toCluster && d.owner.kind !== 'cluster' && <div className="note wa small">{tr('테넌트에서 클러스터 도메인으로 돌리면, 그 아래 host는 다시 승인을 받아야 서비스됩니다.')}</div>}
      <PlanView plan={p.plan} v={v} />
      <OpResult m={p.m} />
    </Dialog>
  );
}

function RemoveDomainDialog({ v, d, onClose, onDone }: { v: IngressTreeView; d: DomainRow; onClose: () => void; onDone: () => void }) {
  const p = usePlanned(CLUSTER_SCOPE, v);
  const [typed, setTyped] = useState('');
  const ops: TreeOp[] = [{ op: 'domain-remove', address: d.host }];
  const slots = v.slots.filter((s) => under(s.address.host.replace(/^\*\./, ''), d.host)).length;
  return (
    <Dialog
      title={tr('트리에서 지우기 · {d}', { d: d.host })}
      width={560}
      danger
      onClose={onClose}
      footer={
        p.m.op ? (
          <SentFooter m={p.m} onClose={onClose} onDone={onDone} />
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              {tr('취소')}
            </button>
            <button type="button" className="btn" disabled={p.busy} onClick={() => void p.preview(ops)}>
              {tr('미리 보기')}
            </button>
            <button type="button" className="btn danger solid" disabled={typed !== d.host || !p.plan || !!p.plan.code || p.m.busy} onClick={() => void p.send(ops, v.root)}>
              {tr('지우기')}
            </button>
          </>
        )
      }
    >
      <p>{tr('{d}와 그 아래 지점(위임 · 승인 대기 요청 포함)을 트리에서 뺍니다. 그 아래 자리가 남아 있으면 지울 수 없습니다.', { d: d.host })}</p>
      {slots > 0 && <div className="note wa small">{tr('이 도메인 아래 자리가 {n}개 있습니다. 먼저 자리를 지우거나 앱에서 빼세요.', { n: slots })}</div>}
      <Field label={tr('확인')} hint={tr('{d} 입력', { d: d.host })}>
        <input className="mono" value={typed} onChange={(e) => setTyped(e.target.value.trim())} />
      </Field>
      <PlanView plan={p.plan} v={v} />
      <OpResult m={p.m} />
    </Dialog>
  );
}

// ── 테넌트 › 인그레스: 내 host 요청 (캔버스 ③) ──

/** 이 테넌트가 클러스터 도메인 아래 요청한 host: 승인 대기와, 승인되어 서비스 중인 것 */
export function myHostRequests(v: IngressTreeView, tenant: string): TMappable[] {
  const ms = new Map(v.mappables.map((m) => [m.id, m]));
  const domainOwner = (h: string) => {
    const d = Object.keys(v.domains)
      .filter((x) => under(h, x))
      .sort((a, b) => b.length - a.length)[0];
    return d ? ms.get(v.domains[d])?.point?.owner : undefined;
  };
  return v.mappables
    .filter((m) => {
      const pt = m.point;
      if (!pt || m.kind !== 'host' || pt.domain || pt.owner.kind !== 'tenant' || pt.owner.tenant !== tenant) return false;
      if (pt.pending) return true;
      const o = domainOwner(m.address.host);
      return !o || o.kind === 'cluster';
    })
    .sort((a, b) => Number(!!b.point?.pending) - Number(!!a.point?.pending) || a.at.localeCompare(b.at));
}

export function MyHostsCard({ tenant, v }: { tenant: string; v: IngressTreeView }) {
  const rows = myHostRequests(v, tenant);
  return (
    <Card title={tr('내 host 요청 ({n})', { n: rows.length })} flush>
      <table className="tbl">
        <thead>
          <tr>
            <th>host</th>
            <th>{tr('상태')}</th>
            <th>{tr('요청')}</th>
          </tr>
        </thead>
        <tbody>
          {rows.length === 0 && (
            <tr>
              <td colSpan={3} className="muted small">
                {tr('클러스터 도메인 아래 요청한 host가 없습니다.')}
              </td>
            </tr>
          )}
          {rows.map((m) => (
            <tr key={m.id}>
              <td className="mono">{m.at}</td>
              <td>{m.point?.pending ? <Badge tone="wa">{tr('승인 대기')}</Badge> : m.point?.off ? <Badge tone="un">{tr('꺼짐')}</Badge> : <Badge tone="ok">{tr('서비스 중')}</Badge>}</td>
              <td className="small muted">{m.point?.request ? `${m.point.request.by} · ${new Date(m.point.request.at * 1000).toLocaleString()}` : '—'}</td>
            </tr>
          ))}
        </tbody>
      </table>
      <div className="small muted" style={{ padding: '8px 12px' }}>
        {tr('승인 전까지 그 host 아래는 서비스되지 않습니다. 거절되면 요청이 지워지고 알림에 까닭이 남습니다.')}
      </div>
    </Card>
  );
}


// ── 테넌트 › 인그레스 › 도메인 (캔버스 v2 화면 지도: 테넌트 도메인 #921 + 내 host 요청) ──

/** 이 테넌트가 주인인 도메인과, 클러스터 도메인 아래 요청한 host */
export function TenantDomainsTab({ tenant }: { tenant: string }) {
  const q = usePoll((s) => ingressTree(tenant, s), [tenant], 0, ingressTreeLive);
  return (
    <Load q={q} what={tr('인그레스 도메인을 읽지 못했습니다')}>
      {(v) => {
        const mine = domainRows(v).filter((d) => d.owner.kind === 'tenant' && d.owner.tenant === tenant);
        return (
          <>
            <Card title={tr('이 테넌트의 도메인 ({n})', { n: mine.length })} flush>
              <table className="tbl">
                <thead>
                  <tr>
                    <th>{tr('도메인')}</th>
                    <th>{tr('인증서')}</th>
                  </tr>
                </thead>
                <tbody>
                  {mine.length === 0 && (
                    <tr>
                      <td colSpan={2} className="muted small">
                        {tr('이 테넌트가 주인인 도메인이 없습니다. 도메인은 시스템 관리자가 더하고 테넌트에게 줍니다.')}
                      </td>
                    </tr>
                  )}
                  {mine.map((d) => (
                    <tr key={d.host}>
                      <td className="mono">{d.host}</td>
                      <td className={d.certs ? undefined : 'muted'}>{d.certs || '—'}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
              <div className="small muted" style={{ padding: '8px 12px' }}>
                {tr('이 테넌트 도메인 아래 주소는 승인 없이 이 테넌트의 앱이 바로 씁니다. 주소는 경로 탭에서 더하고 켜고 끕니다.')}
              </div>
            </Card>
            <MyHostsCard tenant={tenant} v={v} />
          </>
        );
      }}
    </Load>
  );
}
