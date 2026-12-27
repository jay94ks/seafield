// SPDX-License-Identifier: Apache-2.0

import { OpTarget } from './ObjectLink';
import { useCallback, useEffect, useRef, useState } from 'react';
import { Link, useParams } from 'react-router-dom';
import { api, ApiError, newOpId, reasonHeaders } from '../api/client';
import { opGet, toOp } from '../api/endpoints';
import { subscribeLive } from '../lib/live';
import type { DOp } from '../api/dto';
import { ResultCodeName, type OpView } from '../api/types';
import { useAuth } from '../auth/session';
import { fmtTime } from '../lib/format';
import { OpBadge } from './ui';
import { VersionChange } from './VersionChange';
import { ACTION_TITLE } from '../pages/opActionText';
import { ErrorBand } from './states';
import { shortSha } from '../lib/imageFresh';
import { LIMIT_LINK, opReason, reasonWithCode } from '../lib/reasonText';
import { tr } from '../i18n';

/** POST /ops 한 건의 내용. payload 키는 sfcd Go 필드 이름(PascalCase). */
export interface Change {
  action: string;
  payload?: unknown;
  /** 대상 자원의 현재 버전(CAS). 새로 만들 때는 0 */
  expected?: number;
  tenant?: string;
  /** 표시용 */
  target?: string;
  /** 작업 사유(X-SFC-Reason). op digest에 들어가 서명 원본과 함께 간다 */
  reason?: string;
}

export { ERROR_REASON } from '../lib/reasonText';

/**
 * 변경 한 건. 같은 의도(같은 다이얼로그)를 다시 보내면 같은 opId를 쓴다.
 * 응답이 불명이면 새 ID로 다시 제출하지 않고 같은 작업으로 결과를 묻거나 재개만 한다.
 */
type Method = 'POST' | 'PUT' | 'PATCH' | 'DELETE';
export interface McpCallResult {
  ok: boolean;
  server: string;
  tool: string;
  error?: string;
}

export function useMutation() {
  const { session } = useAuth();
  const opId = useRef<string>(newOpId());
  const last = useRef<{ path: string; body: Record<string, unknown>; method: Method; headers?: Record<string, string> }>();
  const [op, setOp] = useState<OpView>();
  const [error, setError] = useState<unknown>();
  const [busy, setBusy] = useState(false);
  /** op 없이 끝나는 응답(MCP 도구 호출 승인: {mcp:{ok, server, tool, error?}}) */
  const [mcp, setMcp] = useState<McpCallResult>();

  /** 전용 끝점(down, deploy, uploads abort 등)에 opId를 붙여 보낸다. */
  /** extra: 응답의 op 밖 칸(보관함 쓰기의 generated 등)을 그 자리에서 넘겨받는다. 이 훅은 그 칸을 들고 있지 않는다 */
  const run = useCallback(async (path: string, body: Record<string, unknown> = {}, method: Method = 'POST', extra?: (r: Record<string, unknown>) => void, headers?: Record<string, string>): Promise<OpView | undefined> => {
    setBusy(true);
    setError(undefined);
    last.current = { path, body, method, headers };
    try {
      const send = method === 'PUT' ? api.put : method === 'PATCH' ? api.patch : method === 'DELETE' ? api.del : api.post;
      // 작업 사유(X-SFC-Reason)는 POST에만 싣는다
      const r = headers && method === 'POST' && Object.keys(headers).length ? await api.postWith<{ op?: DOp; mcp?: McpCallResult }>(path, { ...body, opId: opId.current }, headers) : await send<{ op?: DOp; mcp?: McpCallResult }>(path, { ...body, opId: opId.current });
      extra?.(r as Record<string, unknown>);
      if (!r.op) {
        if (r.mcp) setMcp(r.mcp);
        return undefined;
      }
      const v = toOp(r.op);
      setOp(v);
      return v;
    } catch (e) {
      setError(e);
      return undefined;
    } finally {
      setBusy(false);
    }
  }, []);

  /** 일반 변경: POST /ops. rootRevision 0이면 데몬이 보내기 직전 값으로 채운다. */
  const submit = useCallback(
    (c: Change) =>
      run('/ops', {
        action: c.action,
        principal: session?.user.id ?? '',
        expected: c.expected ?? 0,
        payload: c.payload ?? {},
        rootRevision: 0,
        ...(c.tenant ? { tenant: c.tenant } : {}),
        ...(c.target ? { target: c.target } : {}),
      }, 'POST', undefined, c.reason ? reasonHeaders(c.reason) : undefined),
    [run, session],
  );

  /** 같은 opId·같은 내용으로 다시 보낸다(배포 이어 가기). */
  const again = useCallback(async () => {
    if (last.current) await run(last.current.path, last.current.body, last.current.method, undefined, last.current.headers);
  }, [run]);

  const reset = useCallback(() => {
    opId.current = newOpId();
    last.current = undefined;
    setOp(undefined);
    setError(undefined);
    setMcp(undefined);
  }, []);

  return { run, submit, again, op, setOp, error, busy, reset, opId: opId.current, mcp };
}

type Mutation = ReturnType<typeof useMutation>;
/** 답을 못 받은 요청(연결 끊김·5xx)만 결과를 모른다. 4xx는 데몬이 op를 만들기 전에 거절한 것 */
export const uncertain = (e: unknown) => e !== undefined && (!(e instanceof ApiError) || e.status >= 500);
/** 결과를 모르는 요청은 같은 opId·같은 본문으로, 거절·실패 뒤에는 새 opId로 */
export const sendOp = (m: Mutation, path: string, body: Record<string, unknown>, method: 'POST' | 'PUT' | 'PATCH' | 'DELETE' = 'POST') => {
  if (uncertain(m.error) || (m.op && ['unknown', 'pending', 'running'].includes(m.op.state))) return m.again();
  if (m.op || m.error !== undefined) m.reset();
  return m.run(path, body, method);
};

/** 배포 op의 앱 작업 글 (web-api 06). applied 뒤에만 뜻이 있다 */
export function rolloutText(op: OpView): string | undefined {
  const r = op.rollout;
  if (op.state !== 'applied' || !r) return undefined;
  const st = r.status ? tr(' (sfcd 상태 {status})', { status: r.status }) : '';
  switch (r.state) {
    case 'applying':
      return tr('sfcd가 배포를 받았고 앱 작업이 아직 진행 중입니다{st}. 끝나면 알림이 옵니다.', { st });
    case 'succeeded':
      return tr('앱 작업까지 끝났습니다.');
    case 'failed':
      return tr('sfcd는 배포를 받았지만 앱 작업이 실패했습니다{st}. 앱 화면과 노드 로그에서 이유를 보세요.', { st });
    case 'superseded':
      return tr('끝나기 전에 뒤 배포가 앱을 가져갔습니다.');
    case 'gone':
      return tr('끝나기 전에 앱이 내려갔습니다.');
    case 'unknown':
      return tr('일주일 동안 앱 작업을 읽지 못해 결과를 모릅니다. 앱 화면에서 확인하세요.');
  }
  return undefined;
}

/** 적용 중인 배포 op는 웹 감시가 앱 작업을 읽어 정할 때까지 op 실시간 ref가 올 때마다 다시 읽는다(시계 없음: 웹 감시가 op를 고칠 때 ref가 나간다) */
function useRolloutWatch(op: OpView, onChange?: (op: OpView) => void) {
  const watching = op.state === 'applied' && op.rollout?.state === 'applying' && !!onChange;
  const cb = useRef(onChange);
  cb.current = onChange;
  useEffect(() => {
    if (!watching) return;
    const ctl = new AbortController();
    const read = () => void opGet(op.id, ctl.signal).then((o) => cb.current?.(o), () => undefined);
    const off = subscribeLive({ match: (r) => r.kind === 'op' && (!r.name || r.name === op.id), onRefs: read, onResync: read });
    return () => (ctl.abort(), off());
  }, [watching, op.id]);
}

export function OpPanel({ op, onChange, onContinue }: { op: OpView; onChange?: (op: OpView) => void; onContinue?: () => Promise<void> }) {
  useRolloutWatch(op, onChange);
  const rollText = rolloutText(op);
  const [busy, setBusy] = useState<'' | 'result' | 'resume' | 'step' | 'continue'>('');
  const [error, setError] = useState<unknown>();
  const [stepOp, setStepOp] = useState<OpView>();
  // 단계 원본(<opId>.<n>)을 가진 작업: 배포, 보관함 쓰기(값 넣기·묶음 비밀번호)
  const isJob = op.action === 'deploy' || op.action === 'vault-value' || op.action === 'vault-password';
  // 단계 번호는 0부터. 데몬은 0이면 step을 생략한다.
  const stepNo = op.step ?? 0;
  const stepId = isJob ? `${op.id}.${stepNo}` : '';

  const ask = async (kind: 'result' | 'resume') => {
    setBusy(kind);
    setError(undefined);
    try {
      const r = await api.post<{ op: DOp }>(`/ops/${encodeURIComponent(op.id)}/${kind}`);
      onChange?.(toOp(r.op));
    } catch (e) {
      setError(e);
    } finally {
      setBusy('');
    }
  };
  const settleStep = async () => {
    setBusy('step');
    setError(undefined);
    try {
      const r = await api.post<{ op: DOp }>(`/ops/${encodeURIComponent(stepId)}/result`);
      setStepOp(toOp(r.op));
    } catch (e) {
      setError(e);
    } finally {
      setBusy('');
    }
  };
  const cont = async () => {
    if (!onContinue) return;
    setBusy('continue');
    setError(undefined);
    try {
      await onContinue();
      setStepOp(undefined);
    } finally {
      setBusy('');
    }
  };

  return (
    <div className="inset col" style={{ gap: 8 }} aria-live="polite">
      <div className="row between">
        <span className="row">
          <OpBadge state={op.state} rollout={op.rollout} />
          <b title={op.action}>{ACTION_TITLE[op.action] ?? op.action}</b>
          <OpTarget op={op} />
        </span>
        <Link to={`/system/ops?focus=${encodeURIComponent(op.id)}`} className="small">
          {tr('작업 기록에서 보기')}</Link>
      </div>
      <div className="small muted">
        {tr('작업 ID')}{' '}<code>{op.id}</code> {' '}{tr('· 제출')}{' '}{fmtTime(op.submittedAt)}
        {/* 결과 1에 데몬이 까닭 코드를 붙였으면(#1240) '버전 바뀜'이 아니므로 결과 이름을 붙이지 않는다 */}
        {op.resultCode !== undefined &&
          (op.resultCode === 1 && op.state === 'failed' && !casFailed(op)
            ? tr(' · 결과 {resultCode}', { resultCode: op.resultCode })
            : tr(' · 결과 {resultCode} ({p1})', { resultCode: op.resultCode, p1: ResultCodeName[op.resultCode] ?? '?' }))}
        {op.index ? tr(' · 위치 {index}', { index: op.index }) : ''}
        {op.steps ? tr(' · 단계 {p0}/{steps} 완료', { p0: op.state === 'applied' ? op.steps : stepNo, steps: op.steps }) : ''}
      </div>
      {op.action === 'deploy' && op.state === 'applied' && op.tenant && op.target?.startsWith('app/') && <VersionChange tenant={op.tenant} app={op.target.slice(4)} operation={op.id} />}
      {rollText && <div className="small" style={op.rollout?.state === 'failed' ? { color: 'var(--er)' } : undefined}>{rollText}</div>}
      {op.state === 'failed' && op.resultReason && (
        <div className="small" style={{ color: 'var(--er)' }}>
          {tr('조건이 맞지 않아 거절됐습니다. 같은 요청을 다시 보내도 같습니다. 이유(서버가 알려 준 그대로):')} <span className="mono">{reasonWithCode(op.resultReason, op.resultReasonCode)}</span>
        </div>
      )}
      {op.errorCode && op.state !== 'applied' && !op.errorCode.startsWith('result-') && (
        <div className="small">
          {opReason(op)}
          {LIMIT_LINK.has(op.errorCode) && op.tenant && (
            <>
              {' '}
              <Link to={`/t/${encodeURIComponent(op.tenant)}/settings/nodes`}>{tr('테넌트 설정 › 한도 →')}</Link>
            </>
          )}
        </div>
      )}
      {op.tagMoved && op.tagMoved.length > 0 && (
        <div className="col small" style={{ gap: 2 }}>
          {op.tagMoved.map((t) => (
            <span key={t.service}>
              <span className="mono">{t.service}</span>{' '}
              {t.refused ? (
                <span style={{ color: 'var(--wa)' }}>{tr('태그가 옮겨졌지만 재생성하지 못함: {code}', { code: t.refused })}</span>
              ) : (
                <span>{tr('태그가 옮겨져 새로 만듦')}</span>
              )}{' '}
              <span className="mono muted">
                {shortSha(t.from)} → {shortSha(t.to)}
              </span>
            </span>
          ))}
        </div>
      )}
      {op.state === 'unknown' && !isJob && (
        <>
          <div className="note un small">{tr('결과를 모릅니다. 같은 원 작업으로 결과를 다시 묻거나 명시적으로 재개하세요. 새 ID로 다시 제출하지 않습니다.')}</div>
          <div className="row">
            <button type="button" className="btn sm" disabled={!!busy} onClick={() => ask('result')}>
              {busy === 'result' ? tr('묻는 중…') : tr('결과 조회')}
            </button>
            <button type="button" className="btn sm" disabled={!!busy} onClick={() => ask('resume')}>
              {busy === 'resume' ? tr('재개 중…') : tr('재개')}
            </button>
          </div>
        </>
      )}
      {op.state === 'unknown' && isJob && op.errorCode !== 'input-unknown' && (
        <>
          <div className="note un small">
            {tr('{n}번째 단계(', { n: stepNo + 1 })}<code>{stepId}</code>{tr(')의 결과를 모릅니다. 먼저 그 단계의 결과를 조회해 정산한 뒤, 같은 작업으로 다시 보내면 다음 단계부터 이어 갑니다.')}</div>
          {stepOp && (
            <div className="row small">
              <OpBadge state={stepOp.state} /> {stepOp.action} · {stepOp.state === 'unknown' ? tr('아직 원 결과를 찾지 못했습니다(미실행 증거 아님). 잠시 뒤 다시 물어보세요.') : tr('정산됐습니다.')}
            </div>
          )}
          <div className="row">
            <button type="button" className="btn sm" disabled={!!busy || !stepId} onClick={settleStep}>
              {busy === 'step' ? tr('묻는 중…') : tr('{p0}번째 단계 결과 조회', { p0: stepNo + 1 })}
            </button>
            <button
              type="button"
              className="btn sm primary"
              disabled={!!busy || !onContinue || !stepOp || stepOp.state === 'unknown'}
              title={!onContinue ? tr('이 화면에서는 이어 갈 수 없습니다. 배포 화면에서 같은 원문으로 이어 가세요.') : !stepOp ? tr('먼저 단계 결과를 조회해 주세요.') : undefined}
              onClick={cont}
            >
              {busy === 'continue' ? tr('이어 가는 중…') : tr('같은 작업으로 이어 가기')}
            </button>
          </div>
        </>
      )}
      {error ? <ErrorBand error={error} what={tr('작업 상태를 묻지 못했습니다')} /> : null}
    </div>
  );
}

/** 변경 실패 오류를 사람이 읽을 문장으로 */
export function MutationError({ error }: { error: unknown }) {
  const { tenant } = useParams();
  if (!error) return null;
  const what = error instanceof ApiError && error.code === 'op-conflict' ? tr('같은 작업 ID로 다른 내용이 이미 제출됐습니다. 창을 닫고 다시 시작해 주세요.') : tr('변경을 보내지 못했습니다');
  const code = error instanceof ApiError ? error.code : '';
  return (
    <>
      <ErrorBand error={error} what={what} />
      {LIMIT_LINK.has(code) && tenant && (
        <Link className="small" to={`/t/${encodeURIComponent(tenant)}/settings/nodes`}>
          {tr('테넌트 설정 › 한도 →')}
        </Link>
      )}
    </>
  );
}

/** op가 조건 불일치(버전 바뀜)로 실패했는지 */
/** 결과 1(조건 불일치)이고 데몬이 따로 까닭 코드를 붙이지 않았을 때만 '그사이 바뀜'으로 본다(#1240 VOLUME_CREATE_REFUSED 등) */
export const casFailed = (op?: OpView) => op?.state === 'failed' && op.resultCode === 1 && (!op.errorCode || op.errorCode.startsWith('result-'));
