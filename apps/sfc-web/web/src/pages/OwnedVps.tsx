// SPDX-License-Identifier: Apache-2.0

// 노드 › 보유 VPS (UI-12C, 캔버스 v286 OwnedVps·OwnedVpsIx). 계약: docs/reference/web-api/54-vps.md "보유 VPS (Hostinger)"
// 내가 Hostinger에서 사서 갱신하는 VPS를 붙이고 빼는 화면이다. 클러스터는 사거나 지우거나 구독을 바꾸지 않는다.
// 판단(보류·느려짐·설치 단계)은 sfcd가 하고 화면은 기록·리더가 읽은 값을 보여 준다.
// API 토큰은 입력칸 상태에만 잠깐 두고 보낸 뒤 지운다. 초안·주소·저장소 어디에도 남기지 않는다.
import { useEffect, useState } from 'react';
import { Link, useNavigate } from 'react-router-dom';
import { ApiError } from '../api/client';
import { nodesOverview } from '../api/endpoints';
import type { NodeView, OpView } from '../api/types';
import type { VpsAccount } from '../api/vps';
import {
  INSTALL_TEXT,
  OWNED,
  OWNED_ERROR,
  PROTECT_TEXT,
  bwText,
  daysLeft,
  failureText,
  installCommand,
  money,
  monthOf,
  nextMonthStart,
  ownedInstances,
  ownedVpsView,
  protectState,
  supportedImage,
  type OwnedInstall,
  type OwnedInstance,
  type OwnedProtect,
  type OwnedServer,
  type OwnedServerStatus,
  type OwnedView,
} from '../api/ownedVps';
import { Badge, Card, Field, HelpBox, PageHeader, Tile } from '../components/ui';
import { Load } from '../components/states';
import { Refresh } from '../components/Refresh';
import { Tabs } from '../components/Tabs';
import { Dialog } from '../components/Dialog';
import { Menu, type MenuItem } from '../components/Menu';
import { MutationError, OpPanel, sendOp, useMutation } from '../components/OpPanel';
import { usePoll } from '../lib/usePoll';
import { dayTime, hhmm } from '../lib/format';
import { eulReul, iGa } from '../lib/josa';
import { SERVER_TABS } from './Servers';
import { serversMeasured, vpsLive } from '../lib/liveTopics';

const POLL_MS = 30_000;
const HPANEL = 'https://hpanel.hostinger.com/vps';
const NAME_RE = /^[a-z0-9][a-z0-9-]{0,62}$/;
const ACCOUNT_RE = /^[a-z0-9][a-z0-9-]{0,31}$/;

const errCode = (e: unknown) => (e instanceof ApiError ? e.code : '');
const errMsg = (e: unknown) => (e instanceof ApiError ? OWNED_ERROR[e.code] ?? e.message : String(e));
const iso = (unix?: number) => (unix ? new Date(unix * 1000).toISOString() : undefined);
/** '2027년 3월 14일' */
const longDate = (unix: number) => {
  const d = new Date(unix * 1000);
  return `${d.getFullYear()}년 ${d.getMonth() + 1}월 ${d.getDate()}일`;
};
/** '12월 9일' */
const shortDate = (d: Date) => `${d.getMonth() + 1}월 ${d.getDate()}일`;
/** 노드 endpoint('host:port')의 호스트 */
const hostOf = (n?: NodeView) => (n?.endpoint ?? '').replace(/^\[?([^\]]*?)\]?(:\d+)?$/, '$1');
/** 구독이 곧 끝남(14일 안) */
const SOON_DAYS = 14;

type Tone = 'ok' | 'pr' | 'wa' | 'er' | 'un';
/** 상태 배지와 아래 줄 */
function stateBadge(s: OwnedServer, step: number | undefined, x?: OwnedServerStatus): { tone: Tone; text: string; sub?: string } {
  if (s.phase === 'failed') {
    if (s.failure === 'EXPIRED') return { tone: 'er', text: '구독이 끝나 사라짐', sub: '빼는 것은 운영자가 합니다' };
    return { tone: 'er', text: '설치 실패', sub: failureText(s.failure) };
  }
  if (s.phase === 'installing') {
    const n = step ?? 1;
    const sub = n <= 1 ? 'VPS 읽는 중' : s.install === 'manual' ? (n === 2 ? '직접 설치 명령을 실행하세요' : '초대 발급 · 가입 기다림') : n === 2 ? 'Seafield 설치 · 가입 기다림' : '초대 발급 · 가입 기다림';
    return { tone: 'pr', text: `설치 중 · ${n}/4`, sub };
  }
  if (s.phase === 'running' && x?.instanceStatus === 'off') return { tone: 'wa', text: '공급자가 정지함', sub: 'Hostinger에서 VPS가 꺼짐' };
  if (s.phase === 'running') return { tone: 'ok', text: '실행 중' };
  return { tone: 'un', text: s.phase };
}

type Dlg =
  | { kind: 'attach' }
  | { kind: 'protect' | 'restore' | 'detach' | 'command'; s: OwnedServer }
  | { kind: 'account' }
  | { kind: 'rotate' | 'remove'; a: VpsAccount };

export function OwnedVpsPage() {
  const q = usePoll((s) => ownedVpsView(s), [], POLL_MS, vpsLive);
  const nodes = usePoll((s) => nodesOverview(s), [], POLL_MS, serversMeasured);
  const [dlg, setDlg] = useState<Dlg>();
  const members = nodes.data?.nodes ?? [];
  const close = () => (setDlg(undefined), q.refresh());
  const readAt = Math.max(0, ...(q.data?.status?.servers ?? []).map((x) => x.updatedAt));
  return (
    <>
      <PageHeader
        title="노드"
        ids="UI-12C"
        actions={
          <>
            <span className="small muted">대역폭 10분마다 · 구독 하루 한 번{readAt ? ` · ${hhmm(new Date(readAt * 1000))} 기준` : ''}</span>
            <Refresh q={q} />
          </>
        }
      />
      <Tabs label="노드 탭" items={SERVER_TABS} />
      <HelpBox terms="보유 VPS (내가 사서 가진 VPS) · 구독 (미리 낸 사용 기간) · 월 대역폭 (한 달에 쓸 수 있는 전송량) · 보류 (대역폭이 다 되기 전에 트래픽을 잠시 빼거나 줄임) · 잠시 빼기 (도메인 이름·인그레스에서 뺌) · 낮은 비중 (다른 노드의 1/16만 보냄) · 느려짐 (다 써서 10 Mbps로 제한됨)">
        <b>이 화면은</b> 내가 Hostinger에서 사서 갱신하는 VPS를 클러스터 노드로 붙이는 곳입니다. 클러스터는 이 VPS를 사거나, 지우거나, 다시 설치하거나, 구독을 바꾸지 않습니다. 여기서는 붙이기와 클러스터에서 빼기만 하고, 빼도 VPS와 구독은 Hostinger에 그대로 남습니다. 월 대역폭을 다 쓰면 Hostinger가 그달 끝까지 10 Mbps로 느리게 하므로, 닿기 전에 그 노드로 가는 사용자 트래픽을 잠시 빼거나 줄입니다. 공급자가 만들고 지우는 VPS는 ‘VPS 관리’ 탭에 있습니다. 시스템 관리자만 봅니다.
      </HelpBox>
      <Load q={q} what="보유 VPS 목록을 불러오지 못했습니다">{(v) => <Body v={v} members={members} onDlg={setDlg} />}</Load>
      {dlg?.kind === 'attach' && q.data && <AttachDialog v={q.data} members={members} onClose={close} />}
      {dlg?.kind === 'protect' && q.data && <ProtectDialog v={q.data} s={dlg.s} onClose={close} />}
      {dlg?.kind === 'restore' && q.data && <RestoreDialog v={q.data} s={dlg.s} onClose={close} />}
      {dlg?.kind === 'detach' && q.data && <DetachDialog v={q.data} s={dlg.s} member={members.some((n) => n.id === dlg.s.name)} onClose={close} />}
      {dlg?.kind === 'command' && <CommandDialog s={dlg.s} hosts={q.data?.enrollHosts ?? []} onClose={() => setDlg(undefined)} />}
      {dlg?.kind === 'account' && <AccountDialog onClose={close} />}
      {dlg?.kind === 'rotate' && <RotateDialog a={dlg.a} onClose={close} />}
      {dlg?.kind === 'remove' && q.data && <RemoveAccountDialog v={q.data} a={dlg.a} onClose={close} />}
    </>
  );
}

const FILTERS: [string, string][] = [
  ['', '상태: 전체'],
  ['installing', '설치 중'],
  ['running', '실행 중'],
  ['failed', '설치 실패'],
  ['held', '보류·느려짐'],
];

function Body({ v, members, onDlg }: { v: OwnedView; members: NodeView[]; onDlg: (d: Dlg) => void }) {
  const navigate = useNavigate();
  const [filter, setFilter] = useState('');
  const stat = new Map((v.status?.servers ?? []).map((x) => [x.name, x]));
  const memberIds = new Set(members.map((n) => n.id));
  const held = v.servers.filter((s) => protectState(s, stat.get(s.name)) !== 'normal');
  const rows = v.servers.filter((s) => !filter || (filter === 'held' ? held.includes(s) : s.phase === filter));
  const running = v.servers.filter((s) => s.phase === 'running').length;
  const installing = v.servers.filter((s) => s.phase === 'installing').length;
  const failed = v.servers.filter((s) => s.phase === 'failed').length;
  // 가장 빨리 끝나는 구독
  const subs = v.servers.flatMap((s) => {
    const e = stat.get(s.name)?.expiresAt;
    return e ? [{ s, e }] : [];
  });
  const first = subs.sort((a, b) => a.e - b.e)[0];
  // 갱신 금액: 통화별 합(바꾸지 않음)
  const renew = new Map<string, number>();
  let renewN = 0;
  for (const x of stat.values())
    if (x.currency && x.renewalCost !== undefined) {
      renew.set(x.currency, (renew.get(x.currency) ?? 0) + x.renewalCost);
      renewN++;
    }
  const menu = (s: OwnedServer): MenuItem[] => {
    const step = v.installSteps[s.name];
    const cmd = s.install === 'manual' && s.phase === 'installing' && (step === 2 || step === 3);
    const items: MenuItem[] = [
      { label: '노드 상세', onSelect: () => navigate(`/servers/${encodeURIComponent(s.name)}`), disabledReason: memberIds.has(s.name) ? undefined : '아직 클러스터에 가입하지 않았습니다' },
      { label: '보호 방식 바꾸기…', onSelect: () => onDlg({ kind: 'protect', s }) },
    ];
    if (s.limit) items.push({ label: '보류 끝내기…', onSelect: () => onDlg({ kind: 'restore', s }) });
    if (cmd) items.push({ label: '설치 명령 다시 보기', onSelect: () => onDlg({ kind: 'command', s }) });
    items.push({ label: 'Hostinger 패널 VPS 목록 열기', hint: 'hpanel.hostinger.com/vps · 새 창', onSelect: () => void window.open(HPANEL, '_blank', 'noopener,noreferrer') });
    items.push({ label: '', sep: true }, { label: '클러스터에서 빼기…', danger: true, onSelect: () => onDlg({ kind: 'detach', s }) });
    return items;
  };
  return (
    <>
      {v.statusError && <div className="note wa small">리더가 Hostinger에서 읽은 대역폭·구독을 받지 못했습니다({v.statusError}). 기록만 보입니다.</div>}
      <div className="grid tiles">
        <Tile label="보유 VPS" value={`${v.servers.length}대`} sub={`계정 ${v.accounts.length}개 · 실행 중 ${running} · 설치 중 ${installing}${failed ? ` · 실패 ${failed}` : ''}`} />
        <Tile
          label="가장 빨리 끝나는 구독"
          value={first ? <span className={daysLeft(first.e) <= SOON_DAYS ? 'er-text' : undefined}>{shortDate(new Date(first.e * 1000))}</span> : '—'}
          sub={first ? `${first.s.name}${first.s.voter ? ' · 투표 노드' : ''} · ${daysLeft(first.e)}일 남음` : v.status ? '읽은 구독 없음' : '읽지 못함'}
        />
        <Tile
          label="보류·느려짐"
          value={<span className={held.length ? 'wa-text' : undefined}>{held.length}대</span>}
          sub={held.length ? held.map((s) => `${s.name} ${protectState(s, stat.get(s.name)) === 'slow' ? '느려짐' : PROTECT_TEXT[s.limit?.mode ?? s.protect] ?? s.protect}`).join(' · ') : '없음'}
        />
        <Tile
          label="갱신 금액 (계정 통화별)"
          value={renew.size ? [...renew].map(([c, n]) => `${c} ${money(n, c)}`).join(' · ') : '—'}
          sub={renew.size ? `다음 갱신 ${renewN}건의 합 · 원화로 바꾸지 않음` : '읽은 금액 없음'}
        />
      </div>
      <Card
        title="보유 VPS 서버"
        actions={
          <>
            <select aria-label="상태" value={filter} onChange={(e) => setFilter(e.target.value)} style={{ height: 30 }}>
              {FILTERS.map(([k, t]) => (
                <option key={k} value={k}>
                  {t}
                </option>
              ))}
            </select>
            <button type="button" className="btn primary sm" disabled={!v.accounts.length} title={v.accounts.length ? undefined : '먼저 Hostinger 계정을 추가하세요'} onClick={() => onDlg({ kind: 'attach' })}>
              ＋ 가진 VPS 붙이기
            </button>
          </>
        }
      >
        {!v.servers.length ? (
          <span className="small muted">붙인 VPS가 없습니다.{v.accounts.length ? ' ‘가진 VPS 붙이기’로 붙이세요.' : ' 먼저 아래에서 Hostinger 계정을 추가하세요.'}</span>
        ) : (
          <div style={{ overflowX: 'auto' }}>
            <table className="tbl" style={{ minWidth: 1120 }}>
              <thead>
                <tr>
                  <th>이름</th>
                  <th>플랜 · 위치 · IP</th>
                  <th>상태 · 투표</th>
                  <th>구독</th>
                  <th>이번 달 대역폭 / 월 대역폭</th>
                  <th>보호 상태</th>
                  <th />
                </tr>
              </thead>
              <tbody>
                {rows.map((s) => {
                  const x = stat.get(s.name);
                  const b = stateBadge(s, v.installSteps[s.name], x);
                  return (
                    <tr key={s.name} style={{ verticalAlign: 'top' }}>
                      <td>
                        <b className="mono">{s.name}</b>
                        <span className="small muted" style={{ display: 'block' }}>
                          {s.attachedAt ? dayTime(iso(s.attachedAt)).replace(/ \d{1,2}:\d{2}$/, '') : ''} {s.attachedBy ? `${s.attachedBy}${iGa(s.attachedBy)} ` : ''}
                          {s.phase === 'installing' ? '붙이는 중' : '붙임'} · {INSTALL_TEXT[s.install] ?? s.install}
                        </span>
                      </td>
                      <td>
                        {x?.plan ?? '—'}
                        <span className="small muted" style={{ display: 'block' }}>
                          {[x?.zone, s.publicIP].filter(Boolean).join(' · ') || `VPS ${s.instanceID}`}
                        </span>
                      </td>
                      <td>
                        <Badge tone={b.tone} title={s.failure}>
                          {b.text}
                        </Badge>
                        {b.sub && <span className={`small ${s.phase === 'failed' ? 'er-text' : 'muted'}`} style={{ display: 'block', marginTop: 4 }}>{b.sub}</span>}
                        <span style={{ display: 'block', marginTop: 4 }}>{s.voter ? <Badge tone="pr">투표 노드</Badge> : <span className="small muted">투표권 없음</span>}</span>
                      </td>
                      <td className="small wrap" style={{ minWidth: 170 }}>
                        <SubscriptionCell x={x} />
                      </td>
                      <td className="small wrap">
                        <BandwidthCell s={s} x={x} />
                      </td>
                      <td className="small wrap" style={{ minWidth: 180 }}>
                        <ProtectCell s={s} x={x} onRestore={() => onDlg({ kind: 'restore', s })} />
                      </td>
                      <td>
                        <Menu items={menu(s)} label={`${s.name} 메뉴`} button="⋯" />
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
        <span className="small muted">
          구독은 남은 기간과 끝 날짜만 보입니다. 갱신과 자동 갱신은 Hostinger 패널(hPanel)에서 합니다. 끝나기 14일·3일·1일 전에 알림이 가고, 투표 노드면 장애 대응 사건으로도 올라갑니다. 금액은 계정 통화 그대로 보이고 월말 예상 요금은 없습니다(미리 낸 구독이라서). 행 메뉴(⋯)에서 보호 방식 바꾸기 · 보류 끝내기 · 노드 상세 · 클러스터에서 빼기를 합니다.
        </span>
      </Card>
      <AccountsCard v={v} onDlg={onDlg} />
    </>
  );
}

function SubscriptionCell({ x }: { x?: OwnedServerStatus }) {
  if (!x?.expiresAt) return <span className="muted">{x ? '구독을 읽지 못함' : '—'}</span>;
  const left = daysLeft(x.expiresAt);
  const soon = left <= SOON_DAYS;
  const cost = x.currency && x.renewalCost !== undefined ? `갱신 ${money(x.renewalCost, x.currency)} (${x.currency})` : '';
  return (
    <>
      <span className={soon ? 'er-text' : undefined} style={{ display: 'block', fontSize: 13 }}>
        {longDate(x.expiresAt)}
        {left < 0 ? ' 끝났음' : soon ? ' 끝남' : '까지'}
      </span>
      <span className="muted" style={{ display: 'block' }}>
        {left >= 0 ? `${left}일 남음` : `${-left}일 지남`}
        {soon ? ' · 갱신은 Hostinger 패널에서' : cost ? ` · ${cost}` : ''}
        {x.autoRenew ? ' · 자동 갱신' : ''}
      </span>
    </>
  );
}

function BandwidthCell({ s, x }: { s: OwnedServer; x?: OwnedServerStatus }) {
  if (!x || !x.monthMB || s.phase === 'installing') return (
    <>
      <span className="muted" style={{ display: 'block' }}>—</span>
      <span className="muted">{s.phase === 'installing' ? '가입하면 읽기 시작' : x ? '월 대역폭을 읽지 못함' : '읽지 못함'}</span>
    </>
  );
  const p = Math.min(100, Math.round((x.usedMB / x.monthMB) * 100));
  const over = x.usedMB >= x.monthMB;
  const reset = nextMonthStart();
  const color = over ? 'var(--er)' : p >= 80 ? '#BC4C00' : 'var(--accent)';
  const reach = x.reachAt && x.reachAt * 1000 < reset.getTime() ? new Date(x.reachAt * 1000) : undefined;
  return (
    <>
      <span style={{ display: 'block', fontSize: 13 }}>
        <b>{bwText(x.usedMB)}</b> <span className="muted">/ {bwText(x.monthMB)}</span>
      </span>
      <span role="meter" aria-label={`${s.name} 월 대역폭`} aria-valuenow={p} aria-valuemin={0} aria-valuemax={100} style={{ display: 'block', height: 6, borderRadius: 3, background: 'var(--line)', overflow: 'hidden', width: 150, margin: '3px 0' }}>
        <i style={{ display: 'block', height: '100%', width: `${p}%`, background: color }} />
      </span>
      {over ? (
        <span className="er-text">다 씀 · {shortDate(reset)}까지 10 Mbps</span>
      ) : reach ? (
        <span className="wa-text">{shortDate(reach)}쯤 다 씀</span>
      ) : (
        <span className="muted">이 속도면 이번 달에 닿지 않음 · {shortDate(reset)} 새로 셈</span>
      )}
    </>
  );
}

function ProtectCell({ s, x, onRestore }: { s: OwnedServer; x?: OwnedServerStatus; onRestore: () => void }) {
  const st = protectState(s, x);
  const mode = s.limit?.mode ?? s.protect;
  const restoredNow = s.restored && s.restored.month === monthOf() && s.restored.by;
  const button = s.limit && (
    <button type="button" className="btn sm" style={{ marginTop: 4 }} onClick={onRestore}>
      보류 끝내기…
    </button>
  );
  if (st === 'normal')
    return (
      <>
        <Badge tone="un">평소</Badge>
        <span className="muted" style={{ display: 'block', marginTop: 4 }}>
          가까워지면 {PROTECT_TEXT[s.protect] ?? s.protect}
          {restoredNow ? ` · 이번 달 ${s.restored!.by}${iGa(s.restored!.by!)} 보류를 끝냄(다시 보류하지 않음)` : ''}
        </span>
      </>
    );
  if (st === 'slow')
    return (
      <>
        <Badge tone="er">느려짐</Badge>
        <span className="muted" style={{ display: 'block', marginTop: 4 }}>
          {s.limit ? (mode === 'low-weight' ? '낮은 비중(1/16)으로 보내는 중 · 다른 노드가 없는 경로는 그대로' : 'DNS·인그레스에서 뺌 · 다른 노드가 없는 경로는 작은 몫만') : '보류하지 않음'}
        </span>
        {button}
      </>
    );
  return (
    <>
      <Badge tone="wa">보류 중 · {PROTECT_TEXT[mode] ?? mode}</Badge>
      <span className="muted" style={{ display: 'block', marginTop: 4 }}>
        {dayTime(iso(s.limit!.at))}부터 {mode === 'low-weight' ? '다른 노드의 1/16만 보냄' : 'DNS·인그레스에서 뺌'}
      </span>
      {button}
    </>
  );
}

function AccountsCard({ v, onDlg }: { v: OwnedView; onDlg: (d: Dlg) => void }) {
  return (
    <Card title="Hostinger 계정" actions={<button type="button" className="btn sm" onClick={() => onDlg({ kind: 'account' })}>＋ 계정 추가</button>}>
      {!v.accounts.length ? (
        <span className="small muted">추가한 Hostinger 계정이 없습니다.</span>
      ) : (
        <div className="table-x">
          <table className="tbl">
            <thead>
              <tr>
                <th>계정 이름</th>
                <th>공급자</th>
                <th>API 토큰</th>
                <th>붙은 노드</th>
                <th>통화</th>
                <th>마지막 확인</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {v.accounts.map((a) => {
                const mine = v.servers.filter((s) => s.account === a.name);
                const xs = (v.status?.servers ?? []).filter((x) => mine.some((s) => s.name === x.name));
                const bad = xs.find((x) => x.failure);
                const at = Math.max(0, ...xs.map((x) => x.updatedAt));
                const cur = [...new Set(xs.map((x) => x.currency).filter(Boolean))].join(', ');
                return (
                  <tr key={a.name}>
                    <td>
                      <b>{a.name}</b>
                    </td>
                    <td>{a.vendor === 'hostinger' ? 'Hostinger' : a.vendor}</td>
                    <td className="mono small">…{a.keyHint ?? '????'}</td>
                    <td>{mine.length}대</td>
                    <td>{cur || '—'}</td>
                    <td className="small">
                      {bad ? <Badge tone="er" title={bad.failure}>읽기 실패</Badge> : at ? <Badge tone="ok">연결됨</Badge> : <span className="muted">확인 전</span>}{' '}
                      {at ? <span className="muted">{hhmm(new Date(at * 1000))}</span> : null}
                      {bad && <span className="er-text" style={{ display: 'block' }}>{bad.failure} · 토큰 교체가 필요할 수 있음</span>}
                    </td>
                    <td>
                      <span className="row" style={{ gap: 6, justifyContent: 'flex-end', flexWrap: 'nowrap' }}>
                        <button type="button" className="btn sm" onClick={() => onDlg({ kind: 'rotate', a })}>
                          토큰 교체…
                        </button>
                        <button type="button" className="btn sm danger" onClick={() => onDlg({ kind: 'remove', a })}>
                          지우기…
                        </button>
                      </span>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
      <span className="small muted">API 토큰은 투표 노드가 봉인해 보관하고 웹은 보관하지 않습니다. 같은 Hostinger 계정을 외부 도메인(DNS 공급자)에도 쓸 수 있지만 토큰은 따로 등록합니다. 붙은 노드가 있는 계정은 지울 수 없습니다.</span>
    </Card>
  );
}

// ── 다이얼로그 ───────────────────────────────────────────

function Footer({ m, label, ok, onSend, onClose, danger, cancel = '취소' }: { m: ReturnType<typeof useMutation>; label: string; ok: boolean; onSend: () => void; onClose: () => void; danger?: boolean; cancel?: string }) {
  const done = m.op?.state === 'applied';
  return done ? (
    <button type="button" className="btn primary" onClick={onClose}>
      닫기
    </button>
  ) : (
    <>
      <button type="button" className="btn" onClick={onClose}>
        {cancel}
      </button>
      <button type="button" className={danger ? 'btn danger solid' : 'btn primary'} disabled={!ok || m.busy || (!!m.op && !['unknown', 'failed', 'rejected'].includes(m.op.state))} onClick={onSend}>
        {m.busy ? '보내는 중…' : label}
      </button>
    </>
  );
}
function OpErrors({ m }: { m: ReturnType<typeof useMutation> }) {
  const code = errCode(m.error);
  return (
    <>
      {OWNED_ERROR[code] ? <div className="note er small">{OWNED_ERROR[code]}</div> : <MutationError error={m.error} />}
      {m.op && <OpPanel op={m.op} onChange={(o: OpView) => m.setOp(o)} />}
    </>
  );
}

function ProtectChoice({ value, onChange, disabled, legend }: { value: OwnedProtect; onChange: (p: OwnedProtect) => void; disabled?: boolean; legend: string }) {
  return (
    <fieldset className="col" style={{ gap: 6, border: 0, padding: 0, margin: 0 }} disabled={disabled}>
      <legend className="small" style={{ padding: 0, marginBottom: 4 }}>
        {legend}
      </legend>
      <label className="check">
        <input type="radio" checked={value === 'exclude'} onChange={() => onChange('exclude')} /> 잠시 빼기 (기본)
      </label>
      <span className="small muted" style={{ marginLeft: 24 }}>
        도메인 이름과 인그레스에서 이 노드를 잠시 뺍니다. 그 경로에 다른 노드가 없으면 작은 몫만 남깁니다.
      </span>
      <label className="check">
        <input type="radio" checked={value === 'low-weight'} onChange={() => onChange('low-weight')} /> 낮은 비중
      </label>
      <span className="small muted" style={{ marginLeft: 24 }}>
        빼지 않고 다른 노드의 1/16만 보냅니다.
      </span>
    </fieldset>
  );
}

/** 직접 설치 명령. 클러스터 외부 주소는 이 창에서만 고친다(저장하지 않음) */
function InstallCommand({ name, hosts }: { name: string; hosts: string[] }) {
  // 외부 게이트웨이의 클러스터 앱 경로 호스트(enrollHosts, 정렬): 하나면 채운 입력칸, 여럿이면 고르기, 없으면 빈 입력칸 (캔버스 v288)
  const [host, setHost] = useState(hosts[0] ?? '');
  const [copied, setCopied] = useState(false);
  const cmd = installCommand(host.trim(), name);
  return (
    <div className="col" style={{ gap: 6 }}>
      {hosts.length > 1 ? (
        <Field label="클러스터 외부 주소" hint={`다른 호스트: ${hosts.filter((h) => h !== host).join(' · ')}`}>
          <select className="mono" value={host} onChange={(e) => setHost(e.target.value)}>
            {hosts.map((h) => (
              <option key={h} value={h}>
                {h}
              </option>
            ))}
          </select>
        </Field>
      ) : (
        <Field
          label="클러스터 외부 주소"
          hint={hosts.length ? '외부 게이트웨이의 클러스터 앱 경로 호스트에서 채움' : '외부 게이트웨이에 클러스터 앱 경로가 없습니다. VPS에서 닿는 클러스터 주소를 직접 적으세요. 와일드카드 호스트는 쓸 수 없습니다'}
          error={host.includes('*') ? '와일드카드 호스트는 쓸 수 없습니다' : undefined}
        >
          <input className="mono" value={host} placeholder="sfc.example.com" onChange={(e) => setHost(e.target.value.trim())} autoComplete="off" />
        </Field>
      )}
      <pre className="mono small" style={{ margin: 0, whiteSpace: 'pre-wrap', wordBreak: 'break-all' }} aria-label="설치 명령">
        {cmd}
      </pre>
      <span className="row" style={{ gap: 8 }}>
        <button
          type="button"
          className="btn sm"
          disabled={!host.trim() || host.includes('*')}
          onClick={() =>
            void navigator.clipboard?.writeText(cmd).then(() => {
              setCopied(true);
              setTimeout(() => setCopied(false), 1200);
            })
          }
        >
          {copied ? '복사됨' : '명령 복사'}
        </button>
        <span className="small muted">붙인 뒤 30분 안에 가입하지 않으면 설치 실패(시간 초과)가 됩니다. 행 메뉴의 ‘설치 명령 다시 보기’는 설치 중일 때만 보입니다.</span>
      </span>
    </div>
  );
}

function AttachDialog({ v, members, onClose }: { v: OwnedView; members: NodeView[]; onClose: () => void }) {
  const m = useMutation();
  const [account, setAccount] = useState(v.accounts[0]?.name ?? '');
  const [list, setList] = useState<{ account: string; items?: OwnedInstance[]; error?: unknown }>();
  const [instance, setInstance] = useState('');
  const [name, setName] = useState('');
  const [port, setPort] = useState('7700');
  const [install, setInstall] = useState<OwnedInstall>('ssh');
  const [voter, setVoter] = useState(false);
  const [node, setNode] = useState('');
  const [protect, setProtect] = useState<OwnedProtect>('exclude');
  useEffect(() => {
    if (!account) return;
    const ac = new AbortController();
    setList({ account });
    setInstance('');
    ownedInstances(account, ac.signal).then(
      (items) => setList({ account, items }),
      (error) => !ac.signal.aborted && setList({ account, error }),
    );
    return () => ac.abort();
  }, [account]);
  const bound = new Set(v.servers.map((s) => s.name));
  const free = members.filter((n) => !bound.has(n.id));
  const inst = list?.items?.find((i) => i.id === instance);
  const sub = (unix?: number) => (unix ? new Date(unix * 1000).toISOString().slice(0, 10) : '구독 모름');
  const finalName = install === 'existing' ? node : name;
  const portN = Number(port);
  const portOk = install === 'existing' || (Number.isInteger(portN) && portN > 0 && portN < 65536);
  const nameOk = install === 'existing' ? !!node : NAME_RE.test(name) && !bound.has(name) && !members.some((n) => n.id === name);
  const ok = !!inst && !inst.attached && supportedImage(inst.image) && nameOk && portOk;
  const chosenNode = free.find((n) => n.id === node);
  const ipDiffers = install === 'existing' && chosenNode && inst && hostOf(chosenNode) !== inst.publicIP;
  const send = () =>
    sendOp(m, OWNED.servers, {
      name: finalName,
      account,
      instanceId: instance,
      install,
      ...(install === 'existing' ? {} : { port: portN }),
      ...(install === 'manual' && voter ? { voter: true } : {}),
      protect,
      expected: v.revision,
    });
  const done = m.op?.state === 'applied';
  return (
    <Dialog title="가진 VPS 붙이기" width={720} onClose={onClose} footer={<Footer m={m} label="붙이기" ok={ok} onSend={() => void send()} onClose={onClose} />}>
      <span className="small muted">계정의 VPS 목록은 Hostinger에서 읽기만 합니다. Ubuntu 24.04·26.04 LTS가 아닌 VPS와 이미 붙은 VPS는 고를 수 없습니다.</span>
      <Field label="Hostinger 계정">
        <select value={account} onChange={(e) => setAccount(e.target.value)} disabled={!!m.op}>
          {v.accounts.map((a) => (
            <option key={a.name} value={a.name}>
              {a.name}
            </option>
          ))}
        </select>
      </Field>
      <div className="col" style={{ gap: 4 }}>
        <span className="small">VPS</span>
        {!list?.items && !list?.error && <span className="small muted">Hostinger에서 읽는 중…</span>}
        {list?.error !== undefined && <div className="note er small">VPS 목록을 읽지 못했습니다: {errMsg(list.error)}</div>}
        {list?.items && !list.items.length && <span className="small muted">이 계정에 VPS가 없습니다.</span>}
        {!!list?.items?.length && (
          <div className="table-wrap">
            <table className="tbl">
              <thead>
                <tr>
                  <th />
                  <th>VPS</th>
                  <th>플랜</th>
                  <th>IP</th>
                  <th>운영체제 · 구독</th>
                </tr>
              </thead>
              <tbody>
                {list.items.map((i) => {
                  const why = i.attached ? `이미 붙음 (${i.attached})` : !supportedImage(i.image) ? '고를 수 없음' : '';
                  return (
                    <tr key={i.id} onClick={() => !why && !m.op && setInstance(i.id)} style={{ cursor: why ? 'not-allowed' : 'pointer', opacity: why ? 0.6 : 1 }}>
                      <td>
                        <input type="radio" name="owned-instance" aria-label={`srv-${i.id}`} checked={instance === i.id} disabled={!!why || !!m.op} onChange={() => setInstance(i.id)} />
                      </td>
                      <td className="mono small">
                        srv-{i.id}
                        {i.zone ? <span className="muted"> · {i.zone}</span> : null}
                      </td>
                      <td className="small">{i.plan || '—'}</td>
                      <td className="mono small">{i.publicIP || '—'}</td>
                      <td className="small">
                        {i.attached ? <span className="muted">{why}</span> : (
                          <>
                            {i.image}
                            {' · '}
                            {why ? <span className="er-text">{why}</span> : sub(i.expiresAt)}
                          </>
                        )}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </div>
      <fieldset className="col" style={{ gap: 6, border: 0, padding: 0, margin: 0 }} disabled={!!m.op}>
        <legend className="small" style={{ padding: 0, marginBottom: 4 }}>
          설치 방법
        </legend>
        <label className="check">
          <input type="radio" checked={install === 'ssh'} onChange={() => setInstall('ssh')} /> SSH 자동 설치
        </label>
        <span className="small muted" style={{ marginLeft: 24 }}>
          리더가 계정 SSH 키로 VPS에 들어가 Seafield를 설치하고 가입시킵니다. 투표권 없이 가입합니다.
        </span>
        <label className="check">
          <input type="radio" checked={install === 'manual'} onChange={() => setInstall('manual')} /> 직접 설치 명령
        </label>
        <span className="small muted" style={{ marginLeft: 24 }}>
          설치 명령을 보여 드리면 VPS에서 직접 실행합니다. 투표 노드로 가입할지 고를 수 있습니다.
        </span>
        {install === 'manual' && (
          <label className="check" style={{ marginLeft: 24 }}>
            <input type="checkbox" checked={voter} onChange={(e) => setVoter(e.target.checked)} /> 투표 노드로 가입
            <span className="small muted"> · 합의에 투표합니다. 구독이 끝나면 합의 여유가 줄어 장애 대응 사건으로 알립니다.</span>
          </label>
        )}
        <label className="check">
          <input type="radio" checked={install === 'existing'} onChange={() => setInstall('existing')} /> 이미 가입한 노드에 묶기
        </label>
        <span className="small muted" style={{ marginLeft: 24 }}>
          이미 클러스터에 있는 노드를 이 VPS와 묶어 구독·대역폭만 보이게 합니다. 설치하지 않습니다.
        </span>
      </fieldset>
      {install === 'existing' ? (
        <Field label="묶을 노드" hint="아직 보유 VPS로 묶이지 않은 노드만 고를 수 있습니다." error={ipDiffers ? `이 노드의 주소(${hostOf(chosenNode) || '모름'})가 VPS IP(${inst?.publicIP || '모름'})와 다릅니다. 맞는 노드인지 확인하세요.` : undefined}>
          <select value={node} onChange={(e) => setNode(e.target.value)} disabled={!!m.op}>
            <option value="">노드 고르기</option>
            {free.map((n) => (
              <option key={n.id} value={n.id}>
                {n.id} · {hostOf(n) || '주소 모름'}
                {inst ? (hostOf(n) === inst.publicIP ? ' · IP 같음' : ' · IP 다름') : ''}
              </option>
            ))}
          </select>
        </Field>
      ) : (
        <div className="row" style={{ gap: 12, alignItems: 'flex-start' }}>
          <Field label="노드 이름" hint="클러스터에서 부를 이름" error={name && !nameOk ? (NAME_RE.test(name) ? '같은 이름의 노드가 있습니다' : '소문자·숫자·- 만') : undefined}>
            <input className="mono" value={name} placeholder="hs-sg-1" onChange={(e) => setName(e.target.value.trim())} disabled={!!m.op} autoComplete="off" />
          </Field>
          <Field label="SFCP 포트" hint="새 노드가 받을 포트" error={port && !portOk ? '1–65535' : undefined}>
            <input value={port} inputMode="numeric" onChange={(e) => setPort(e.target.value.trim())} disabled={!!m.op} style={{ width: 100 }} />
          </Field>
        </div>
      )}
      <ProtectChoice value={protect} onChange={setProtect} disabled={!!m.op} legend="월 대역폭이 다 되기 전에" />
      <span className="small muted">클러스터는 이 VPS를 사거나, 지우거나, 다시 설치하거나, 구독을 바꾸지 않습니다. 갱신은 Hostinger 패널에서 하세요.</span>
      <OpErrors m={m} />
      {done && install === 'manual' && <InstallCommand name={finalName} hosts={v.enrollHosts} />}
    </Dialog>
  );
}

function CommandDialog({ s, hosts, onClose }: { s: OwnedServer; hosts: string[]; onClose: () => void }) {
  return (
    <Dialog
      title={`${s.name} 설치 명령`}
      width={720}
      onClose={onClose}
      footer={
        <button type="button" className="btn primary" onClick={onClose}>
          닫기
        </button>
      }
    >
      <InstallCommand name={s.name} hosts={hosts} />
    </Dialog>
  );
}

function ProtectDialog({ v, s, onClose }: { v: OwnedView; s: OwnedServer; onClose: () => void }) {
  const m = useMutation();
  const [p, setP] = useState<OwnedProtect>(s.protect === 'low-weight' ? 'low-weight' : 'exclude');
  const send = () => sendOp(m, OWNED.server(s.name), { protect: p, expected: v.revision }, 'PATCH');
  return (
    <Dialog title={`${s.name} · 월 대역폭이 다 되기 전에`} width={560} onClose={onClose} footer={<Footer m={m} label="저장" ok={p !== s.protect} onSend={() => void send()} onClose={onClose} />}>
      <ProtectChoice value={p} onChange={setP} disabled={!!m.op} legend="보호 방식" />
      {s.limit && <span className="small muted">지금 보류 중이라 다음 요청부터 바뀐 방식으로 보냅니다.</span>}
      <OpErrors m={m} />
    </Dialog>
  );
}

function RestoreDialog({ v, s, onClose }: { v: OwnedView; s: OwnedServer; onClose: () => void }) {
  const m = useMutation();
  const send = () => sendOp(m, OWNED.server(s.name), { restore: true, expected: v.revision }, 'PATCH');
  return (
    <Dialog title={`${s.name} 보류를 끝낼까요?`} width={560} onClose={onClose} footer={<Footer m={m} label="보류 끝내기" ok onSend={() => void send()} onClose={onClose} />}>
      <p style={{ margin: 0 }}>
        도메인 이름과 인그레스에 이 노드를 바로 되돌립니다. 월 대역폭을 다 쓰면 Hostinger가 {shortDate(nextMonthStart())}까지 10 Mbps로 느리게 하고, 그 노드로 가는 사용자는 느려집니다.
      </p>
      <span className="small muted">이번 달에는 다시 보류하지 않습니다. 다음 달 1일부터 다시 지켜봅니다.</span>
      <OpErrors m={m} />
    </Dialog>
  );
}

function DetachDialog({ v, s, member, onClose }: { v: OwnedView; s: OwnedServer; member: boolean; onClose: () => void }) {
  const m = useMutation();
  const [typed, setTyped] = useState('');
  const send = () => sendOp(m, OWNED.server(s.name), { expected: v.revision }, 'DELETE');
  return (
    <Dialog title={`${s.name}${eulReul(s.name)} 클러스터에서 뺄까요?`} width={560} danger onClose={onClose} footer={<Footer m={m} label="클러스터에서 빼기" danger ok={typed === s.name} onSend={() => void send()} onClose={onClose} />}>
      <p style={{ margin: 0 }}>보유 VPS 기록을 지웁니다. VPS와 구독은 Hostinger에 그대로 남습니다. 필요하면 Hostinger 패널(hPanel)에서 정리하세요.</p>
      {member && (
        <div className="note wa small">
          이 노드는 아직 클러스터에 가입해 있습니다. 먼저 <Link to={`/servers/${encodeURIComponent(s.name)}`}>노드 상세</Link>에서 비우기와 제거를 하세요. 노드가 응답하지 않거나 VPS가 이미 사라졌으면 제거에서 ‘바로 지우기’를 쓰세요.
        </div>
      )}
      <Field label={<>확인하려면 <b className="mono">{s.name}</b> 입력</>}>
        <input className="mono" value={typed} onChange={(e) => setTyped(e.target.value.trim())} disabled={!!m.op} autoComplete="off" />
      </Field>
      <OpErrors m={m} />
    </Dialog>
  );
}

function AccountDialog({ onClose }: { onClose: () => void }) {
  const m = useMutation();
  const [name, setName] = useState('');
  const [token, setToken] = useState('');
  const nameOk = ACCOUNT_RE.test(name);
  const send = async () => {
    const op = await sendOp(m, OWNED.accounts, { name, vendor: 'hostinger', features: ['vps-owned'], token });
    if (op && op.state !== 'unknown') setToken('');
  };
  return (
    <Dialog title="Hostinger 계정 추가" width={560} onClose={onClose} footer={<Footer m={m} label="추가" ok={nameOk && !!token && token.length <= 256} onSend={() => void send()} onClose={onClose} />}>
      <Field label="계정 이름" error={name && !nameOk ? '소문자·숫자·- 만' : undefined}>
        <input value={name} placeholder="hostinger-main" onChange={(e) => setName(e.target.value.trim())} disabled={!!m.op} autoComplete="off" />
      </Field>
      <Field label="API 토큰" hint="Hostinger 패널 › 계정 › API에서 만든 토큰. 투표 노드가 봉인하고 웹은 보관하지 않습니다.">
        <input type="password" value={token} onChange={(e) => setToken(e.target.value)} disabled={!!m.op} autoComplete="off" spellCheck={false} />
      </Field>
      <span className="small muted">VPS 읽기와 켜고 끄기만 씁니다. 구매·재설치·구독 변경 요청은 보내지 않습니다. 관리형 공급자는 ‘VPS 관리’ 탭에서 연결합니다.</span>
      <OpErrors m={m} />
    </Dialog>
  );
}

function RotateDialog({ a, onClose }: { a: VpsAccount; onClose: () => void }) {
  const m = useMutation();
  const [token, setToken] = useState('');
  const send = async () => {
    const op = await sendOp(m, OWNED.rotate(a.name), { token });
    if (op && op.state !== 'unknown') setToken('');
  };
  return (
    <Dialog title={`${a.name} 토큰 교체`} width={560} onClose={onClose} footer={<Footer m={m} label="교체" ok={!!token && token.length <= 256} onSend={() => void send()} onClose={onClose} />}>
      <Field label="새 API 토큰">
        <input type="password" value={token} onChange={(e) => setToken(e.target.value)} disabled={!!m.op} autoComplete="off" spellCheck={false} />
      </Field>
      <span className="small muted">
        지금 토큰 끝 4자: <span className="mono">…{a.keyHint ?? '????'}</span>. 새 SSH 키도 같이 받습니다. 바꾼 뒤 옛 토큰은 Hostinger 패널에서 지우세요.
      </span>
      <OpErrors m={m} />
    </Dialog>
  );
}

function RemoveAccountDialog({ v, a, onClose }: { v: OwnedView; a: VpsAccount; onClose: () => void }) {
  const m = useMutation();
  const n = v.servers.filter((s) => s.account === a.name).length;
  const send = async () => {
    await sendOp(m, OWNED.account(a.name), {}, 'DELETE');
  };
  return (
    <Dialog title={`${a.name} 계정 지우기`} width={560} danger onClose={onClose} footer={<Footer m={m} label="계정 지우기" danger ok={!n} cancel={n ? '닫기' : '취소'} onSend={() => void send()} onClose={onClose} />}>
      {n ? (
        <div className="note er small">
          이 계정에 붙은 노드가 {n}대 있어 지울 수 없습니다. 노드를 먼저 클러스터에서 빼세요.
        </div>
      ) : (
        <p style={{ margin: 0 }}>봉인한 토큰을 지우고 계정을 목록에서 뺍니다. Hostinger 쪽 계정과 토큰은 그대로입니다.</p>
      )}
      <OpErrors m={m} />
    </Dialog>
  );
}
