// SPDX-License-Identifier: Apache-2.0

// 상태 검사 규칙 (UI-90·91, 캔버스 v2 TenantHealthRules · LifecycleIx).
// 스크립트는 JavaScript 파일 하나(check.js, ES 모듈, default export가 검사 함수)이고, 검사할 컨테이너가 도는 노드의 sfcd 안 QuickJS(WASM)에서 돈다.
// 계약: docs/reference/web-api/36-ui-90-91.md, 모양: lifecycle/v1/lifecycle.d.ts. sfcd: put-lifecycle-script / retire-·delete-lifecycle-script / set-lifecycle-policy.
// 웹은 원본 글도 정책도 저장하지 않는다. 문법 검사는 저장할 때 sfcd가 한다(따로 검사·시험 실행 API는 아직 없다).
import { changedLines, DraftBand, useStoredDraft, useUnsaved } from '../components/Unsaved';
import { useEffect, useRef, useState } from 'react';
import { ApiError } from '../api/client';
import { lifecycleCheck, lifecycleDetail, lifecyclePath, lifecyclePolicy, lifecycleScripts, lifecycleTrial, type LifecyclePhase, type LifecyclePolicyView, type LifecycleTrialResult } from '../api/endpoints';
import type { DLifecycleUse } from '../api/dto';
import type { DiffLine, LifecycleView, OpView } from '../api/types';
import { useTenantRole } from '../auth/session';
import { Badge, Card, Field, HelpBox, KV, PageHeader } from '../components/ui';
import { Refresh } from '../components/Refresh';
import { Tabs } from '../components/Tabs';
import { Dialog } from '../components/Dialog';
import { DiffView } from '../components/Code';
import { MutationError, OpPanel, useMutation } from '../components/OpPanel';
import { usePoll } from '../lib/usePoll';
import { fmtBytes } from '../lib/format';
import { eulReul } from '../lib/josa';
import { NoTenant } from './Deploy';
import { MFrame } from './Shared';
import { usePhone } from '../lib/viewport';
import { MCards, MTiles, MWideNote } from '../mobile/ReadOnly';
import { Load } from '../components/states';
import { useNodes } from './SharedCreate';
import { tr } from '../i18n';
import LIFECYCLE_DTS from '../assets/lifecycle.d.ts.txt?raw';
import { nodeName } from '../lib/nodeNames';
import { BOOK, bookLive } from '../lib/liveTopics';

const NEED = tr('테넌트 관리자 권한 필요');
const KiB = 1024;
const MiB = 1024 ** 2;

/** 앱 화면 묶음의 탭 (캔버스: 앱 · 보관함 · 상태 검사 규칙) */
const APP_TABS = [
  { to: '/deploy', label: tr('앱'), end: true },
  { to: '/deploy/archived', label: tr('보관함') },
  { to: '/shared/lifecycle', label: tr('상태 검사 규칙') },
];

const HEAD = '/// <reference path="lifecycle.d.ts" />\n/** @type {SfcLifecycle.Check} */\nexport default async function check(req, probe) {\n';
/** 시작 틀. 모두 export default async function check(req, probe)로 시작한다 */
export const TEMPLATES: Record<string, string> = {
  healthz: `${HEAD}  const r = await probe.healthz({ service: "web", port: 8080, path: "/readyz", expect: [200] });\n  if (!r.match) return { status: "fail", reason: \`readyz \${r.statusCode}\` };\n  return { status: "pass" };\n}\n`,
  connect: `${HEAD}  const r = await probe.connect({ service: "redis", port: 6379 });\n  return r.connected ? { status: "pass" } : { status: "fail", reason: "closed" };\n}\n`,
  dependency: `${HEAD}  const db = await probe.dependency({ service: "db", condition: "service_healthy" });\n  if (db.status !== "pass") return { status: "unknown", reason: "db-not-ready" };\n  return { status: "pass" };\n}\n`,
  empty: `${HEAD}  return { status: "pass" };\n}\n`,
};
const TEMPLATE_NAME: Record<string, string> = { healthz: tr('HTTP 응답 (healthz)'), connect: tr('TCP 연결 (connect)'), dependency: tr('의존 서비스 (dependency)'), empty: tr('빈 함수') };

/** probe 함수 다섯 (lifecycle.d.ts Probe) */
const PROBES: { id: string; args: string; ret: string }[] = [
  { id: 'healthz', args: '{service, port, path, method, tls, expect, maxBytes}', ret: '{statusCode, match}' },
  { id: 'connect', args: '{service, port, send, readBytes}', ret: '{connected, data}' },
  { id: 'exec', args: '{service, argv, maxBytes}', ret: '{exited, exitCode, stdout, truncated}' },
  { id: 'file', args: '{service, path, kind, digest, maxBytes}', ret: '{exists, match, kind, mode}' },
  { id: 'dependency', args: '{service, condition}', ret: '{status, generation, revision}' },
];
const CAPS = PROBES.map((p) => p.id);

type Diag = { line: number; column: number; message: string };
/** 422 compile-error 의 진단 목록 */
const diagsOf = (e: unknown): Diag[] | undefined => (e instanceof ApiError && e.code === 'compile-error' ? (((e.body as { diagnostics?: Diag[] }).diagnostics ?? []) as Diag[]) : undefined);
/** import 줄 (모듈은 아직 받지 않는다. sfcd는 주석 안의 import도 거절한다) */
export const importLine = (src: string) => {
  const i = src.split('\n').findIndex((l) => /^\s*import[\s{*"']/.test(l) || /\bimport\s*\(/.test(l));
  return i < 0 ? 0 : i + 1;
};
const bytesOf = (s: string) => new TextEncoder().encode(s).length;

const ERR: Record<string, string> = {
  'policy-disabled': tr('상태 검사 정책이 없거나 꺼져 있어 스크립트를 올릴 수 없습니다. 아래 정책을 먼저 저장하거나 켜세요.'),
  'not-active': tr('이미 비활성인 버전입니다.'),
  active: tr('활성 버전은 지울 수 없습니다. 먼저 폐기하세요.'),
  deleted: tr('이미 지운 버전입니다.'),
  'invalid-policy': tr('정책이 규칙에 어긋납니다.'),
  'module-not-supported': tr('모듈은 아직 받지 않습니다. 필요한 코드를 이 파일 안에 넣어 주세요.'),
  invalid: tr('원문이 정책의 최대 크기를 넘었거나 형식이 맞지 않습니다.'),
};
function LcErr({ e }: { e: unknown }) {
  if (e === undefined) return null;
  if (e instanceof ApiError && ERR[e.code])
    return (
      <div className="note wa">
        {ERR[e.code]}
        {(e.code === 'invalid-policy' || e.code === 'invalid') && e.message ? <span className="small"> ({e.message})</span> : null}
      </div>
    );
  return <MutationError error={e} />;
}

/** 목록 상태 칸 */
function stateOf(l: LifecycleView) {
  const live = l.versions.filter((v) => !v.deleted);
  if (live.some((v) => v.active)) return <Badge tone="ok">{tr('활성')}</Badge>;
  if (live.length) return <Badge tone="un">{tr('폐기됨')}</Badge>;
  return <Badge tone="un">{tr('지움')}</Badge>;
}

/** lifecycle.d.ts 내려받기 (편집기 자동 완성용. TypeScript 원문은 받지 않는다) */
function downloadDts() {
  const url = URL.createObjectURL(new Blob([LIFECYCLE_DTS], { type: 'text/plain' }));
  const a = document.createElement('a');
  a.href = url;
  a.download = 'lifecycle.d.ts';
  a.click();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

export function LifecyclePage() {
  return usePhone() ? <MLifecycle /> : <DesktopLifecycle />;
}

/** 휴대폰 상태 검사 규칙 (UI-M11 ③ 모양) */
function MLifecycle() {
  const { tenant } = useTenantRole();
  const q = usePoll((s) => (tenant ? lifecycleScripts(tenant, s) : Promise.resolve(undefined)), [tenant], 0, bookLive(BOOK.lifecycle));
  const items = q.data?.items ?? [];
  const pol = q.data?.policy;
  const forbidden = q.error instanceof ApiError && q.error.status === 403;
  const active = items.filter((l) => l.versions.some((v) => v.active && !v.deleted)).length;
  return (
    <MFrame title={tr('상태 검사 규칙')} wide={tr('스크립트 만들기·올리기·폐기·정책 바꾸기는 넓은 화면에서')}>
      {forbidden ? (
        <div className="bn info">{tr('상태 검사 스크립트는 테넌트 관리자만 볼 수 있습니다.')}</div>
      ) : (
        <Load q={q} what={tr('상태 검사 스크립트를 불러오지 못했습니다')}>
          {() => (
            <>
              <MTiles
                items={[
                  { label: tr('스크립트'), value: items.length, sub: tr('활성 {active}', { active }) },
                  { label: tr('정책'), value: !pol?.configured ? tr('없음') : pol.enabled ? tr('켜짐') : tr('꺼짐'), sub: !pol?.configured ? tr('아직 저장하지 않음') : tr('스크립트 올리기 허용'), warn: !!pol?.configured && !pol.enabled },
                ]}
              />
              <MCards
                empty={tr('스크립트가 없습니다.')}
                items={items.map((l) => {
                  const live = l.versions.filter((v) => !v.deleted);
                  const cur = live.find((v) => v.active);
                  return {
                    key: l.name,
                    title: l.name,
                    badge: cur ? ['ok', tr('활성')] : live.length ? ['un', tr('폐기됨')] : ['un', tr('지움')],
                    lines: [tr('버전 {p0}{p1} · 남은 버전 {length}', { p0: l.latestRevision || '—', p1: cur && cur.revision !== l.latestRevision ? tr(' · 쓰는 버전 {revision}', { revision: cur.revision }) : '', length: live.length }), cur ? `JavaScript · ${fmtBytes(cur.length)}` : undefined],
                  };
                })}
              />
              <MWideNote>{tr('HTTP·TCP 같은 기본 검사는 엔진이 직접 합니다')}</MWideNote>
            </>
          )}
        </Load>
      )}
    </MFrame>
  );
}

function DesktopLifecycle() {
  const { tenant, canDeploy } = useTenantRole();
  const q = usePoll((s) => (tenant ? lifecycleScripts(tenant, s) : Promise.resolve(undefined)), [tenant], 0, bookLive(BOOK.lifecycle));
  const pq = usePoll((s) => (tenant ? lifecyclePolicy(tenant, s) : Promise.resolve(undefined)), [tenant], 0, bookLive(BOOK.lifecycle));
  const [selName, setSelName] = useState<string>();
  const [create, setCreate] = useState(false);
  const items = q.data?.items ?? [];
  const pol = q.data?.policy;
  const sel = items.find((l) => l.name === selName) ?? items[0];
  const forbidden = q.error instanceof ApiError && q.error.status === 403;
  const refresh = () => (void q.refresh(), void pq.refresh());
  return (
    <>
      <PageHeader
        title={tr('앱')}
        ids="UI-90 · UI-91"
        actions={
          <>
            <Refresh q={q} />
            {tenant && (
              <button type="button" className="btn primary" disabled={!canDeploy || (pol && (!pol.configured || !pol.enabled))} title={!canDeploy ? NEED : pol && !pol.configured ? tr('상태 검사 정책이 아직 없습니다') : pol && !pol.enabled ? tr('상태 검사 정책이 꺼져 있습니다') : undefined} onClick={() => setCreate(true)}>
                {tr('＋ 스크립트 만들기')}
              </button>
            )}
          </>
        }
      />
      <Tabs label={tr('앱 탭')} items={APP_TABS} />
      <HelpBox terms={tr('상태 검사 (lifecycle) · 폐기 (retire, 새로 쓰지 못하게 막되 기록은 남김) · 버전 (revision) · probe (컨테이너를 들여다보는 함수)')}>
        <b>{tr('이 화면은')}</b> {tr('앱이 제대로 떠 있는지 확인하는 사용자 스크립트를 관리합니다. HTTP·TCP 같은 기본 검사는 엔진이 직접 하고, 여기서는 JavaScript로 쓴 추가 검사만 다룹니다. 스크립트는 검사할 컨테이너가 도는 노드의 sfcd 안 QuickJS(WASM)에서 돕니다.')}
      </HelpBox>
      {!tenant ? (
        <NoTenant />
      ) : (
        <>
          {pol && !pol.configured && <div className="note">{tr('상태 검사 정책이 아직 없어 스크립트를 올릴 수 없습니다. 아래 정책을 저장하면 기본값으로 시작합니다.')}</div>}
          {pol && pol.configured && !pol.enabled && <div className="note wa">{tr('상태 검사 정책이 꺼져 있어 스크립트를 올릴 수 없습니다. 아래 정책에서 켜세요.')}</div>}
          <div className="side-main">
            <Card title={tr('상태 검사 스크립트')} className="lc-list">
              {forbidden ? (
                <span className="small muted">{tr('상태 검사 스크립트는 테넌트 관리자만 볼 수 있습니다.')}</span>
              ) : q.error ? (
                <MutationError error={q.error} />
              ) : items.length === 0 ? (
                <span className="small muted">{q.data ? tr('스크립트가 없습니다.') : tr('불러오는 중…')}</span>
              ) : (
                <table className="tbl">
                  <thead>
                    <tr>
                      <th>{tr('이름')}</th>
                      <th>{tr('버전')}</th>
                      <th>{tr('상태')}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {items.map((l) => (
                      <tr key={l.name} className={l.name === sel?.name ? 'selected' : undefined} onClick={() => setSelName(l.name)} style={{ cursor: 'pointer' }} aria-selected={l.name === sel?.name}>
                        <td className="mono">{l.name}</td>
                        <td>{l.latestRevision ? `v${l.latestRevision}` : '—'}</td>
                        <td>{stateOf(l)}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              )}
              <span className="small muted">{tr('이름 붙인 스크립트 · 쓰는 앱 수는 상세에. Go로 쓴 옛 스크립트는 재초기화로 사라지므로 옮겨 오기가 없습니다.')}</span>
            </Card>
            {sel && <ScriptCard key={sel.name} tenant={tenant} script={sel} canDeploy={canDeploy} policy={pq.data?.policy} policyOn={!!pol?.configured && !!pol.enabled} onChanged={refresh} />}
          </div>
          {!forbidden && <PolicyCard tenant={tenant} canDeploy={canDeploy} q={pq} onChanged={refresh} />}
        </>
      )}
      {create && tenant && (
        <CreateScriptDialog
          tenant={tenant}
          taken={items.map((l) => l.name)}
          onClose={() => setCreate(false)}
          onDone={(name) => {
            setSelName(name);
            void q.refresh();
          }}
        />
      )}
    </>
  );
}

function ScriptCard({ tenant, script, canDeploy, policy, policyOn, onChanged }: { tenant: string; script: LifecycleView; canDeploy: boolean; policy?: LifecyclePolicyView; policyOn: boolean; onChanged: () => void }) {
  const [rev, setRev] = useState<number>();
  const d = usePoll((s) => lifecycleDetail(tenant, script.name, rev ?? script.latestRevision, s), [tenant, script.name, rev ?? script.latestRevision], 0);
  const sc = d.data?.script ?? script;
  // 고칠 수 있는 기준 버전: 지우지 않은 가장 새 버전. 활성 버전은 여럿일 수 있다(앱이 버전을 고정한다)
  const base = sc.latestRevision;
  const shown = rev ?? base;
  const ver = sc.versions.find((v) => v.revision === shown);
  const old = shown !== base;
  const [text, setText] = useState<string>();
  const [dlg, setDlg] = useState<'retire' | 'delete'>();
  const m = useMutation();
  // 처음 보낸 본문을 고정한다. 다시 보내기는 같은 본문, 고친 뒤에는 새 opId
  const sent = useRef<{ source: string; expected: number; node?: string }>();
  // node를 비우면 sfcd가 고르지만 첫 응답을 잃으면 복구하지 못한다. 노드 목록 첫 노드를 기본으로 보낸다(같은 opId면 같은 node)
  const nodes = useNodes(tenant);
  const node = nodes[0]?.id;
  useEffect(() => {
    if (d.data && text === undefined && !old) setText(d.data.source ?? '');
  }, [d.data, text, old]);
  const source = old ? (d.data?.source ?? '') : (text ?? d.data?.source ?? '');
  const dirty = !old && text !== undefined && d.data !== undefined && text.trim() !== '' && text !== (d.data.source ?? '');
  // 저장 안 한 입력 지키기(캔버스 v224 UnsavedGuard)
  const scope = `${tenant}/${script.name}`;
  const stored = useStoredDraft<string>('lifecycle', scope);
  const un = useUnsaved({ dirty, what: tr('{name} 상태 검사 스크립트', { name: script.name }), count: d.data ? changedLines(d.data.source ?? '', text ?? '') : 0, unit: tr('줄'), draft: { kind: 'lifecycle', scope, value: text ?? '', rev: sc.recordRevision } });
  const limit = policy?.sourceBytes ?? 256 * KiB;
  const size = bytesOf(source);
  const tooBig = size > limit;
  const imp = old ? 0 : importLine(source);
  // 문법 오류를 받은 원문은 고치기 전에는 다시 저장하지 않는다
  // 입력 중 검사(POST lifecycles/check): 멈춘 뒤 0.7초에 돌리고, 지금 원문의 결과만 쓴다
  const [checked, setChecked] = useState<{ source: string; ok: boolean; diags: Diag[] }>();
  const runCheck = async (src: string) => {
    try {
      const r = await lifecycleCheck(tenant, src);
      setChecked({ source: src, ok: r.ok, diags: r.diagnostics ?? [] });
    } catch {
      setChecked(undefined);
    }
  };
  useEffect(() => {
    if (old || !canDeploy || !source.trim() || checked?.source === source) return;
    const t = window.setTimeout(() => void runCheck(source), 700);
    return () => window.clearTimeout(t);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [source, old, canDeploy]);
  const liveBad = !old && checked?.source === source && !checked.ok;
  const saveDiags = diagsOf(m.error);
  const diags = saveDiags ?? (liveBad ? checked!.diags : undefined);
  const failedSame = (!!saveDiags && sent.current?.source === source) || liveBad;
  const [trial, setTrial] = useState(false);
  const save = () => {
    const body = { source, expected: sc.recordRevision, ...(node ? { node } : {}) };
    if (!sent.current || JSON.stringify(sent.current) !== JSON.stringify(body)) {
      // 다른 본문은 새 작업이다(끝난 작업 뒤에도 새 opId)
      if (sent.current || m.op || m.error !== undefined) m.reset();
      sent.current = body;
    }
    void m.run(lifecyclePath(tenant, script.name), sent.current, 'PUT').then((o) => {
      if (o?.state === 'applied') {
        un.clear();
        stored.drop();
        sent.current = undefined;
        setText(undefined);
        setRev(undefined);
        void d.refresh();
        onChanged();
      }
    });
  };
  const live = sc.versions.filter((v) => !v.deleted).sort((a, b) => b.revision - a.revision);
  const uses = d.data?.usedBy;
  const usesHere = uses?.filter((u) => u.revision === shown);
  const apps = [...new Set((usesHere ?? []).map((u) => u.app ?? u.standalone ?? '?'))];
  const caps = new Set(policy?.execution.capabilities ?? CAPS);
  const lines = source.split('\n').length;
  const next = sc.recordRevision + 1;
  return (
    <Card
      className="lc-script"
      title={
        <span className="row" style={{ gap: 8 }}>
          <h2 className="mono">{script.name}</h2>
          <span className="muted">{shown ? (old ? tr('버전 {n}', { n: shown }) : tr('버전 {n} (현재)', { n: shown })) : '—'}</span>
          {un.badge}
          {un.guard}
        </span>
      }
      actions={
        <>
          <select aria-label={tr('버전')} value={shown} onChange={(e) => setRev(Number(e.target.value) === base ? undefined : Number(e.target.value))}>
            {live.map((v) => (
              <option key={v.revision} value={v.revision}>
                {tr('버전')} {v.revision}
                {v.revision === base ? tr(' (현재)') : v.active ? tr(' (활성 · 읽기 전용)') : tr(' (읽기 전용)')}
              </option>
            ))}
          </select>
          <button type="button" className="btn danger" disabled={!canDeploy || !ver?.active} title={!canDeploy ? NEED : !ver?.active ? tr('활성 버전만 폐기할 수 있습니다') : undefined} onClick={() => setDlg('retire')}>
            {tr('폐기')}
          </button>
          <button type="button" className="btn danger" disabled={!canDeploy || !ver || ver.active || ver.deleted} title={!canDeploy ? NEED : ver?.active ? tr('활성 버전은 먼저 폐기하세요') : undefined} onClick={() => setDlg('delete')}>
            {tr('삭제')}
          </button>
        </>
      }
    >
      <span className="small muted">
        JavaScript · {fmtBytes(size)} / {fmtBytes(limit)}
        {usesHere === undefined ? '' : ` · ${tr('쓰는 앱 {n}', { n: apps.length })}${apps.length ? ` (${apps.join(', ')})` : ''}`}
      </span>
      {d.error !== undefined && <MutationError error={d.error} />}
      {stored.draft && !dirty && !old && canDeploy && <DraftBand draft={stored.draft} what={script.name} rev={sc.recordRevision} unit={tr('줄')} onResume={() => (setText(stored.draft!.value), stored.drop())} onDiscard={stored.drop} />}
      {d.data && !d.data.sourceAvailable && (
        <div className="note">
          {tr('이 버전의 원문을 읽을 수 없습니다')}
          {ver ? ` (digest ${ver.digest.slice(0, 12)} · ${ver.length} B)` : ''}.{old ? '' : tr(' 새 원문을 넣으면 새 버전으로 올립니다.')}
        </div>
      )}
      <div className="g2" style={{ gridTemplateColumns: 'minmax(0, 2fr) minmax(240px, 1fr)', alignItems: 'start' }}>
        <div className="editor">
          <div className="ed-head">
            <code>check.js</code>
            <span className="small muted">{old ? tr('읽기 전용') : tr('{lines}줄', { lines })}</span>
          </div>
          <textarea aria-label={tr('스크립트 원문')} spellCheck={false} value={source} readOnly={old || !canDeploy} onChange={(e) => setText(e.target.value)} style={{ minHeight: 280 }} />
          {diags && (
            <div className="ed-foot note er small" style={{ margin: 0, borderRadius: 0 }}>
              {diags.length === 0
                ? tr('문법 검사를 통과하지 못했습니다.')
                : diags.map((x, i) => (
                    <div key={i} className="mono">
                      {x.line > 0 ? `${x.line}:${x.column} ` : ''}
                      {x.message}
                    </div>
                  ))}
              <div>{tr('이 줄을 고치기 전에는 새 리비전 저장이 꺼집니다.')}</div>
            </div>
          )}
        </div>
        <ProbeRef caps={caps} />
      </div>
      {imp > 0 && <div className="note wa small">{tr('{line}행에 import가 있습니다. 모듈은 아직 받지 않아 저장이 거절됩니다. 필요한 코드를 이 파일 안에 넣어 주세요.', { line: imp })}</div>}
      {tooBig && <div className="note er small">{tr('원문이 정책의 최대 크기({limit})보다 큽니다.', { limit: fmtBytes(limit) })}</div>}
      <div className="row between" style={{ flexWrap: 'wrap', gap: 8 }}>
        <span className="row" style={{ gap: 8, flexWrap: 'wrap' }}>
          <button type="button" className="btn" onClick={downloadDts}>
            {tr('lifecycle.d.ts 받기')}
          </button>
          <button type="button" className="btn" disabled={!canDeploy || !source.trim()} title={!canDeploy ? NEED : undefined} onClick={() => void runCheck(source)}>
            {tr('문법 검사')}
          </button>
          <button type="button" className="btn" disabled={!canDeploy || !source.trim() || !policyOn} title={!canDeploy ? NEED : !policyOn ? tr('상태 검사 정책이 없거나 꺼져 있습니다') : tr('저장하기 전에 실행 중인 컨테이너 하나에 한 번 돌려 봅니다')} onClick={() => setTrial(true)}>
            {tr('시험 실행…')}
          </button>
          {checked?.source === source && checked.ok && <span className="small" style={{ color: 'var(--ok)' }}>{tr('문법 검사 통과')}</span>}
        </span>
        <button type="button" className="btn primary" disabled={!canDeploy || old || !dirty || m.busy || !policyOn || tooBig || failedSame} title={!policyOn ? tr('상태 검사 정책이 없거나 꺼져 있습니다') : undefined} onClick={save}>
          {tr('새 리비전 저장 (버전 {n})', { n: next })}
        </button>
      </div>
      <span className="small muted">{tr('입력을 멈추면 저장 때와 같은 문법 검사를 돌려 오류를 줄:열로 보여 줍니다. 시험 실행은 저장하지 않은 원문을 실행 중인 컨테이너 하나에 한 번 돌리고 결과만 보여 줍니다(기록·재시작 없음).')}</span>
      <span className="small muted">{tr('스크립트는 파일 하나입니다. TypeScript 원문은 받지 않고 lifecycle.d.ts로 편집기 자동 완성만 돕습니다. 결과는 검사 결과일 뿐이고 시작·종료·재시작은 담당 노드의 sfcd가 정책으로 정합니다.')}</span>
      {m.error !== undefined && !diags && <LcErr e={m.error} />}
      {m.op && <OpPanel op={m.op} onChange={(o: OpView) => (m.setOp(o), o.state === 'applied' && (void d.refresh(), onChanged()))} />}
      {trial && <TrialDialog tenant={tenant} source={source} uses={uses ?? []} onClose={() => setTrial(false)} />}
      {dlg && ver && (
        <RetireDeleteDialog
          kind={dlg}
          tenant={tenant}
          name={script.name}
          revision={ver.revision}
          expected={sc.recordRevision}
          uses={usesHere}
          onClose={() => setDlg(undefined)}
          onDone={() => {
            setRev(undefined);
            void d.refresh();
            onChanged();
          }}
        />
      )}
    </Card>
  );
}

/** probe 함수 다섯 설명. 정책에서 끈 probe는 회색 */
const PHASES: LifecyclePhase[] = ['readiness', 'liveness', 'startup', 'shutdown'];
const TRIAL_STATUS: Record<LifecycleTrialResult['status'], ['ok' | 'er' | 'un', () => string]> = { pass: ['ok', () => tr('통과')], fail: ['er', () => tr('실패')], unknown: ['un', () => tr('알 수 없음')] };
const TRIAL_REASON: Record<string, () => string> = {
  'lifecycle-disabled': () => tr('상태 검사 정책이 없거나 꺼져 있습니다.'),
  'no-running-task': () => tr('그 서비스에 실행 중인 컨테이너가 없습니다.'),
  'task-not-running': () => tr('고른 인스턴스가 실행 중이 아닙니다.'),
  'check-busy': () => tr('그 노드의 상태 검사가 동시 실행 한도에 찼습니다. 잠시 뒤 다시 해 보세요.'),
  'output-exceeded': () => tr('출력이 정책의 한도를 넘었습니다.'),
};

/** 저장 전 시험 실행(POST lifecycles/trial). 매개변수는 한 줄에 이름=값, 64개까지 */
export function trialParams(text: string): { value?: Record<string, string>; error?: string } {
  const out: Record<string, string> = {};
  for (const [i, raw] of text.split('\n').entries()) {
    const line = raw.trim();
    if (!line) continue;
    const eq = line.indexOf('=');
    if (eq <= 0) return { error: tr('{n}번째 줄: 이름=값 모양으로 적습니다.', { n: i + 1 }) };
    out[line.slice(0, eq).trim()] = line.slice(eq + 1).trim();
  }
  if (Object.keys(out).length > 64) return { error: tr('매개변수는 64개까지입니다.') };
  return { value: out };
}

function TrialDialog({ tenant, source, uses, onClose }: { tenant: string; source: string; uses: DLifecycleUse[]; onClose: () => void }) {
  const pairs = [...new Map(uses.filter((u) => u.app && u.service).map((u) => [`${u.app}/${u.service}`, u])).values()];
  const [app, setApp] = useState(pairs[0]?.app ?? '');
  const [service, setService] = useState(pairs[0]?.service ?? '');
  const [instance, setInstance] = useState('');
  const [phase, setPhase] = useState<LifecyclePhase>('readiness');
  const [params, setParams] = useState('');
  const [busy, setBusy] = useState(false);
  const [res, setRes] = useState<LifecycleTrialResult>();
  const [error, setError] = useState<unknown>();
  const p = trialParams(params);
  const run = async () => {
    setBusy(true);
    setError(undefined);
    setRes(undefined);
    try {
      setRes(await lifecycleTrial(tenant, { source, app: app.trim(), service: service.trim(), ...(instance.trim() ? { instance: instance.trim() } : {}), phase, ...(p.value && Object.keys(p.value).length ? { parameters: p.value } : {}) }));
    } catch (e) {
      setError(e);
    } finally {
      setBusy(false);
    }
  };
  const srcErr = error instanceof ApiError && error.code === 'LIFECYCLE_SOURCE_INVALID' ? error.message : undefined;
  return (
    <Dialog
      title={tr('시험 실행')}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose}>
            {tr('닫기')}
          </button>
          <button type="button" className="btn primary" disabled={busy || !app.trim() || !service.trim() || !!p.error} onClick={() => void run()}>
            {busy ? tr('실행 중…') : tr('한 번 실행')}
          </button>
        </>
      }
    >
      <p className="small muted" style={{ margin: 0 }}>
        {tr('지금 편집기의 원문(저장 안 함)을 그 서비스의 실행 중인 컨테이너 하나에 한 번 돌립니다. 결과는 기록하지 않고, 실패해도 재시작 같은 동작은 없습니다.')}
      </p>
      {pairs.length > 0 && (
        <Field label={tr('쓰는 곳에서 고르기')}>
          <select
            value={`${app}/${service}`}
            onChange={(e) => {
              const u = pairs.find((x) => `${x.app}/${x.service}` === e.target.value);
              if (u) (setApp(u.app ?? ''), setService(u.service ?? ''));
            }}
          >
            {!pairs.some((x) => x.app === app && x.service === service) && <option value={`${app}/${service}`}>{tr('직접 입력')}</option>}
            {pairs.map((u) => (
              <option key={`${u.app}/${u.service}`} value={`${u.app}/${u.service}`}>
                {u.app} / {u.service}
              </option>
            ))}
          </select>
        </Field>
      )}
      <div className="row" style={{ gap: 12, flexWrap: 'wrap', alignItems: 'flex-start' }}>
        <Field label={tr('앱')}>
          <input value={app} onChange={(e) => setApp(e.target.value)} style={{ width: 160 }} />
        </Field>
        <Field label={tr('서비스')}>
          <input value={service} onChange={(e) => setService(e.target.value)} style={{ width: 140 }} />
        </Field>
        <Field label={tr('인스턴스')} hint={tr('비우면 첫 번째')}>
          <input value={instance} onChange={(e) => setInstance(e.target.value)} style={{ width: 140 }} />
        </Field>
        <Field label={tr('단계')}>
          <select value={phase} onChange={(e) => setPhase(e.target.value as LifecyclePhase)}>
            {PHASES.map((x) => (
              <option key={x} value={x}>
                {x}
              </option>
            ))}
          </select>
        </Field>
      </div>
      <Field label={tr('매개변수')} hint={tr('한 줄에 이름=값, 64개까지')}>
        <textarea value={params} onChange={(e) => setParams(e.target.value)} spellCheck={false} style={{ minHeight: 60 }} />
      </Field>
      {p.error && <div className="note wa small">{p.error}</div>}
      {srcErr ? <div className="note er small mono">{srcErr}</div> : error !== undefined && <LcErr e={error} />}
      {res && (
        <div className="col" style={{ gap: 6 }}>
          <span className="row" style={{ gap: 8, flexWrap: 'wrap' }}>
            <Badge tone={TRIAL_STATUS[res.status]?.[0] ?? 'un'}>{TRIAL_STATUS[res.status]?.[1]() ?? res.status}</Badge>
            {res.node && <span className="small">{tr('노드 {n}', { n: nodeName(res.node) })}</span>}
            {res.instance && <span className="small mono">{res.instance}</span>}
            <span className="small muted">{res.durationMS} ms</span>
          </span>
          {res.reason && <div className="small">{TRIAL_REASON[res.reason]?.() ?? res.reason}</div>}
          <pre className="mono small" style={{ maxHeight: 240, overflow: 'auto', margin: 0, whiteSpace: 'pre-wrap' }}>{res.console || tr('(console 출력 없음)')}</pre>
          {res.consoleTruncated && <span className="small muted">{tr('출력이 정책의 한도에서 잘렸습니다.')}</span>}
        </div>
      )}
    </Dialog>
  );
}

function ProbeRef({ caps }: { caps: Set<string> }) {
  return (
    <div className="col" style={{ gap: 6 }}>
      <b className="small">{tr('probe 함수 다섯')}</b>
      {PROBES.map((p) => {
        const on = caps.has(p.id);
        return (
          <div key={p.id} className="small mono" style={on ? undefined : { color: 'var(--muted)', opacity: 0.6 }} title={on ? undefined : tr('정책에서 꺼짐')}>
            <b>probe.{p.id}</b>({p.args}) → {p.ret}
            {on ? '' : ` · ${tr('꺼짐')}`}
          </div>
        );
      })}
      <span className="small">
        {tr('돌려줄 값:')} <span className="mono">{'{status: "pass" | "fail" | "unknown", reason?}'}</span> {tr('· reason 한 줄 1KiB까지')}
      </span>
      <span className="small muted">{tr('정책에서 끈 probe는 회색으로 보이고 부르면 unknown입니다. 주소는 못 넣고 service 이름으로만 고릅니다. 시간 초과·메모리 초과·예외·잘못된 돌려줄 값은 모두 unknown입니다.')}</span>
    </div>
  );
}

function RetireDeleteDialog({ kind, tenant, name, revision, expected, uses, onClose, onDone }: { kind: 'retire' | 'delete'; tenant: string; name: string; revision: number; expected: number; uses?: DLifecycleUse[]; onClose: () => void; onDone: () => void }) {
  const m = useMutation();
  // 연 때의 버전·기록 revision을 고정한다
  const [body] = useState({ revision, expected });
  const del = kind === 'delete';
  const inUse = m.error instanceof ApiError && m.error.code === 'in-use';
  const apps = [...new Set((uses ?? []).filter((u) => u.kind !== 'build-job').map((u) => (u.standalone ? tr('{standalone}(단독 컨테이너)', { standalone: u.standalone }) : (u.app ?? '?'))))];
  return (
    <Dialog
      title={del ? tr('{name} 버전 {revision}{p2} 삭제할까요?', { name, revision, p2: eulReul(String(revision)) }) : tr('{name}{p1} 폐기할까요?', { name, p1: eulReul(name) })}
      danger
      width={420}
      onClose={onClose}
      footer={
        m.op ? (
          <button type="button" className="btn primary" onClick={onClose}>
            {tr('닫기')}
          </button>
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              {tr('취소')}
            </button>
            <button type="button" className="btn danger solid" disabled={m.busy || inUse || (del && (uses?.length ?? 0) > 0)} onClick={() => void m.run(del ? lifecyclePath(tenant, name) : `${lifecyclePath(tenant, name)}/retire`, body, del ? 'DELETE' : 'POST').then((o) => o?.state === 'applied' && onDone())}>
              {del ? tr('삭제') : tr('폐기')}
            </button>
          </>
        )
      }
    >
      {del ? (
        <p>{tr('이 버전 기록을 지웁니다. 되돌릴 수 없습니다.')}</p>
      ) : (
        <p>
          {uses === undefined ? '' : tr('쓰는 앱 {length}개는 지금 버전으로 계속 검사합니다. ', { length: apps.length })}
          {tr('새 앱은 이 스크립트를 고를 수 없습니다.')}
        </p>
      )}
      {del && ((uses?.length ?? 0) > 0 || inUse) && (
        <div className="note er">
          {name}
          {tr('는')} {apps.length ? tr('앱 {length}개({p1})', { length: apps.length, p1: apps.join(', ') }) : tr('빌드 작업')}
          {tr('가 써서 삭제할 수 없습니다. 먼저 폐기하고 앱에서 빼세요.')}
        </div>
      )}
      {del && uses === undefined && <span className="small muted">{tr('쓰는 앱을 읽을 수 없습니다. 쓰는 곳이 있으면 sfcd가 거절합니다.')}</span>}
      {m.error !== undefined && !inUse && <LcErr e={m.error} />}
      {m.op && <OpPanel op={m.op} onChange={(o: OpView) => (m.setOp(o), o.state === 'applied' && onDone())} />}
    </Dialog>
  );
}

const NAME = /^[a-z0-9][a-z0-9-]{0,62}$/;
function CreateScriptDialog({ tenant, taken, onClose, onDone }: { tenant: string; taken: string[]; onClose: () => void; onDone: (name: string) => void }) {
  const m = useMutation();
  const [name, setName] = useState('');
  const [tpl, setTpl] = useState('healthz');
  const [sent, setSent] = useState<{ name: string; body: Record<string, unknown> }>();
  const err = sent ? undefined : name && !NAME.test(name) ? tr('소문자·숫자·\'-\'로 씁니다.') : taken.includes(name) ? tr('이미 있는 이름입니다.') : undefined;
  const go = () => {
    const s = sent ?? { name, body: { source: TEMPLATES[tpl], expected: 0 } };
    setSent(s);
    void m.run(lifecyclePath(tenant, s.name), s.body, 'PUT').then((o) => o?.state === 'applied' && onDone(s.name));
  };
  const diags = diagsOf(m.error);
  return (
    <Dialog
      title={tr('상태 검사 스크립트 만들기')}
      onClose={onClose}
      footer={
        m.op ? (
          <button type="button" className="btn primary" onClick={onClose}>
            {tr('닫기')}
          </button>
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              {tr('취소')}
            </button>
            <button type="button" className="btn primary" disabled={(!name || !!err) && !sent} onClick={go}>
              {tr('만들기')}
            </button>
          </>
        )
      }
    >
      <Field label={tr('이름')} hint={tr('테넌트 안에서 하나 · 소문자·숫자·-')} error={err}>
        <input className="mono" value={name} onChange={(e) => setName(e.target.value.trim())} placeholder="redis-ping" disabled={!!sent} />
      </Field>
      <Field label={tr('시작 틀')} hint={tr('모두 export default async function check(req, probe) 로 시작합니다')}>
        <select value={tpl} onChange={(e) => setTpl(e.target.value)} disabled={!!sent}>
          {Object.keys(TEMPLATES).map((k) => (
            <option key={k} value={k}>
              {TEMPLATE_NAME[k]}
            </option>
          ))}
        </select>
      </Field>
      {diags ? <div className="note er small">{diags.map((x) => `${x.line > 0 ? `${x.line}:${x.column} ` : ''}${x.message}`).join(' · ') || tr('문법 검사를 통과하지 못했습니다.')}</div> : <LcErr e={m.error} />}
      {m.op && <OpPanel op={m.op} onChange={(o: OpView) => (m.setOp(o), o.state === 'applied' && onDone(sent!.name))} />}
    </Dialog>
  );
}

/** 정책 → 보여 줄 값 */
const secs = (ms: number) => (ms % 1000 ? `${ms} ms` : tr('{n}초', { n: ms / 1000 }));
const kib = (n: number) => (n % MiB === 0 ? `${n / MiB} MiB` : n % KiB === 0 ? `${n / KiB} KiB` : `${n} B`);

/** UI-91 상태 검사 정책 카드: 요약과 '정책 고치기…' */
function PolicyCard({ tenant, canDeploy, q, onChanged }: { tenant: string; canDeploy: boolean; q: ReturnType<typeof usePoll<{ configured: boolean; policy: LifecyclePolicyView } | undefined>>; onChanged: () => void }) {
  const [edit, setEdit] = useState(false);
  const p = q.data?.policy;
  const e = p?.execution;
  const off = CAPS.filter((c) => !e?.capabilities.includes(c));
  return (
    <Card
      title={<h2>{tr('상태 검사 정책')}{p && q.data?.configured ? ` · policy rev ${p.revision}` : ''}</h2>}
      actions={
        <button type="button" className="btn" disabled={!p || !canDeploy} title={canDeploy ? undefined : NEED} onClick={() => setEdit(true)}>
          {tr('정책 고치기…')}
        </button>
      }
    >
      {q.error !== undefined && <MutationError error={q.error} />}
      {q.data && !q.data.configured && <span className="small muted">{tr('정책이 아직 없습니다. 저장하면 아래 기본값으로 시작합니다.')}</span>}
      {p && e && (
        <KV
          items={[
            [tr('상태'), p.enabled ? tr('켜짐 · 스크립트를 올릴 수 있음') : tr('꺼짐 · 새 스크립트를 올릴 수 없음')],
            [tr('동시 실행'), tr('노드마다 {n}', { n: e.maxConcurrent })],
            [tr('시간'), secs(e.timeoutMS)],
            [tr('메모리'), tr('{v} (WASM 메모리 상한)', { v: kib(e.memoryBytes) })],
            [tr('진단 출력'), tr('{v} (console.log)', { v: kib(e.outputBytes) })],
            [tr('probe 응답'), kib(e.probeBytes)],
            [tr('원문 최대 크기'), kib(p.sourceBytes)],
            [
              tr('허용 probe'),
              <>
                {e.capabilities.join(' · ') || '—'}
                {off.length ? <span className="muted"> ({tr('{list} 꺼짐', { list: off.join(' · ') })})</span> : null}
              </>,
            ],
            [tr('모듈'), tr('아직 받지 않음 · import "sfc:이름" 자리만 있음')],
          ]}
        />
      )}
      <span className="small muted">{tr('예전 Go 판의 실행 방식·빌드 노드·툴체인·컴파일 캐시·모듈 잠금 칸은 없어졌습니다. 정책은 이 테넌트의 관리자가 바꿉니다.')}</span>
      {edit && p && q.data && (
        <PolicyDialog
          tenant={tenant}
          from={p}
          configured={q.data.configured}
          onClose={() => setEdit(false)}
          onDone={() => {
            void q.refresh();
            onChanged();
          }}
        />
      )}
    </Card>
  );
}

type Form = { enabled: boolean; source: string; concurrent: string; timeout: string; memory: string; output: string; probe: string; caps: string[] };
const formOf = (p: LifecyclePolicyView): Form => ({
  enabled: p.enabled,
  source: String(p.sourceBytes / KiB),
  concurrent: String(p.execution.maxConcurrent),
  timeout: String(p.execution.timeoutMS / 1000),
  memory: String(p.execution.memoryBytes / MiB),
  output: String(p.execution.outputBytes / KiB),
  probe: String(p.execution.probeBytes / KiB),
  caps: [...p.execution.capabilities],
});
/** 화면 값 → PUT 본문. 범위 밖이면 그 이유 */
export function policyBody(p: LifecyclePolicyView, v: Form): { body?: { enabled: boolean; sourceBytes: number; execution: LifecyclePolicyView['execution']; expected: number }; bad?: string } {
  const n = (s: string) => Number(s.trim());
  const sourceBytes = Math.round(n(v.source) * KiB);
  const maxConcurrent = n(v.concurrent);
  const timeoutMS = Math.round(n(v.timeout) * 1000);
  const memoryBytes = Math.round(n(v.memory) * MiB);
  const outputBytes = Math.round(n(v.output) * KiB);
  const probeBytes = Math.round(n(v.probe) * KiB);
  const bad =
    !(sourceBytes >= 1 && sourceBytes <= 256 * KiB) ? tr('원문 최대 크기는 256 KiB까지입니다.')
    : !(Number.isInteger(maxConcurrent) && maxConcurrent >= 1 && maxConcurrent <= 128) ? tr('동시 실행은 1~128입니다.')
    : !(timeoutMS >= 1 && timeoutMS <= 600_000) ? tr('시간은 10분(600초)까지입니다.')
    : !(memoryBytes >= 16 * MiB && memoryBytes <= 1024 * MiB) ? tr('메모리는 16~1024 MiB입니다.')
    : !(outputBytes >= 1 && outputBytes <= MiB && probeBytes >= 1 && probeBytes <= MiB) ? tr('진단 출력과 probe 응답은 1024 KiB까지입니다.')
    : v.caps.length === 0 ? tr('probe를 하나 이상 켜세요.')
    : undefined;
  if (bad) return { bad };
  // sfcd처럼 이름순(그래야 검토 화면에서 순서만 바뀐 것이 변경으로 보이지 않는다)
  const caps = CAPS.filter((c) => v.caps.includes(c)).sort();
  return { body: { enabled: v.enabled, sourceBytes, execution: { ...p.execution, maxConcurrent, timeoutMS, memoryBytes, outputBytes, probeBytes, capabilities: caps }, expected: p.revision } };
}

function PolicyDialog({ tenant, from, configured, onClose, onDone }: { tenant: string; from: LifecyclePolicyView; configured: boolean; onClose: () => void; onDone: () => void }) {
  const m = useMutation();
  const [v, setV] = useState<Form>(() => formOf(from));
  const [review, setReview] = useState<{ body: NonNullable<ReturnType<typeof policyBody>['body']>; diff: DiffLine[] }>();
  const { body, bad } = policyBody(from, v);
  const set = (k: keyof Form) => (e: { target: { value: string } }) => setV((x) => ({ ...x, [k]: e.target.value }));
  const toReview = () => {
    if (!body) return;
    const diff: DiffLine[] = [];
    const pair = (k: string, x: string, y: string) => (x === y ? diff.push({ op: ' ', text: `${k}: ${x}` }) : diff.push({ op: '-', text: `${k}: ${x}` }, { op: '+', text: `${k}: ${y}` }));
    const a = from.execution;
    const b = body.execution;
    pair('enabled', String(from.enabled), String(body.enabled));
    pair('source', kib(from.sourceBytes), kib(body.sourceBytes));
    diff.push({ op: ' ', text: 'execution:' });
    pair('  concurrency', String(a.maxConcurrent), String(b.maxConcurrent));
    pair('  timeout', secs(a.timeoutMS), secs(b.timeoutMS));
    pair('  memory', kib(a.memoryBytes), kib(b.memoryBytes));
    pair('  output', kib(a.outputBytes), kib(b.outputBytes));
    pair('  probeBytes', kib(a.probeBytes), kib(b.probeBytes));
    pair('  probe', `[${a.capabilities.join(', ')}]`, `[${b.capabilities.join(', ')}]`);
    setReview({ body, diff });
  };
  const rev = from.revision;
  return (
    <Dialog
      title={review ? tr('정책 변경 검토') : tr('상태 검사 정책 고치기')}
      width={560}
      onClose={onClose}
      footer={
        m.op ? (
          <button type="button" className="btn primary" onClick={onClose}>
            {tr('닫기')}
          </button>
        ) : review ? (
          <>
            <button type="button" className="btn" disabled={m.busy} onClick={() => setReview(undefined)}>
              {tr('이전')}
            </button>
            <button type="button" className="btn primary" disabled={m.busy} onClick={() => void m.run(`/t/${encodeURIComponent(tenant)}/lifecycle-policy`, review.body, 'PUT').then((o) => o?.state === 'applied' && onDone())}>
              {tr('저장')}
            </button>
          </>
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              {tr('취소')}
            </button>
            <button type="button" className="btn primary" disabled={!!bad} onClick={toReview}>
              {tr('검토')}
            </button>
          </>
        )
      }
    >
      {review ? (
        <>
          <span className="small muted mono">{configured ? `policy rev ${rev} → ${rev + 1}` : tr('새 정책 (rev 1)')}</span>
          <DiffView lines={review.diff} compact={false} />
          <span className="small muted">{tr('lifecycle-policy.yaml 모양: 최상위 source(원문 최대 크기)와 예약된 modules가 있습니다.')}</span>
        </>
      ) : (
        <>
          <label className="check">
            <input type="checkbox" checked={v.enabled} onChange={(e) => setV((x) => ({ ...x, enabled: e.target.checked }))} /> {tr('상태 검사 스크립트 쓰기 (끄면 새 스크립트를 올릴 수 없습니다)')}
          </label>
          <div className="g2">
            <Field label={tr('동시 실행 (노드마다)')}>
              <input inputMode="numeric" value={v.concurrent} onChange={set('concurrent')} />
            </Field>
            <Field label={tr('시간 (초)')}>
              <input inputMode="decimal" value={v.timeout} onChange={set('timeout')} />
            </Field>
            <Field label={tr('메모리 (MiB)')}>
              <input inputMode="numeric" value={v.memory} onChange={set('memory')} />
            </Field>
            <Field label={tr('원문 최대 크기 (KiB)')}>
              <input inputMode="numeric" value={v.source} onChange={set('source')} />
            </Field>
            <Field label={tr('진단 출력 (KiB)')}>
              <input inputMode="numeric" value={v.output} onChange={set('output')} />
            </Field>
            <Field label={tr('probe 응답 (KiB)')}>
              <input inputMode="numeric" value={v.probe} onChange={set('probe')} />
            </Field>
          </div>
          <Field label={tr('허용 probe')} group>
            <span className="row" style={{ gap: 12, flexWrap: 'wrap' }}>
              {CAPS.map((c) => (
                <label key={c} className="row nowrap mono" style={{ gap: 4 }}>
                  <input type="checkbox" style={{ width: 'auto', height: 'auto' }} checked={v.caps.includes(c)} onChange={(e) => setV((x) => ({ ...x, caps: e.target.checked ? [...x.caps, c] : x.caps.filter((y) => y !== c) }))} />
                  {c}
                </label>
              ))}
            </span>
          </Field>
          {bad && <div className="note er small">{bad}</div>}
        </>
      )}
      <LcErr e={m.error} />
      {m.op && <OpPanel op={m.op} onChange={(o: OpView) => (m.setOp(o), o.state === 'applied' && onDone())} />}
    </Dialog>
  );
}
