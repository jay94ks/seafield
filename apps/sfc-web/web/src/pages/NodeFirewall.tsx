// SPDX-License-Identifier: Apache-2.0

// 노드 상세 › 방화벽 설정 탭 (UI-1G, 캔버스 v263 NodeFirewall · NodeFirewallIx). 시스템 관리자만.
// 계약: docs/reference/web-api/05-section.md node-firewall 행, docs/reference/node-firewall.md (#740).
// Raft 없이 그 노드가 바로 적용한다. 변경은 읽은 revision과 바꿀 것(delta)만 보내고, 응답은 늘 200에 code로 실패를 알린다.
import { nodeName } from '../lib/nodeNames';
import { useEffect, useRef, useState } from 'react';
import { Link } from 'react-router-dom';
import { ForwardBlocksNotice } from '../components/forwardBlocks';
import { ApiError, newOpId } from '../api/client';
import type { DFirewall, DFirewallChange, DFirewallDelta, DFirewallResult, DFirewallRule } from '../api/dto';
import { nodeFirewall, nodeFirewallChange, nodeFirewallLog, users } from '../api/endpoints';
import { Dialog } from '../components/Dialog';
import { Refresh } from '../components/Refresh';
import { Load } from '../components/states';
import { useToast } from '../components/Toast';
import { Badge, Card, Field, HelpBox } from '../components/ui';
import { dayTime } from '../lib/format';
import { iGa } from '../lib/josa';
import { ACTION_TEXT, MAX_COMMENT, presetTag, type FwPreset, type FwPresetRule, PROTO_TEXT, deltaText, needsPorts, MAX_SOURCES, ruleErrors, ruleKey, ruleText } from '../lib/firewallRules';
import { usePoll } from '../lib/usePoll';
import { AddrList, defaultChecks } from '../components/AddressPicker';
import type { Addr } from '../lib/addr';
import { useNodeAddrs } from '../lib/pickSources';
import { applyPresetRule, nextMemo, PresetBatch, PresetChips, useMyPresets } from '../components/FwPresets';
import { PresetDialog } from '../components/FwPresetEdit';
import { tr } from '../i18n';

/** 방화벽 출처: 시스템 대역도 막지 않고 경고만(캔버스 AddressPicker ⑤) */
export const sourceChecks = (a: Addr) => defaultChecks(a).map((c) => ({ ...c, level: 'warn' as const }));

/** 잠금 규칙 이름 → [규칙, 왜] (캔버스 잠금 규칙 카드). '열림'은 노드가 준 포트로 채운다 */
const LOCKED: Record<string, [string, string, string?]> = {
  established: [tr('이미 맺은 연결 · 관련 연결'), 'conntrack ESTABLISHED, RELATED', tr('모두')],
  loopback: [tr('루프백 (lo)'), tr('노드 안 통신'), tr('모두')],
  'icmpv6-neighbor': [tr('IPv6 이웃 탐색'), tr('망 진단과 IPv6 동작'), tr('ICMPv6 이웃 탐색 · packet-too-big')],
  sfcp: ['SFCP', tr('다른 노드·원격 CLI 접속 (node.yaml node.listen)')],
  'keep-open': [tr('운영자 접속 보장'), tr('node.yaml firewall.keep_open · 원격에서 못 바꿈')],
  'sfc-devices': [tr('sfcd 장치'), tr('가상 브릿지·TUN 패킷은 격리 규칙이 따로 판정'), 'md* · TUN'],
  ingress: [tr('인그레스 입구'), tr('이 노드가 맡은 인그레스 경로 · 설정이 바뀌면 같이 바뀜')],
};

/** 캔버스 잠금 규칙 카드의 줄 순서 */
const LOCKED_ORDER = ['established', 'loopback', 'icmpv6-neighbor', 'sfcp', 'keep-open', 'sfc-devices', 'ingress'];

/** 같은 이름의 잠금 규칙(keep_open 여러 개, 입구 80·443)은 한 줄로 묶는다 */
export function lockedRows(locked: DFirewall['locked']): { name: string; label: string; open: string; why: string }[] {
  const out: { name: string; label: string; open: string; why: string }[] = [];
  for (const l of locked) {
    const port = l.proto && l.port ? `${l.proto}/${l.port}` : undefined;
    const row = out.find((r) => r.name === l.name);
    if (row) {
      if (port) row.open = row.open ? `${row.open} · ${port}` : port;
      continue;
    }
    const [label, why, fixed] = LOCKED[l.name] ?? [l.name, l.reason];
    out.push({ name: l.name, label, why, open: fixed ?? port ?? '' });
  }
  const at = (n: string) => (LOCKED_ORDER.includes(n) ? LOCKED_ORDER.indexOf(n) : LOCKED_ORDER.length);
  return out.sort((a, b) => at(a.name) - at(b.name));
}

const CODE_TEXT: Record<string, string> = {
  'not-managed': tr('이 노드는 방화벽을 제어하지 않습니다.'),
  invalid: tr('규칙이나 정책이 올바르지 않습니다.'),
  duplicate: tr('이미 같은 규칙이 있습니다.'),
  'too-many': tr('이 노드의 규칙이 256개라 더 넣을 수 없습니다.'),
  missing: tr('없는 규칙입니다. 다른 사람이 먼저 지웠을 수 있습니다.'),
  'operation-conflict': tr('같은 작업 ID로 다른 변경을 보냈습니다. 다시 적용하세요.'),
};

type Outcome = { kind: 'done' } | { kind: 'band'; tone: 'warn' | 'err'; text: string } | { kind: 'failed' };

/** 변경 하나 보내기. 같은 변경을 다시 보낼 때(연결이 끊겨 결과를 모를 때)는 같은 opId를 쓴다 */
function useFirewallChange(node: string, onChanged: () => void) {
  const toast = useToast();
  const opId = useRef(newOpId());
  const [busy, setBusy] = useState(false);
  const send = async (revision: number, delta: DFirewallDelta): Promise<Outcome> => {
    setBusy(true);
    try {
      const r: DFirewallResult = await nodeFirewallChange(node, { opId: opId.current, revision, ...delta });
      opId.current = newOpId();
      if (!r.code) {
        toast(tr('✓ {node} 방화벽에 적용했습니다 · revision {v}', { node: nodeName(node), v: r.firewall?.revision ?? r.change?.to ?? '' }));
        onChanged();
        return { kind: 'done' };
      }
      onChanged();
      if (r.code === 'revision') {
        const now = r.firewall?.revision;
        let who = tr('다른 사람');
        try {
          const last = (await nodeFirewallLog(node)).log?.[0];
          if (last) who = (await loadUserNames()).get(last.user) ?? last.user;
        } catch {
          /* 누가 바꿨는지 못 읽어도 알린다 */
        }
        return { kind: 'band', tone: 'warn', text: tr('{who}{iGa} 먼저 바꿔서 적용하지 않았습니다 (revision {revision} → {v}). 새 규칙을 다시 읽었습니다. 확인하고 다시 적용하세요.', { who: who, iGa: iGa(who), revision: revision, v: now ?? '?' }) };
      }
      if (r.code === 'apply-failed') {
        toast(tr('! 적용 실패: {v}. 이전 규칙이 그대로 적용되어 있습니다', { v: r.error ?? tr('iptables 오류') }), 'er', 10_000);
        return { kind: 'failed' };
      }
      return { kind: 'band', tone: r.code === 'duplicate' ? 'warn' : 'err', text: `${CODE_TEXT[r.code] ?? tr('바꾸지 못했습니다.')}${r.error ? ` (${r.error})` : ''}` };
    } catch (e) {
      // 연결이 끊겨 결과를 모를 수 있다: opId를 그대로 두어 다시 보내도 한 번만 적용되게 한다
      if (e instanceof ApiError && e.code === 'unavailable') toast(tr('! {node}에 연결되어 있지 않아 바꾸지 못했습니다', { node: nodeName(node) }), 'er', 10_000);
      else toast(tr('! 바꾸지 못했습니다: {v}', { v: e instanceof Error ? e.message : String(e) }), 'er', 10_000);
      return { kind: 'failed' };
    } finally {
      setBusy(false);
    }
  };
  return { send, busy };
}

/** 기록의 user는 사용자 ID다. 사용자 목록을 한 번 읽어 이름으로 바꾼다(못 읽으면 ID 그대로) */
let userList: Promise<Map<string, string>> | undefined;
const loadUserNames = () =>
  (userList ??= users()
    .then((p) => new Map(p.items.map((u) => [u.id, u.username])))
    .catch(() => {
      userList = undefined;
      return new Map<string, string>();
    }));
function useUserNames() {
  const [m, setM] = useState<Map<string, string>>();
  useEffect(() => {
    let alive = true;
    void loadUserNames().then((x) => alive && setM(x));
    return () => {
      alive = false;
    };
  }, []);
  return (id: string) => m?.get(id) ?? id;
}

export function FirewallTab({ node }: { node: string }) {
  const q = usePoll((s) => nodeFirewall(node, s), [node], 0);
  const [logKey, setLogKey] = useState(0);
  const changed = () => {
    q.refresh();
    setLogKey((k) => k + 1);
  };
  return (
    <div className="col" style={{ gap: 16 }}>
      <HelpBox terms={tr('방화벽 (iptables · ip6tables, 노드 안에서는 nftables 규칙으로 읽음) · 잠금 규칙 (자동, 지울 수 없음) · 기본 정책 · 노드에 원래 있던 규칙 (운영자 규칙)')}>
        <b>{tr('이 화면은')}</b>  {tr('이 노드로 들어오는 연결 규칙입니다. 노드에 원래 있던 규칙은 그대로 두고, 그 앞에서 먼저 판정하는 규칙을 더합니다. 규칙은 이 노드에만 바로 적용되고, 누가 무엇을 바꿨는지만 클러스터에 기록됩니다. 노드의 node.yaml에서 방화벽 제어를 켠 노드만 바꿀 수 있습니다.')}
      </HelpBox>
      <Load q={q} what={tr('방화벽 설정을 읽지 못했습니다')}>
        {(r) => (
          <>
            <ForwardBlocksNotice blocks={r.firewall?.forwardBlocks} />
            {r.firewall?.managed ? <Managed node={node} fw={r.firewall} q={q} logKey={logKey} onChanged={changed} /> : <NotManaged />}
          </>
        )}
      </Load>
    </div>
  );
}

function NotManaged() {
  return (
    <div className="col" style={{ gap: 10 }}>
      <div className="bn info">
        <b>{tr('이 노드는 방화벽을 제어하지 않습니다.')}</b>  {tr('노드의 node.yaml에')} <span className="mono">firewall: {'{managed: true}'}</span>{tr('를 넣고 sfcd를 다시 시작하면 여기서 바꿀 수 있습니다. 운영자 접속 포트는')} <span className="mono">keep_open</span>{tr('(기본 tcp/22)으로 항상 열립니다.')}
      </div>
    </div>
  );
}

type RuleDlg = { kind: 'add' } | { kind: 'edit'; rule: DFirewallRule } | { kind: 'delete'; rule: DFirewallRule } | { kind: 'drop' };

function Managed({ node, fw, q, logKey, onChanged }: { node: string; fw: DFirewall; q: Parameters<typeof Refresh>[0]['q']; logKey: number; onChanged: () => void }) {
  const [dlg, setDlg] = useState<RuleDlg>();
  const [policy, setPolicy] = useState(fw.policy ?? 'return');
  const [band, setBand] = useState<Extract<Outcome, { kind: 'band' }>>();
  const ch = useFirewallChange(node, onChanged);
  const max = fw.maxRules ?? 256;
  const current = fw.policy ?? 'return';
  useEffect(() => setPolicy(current), [current]);
  const allows = fw.rules.some((r) => r.action === 'allow');
  const applyPolicy = async () => {
    setBand(undefined);
    const o = await ch.send(fw.revision, { policy });
    if (o.kind === 'band') setBand(o);
  };
  const locked = lockedRows(fw.locked);
  return (
    <>
      <div className="row between small muted" style={{ flexWrap: 'wrap', gap: 8 }}>
        <span>{tr('제어 켜짐 (node.yaml firewall.managed) · revision')} {fw.revision}  {tr('· IPv4·IPv6에 같이 적용 · 시스템 관리자만 바꿀 수 있음')}</span>
        <span className="row" style={{ gap: 12 }}>
          <span>
            
            {tr('규칙')} {fw.rules.length} / {max}
          </span>
          <Refresh q={q} poll={false} />
        </span>
      </div>
      {!fw.applied && (
        <div className="bn err">
          
          {tr('저장된 규칙을 이 노드에 적용하지 못했습니다')}{fw.applyError ? `: ${fw.applyError}` : ''}{tr('. 커널에는 이전 규칙이 남아 있습니다. 규칙을 고치거나 다시 적용하세요.')}
        </div>
      )}
      {band && <div className={`bn ${band.tone}`}>{band.text}</div>}
      <div className="grid-2">
        <Card title={tr('기본 정책')} actions={(current === 'inherit' ? fw.effective ?? fw.cluster?.policy : current) === 'drop' ? <Badge tone="er">{current === 'inherit' ? tr('클러스터 값 따름 · 막기') : tr('막기')}</Badge> : <Badge tone="ok">{current === 'inherit' ? tr('클러스터 값 따름 · 넘김') : tr('원래 규칙으로 넘김')}</Badge>}>
          <span className="small">{tr('아래 규칙 어디에도 맞지 않는 연결을 어떻게 할지 정합니다.')}</span>
          <div className="col" style={{ gap: 8 }} role="radiogroup" aria-label={tr('기본 정책')}>
            <label className="row" style={{ alignItems: 'flex-start', gap: 8, cursor: 'pointer' }}>
              <input type="radio" name={`fw-policy-${node}`} checked={policy === 'inherit'} onChange={() => setPolicy('inherit')} style={{ marginTop: 3 }} />
              <span>
                {tr('클러스터 값 따름')}
                <span className="small muted" style={{ display: 'block' }}>
                  {fw.cluster ? tr('지금 클러스터 기본 정책은 ‘{p}’입니다', { p: fw.cluster.policy === 'drop' ? tr('막기') : tr('원래 규칙으로 넘김') }) : tr('클러스터 기본 정책을 따릅니다')} · <Link to="/c/policy/firewall">{tr('정책 › 방화벽 기본값 →')}</Link>
                </span>
              </span>
            </label>
            <label className="row" style={{ alignItems: 'flex-start', gap: 8, cursor: 'pointer' }}>
              <input type="radio" name={`fw-policy-${node}`} checked={policy === 'return'} onChange={() => setPolicy('return')} style={{ marginTop: 3 }} />
              <span>
                
                {tr('이 노드만 다르게 · 노드에 원래 있던 규칙으로 넘김')}
                <span className="small muted" style={{ display: 'block' }}>
                  {tr('켜도 달라지는 것이 없습니다')}
                </span>
              </span>
            </label>
            <label className="row" style={{ alignItems: 'flex-start', gap: 8, cursor: 'pointer' }}>
              <input type="radio" name={`fw-policy-${node}`} checked={policy === 'drop'} onChange={() => setPolicy('drop')} style={{ marginTop: 3 }} />
              <span>
                
                {tr('이 노드만 다르게 · 막기')}
                <span className="small muted" style={{ display: 'block' }}>
                  {tr('여기 규칙이 전부 정합니다. 원래 있던 규칙은 남아 있지만 쓰이지 않습니다')}
                </span>
              </span>
            </label>
          </div>
          <div className="row" style={{ justifyContent: 'flex-end' }}>
            <button type="button" className="btn" disabled={policy === current || ch.busy} onClick={() => (policy === 'drop' && !allows ? setDlg({ kind: 'drop' }) : void applyPolicy())}>
              
              {tr('정책 바꾸기…')}
            </button>
          </div>
        </Card>
        <Card title={tr('잠금 규칙')} actions={<span className="small muted">{tr('자동 · 지울 수 없음 · 가장 먼저 판정')}</span>}>
          <table className="tbl">
            <thead>
              <tr>
                <th>{tr('규칙')}</th>
                <th>{tr('열림')}</th>
                <th>{tr('왜')}</th>
              </tr>
            </thead>
            <tbody>
              {locked.map((l) => (
                <tr key={l.name}>
                  <td className="wrap">{l.label}</td>
                  <td className={`wrap${/\//.test(l.open) || l.name === 'sfc-devices' ? ' mono' : ''}`}>{l.open || '—'}</td>
                  <td className="wrap">{l.why}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </Card>
      </div>
      <Card
        title={tr('규칙')}
        actions={
          <button type="button" className="btn primary" disabled={fw.rules.length >= max} title={fw.rules.length >= max ? tr('규칙은 {max}개까지', { max: max }) : undefined} onClick={() => setDlg({ kind: 'add' })}>
            
            {tr('규칙 추가')}
          </button>
        }
      >
        {fw.rules.length >= max && <div className="bn err">{tr('이 노드의 규칙이')} {max}{tr('개라 더 넣을 수 없습니다.')}</div>}
        <div style={{ overflowX: 'auto' }}>
          <table className="tbl">
            <thead>
              <tr>
                <th>{tr('동작')}</th>
                <th>{tr('프로토콜')}</th>
                <th>{tr('포트')}</th>
                <th>{tr('출처')}</th>
                <th>{tr('메모')}</th>
                <th aria-label={tr('작업')} />
              </tr>
            </thead>
            <tbody>
              {sortRules(fw.rules).map((r) => (
                <tr key={r.id}>
                  <td>{r.action === 'deny' ? <Badge tone="er">{tr('막기')}</Badge> : <Badge tone="ok">{tr('허용')}</Badge>}</td>
                  <td>{PROTO_TEXT[r.proto]}</td>
                  <td className="mono">
                    {r.ports ?? '—'}
                    {presetTag(r) && (
                      <>
                        {' '}
                        <Badge tone="tag">{presetTag(r)}</Badge>
                      </>
                    )}
                  </td>
                  <td className="wrap">{r.from.length ? <span className="mono" style={{ whiteSpace: 'pre-line' }}>{r.from.join('\n')}</span> : <span className="muted">{tr('모든 곳')}</span>}</td>
                  <td className="wrap">{r.comment || '—'}</td>
                  <td>
                    <span className="row" style={{ gap: 6, justifyContent: 'flex-end', flexWrap: 'nowrap' }}>
                      <button type="button" className="btn sm" onClick={() => setDlg({ kind: 'edit', rule: r })}>
                        
                        {tr('수정')}
                      </button>
                      <button type="button" className="btn sm danger" onClick={() => setDlg({ kind: 'delete', rule: r })}>
                        
                        {tr('지우기')}
                      </button>
                    </span>
                  </td>
                </tr>
              ))}
              {!fw.rules.length && (
                <tr>
                  <td colSpan={6} className="muted">
                    
                    {tr('아직 규칙이 없습니다. 잠금 규칙에 맞지 않는 연결은 기본 정책을 따릅니다.')}
                  </td>
                </tr>
              )}
            </tbody>
          </table>
        </div>
        <span className="small muted">{tr('막기 규칙을 허용 규칙보다 먼저 판정하므로 순서는 없습니다. 출처를 비우면 모든 곳입니다. IPv4와 IPv6 주소를 섞어 쓸 수 있습니다.')}</span>
      </Card>
      <div className="grid-2">
        <Card title={tr('노드에 원래 있던 규칙')} actions={<Badge tone="un">{tr('nft 표현식(읽기만)')}</Badge>}>
          <pre className="code dark" aria-label={tr('노드에 원래 있던 규칙(nft 표현식)')}>
            {operatorLines(fw)}
          </pre>
          {fw.operatorTruncated && <span className="small wa-text">{tr('줄이 많아 400줄까지만 보입니다.')}</span>}
          <span className="small muted">{tr('노드에서 직접 넣은 들어오는 연결 규칙을 nft 표현식으로 보여 줍니다(iptables 문법이 아닙니다). 여기서 바꾸지 않습니다. 여기 규칙에 맞지 않는 연결은 이 규칙으로 판정합니다. 기본 정책을 ‘막기’로 바꾸면 쓰이지 않습니다.')}</span>
        </Card>
        <FirewallLog node={node} reload={logKey} />
      </div>
      {(dlg?.kind === 'add' || dlg?.kind === 'edit') && <RuleDialog node={node} fw={fw} rule={dlg.kind === 'edit' ? dlg.rule : undefined} onClose={() => setDlg(undefined)} onChanged={onChanged} />}
      {dlg?.kind === 'delete' && <DeleteDialog node={node} fw={fw} rule={dlg.rule} onClose={() => setDlg(undefined)} onChanged={onChanged} />}
      {dlg?.kind === 'drop' && <DropDialog node={node} fw={fw} onClose={() => setDlg(undefined)} onChanged={onChanged} />}
    </>
  );
}

/** 막기 먼저(판정 순서), 그다음 ID 순 */
const sortRules = (rules: DFirewallRule[]) => [...rules].sort((a, b) => (a.action === b.action ? Number((a.id ?? 'r0').slice(1)) - Number((b.id ?? 'r0').slice(1)) : a.action === 'deny' ? -1 : 1));

/** 운영자 규칙 상자: nft 표현식 그대로, 체인 머리줄은 흐리게 */
function operatorLines(fw: DFirewall) {
  const lines = fw.operator ?? [];
  if (!lines.length) return [<span key="none">{tr('(규칙 없음)')}{'\n'}</span>];
  return lines.map((l, i) => (
    <span key={i} className={l.startsWith(' ') ? undefined : 'muted'}>
      {l}
      {'\n'}
    </span>
  ));
}

function FirewallLog({ node, reload }: { node: string; reload: number }) {
  const first = usePoll((s) => nodeFirewallLog(node, undefined, s), [node, reload], 0);
  const [older, setOlder] = useState<DFirewallChange[]>([]);
  const [more, setMore] = useState<boolean>();
  const [busy, setBusy] = useState(false);
  const names = useUserNames();
  useEffect(() => {
    setOlder([]);
    setMore(undefined);
  }, [first.data]);
  const rows = [...(first.data?.log ?? []), ...older];
  const hasMore = more ?? first.data?.more ?? false;
  const loadMore = async () => {
    const last = rows[rows.length - 1];
    if (!last) return;
    setBusy(true);
    try {
      const r = await nodeFirewallLog(node, last.to);
      const seen = new Set(rows.map((x) => x.operation));
      setOlder((o) => [...o, ...(r.log ?? []).filter((x) => !seen.has(x.operation))]);
      setMore(!!r.more);
    } finally {
      setBusy(false);
    }
  };
  return (
    <Card title={tr('변경 기록')} actions={<span className="small muted">{tr('50건씩 · 더 보기')}</span>}>
      <Load q={first} what={tr('변경 기록을 읽지 못했습니다')}>
        {() => (
          <>
            <table className="tbl">
              <thead>
                <tr>
                  <th>{tr('시각')}</th>
                  <th>{tr('사용자')}</th>
                  <th>{tr('변경')}</th>
                  <th>revision</th>
                </tr>
              </thead>
              <tbody>
                {rows.map((c) => (
                  <tr key={c.operation}>
                    <td style={{ whiteSpace: 'nowrap' }}>{dayTime(new Date(c.at * 1000).toISOString())}</td>
                    <td>{names(c.user)}</td>
                    <td className="wrap">{deltaText(c.delta, c.added)}</td>
                    <td style={{ whiteSpace: 'nowrap' }}>
                      {c.from} → {c.to}
                    </td>
                  </tr>
                ))}
                {!rows.length && (
                  <tr>
                    <td colSpan={4} className="muted">
                      
                      {tr('아직 바꾼 기록이 없습니다.')}
                    </td>
                  </tr>
                )}
              </tbody>
            </table>
            {hasMore && (
              <div className="row" style={{ justifyContent: 'center' }}>
                <button type="button" className="btn sm" disabled={busy} onClick={() => void loadMore()}>
                  {busy ? tr('읽는 중…') : tr('더 보기')}
                </button>
              </div>
            )}
          </>
        )}
      </Load>
      <span className="small muted">{tr('기록은 클러스터에 남고, 규칙 자체는 이 노드에만 있습니다. 기록으로 규칙을 되살리지는 않습니다.')}</span>
    </Card>
  );
}

const blank = (): DFirewallRule => ({ action: 'allow', proto: 'tcp', ports: '', from: [], comment: '' });
/** 보낼 모양: 빈 칸은 뺀다 */
const tidy = (r: DFirewallRule): DFirewallRule => ({ ...(r.id ? { id: r.id } : {}), action: r.action, proto: r.proto, ...(needsPorts(r.proto) && r.ports ? { ports: r.ports.trim() } : {}), from: r.from, ...(r.comment?.trim() ? { comment: r.comment.trim() } : {}) });
const same = (a: DFirewallRule, b: DFirewallRule) => ruleKey(a) === ruleKey(b) && (a.comment ?? '') === (b.comment ?? '');

function RuleDialog({ node, fw, rule, onClose, onChanged }: { node: string; fw: DFirewall; rule?: DFirewallRule; onClose: () => void; onChanged: () => void }) {
  const named = useNodeAddrs();
  const [r, setR] = useState<DFirewallRule>(() => (rule ? { ...rule, ports: rule.ports ?? '', comment: rule.comment ?? '', from: [...rule.from] } : blank()));
  const [typed, setTyped] = useState('');
  const [band, setBand] = useState<Extract<Outcome, { kind: 'band' }>>();
  const ch = useFirewallChange(node, onChanged);
  // 프리셋: 한 줄짜리는 칸을 채우고, 여러 줄(웹 = 3개)은 규칙 여러 개를 한 번에 더한다
  const [preset, setPreset] = useState<FwPreset>();
  // 잠금 프리셋 SFCP의 포트는 이 노드의 실제 값(없으면 숫자 없이)
  const sfcpOpen = lockedRows(fw.locked ?? []).find((l) => l.name === 'sfcp')?.open ?? '';
  const [batch, setBatch] = useState<{ x: FwPresetRule; on: boolean }[]>([]);
  const multi = !rule && batch.length > 1;
  const choosePreset = (p: FwPreset) => {
    if (preset?.id === p.id) return (setPreset(undefined), setBatch([]));
    setPreset(p);
    const comment = nextMemo(r.comment, preset, p);
    if (p.rules.length === 1) {
      setBatch([]);
      // 노드 방화벽은 required를 받지 않는다(web-api 66): 필수는 빼고 넣는다
      const n = applyPresetRule(r, p.rules[0], false);
      setR({ ...n, comment });
    } else {
      setBatch(p.rules.map((x) => ({ x, on: true })));
      setR({ ...r, comment });
    }
  };
  const mine = useMyPresets();
  // 점선 ‘＋ 내 프리셋’: 지금 칸(여러 줄이면 고른 줄들)으로 내 프리셋 만들기 창을 이 창 자리에 연다
  const [saving, setSaving] = useState(false);
  const one = (x: FwPresetRule) => tidy(applyPresetRule(r, x, false));
  const exists = (x: FwPresetRule) => fw.rules.some((y) => ruleKey(y) === ruleKey(one(x)));
  const out = tidy(r);
  const outs = multi ? batch.filter((b) => b.on && !exists(b.x)).map((b) => one(b.x)) : [out];
  const errs = multi ? Object.assign({}, ...outs.map((o) => ruleErrors(o))) as ReturnType<typeof ruleErrors> : ruleErrors(out);
  const dup = multi ? undefined : fw.rules.find((x) => x.id !== rule?.id && ruleKey(x) === ruleKey(out));
  const full = !rule && fw.rules.length + outs.length > (fw.maxRules ?? 256);
  const unchanged = !!rule && same(tidy({ ...rule, ports: rule.ports ?? '' }), out);
  const apply = async () => {
    setBand(undefined);
    const o = await ch.send(fw.revision, rule ? { update: [out] } : { add: outs });
    if (o.kind === 'done') onClose();
    else if (o.kind === 'band') setBand(o);
  };
  const portsOff = !needsPorts(r.proto);
  if (saving && mine.data) {
    const init = (multi ? batch.filter((b) => b.on).map((b) => one(b.x)) : [out]).filter((x) => !Object.keys(ruleErrors(x)).length).map(({ id: _id, ...x }) => x);
    return <PresetDialog list={mine.data} init={init} onClose={() => setSaving(false)} onDone={mine.reload} />;
  }
  return (
    <Dialog
      title={rule ? tr('{id} 수정', { id: rule.id }) : tr('규칙 추가 · {node}', { node: nodeName(node) })}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose}>
            
            {tr('취소')}
          </button>
          <button type="button" className="btn primary" disabled={ch.busy || unchanged || !!dup || full || (multi && !outs.length) || Object.keys(errs).length > 0 || !!typed.trim()} title={typed.trim() ? tr('적은 출처를 먼저 더하거나 지우세요') : undefined} onClick={() => void apply()}>
            {ch.busy ? tr('적용하는 중…') : multi ? tr('규칙 {n}개 더하기', { n: outs.length }) : tr('적용')}
          </button>
        </>
      }
    >
      {rule ? (
        <div className="row" style={{ gap: 10 }}>
          <Field label={tr('동작')}>
            <select value={r.action} onChange={(e) => setR({ ...r, action: e.target.value as DFirewallRule['action'] })}>
              <option value="allow">{ACTION_TEXT.allow}</option>
              <option value="deny">{ACTION_TEXT.deny}</option>
            </select>
          </Field>
          <ProtoField r={r} setR={setR} />
        </div>
      ) : (
        <>
          <Field label={tr('동작')} group>
            <span className="col" style={{ gap: 6 }} role="radiogroup" aria-label={tr('동작')}>
              <label className="row" style={{ gap: 8, cursor: 'pointer' }}>
                <input type="radio" name="fw-action" checked={r.action === 'allow'} onChange={() => setR({ ...r, action: 'allow' })} />
                
                {tr('허용')}
              </label>
              <label className="row" style={{ gap: 8, cursor: 'pointer', alignItems: 'flex-start' }}>
                <input type="radio" name="fw-action" checked={r.action === 'deny'} onChange={() => setR({ ...r, action: 'deny' })} style={{ marginTop: 3 }} />
                <span>
                  
                  {tr('막기')}
                  <span className="small muted" style={{ display: 'block' }}>
                    
                    {tr('허용보다 먼저 판정합니다')}
                  </span>
                </span>
              </label>
            </span>
          </Field>
        </>
      )}
      {!multi && <div className="row" style={{ gap: 10, alignItems: 'flex-start' }}>
        {!rule && <ProtoField r={r} setR={setR} />}
        <Field label={tr('포트')} hint={tr('하나 또는 범위 (30000-30100). icmp·모두는 비움')} error={!portsOff && r.ports ? errs.ports : undefined}>
          <input className="mono" value={portsOff ? '' : (r.ports ?? '')} disabled={portsOff} placeholder={portsOff ? '' : '443'} onChange={(e) => setR({ ...r, ports: e.target.value.trim() })} />
        </Field>
      </div>}
      <Field label={tr('출처')} hint={tr('IP·CIDR 여러 개. 비우면 모든 곳. Enter·쉼표로 더하기, 붙여 넣으면 여러 개')} error={r.from.length ? errs.from : undefined} group>
        <AddrList
          value={r.from}
          onChange={(from) => setR({ ...r, from })}
          onTyping={setTyped}
          none={tr('모든 곳 (비우면 제한 없음)')}
          ariaLabel={tr('출처')}
          max={MAX_SOURCES}
          named={named}
          checks={sourceChecks}
          where={tr('방화벽 규칙 › 출처 · 여러 개')}
        />
      </Field>
      {!rule && r.action === 'allow' && !r.from.length && outs.length > 0 && <div className="note wa small">{tr('공개 인터넷 전체(모든 곳)에 포트 {n}개를 엽니다. 필요한 곳만 출처로 고르는 것을 권합니다.', { n: outs.length })}</div>}
      <Field label={tr('메모')} hint={tr('{MAX_COMMENT}자까지', { MAX_COMMENT: MAX_COMMENT })} error={errs.comment}>
        <input value={r.comment ?? ''} maxLength={MAX_COMMENT + 10} onChange={(e) => setR({ ...r, comment: e.target.value })} />
      </Field>
      {multi && preset && <PresetBatch name={preset.name} action={r.action} batch={batch} setBatch={setBatch} exists={exists} count={outs.length} />}
      {!rule && <PresetChips preset={preset} onPick={choosePreset} sfcpOpen={sfcpOpen} mine={mine.list} onNew={mine.data ? () => setSaving(true) : undefined} />}
      {dup && (
        <div className="bn warn">
          
          {tr('이미 같은 규칙이 있습니다:')} {dup.id} {ruleText(dup)}
        </div>
      )}
      {full && <div className="bn err">{tr('이 노드의 규칙이')} {fw.maxRules ?? 256}{tr('개라 더 넣을 수 없습니다.')}</div>}
      {band && <div className={`bn ${band.tone}`}>{band.text}</div>}
      <span className="small muted">{tr('저장하면 이 노드에 바로 적용합니다. 노드가 연결되어 있지 않으면 실패하고, 나중에 적용되도록 쌓아 두지 않습니다.')}</span>
    </Dialog>
  );
}

export function ProtoField({ r, setR }: { r: DFirewallRule; setR: (r: DFirewallRule) => void }) {
  return (
    <Field label={tr('프로토콜')} hint={tr('tcp · udp · icmp · 모두')}>
      <select value={r.proto} onChange={(e) => setR({ ...r, proto: e.target.value as DFirewallRule['proto'] })}>
        <option value="tcp">tcp</option>
        <option value="udp">udp</option>
        <option value="icmp">icmp</option>
        <option value="any">{tr('모두')}</option>
      </select>
    </Field>
  );
}

function DeleteDialog({ node, fw, rule, onClose, onChanged }: { node: string; fw: DFirewall; rule: DFirewallRule; onClose: () => void; onChanged: () => void }) {
  const ch = useFirewallChange(node, onChanged);
  const [band, setBand] = useState<Extract<Outcome, { kind: 'band' }>>();
  return (
    <Dialog
      title={tr('{id} 규칙을 지울까요?', { id: rule.id })}
      width={420}
      danger
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose}>
            
            {tr('취소')}
          </button>
          <button type="button"
            className="btn danger"
            disabled={ch.busy}
            onClick={() =>
              void ch.send(fw.revision, { delete: [rule.id ?? ''] }).then((o) => {
                if (o.kind === 'done') onClose();
                else if (o.kind === 'band') setBand(o);
              })
            }
          >
            {ch.busy ? tr('지우는 중…') : tr('지우기')}
          </button>
        </>
      }
    >
      <span>
        {ruleText(rule)}
        {rule.comment ? ` (${rule.comment})` : ''}
      </span>
      <span className="small muted">{tr('지우면 이 연결은 다음 규칙과 기본 정책을 따릅니다.')}</span>
      {band && <div className={`bn ${band.tone}`}>{band.text}</div>}
    </Dialog>
  );
}

/** 허용 규칙이 하나도 없을 때 '막기'로 바꾸기: 한 번 더 묻는다 */
function DropDialog({ node, fw, onClose, onChanged }: { node: string; fw: DFirewall; onClose: () => void; onChanged: () => void }) {
  const ch = useFirewallChange(node, onChanged);
  const [band, setBand] = useState<Extract<Outcome, { kind: 'band' }>>();
  const open = lockedRows(fw.locked)
    .filter((l) => ['sfcp', 'keep-open', 'ingress'].includes(l.name) && l.open)
    .map((l) => (l.name === 'sfcp' ? 'SFCP' : l.name === 'keep-open' ? `${l.open}(keep_open)` : tr('인그레스 입구({open})', { open: l.open })));
  return (
    <Dialog
      title={tr('기본 정책을 ‘막기’로 바꿀까요?')}
      width={420}
      danger
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose}>
            
            {tr('취소')}
          </button>
          <button type="button"
            className="btn danger"
            disabled={ch.busy}
            onClick={() =>
              void ch.send(fw.revision, { policy: 'drop' }).then((o) => {
                if (o.kind === 'done') onClose();
                else if (o.kind === 'band') setBand(o);
              })
            }
          >
            {ch.busy ? tr('바꾸는 중…') : tr('막기로 바꾸기')}
          </button>
        </>
      }
    >
      <div className="bn warn">{tr('잠금 규칙 말고 허용 규칙이 없습니다. 바꾸면')} {open.length ? open.join(', ') : tr('잠금 규칙')}{tr('만 열리고 나머지는 모두 막힙니다.')}</div>
      <span className="small muted">{tr('노드에 원래 있던 규칙은 남지만 쓰이지 않습니다.')}</span>
      {band && <div className={`bn ${band.tone}`}>{band.text}</div>}
    </Dialog>
  );
}
