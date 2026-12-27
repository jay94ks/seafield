// SPDX-License-Identifier: Apache-2.0

// 클러스터 › 정책 (캔버스 v2 ClusterPolicyEgress · ClusterPolicyUpstreams · ClusterPolicyFirewall · ClusterFirewallIx).
// 탭: 바깥 연결 · 외부 이름 확인 · 방화벽 기본값. 바깥 연결·외부 이름 확인은 망 화면(NetFrame)이 클러스터 범위에서 이 틀을 쓴다.
// 방화벽 기본값(UI-C3): GET/POST /firewall (cluster-firewall · set-cluster-firewall, 시스템 관리자). 변경은 읽은 revision + delta만
// 보내는 서명된 관리 변경이다. 노드별 적용 상태는 각 노드의 GET /nodes/{node}/firewall(cluster.revision)로 본다.
// 규칙 프리셋(캔버스 FirewallPresets ①②④): 추가 창 맨 위 프리셋 줄, 규칙 표의 이름표, 맨 아래 프리셋 관리 카드.
import { useState, type ReactNode } from 'react';
import { Link } from 'react-router-dom';
import type { DClusterFirewall, DFirewallRule } from '../api/dto';
import { CLUSTER_FIREWALL_PATH, clusterFirewall, nodeFirewall, nodesOverview } from '../api/endpoints';
import { AddrList } from '../components/AddressPicker';
import { Dialog } from '../components/Dialog';
import { MutationError, OpPanel, sendOp, useMutation } from '../components/OpPanel';
import { Refresh } from '../components/Refresh';
import { Load } from '../components/states';
import { Tabs } from '../components/Tabs';
import { SettingsTabs } from './AiSettings';
import { useToast } from '../components/Toast';
import { Badge, Card, Field, HelpBox, PageHeader } from '../components/ui';
import { useToV2 } from '../layout/Scope';
import { FW_PRESETS, presetFromMine, MAX_COMMENT, MAX_SOURCES, PROTO_TEXT, needsPorts, presetRulesText, presetTag, presetUses, ruleErrors, ruleKey, ruleText, type FwPreset, type FwPresetRule } from '../lib/firewallRules';
import { useNodeAddrs } from '../lib/pickSources';
import { usePoll } from '../lib/usePoll';
import { firewallRowsLive, type FirewallRow } from '../lib/firewallRows';
import { ProtoField, lockedRows, sourceChecks } from './NodeFirewall';
import { applyPresetRule, nextMemo, PresetBatch, PresetChips, useMyPresets } from '../components/FwPresets';
import { PresetDialog } from '../components/FwPresetEdit';
import type { MyPreset } from '../api/firewallPresets';
import { tr } from '../i18n';
import { NodeName, nodeName } from '../lib/nodeNames';
import { bookLive, BOOK } from '../lib/liveTopics';

/** 정책 탭 (캔버스 Map: 바깥 연결 · 외부 이름 확인 · 방화벽 기본값) */
export function PolicyTabs() {
  return (
    <>
      <SettingsTabs />
      <Tabs
        sub
        label={tr('정책 탭')}
        items={[
          { to: '/c/settings/policy', label: tr('바깥 연결') },
          { to: '/c/settings/policy/upstreams', label: tr('외부 이름 확인') },
          { to: '/c/settings/policy/firewall', label: tr('방화벽 기본값') },
        ]}
      />
    </>
  );
}

// ── 방화벽 기본값 (UI-C3) ──

type NodeRow = FirewallRow;
const readFirewallRow = (id: string, s: AbortSignal): Promise<NodeRow> => nodeFirewall(id, s).then((r) => ({ id, fw: r.firewall }), () => ({ id, error: true }));
async function readFirewallRows(s: AbortSignal): Promise<NodeRow[]> {
  const o = await nodesOverview(s);
  return Promise.all(o.nodes.filter((n) => !n.retired).map((n) => readFirewallRow(n.id, s)));
}
type Dlg = { kind: 'add' } | { kind: 'edit'; rule: DFirewallRule } | { kind: 'delete'; rule: DFirewallRule } | { kind: 'policy' };
const POLICY_TEXT: Record<'return' | 'drop', string> = { return: tr('원래 규칙으로 넘김'), drop: tr('막기') };

export function ClusterFirewallPage() {
  const q = usePoll((s) => clusterFirewall(s), [], 0, bookLive(BOOK.firewall));
  const nq = usePoll(readFirewallRows, [], 0, firewallRowsLive(readFirewallRows, readFirewallRow));
  const [dlg, setDlg] = useState<Dlg>();
  const reload = () => void Promise.all([q.refresh(), nq.refresh()]);
  const full = !!q.data && q.data.rules.length >= (q.data.maxRules ?? 256);
  return (
    <>
      <PageHeader
        title={tr('정책')}
        ids="UI-C3"
        actions={
          <>
            <Refresh q={q} />
            <button type="button" className="btn primary" disabled={!q.data || full} title={full ? tr('규칙은 {max}개까지', { max: q.data?.maxRules ?? 256 }) : undefined} onClick={() => setDlg({ kind: 'add' })}>
              {tr('규칙 추가')}
            </button>
          </>
        }
      />
      <PolicyTabs />
      <HelpBox terms={tr('클러스터 방화벽 (cluster firewall) · 필수 규칙 (required) · 일반 규칙 · 기본 정책 (policy) · 클러스터 값 따름 (inherit)')}>
        <b>{tr('이 화면은')}</b> {tr('방화벽 제어를 켠 모든 노드에 바탕으로 깔리는 클러스터 기본값입니다. 노드마다 그 위에 규칙을 더하거나 기본 정책을 다르게 할 수 있습니다. 단,')} <b>{tr('필수 규칙')}</b>
        {tr('은 노드 설정으로 덮을 수 없습니다. 운영자 접속(SSH)처럼 꼭 열려 있어야 하는 것을 여기에 둡니다.')}
      </HelpBox>
      <Load q={q} what={tr('클러스터 방화벽을 불러오지 못했습니다')}>
        {(fw) => (
          <>
            <OrderCard />
            <div className="grid-2">
              <PolicyCard fw={fw} nodes={nq.data} onChange={() => setDlg({ kind: 'policy' })} />
              <NodesCard fw={fw} q={nq} />
            </div>
            <RulesCard
              title={tr('필수 규칙')}
              badge={<Badge tone="wa">{tr('🔒 필수')}</Badge>}
              sub={tr('② 노드 규칙보다 먼저 · 노드에서 덮거나 끌 수 없음')}
              rules={fw.rules.filter((r) => r.required)}
              empty={tr('필수 규칙이 없습니다.')}
              foot={tr('노드의 막기 규칙이 여기 허용과 겹치면 그 부분은 필수 규칙이 이깁니다. 노드 화면에 ‘필수 규칙에 가려짐’으로 보입니다.')}
              onEdit={(rule) => setDlg({ kind: 'edit', rule })}
              onDelete={(rule) => setDlg({ kind: 'delete', rule })}
            />
            <RulesCard
              title={tr('일반 규칙')}
              sub={tr('④ 노드 규칙 다음 · 노드 규칙이 이김')}
              rules={fw.rules.filter((r) => !r.required)}
              empty={tr('일반 규칙이 없습니다.')}
              onEdit={(rule) => setDlg({ kind: 'edit', rule })}
              onDelete={(rule) => setDlg({ kind: 'delete', rule })}
            />
            <PresetsCard fw={fw} nodes={nq.data} />
            {dlg?.kind === 'add' && <RuleDialog fw={fw} onClose={() => setDlg(undefined)} onDone={reload} />}
            {dlg?.kind === 'edit' && <RuleDialog fw={fw} rule={dlg.rule} onClose={() => setDlg(undefined)} onDone={reload} />}
            {dlg?.kind === 'delete' && <DeleteDialog fw={fw} rule={dlg.rule} nodes={nq.data} onClose={() => setDlg(undefined)} onDone={reload} />}
            {dlg?.kind === 'policy' && <PolicyDialog fw={fw} nodes={nq.data} onClose={() => setDlg(undefined)} onDone={reload} />}
          </>
        )}
      </Load>
    </>
  );
}

function OrderCard() {
  const steps = [tr('① 잠금 (자동)'), tr('② 클러스터 필수'), tr('③ 노드 규칙'), tr('④ 클러스터 일반'), tr('⑤ 기본 정책')];
  return (
    <Card title={tr('판정 순서')} actions={<span className="small muted">{tr('먼저 맞는 규칙이 결정 · 같은 단계 안에서는 막기가 먼저')}</span>}>
      <div className="row wrap" style={{ gap: 8, alignItems: 'center' }}>
        {steps.map((s, i) => (
          <span key={s} className="row" style={{ gap: 8 }}>
            {i > 0 && <span className="muted">→</span>}
            <Badge tone={i === 1 ? 'wa' : 'tag'}>{s}</Badge>
          </span>
        ))}
      </div>
      <span className="small muted">{tr('SFCP(udp/7443)와 각 노드 node.yaml의 keep_open은 ① 잠금 규칙이라 여기서도 노드에서도 지울 수 없습니다. keep_open은 출처를 정할 수 있습니다(예: tcp/22 ← 192.168.1.0/24).')}</span>
    </Card>
  );
}

/** 클러스터 값을 따르는 노드 (제어 켜짐 · policy inherit) */
const following = (nodes?: NodeRow[]) => (nodes ?? []).filter((n) => n.fw?.managed && n.fw.policy === 'inherit').map((n) => n.id);

function PolicyCard({ fw, nodes, onChange }: { fw: DClusterFirewall; nodes?: NodeRow[]; onChange: () => void }) {
  const fol = following(nodes);
  const managed = (nodes ?? []).filter((n) => n.fw?.managed).length;
  return (
    <Card title={tr('기본 정책')} actions={<button type="button" className="btn sm" onClick={onChange}>{tr('정책 바꾸기…')}</button>}>
      <div className="col" style={{ gap: 8 }}>
        {(['return', 'drop'] as const).map((p) => (
          <div key={p} className="row" style={{ gap: 8, alignItems: 'baseline' }}>
            <span aria-hidden>{fw.policy === p ? '●' : '○'}</span>
            <span>
              <b>{POLICY_TEXT[p]}</b>
              {fw.policy === p && <> {' '}<Badge tone="pr">{tr('지금')}</Badge></>}
              <span className="small muted" style={{ display: 'block' }}>
                {p === 'return' ? tr('노드에 원래 있던 규칙으로 넘깁니다. 켜도 달라지는 것이 없는 기본값입니다.') : tr('어느 규칙에도 맞지 않으면 막습니다.')}
              </span>
            </span>
          </div>
        ))}
      </div>
      <span className="small muted">
        {nodes ? tr('‘클러스터 값 따름’인 노드에 적용됩니다. 지금 제어를 켠 {n}대 중 {m}대{names}.', { n: managed, m: fol.length, names: fol.length ? `(${fol.map(nodeName).join(', ')})` : '' }) : tr('‘클러스터 값 따름’인 노드에 적용됩니다.')}
      </span>
    </Card>
  );
}

function NodesCard({ fw, q }: { fw: DClusterFirewall; q: Parameters<typeof Refresh>[0]['q'] & { data?: NodeRow[] } }) {
  const v2 = useToV2();
  return (
    <Card title={tr('적용 노드')} actions={<span className="small muted">{tr('node.yaml에서 제어를 켠 노드만')}</span>}>
      <Load q={q} what={tr('노드 목록을 불러오지 못했습니다')}>
        {(rows) => (
          <div style={{ overflowX: 'auto' }}>
            <table className="tbl">
              <thead>
                <tr>
                  <th>{tr('노드')}</th>
                  <th>{tr('제어')}</th>
                  <th>{tr('기본 정책')}</th>
                  <th>{tr('노드 규칙')}</th>
                  <th>{tr('적용')}</th>
                </tr>
              </thead>
              <tbody>
                {rows.map((n) => {
                  const f = n.fw;
                  const on = !!f?.managed;
                  return (
                    <tr key={n.id}>
                      <td>
                        <Link to={v2(`/c/nodes/${encodeURIComponent(n.id)}/firewall`)}><NodeName id={n.id} /></Link>
                      </td>
                      <td>{n.error ? <Badge tone="un">{tr('연결 안 됨')}</Badge> : on ? <Badge tone="ok">{tr('켜짐')}</Badge> : <Badge tone="un">{tr('꺼짐')}</Badge>}</td>
                      <td className="wrap">{!on ? '—' : f!.policy === 'inherit' ? tr('클러스터 값 따름') : tr('이 노드만 다르게 · {p}', { p: POLICY_TEXT[f!.policy ?? 'return'] })}</td>
                      <td>{on ? tr('{n}개', { n: f!.rules.length }) : '—'}</td>
                      <td className="wrap">
                        {n.error ? tr('지금 값을 모름') : !on ? tr('적용 안 함') : !f!.cluster ? tr('모름') : f!.cluster.revision === fw.revision ? <Badge tone="ok">{tr('rev {r} 적용됨', { r: f!.cluster.revision })}</Badge> : <Badge tone="wa">{tr('rev {r} · 아직 rev {now} 아님', { r: f!.cluster.revision, now: fw.revision })}</Badge>}
                        {on && !f!.applied && <> {' '}<Badge tone="er">{tr('적용 실패')}</Badge></>}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </Load>
      <span className="small muted">{tr('연결 안 된 노드는 다시 연결되면 지금 값을 받습니다. 제어가 꺼진 노드는 켜질 때 받습니다.')}</span>
    </Card>
  );
}

function RulesCard({ title, badge, sub, rules, empty, foot, onEdit, onDelete }: { title: string; badge?: ReactNode; sub: string; rules: DFirewallRule[]; empty: string; foot?: string; onEdit: (r: DFirewallRule) => void; onDelete: (r: DFirewallRule) => void }) {
  return (
    <Card
      title={title}
      actions={
        <span className="row small muted" style={{ gap: 8 }}>
          {badge}
          {sub}
        </span>
      }
    >
      {rules.length === 0 ? (
        <span className="muted">{empty}</span>
      ) : (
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
              {rules.map((r) => (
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
                      <button type="button" className="btn sm" onClick={() => onEdit(r)}>
                        {tr('수정')}
                      </button>
                      <button type="button" className="btn sm danger" onClick={() => onDelete(r)}>
                        {tr('지우기')}
                      </button>
                    </span>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {foot && <span className="small muted">{foot}</span>}
    </Card>
  );
}

/** 보낼 모양: 빈 칸은 뺀다 */
const tidy = (r: DFirewallRule): DFirewallRule => ({
  ...(r.id ? { id: r.id } : {}),
  action: r.action,
  proto: r.proto,
  ...(needsPorts(r.proto) && r.ports ? { ports: r.ports.trim() } : {}),
  from: r.from,
  ...(r.comment?.trim() ? { comment: r.comment.trim() } : {}),
  ...(r.required ? { required: true } : {}),
});

/** 보내고 결과(op)를 창 안에 보이는 공통 꼬리. 적용되면 닫고 다시 읽는다 */
function useSend(onDone: () => void, onClose: () => void, okText: string) {
  const m = useMutation();
  const toast = useToast();
  const send = async (body: Record<string, unknown>) => {
    const o = await sendOp(m, CLUSTER_FIREWALL_PATH, body);
    if (o?.state === 'applied') {
      toast(okText);
      onDone();
      onClose();
    }
  };
  return { m, send };
}

function RuleDialog({ fw, rule, onClose, onDone }: { fw: DClusterFirewall; rule?: DFirewallRule; onClose: () => void; onDone: () => void }) {
  const named = useNodeAddrs();
  const [r, setR] = useState<DFirewallRule>(() => (rule ? { ...rule, ports: rule.ports ?? '', comment: rule.comment ?? '', from: [...rule.from] } : { action: 'allow', proto: 'tcp', ports: '', from: [], comment: '', required: false }));
  const [typed, setTyped] = useState('');
  const { m, send } = useSend(onDone, onClose, rule ? tr('{id} 규칙을 바꿨습니다', { id: rule.id ?? '' }) : tr('클러스터 규칙을 더했습니다'));
  // 프리셋(노드 규칙 추가 창과 같은 줄): 한 줄짜리는 칸을 채우고, 여러 줄(웹 = 3개)은 규칙 여러 개를 한 번에 더한다
  const [preset, setPreset] = useState<FwPreset>();
  const [batch, setBatch] = useState<{ x: FwPresetRule; on: boolean }[]>([]);
  const multi = !rule && batch.length > 1;
  const choosePreset = (p: FwPreset) => {
    if (preset?.id === p.id) return (setPreset(undefined), setBatch([]));
    setPreset(p);
    const comment = nextMemo(r.comment, preset, p);
    if (p.rules.length === 1) {
      setBatch([]);
      const n = applyPresetRule(r, p.rules[0], true);
      setR({ ...n, comment });
    } else {
      setBatch(p.rules.map((x) => ({ x, on: true })));
      setR({ ...r, comment });
    }
  };
  const mine = useMyPresets();
  // 점선 ‘＋ 내 프리셋’: 지금 칸(여러 줄이면 고른 줄들)으로 내 프리셋 만들기 창을 이 창 자리에 연다
  const [saving, setSaving] = useState(false);
  const one = (x: FwPresetRule) => tidy(applyPresetRule(r, x, true));
  const exists = (x: FwPresetRule) => fw.rules.some((y) => ruleKey(y) === ruleKey(one(x)));
  const out = tidy(r);
  const outs = multi ? batch.filter((b) => b.on && !exists(b.x)).map((b) => one(b.x)) : [out];
  const errs = multi ? (Object.assign({}, ...outs.map((o) => ruleErrors(o))) as ReturnType<typeof ruleErrors>) : ruleErrors(out);
  const dup = multi ? undefined : fw.rules.find((x) => x.id !== rule?.id && ruleKey(x) === ruleKey(out));
  const full = !rule && fw.rules.length + outs.length > (fw.maxRules ?? 256);
  const unchanged = !!rule && JSON.stringify(tidy({ ...rule, ports: rule.ports ?? '' })) === JSON.stringify(out);
  const portsOff = !needsPorts(r.proto);
  if (saving && mine.data) {
    const init = (multi ? batch.filter((b) => b.on).map((b) => one(b.x)) : [out]).filter((x) => !Object.keys(ruleErrors(x)).length).map(({ id: _id, ...x }) => x);
    return <PresetDialog list={mine.data} init={init} onClose={() => setSaving(false)} onDone={mine.reload} />;
  }
  return (
    <Dialog
      title={rule ? tr('{id} 수정 (방화벽 기본값)', { id: rule.id ?? '' }) : tr('클러스터 규칙 추가')}
      width={560}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose}>
            {tr('취소')}
          </button>
          <button
            type="button"
            className="btn primary"
            disabled={m.busy || unchanged || !!dup || full || (multi && !outs.length) || Object.keys(errs).length > 0 || !!typed.trim()}
            title={typed.trim() ? tr('적은 출처를 먼저 더하거나 지우세요') : full ? tr('규칙은 {max}개까지', { max: fw.maxRules ?? 256 }) : undefined}
            onClick={() => void send({ revision: fw.revision, ...(rule ? { update: [out] } : { add: outs }) })}
          >
            {m.busy ? tr('보내는 중…') : multi ? tr('규칙 {n}개 더하기', { n: outs.length }) : tr('변경 보내기')}
          </button>
        </>
      }
    >
      <Field label={tr('종류')} group>
        <span className="col" style={{ gap: 6 }} role="radiogroup" aria-label={tr('종류')}>
          <label className="row" style={{ gap: 8, cursor: 'pointer', alignItems: 'flex-start' }}>
            <input type="radio" name="cfw-kind" checked={!!r.required} onChange={() => setR({ ...r, required: true })} style={{ marginTop: 3 }} />
            <span>
              {tr('🔒 필수')}
              <span className="small muted" style={{ display: 'block' }}>
                {tr('노드 규칙보다 먼저 · 노드에서 덮을 수 없음. 운영자 접속처럼 꼭 필요한 것만')}
              </span>
            </span>
          </label>
          <label className="row" style={{ gap: 8, cursor: 'pointer', alignItems: 'flex-start' }}>
            <input type="radio" name="cfw-kind" checked={!r.required} onChange={() => setR({ ...r, required: false })} style={{ marginTop: 3 }} />
            <span>
              {tr('일반')}
              <span className="small muted" style={{ display: 'block' }}>
                {tr('노드 규칙 다음 · 노드가 다르게 정할 수 있음')}
              </span>
            </span>
          </label>
        </span>
      </Field>
      <div className="row" style={{ gap: 10, alignItems: 'flex-start' }}>
        <Field label={tr('동작')}>
          <select value={r.action} onChange={(e) => setR({ ...r, action: e.target.value as DFirewallRule['action'] })}>
            <option value="allow">{tr('허용')}</option>
            <option value="deny">{tr('막기')}</option>
          </select>
        </Field>
        {!multi && <ProtoField r={r} setR={setR} />}
        {!multi && (
          <Field label={tr('포트')} hint={tr('하나 또는 범위 (30000-30100). icmp·모두는 비움')} error={!portsOff && r.ports ? errs.ports : undefined}>
            <input className="mono" value={portsOff ? '' : (r.ports ?? '')} disabled={portsOff} placeholder={portsOff ? '' : '22'} onChange={(e) => setR({ ...r, ports: e.target.value.trim() })} />
          </Field>
        )}
      </div>
      <Field label={tr('출처')} hint={tr('IP·CIDR 여러 개. 비우면 모든 곳. Enter·쉼표로 더하기, 붙여 넣으면 여러 개')} error={r.from.length ? errs.from : undefined} group>
        <AddrList value={r.from} onChange={(from) => setR({ ...r, from })} onTyping={setTyped} none={tr('모든 곳 (비우면 제한 없음)')} ariaLabel={tr('출처')} max={MAX_SOURCES} named={named} checks={sourceChecks} where={tr('방화벽 규칙 › 출처 · 여러 개')} />
      </Field>
      <Field label={tr('메모')} hint={tr('{MAX_COMMENT}자까지', { MAX_COMMENT: MAX_COMMENT })} error={errs.comment}>
        <input value={r.comment ?? ''} maxLength={MAX_COMMENT + 10} onChange={(e) => setR({ ...r, comment: e.target.value })} />
      </Field>
      {multi && preset && <PresetBatch name={preset.name} action={r.action} batch={batch} setBatch={setBatch} exists={exists} count={outs.length} />}
      {!rule && <PresetChips preset={preset} onPick={choosePreset} mine={mine.list} onNew={mine.data ? () => setSaving(true) : undefined} />}
      {dup && (
        <div className="bn warn">
          {tr('이미 같은 규칙이 있습니다:')} {dup.id} {ruleText(dup)}
        </div>
      )}
      <span className="small muted">{tr('클러스터 관리 변경이라 서명해서 제출합니다. 방화벽 제어를 켠 노드가 받아 적용하고, 연결 안 된 노드는 다시 연결되면 받습니다.')}</span>
      {m.op && <OpPanel op={m.op} />}
      <MutationError error={m.error} />
    </Dialog>
  );
}

/** 프리셋 관리 카드 (캔버스 FirewallPresets ④). 쓰는 규칙 = 클러스터 규칙 + 방화벽 제어를 켠 노드의 규칙 중 같은 프로토콜·포트 */
function PresetsCard({ fw, nodes }: { fw: DClusterFirewall; nodes?: NodeRow[] }) {
  const rules = [...fw.rules, ...(nodes ?? []).flatMap((n) => (n.fw?.managed ? n.fw.rules : []))];
  const sfcpOpen = (nodes ?? []).map((n) => (n.fw ? lockedRows(n.fw.locked ?? []).find((l) => l.name === 'sfcp')?.open : undefined)).find(Boolean);
  // 내 프리셋(web-api 66): 읽지 못하면 기본 제공만 보이고 만들기는 막는다
  const mine = useMyPresets();
  const [dlg, setDlg] = useState<{ preset?: MyPreset }>();
  const full = !!mine.data && mine.data.presets.length >= mine.data.maxPresets;
  const builtin = FW_PRESETS.filter((p) => !p.locked);
  const locked = FW_PRESETS.filter((p) => p.locked);
  const row = (p: FwPreset, tag: ReactNode, edit?: MyPreset) => (
    <tr key={p.id}>
      <td>
        <b>{p.name}</b> {tag}
      </td>
      <td className="mono">{p.locked ? (sfcpOpen ?? '—') : presetRulesText(p)}</td>
      <td>{p.locked ? tr('잠금') : presetUses(p, rules) || '—'}</td>
      <td>
        {edit ? (
          <button type="button" className="btn sm" onClick={() => setDlg({ preset: edit })}>
            {tr('수정')}
          </button>
        ) : (
          <span className="muted">—</span>
        )}
      </td>
    </tr>
  );
  return (
    <Card title={tr('프리셋')} actions={mine.data && <span className="small muted">{tr('내 프리셋 {n}/{max}', { n: mine.data.presets.length, max: mine.data.maxPresets })}</span>}>
      <div style={{ overflowX: 'auto' }}>
        <table className="tbl">
          <thead>
            <tr>
              <th>{tr('프리셋')}</th>
              <th>{tr('규칙')}</th>
              <th>{tr('쓰는 규칙')}</th>
              <th />
            </tr>
          </thead>
          <tbody>
            {builtin.map((p) => row(p, <Badge tone="un">{tr('기본 제공')}</Badge>))}
            {(mine.data?.presets ?? []).map((m) => row(presetFromMine(m), <Badge tone="pr">{tr('내 프리셋')}</Badge>, m))}
            {locked.map((p) => row(p, <Badge tone="wa">{tr('잠금 · 자동')}</Badge>))}
          </tbody>
        </table>
      </div>
      <div>
        <button
          type="button"
          className="btn"
          disabled={!mine.data || full}
          title={!mine.data ? tr('내 프리셋을 읽지 못했습니다') : full ? tr('내 프리셋은 {max}개까지', { max: mine.data.maxPresets }) : undefined}
          onClick={() => setDlg({})}
        >
          {tr('＋ 내 프리셋 만들기')}
        </button>
      </div>
      <span className="small muted">{tr('프리셋은 칸을 채우는 도구라 규칙에 묶이지 않습니다. 내 프리셋은 이 계정에만 보이고, 출처 · 메모까지 담을 수 있습니다. 노드 › 방화벽 탭의 규칙 추가 창도 같은 프리셋 줄을 씁니다.')}</span>
      {dlg && mine.data && <PresetDialog list={mine.data} preset={dlg.preset} onClose={() => setDlg(undefined)} onDone={mine.reload} />}
    </Card>
  );
}

function DeleteDialog({ fw, rule, nodes, onClose, onDone }: { fw: DClusterFirewall; rule: DFirewallRule; nodes?: NodeRow[]; onClose: () => void; onDone: () => void }) {
  const { m, send } = useSend(onDone, onClose, tr('{id} 규칙을 지웠습니다', { id: rule.id ?? '' }));
  // 운영자 접속(tcp/22)을 여는 필수 허용을 지우면, keep_open이 없는 노드를 짚어 준다(캔버스 ClusterFirewallIx)
  const ssh = rule.required && rule.action === 'allow' && (rule.proto === 'tcp' || rule.proto === 'any') && (!rule.ports || rule.ports === '22');
  const noKeep = ssh ? (nodes ?? []).filter((n) => n.fw?.managed && !n.fw.locked.some((l) => l.name === 'keep-open')).map((n) => n.id) : [];
  return (
    <Dialog
      title={rule.required ? tr('필수 규칙을 지울까요?') : tr('{id} 규칙을 지울까요?', { id: rule.id ?? '' })}
      width={420}
      danger
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose}>
            {tr('취소')}
          </button>
          <button type="button" className="btn danger" disabled={m.busy} onClick={() => void send({ revision: fw.revision, delete: [rule.id ?? ''] })}>
            {m.busy ? tr('지우는 중…') : tr('지우기')}
          </button>
        </>
      }
    >
      <span>
        {ruleText(rule)}
        {rule.comment ? ` (${rule.comment})` : ''}
      </span>
      {noKeep.length > 0 && <div className="bn warn">{tr('node.yaml keep_open이 없는 노드({nodes})는 이 규칙 말고 tcp/22를 여는 규칙이 없으면 SSH로 들어갈 수 없게 됩니다.', { nodes: noKeep.map(nodeName).join(', ') })}</div>}
      <span className="small muted">{tr('지우면 이 연결은 다음 규칙과 기본 정책을 따릅니다.')}</span>
      {m.op && <OpPanel op={m.op} />}
      <MutationError error={m.error} />
    </Dialog>
  );
}

function PolicyDialog({ fw, nodes, onClose, onDone }: { fw: DClusterFirewall; nodes?: NodeRow[]; onClose: () => void; onDone: () => void }) {
  const next = fw.policy === 'drop' ? 'return' : 'drop';
  const { m, send } = useSend(onDone, onClose, tr('기본 정책을 ‘{p}’(으)로 바꿨습니다', { p: POLICY_TEXT[next] }));
  const rows = (nodes ?? []).filter((n) => n.fw?.managed);
  return (
    <Dialog
      title={tr('클러스터 기본 정책을 ‘{p}’(으)로 바꿀까요?', { p: POLICY_TEXT[next] })}
      width={560}
      danger={next === 'drop'}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose}>
            {tr('취소')}
          </button>
          <button type="button" className={next === 'drop' ? 'btn danger' : 'btn primary'} disabled={m.busy} onClick={() => void send({ revision: fw.revision, policy: next })}>
            {m.busy ? tr('바꾸는 중…') : next === 'drop' ? tr('막기로 바꾸기') : tr('넘김으로 바꾸기')}
          </button>
        </>
      }
    >
      <span className="small muted">{tr('‘클러스터 값 따름’ 노드에만 적용됩니다.')}</span>
      {rows.length > 0 && (
        <table className="tbl">
          <thead>
            <tr>
              <th>{tr('노드')}</th>
              <th>{tr('지금')}</th>
              <th>{tr('바뀐 뒤')}</th>
            </tr>
          </thead>
          <tbody>
            {rows.map((n) => {
              const inherit = n.fw!.policy === 'inherit';
              return (
                <tr key={n.id}>
                  <td><NodeName id={n.id} /></td>
                  <td>{inherit ? tr('따름 · {p}', { p: POLICY_TEXT[fw.policy] }) : tr('다르게 · {p}', { p: POLICY_TEXT[(n.fw!.policy as 'return' | 'drop') ?? 'return'] })}</td>
                  <td>{inherit ? <b>{POLICY_TEXT[next]}</b> : tr('그대로')}</td>
                </tr>
              );
            })}
          </tbody>
        </table>
      )}
      {next === 'drop' && <span className="small muted">{tr('막기가 되어도 잠금 규칙(SFCP · keep_open)과 필수 규칙은 열려 있습니다.')}</span>}
      {m.op && <OpPanel op={m.op} />}
      <MutationError error={m.error} />
    </Dialog>
  );
}
