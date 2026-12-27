// SPDX-License-Identifier: Apache-2.0

import { NodeName } from '../lib/nodeNames';
import { useEffect, useMemo, useState } from 'react';
import YAML from 'yaml';
import { Link } from 'react-router-dom';
import { enc } from '../api/client';
import { appPath, plan as fetchPlan } from '../api/endpoints';
import type { PlanIngressSlot, PlanIngressTarget, PlanReply } from '../api/types';
import { Badge, Card, type Tone } from '../components/ui';
import { ErrorBand } from '../components/states';
import { DiffView, yamlCheck } from '../components/Code';
import { MutationError, OpPanel, useMutation } from '../components/OpPanel';
import { ApprovalPrompt } from './VaultApproval';
import { acmePathHits, hitRows } from '../lib/acmePath';
import { sha256Hex } from '../lib/cryptoCompat';
import { APPLY_WAY, applySummary, applyWay, initChanges, interruptionText } from '../lib/planChanges';
import { tr } from '../i18n';

export type FlowStep = 1 | 2 | 3 | 4;

export function Steps({ step }: { step: FlowStep }) {
  const names = [tr('작성·검사'), tr('변경 미리보기'), tr('업로드·제출'), tr('진행')];
  return (
    <ol className="steps" aria-label={tr('배포 단계')}>
      {names.map((n, i) => {
        const s = (i + 1) as FlowStep;
        return (
          <li key={n} className={s < step ? 'done' : s === step ? 'on' : ''} aria-current={s === step ? 'step' : undefined}>
            {s < step ? '✓ ' : ''}
            {s} {n}
          </li>
        );
      })}
    </ol>
  );
}

/** user: root 또는 "0:0"인 서비스(root 모드, devel/design/root-containers.md) */
export function rootServices(yaml: string): string[] {
  try {
    const services = (YAML.parse(yaml) as { services?: Record<string, { user?: unknown } | null> } | null)?.services ?? {};
    return Object.entries(services)
      .filter(([, s]) => s?.user === 'root' || s?.user === '0:0')
      .map(([n]) => n)
      .sort();
  } catch {
    return [];
  }
}

/** 배포 본문의 digest: yaml 자체의 SHA-256 hex(계획 응답의 digest와 다르다). */
export async function yamlDigest(text: string): Promise<string> {
  return sha256Hex(new TextEncoder().encode(text));
}

const CHANGE: Record<PlanReply['services'][number]['change'], [Tone, string]> = { add: ['ok', tr('추가')], update: ['wa', tr('변경')], remove: ['er', tr('제거')], keep: ['un', tr('유지')] };

/**
 * app.yaml → 검사·변경 미리보기(plan) → 업로드·제출(deploy) → 진행.
 * app.yaml · 폼 · 그래프 어느 방식이든 이 경로 하나로 배포한다(별도 배포 로직 없음).
 */
const DROPPED_KEYS = ['schema', 'tenant', 'deployment_id'];

export function DeployFlow({
  tenant,
  yaml,
  canDeploy,
  onStep,
  gitWarning,
  deployment,
  currentVersion,
  before,
}: {
  tenant: string;
  yaml: string;
  canDeploy: boolean;
  onStep?: (s: FlowStep) => void;
  gitWarning?: boolean;
  deployment?: string;
  currentVersion?: number;
  /** 실행 중 app.yaml. 있으면 init처럼 컨테이너를 새로 만드는 설정 변경을 미리보기에 따로 알린다 */
  before?: string;
}) {
  const [plan, setPlan] = useState<PlanReply>();
  const [planFor, setPlanFor] = useState<string>();
  const [planError, setPlanError] = useState<unknown>();
  const [planning, setPlanning] = useState(false);
  const [reviewed, setReviewed] = useState(false);
  const [replaceAll, setReplaceAll] = useState(false);
  const [prune, setPrune] = useState(false);
  const m = useMutation();
  const stale = plan && planFor !== yaml;
  const step: FlowStep = m.op ? 4 : plan && !stale ? (reviewed ? 3 : 2) : 1;
  useEffect(() => onStep?.(step), [step, onStep]);

  // 내용이 바뀌면 이전 계획·확인은 무효
  useEffect(() => {
    if (stale) setReviewed(false);
  }, [stale]);

  const check = yamlCheck(yaml);
  // app.yaml 새 형식: 테넌트는 요청 범위, 배포 구성 ID는 노드가 정하므로 x-sfc.schema·tenant·deployment_id는 거절된다
  const dropped = useMemo(() => {
    try {
      const xm = (YAML.parse(yaml) as { 'x-sfc'?: Record<string, unknown> } | null)?.['x-sfc'];
      return xm && typeof xm === 'object' ? DROPPED_KEYS.filter((k) => k in xm) : [];
    } catch {
      return [];
    }
  }, [yaml]);
  const tenantMismatch = dropped.length > 0;
  const initChanged = useMemo(() => initChanges(before, yaml), [before, yaml]);
  const acmeHits = useMemo(() => acmePathHits(yaml), [yaml]);
  const acmeWarn = acmeHits.length > 0 && (
    <div className="note wa small">
      ⚠ {acmeHits.map(hitRows).join(', ')}: <code>/.well-known/acme-challenge/</code> {' '}{tr('경로는 인증서 자동화가 쓰므로 무시됩니다. 이 경로의 요청은 언제나 웹 앱의 HTTP 확인 응답기로 갑니다. 배포는 그대로 진행합니다.')}</div>
  );
  const runPlan = async (all = replaceAll, remove = prune) => {
    setPlanning(true);
    setPlanError(undefined);
    try {
      const r = await fetchPlan(tenant, yaml, deployment, all, remove);
      setPlan(r);
      setPlanFor(yaml);
      setReviewed(false);
      if (!m.op) m.reset();
    } catch (e) {
      setPlan(undefined);
      setPlanError(e);
    } finally {
      setPlanning(false);
    }
  };
  const deploy = async () => {
    const digest = await yamlDigest(yaml);
    await m.run(`/t/${enc(tenant)}/apps/deploy`, { yaml, digest, ...(deployment ? { deployment } : {}), ...(replaceAll && plan?.replacement?.all ? { replaceAll: true } : {}), ...(prune ? { prune: true } : {}) });
  };

  return (
    <Card title={tr('변경 미리보기')} actions={currentVersion !== undefined && <span className="small muted">{tr('실행 중 버전')}{' '}{currentVersion}</span>}>
      {!plan || stale ? (
        <>
          <p className="small muted">{stale ? tr('내용이 바뀌었습니다. 다시 검사하세요.') : tr('검사를 누르면 노드가 계획을 계산해 무엇이 바뀌는지 보여 줍니다. 아직 아무것도 바뀌지 않습니다.')}</p>
          {tenantMismatch && (
            <div className="note er small">
              {tr('app.yaml 맨 위 x-sfc의')}{' '}{dropped.map((k, i) => (
                <span key={k}>
                  {i ? ', ' : ''}
                  <code>{k}</code>
                </span>
              ))}
              {tr('는 이제 쓰지 않아 거절됩니다. 지우고 다시 검사하세요. 테넌트는 상단에서 고른 곳(')}<code>{tenant}</code>{tr(')으로, 배포 구성은 노드가 앱 이름으로 정합니다.')}</div>
          )}
          {acmeWarn}
          <button type="button" className="btn primary" disabled={!check.ok || planning || tenantMismatch} onClick={() => void runPlan()}>
            {planning ? tr('계산 중…') : tr('검사하고 변경 미리보기')}
          </button>
        </>
      ) : (
        <>
          <div className="row small">
            <span>
              <b>{plan.app}</b>
              {deployment ? tr(' · 배포 구성 {deployment}', { deployment }) : ''}
            </span>
            {/* 항목별 미리보기(changes)가 오면 데몬은 서비스 수를 세지 않는다(모두 0). 그때 요약은 아래 바뀌는 항목이 맡는다 */}
            {plan.changes.length === 0 && (
              <>
                <Badge tone="ok">{tr('추가')}{' '}{plan.counts.add}</Badge>
                <Badge tone="wa">{tr('변경')}{' '}{plan.counts.change}</Badge>
                {plan.counts.remove > 0 && <Badge tone="er">{tr('제거')}{' '}{plan.counts.remove}</Badge>}
                <Badge tone="un">{tr('유지')}{' '}{plan.counts.keep}</Badge>
              </>
            )}
          </div>
          {plan.services.length > 0 && (
            <div className="table-wrap">
              <table className="tbl">
                <thead>
                  <tr>
                    <th>{tr('서비스')}</th>
                    <th>{tr('노드')}</th>
                    <th>{tr('이미지')}</th>
                    <th>{tr('변화')}</th>
                  </tr>
                </thead>
                <tbody>
                  {plan.services.map((sv) => (
                    <tr key={sv.name}>
                      <td>{sv.name}</td>
                      <td>{sv.node ? <NodeName id={sv.node} /> : '—'}</td>
                      <td>
                        <code title={sv.image}>{sv.image.replace(/@sha256:(.{8}).*/, '@sha256:$1…')}</code>
                      </td>
                      <td>
                        <Badge tone={CHANGE[sv.change][0]}>{CHANGE[sv.change][1]}</Badge>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
          {plan.changes.length > 0 ? <PlanChanges plan={plan} /> : plan.diff.length > 0 ? <DiffView lines={plan.diff} /> : <span className="small muted">{tr('원문 차이를 받지 못했습니다.')}</span>}
          {initChanged.length > 0 && (
            <div className="note wa small">
              <Badge tone={APPLY_WAY.interrupt[0]}>{tr('컨테이너 새로 만듦')}</Badge>{' '}
              {tr('init 프로세스 설정이 바뀌는 서비스: {s}. 실행 중인 컨테이너를 고칠 수 없어 새로 만들어 교체합니다. 다른 노드에 받아 줄 복제본이 없으면 교체하는 동안 멈춥니다(위 적용 방식 참고).', { s: initChanged.join(', ') })}
            </div>
          )}
          <PlanPrune plan={plan} prune={prune} onPrune={(v) => { setPrune(v); void runPlan(replaceAll, v); }} busy={planning} />
          <PlanReplacement plan={plan} replaceAll={replaceAll} onReplaceAll={(v) => { setReplaceAll(v); void runPlan(v); }} busy={planning} />
          <PlanIngress plan={plan} tenant={tenant} />
          {acmeWarn}
          {gitWarning && <div className="note wa small">{tr('자동 배포(Git) 앱입니다. 여기서 바꾸면 Git과 달라집니다.')}</div>}
          {rootServices(yaml).length > 0 && (
            <div className="note wa small">
              {tr('root 모드 앱 서비스: 권장하지 않음 (')}{rootServices(yaml).join(', ')}{tr('). 컨테이너 안 root는 노드의 root와 같은 UID라, 엔진이나 커널 취약점으로 빠져나가면 노드를 잃습니다. 붙은 데이터 저장소 파일의 소유자도 바꿀 수 있습니다. 노드의 node.yaml 허용과 관리자 허가가 있어야 뜹니다.')}</div>
          )}
          {!m.op ? (
            <>
              <label className="check">
                <input type="checkbox" checked={reviewed} onChange={(e) => setReviewed(e.target.checked)} /> {' '}{tr('바뀌는 점을 확인했습니다')}</label>
              <div className="small muted">
                {tr('작업 ID')}{' '}<code>{m.opId}</code> {' '}{tr('· 같은 제출을 다시 누르면 같은 작업으로 이어 갑니다(새로 올리지 않음).')}</div>
              <div className="row between">
                <button type="button" className="btn" onClick={() => (setPlan(undefined), setReviewed(false))}>
                  {tr('이전')}</button>
                <button type="button"
                  className="btn primary"
                  disabled={!reviewed || !canDeploy || m.busy}
                  title={canDeploy ? undefined : tr('이 테넌트의 배포 권한이 필요합니다')}
                  onClick={() => void deploy()}
                >
                  {m.busy ? tr('보내는 중…') : tr('업로드하고 제출')}
                </button>
              </div>
            </>
          ) : null}
          <MutationError error={m.error} />
          {m.op && (
            <>
              <OpPanel op={m.op} onChange={m.setOp} onContinue={m.again} />
              <ApprovalPrompt tenant={tenant} op={m.op} onOp={m.setOp} />
              {m.op.state === 'applied' && (
                <Link className="btn primary" to={appPath(tenant, plan.app)}>
                  {tr('앱 개요로 →')}</Link>
              )}
            </>
          )}
        </>
      )}
      {planError ? <ErrorBand error={planError} what={tr('검사하지 못했습니다')} onRetry={() => void runPlan()} /> : null}
    </Card>
  );
}

/** 바뀐 항목마다 적용 방식(Z9): 바로 적용 · 끊김 없는 교체 · 끊김 있음(이유). 그대로인 항목은 접는다 */
export function PlanChanges({ plan }: { plan: PlanReply }) {
  const [showKeep, setShowKeep] = useState(false);
  const keep = plan.changes.filter((c) => c.action === 'Keep').length;
  const rows = showKeep ? plan.changes : plan.changes.filter((c) => c.action !== 'Keep');
  const summary = applySummary(plan.changes);
  return (
    <div className="col" style={{ gap: 8 }}>
      <div className="row small" style={{ gap: 6, flexWrap: 'wrap' }}>
        <b>{tr('바뀌는 항목')}</b>
        {summary.length === 0 && <span className="muted">{tr('바뀌는 항목이 없습니다.')}</span>}
        {summary.map((s) => (
          <Badge key={s.way} tone={APPLY_WAY[s.way][0]}>
            {APPLY_WAY[s.way][1]} {s.count}
          </Badge>
        ))}
        {keep > 0 && (
          <button type="button" className="btn sm ghost" onClick={() => setShowKeep(!showKeep)}>
            {showKeep ? tr('그대로인 항목 숨기기') : tr('그대로인 항목 {keep}개 보기', { keep })}
          </button>
        )}
      </div>
      {rows.length > 0 && (
        <div className="table-wrap">
          <table className="tbl plan-changes">
            <thead>
              <tr>
                <th>{tr('항목')}</th>
                <th>{tr('적용 방식')}</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((c, i) => {
                const w = applyWay(c);
                return (
                  <tr key={`${c.key}-${i}`}>
                    <td>
                      <code title={c.reason}>{c.key}</code>
                    </td>
                    <td>
                      <Badge tone={APPLY_WAY[w][0]} title={w === 'other' ? c.action : undefined}>
                        {APPLY_WAY[w][1]}
                      </Badge>
                      {c.interruption && <span className="small"> {interruptionText(c.interruption)}</span>}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
      {plan.changes.some((c) => c.interruption) && <div className="note wa small">{tr('끊김 있음 항목은 교체하는 동안 그 서비스가 잠시 멈춥니다. 데이터를 지키는 쪽이 무중단보다 먼저입니다.')}</div>}
    </div>
  );
}

const SLOT_CHANGE: Record<PlanIngressSlot['change'], [Tone, () => string]> = { add: ['ok', () => tr('더함')], change: ['wa', () => tr('바뀜')], remove: ['er', () => tr('지움')] };
const slotAddress = (s: PlanIngressSlot) => `${s.host}${s.ports.length ? `:${s.ports.join(',')}` : ''}${s.path}`;
const slotTargets = (es: PlanIngressTarget[]) =>
  es.length ? es.map((e) => `${e.service ?? e.name}${e.port ? `:${e.port}` : ''}${e.weight ? ` ×${e.weight}` : ''}${e.off ? ` (${tr('꺼짐')})` : ''}`).join(', ') : '—';

/** 교체 계획: 다른 노드 task까지 같이 멈춰야 하면(blockedCode) 이 배포는 거절된다는 것을 미리 알린다 */
export function PlanReplacement({ plan, replaceAll, onReplaceAll, busy }: { plan: PlanReply; replaceAll?: boolean; onReplaceAll?: (v: boolean) => void; busy?: boolean }) {
  const r = plan.replacement;
  if (!r) return null;
  if (r.all) {
    const tasks = r.waves.flatMap((w) => w.tasks).join(', ');
    return (
      <div className="col" style={{ gap: 4 }}>
        <Badge tone="er">{tr('전체 교체')}</Badge>
        <p className="small">
          {tr('다음 task가 한꺼번에 멈춘 뒤 새 task가 depends_on 순서로 시작됩니다')}: <code>{tasks}</code>. {tr('그동안 앱은 내려가 있고 이 앱의 경로는 503을 돌려줍니다.')}
        </p>
        {onReplaceAll && (
          <label className="small">
            <input type="checkbox" checked={!!replaceAll} disabled={busy} onChange={(e) => onReplaceAll(e.target.checked)} /> {tr('전체 교체로 배포 (앱이 잠시 내려갑니다)')}
          </label>
        )}
      </div>
    );
  }
  if (!r.blockedCode) {
    return (
      <p className="small muted">
        {tr('바뀐 task는 노드 하나씩 차례로 교체됩니다')}: {r.waves.map((w) => w.node).join(', ')}
      </p>
    );
  }
  return (
    <div className="col" style={{ gap: 4 }}>
      <Badge tone="er">{tr('순차 교체가 안 됩니다')}</Badge>
      <p className="small">
        {tr('이 변경은 순차 교체가 안 됩니다')}: <code>{r.blockedCode}</code> {r.blocker ? <code>{r.blocker}</code> : null}. {tr('다른 노드의 task까지 같이 멈춰야 해서 배포가 거절됩니다. 전체 교체를 고르면 한 번에 멈추고 다시 시작합니다.')}
        {r.blockedCode === 'ROLLING_DEPENDENCY_CONFLICT' ? <> {tr('새 서비스가 이 파일에서 함께 바뀌는 서비스를 기다리는 경우라면, 죽은 서비스만 고친 파일을 먼저 배포하고 정상이 된 뒤 나머지를 배포하세요.')}</> : null}
      </p>
      {onReplaceAll && (
        <label className="small">
          <input type="checkbox" checked={!!replaceAll} disabled={busy} onChange={(e) => onReplaceAll(e.target.checked)} /> {tr('전체 교체로 배포 (앱이 잠시 내려갑니다)')}
        </label>
      )}
    </div>
  );
}

/** 파일에서 뺀 서비스: 그대로 두는 것이 기본이고, 고르면 새 것이 뜬 뒤에 지운다 */
export function PlanPrune({ plan, prune, onPrune, busy }: { plan: PlanReply; prune: boolean; onPrune: (v: boolean) => void; busy?: boolean }) {
  const left = plan.changes.filter((c) => (c.action === 'KeepOrphan' || c.action === 'Remove') && c.key.startsWith('task/'));
  if (!left.length && !prune) return null;
  if (plan.followsGit) {
    // Git을 따르는 앱은 파일의 sync.prune이 정한다. KeepOrphan만 남으면 꺼져 있는 것.
    if (!left.some((c) => c.action === 'KeepOrphan')) return null;
    return <p className="small">{tr('이 앱은 Git을 따릅니다. 파일에서 뺀 서비스를 지우려면 파일의 x-sfc.cd sync.prune을 설정하세요')}: <code>{left.map((c) => c.key).join(', ')}</code></p>;
  }
  return (
    <div className="col" style={{ gap: 4 }}>
      {!prune && <p className="small">{tr('파일에서 뺀 서비스는 계속 실행됩니다')}: <code>{left.map((c) => c.key).join(', ')}</code></p>}
      <label className="small">
        <input type="checkbox" checked={prune} disabled={busy} onChange={(e) => onPrune(e.target.checked)} /> {tr('파일에서 뺀 서비스도 지우기 (볼륨과 데이터는 남습니다)')}
      </label>
    </div>
  );
}

/** 배포가 바꾸는 인그레스 트리 slot과 승인을 기다리는 host (#1206, app-plan-stream waitingHosts·ingressSlots) */
export function PlanIngress({ plan, tenant }: { plan: PlanReply; tenant: string }) {
  if (!plan.ingressSlots.length && !plan.waitingHosts.length) return null;
  const manual = plan.ingressSlots.filter((s) => s.manual);
  return (
    <div className="col" style={{ gap: 8 }}>
      {plan.ingressSlots.length > 0 && (
        <>
          <b className="small">{tr('인그레스 변경')}</b>
          <div className="table-wrap">
            <table className="tbl">
              <thead>
                <tr>
                  <th>{tr('주소')}</th>
                  <th>{tr('변경')}</th>
                  <th>{tr('지금')}</th>
                  <th>{tr('배포 뒤')}</th>
                </tr>
              </thead>
              <tbody>
                {plan.ingressSlots.map((s) => (
                  <tr key={`${s.change}-${slotAddress(s)}`}>
                    <td>
                      <code>{slotAddress(s)}</code>
                    </td>
                    <td>
                      <Badge tone={SLOT_CHANGE[s.change][0]}>{SLOT_CHANGE[s.change][1]()}</Badge>
                      {s.manual && (
                        <>
                          {' '}
                          <Badge tone="er">{tr('손으로 만든 slot')}</Badge>
                        </>
                      )}
                    </td>
                    <td className="small">{slotTargets(s.before)}</td>
                    <td className="small">{s.change === 'remove' ? '—' : slotTargets(s.entries)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </>
      )}
      {manual.length > 0 && (
        <div className="note er small">
          {tr('{a}에 손으로 만든 인그레스 slot이 있어 배포가 INGRESS_MANUAL_CONFLICT로 멈춥니다. 인그레스 트리에서 그 slot을 지우거나 앱의 주소를 바꾼 뒤 다시 검사하세요.', { a: manual.map(slotAddress).join(', ') })}{' '}
          <Link to="/c/ingress?tab=tree">{tr('인그레스 트리 열기')}</Link>
        </div>
      )}
      {plan.waitingHosts.length > 0 && (
        <div className="note wa small">
          {tr('승인을 기다리는 주소: {h}. 배포는 되지만 시스템 관리자가 승인하기 전에는 이 주소로 트래픽이 오지 않습니다.', { h: plan.waitingHosts.join(', ') })}{' '}
          <Link to={`/t/${encodeURIComponent(tenant)}/approvals`}>{tr('승인 대기 보기')}</Link>
        </div>
      )}
    </div>
  );
}
