// SPDX-License-Identifier: Apache-2.0

// 노드 상세 › 엔진 탭 (UI-1E, 캔버스 v240·v241 NodeEngine).
// 엔진의 상태·설정·압박은 탭을 열거나 새로 읽을 때 그 노드에 물어 보인다(시스템 관리자).
// 컨테이너 표에는 로그 대기열의 담긴 크기와 읽히기 전에 버린 줄도 보인다.
import { useEffect, useState } from 'react';
import { Link } from 'react-router-dom';
import { changeNodeEngine, nodeEngine, type DEngineChange, type DEngineChangeResult, type DEngineLog, type DNodeEngine } from '../api/endpoints';
import type { NodeView } from '../api/types';
import { ConfirmDialog } from '../components/Dialog';
import { Badge, Card, Field, HelpBox, KV, type Tone } from '../components/ui';
import { tr } from '../i18n';
import { fmtBytes, fmtTime } from '../lib/format';
import { nodeName } from '../lib/nodeNames';
import { usePoll } from '../lib/usePoll';

/** 엔진 정보 › 빌드 칸 (캔버스 NodeEngineIx 표) */
export function engineBuild(node: NodeView): { tone: Tone; text: string; why?: string } {
  const b = node.build;
  if (!b) return { tone: 'un', text: tr('알 수 없음'), why: tr('클러스터가 아직 빌드 여부를 보고하지 않았습니다') };
  if (b.enabled) return { tone: 'ok', text: tr('받을 수 있음') };
  if (b.reason === 'ENGINE_BUILD_OFF') return { tone: 'wa', text: tr('꺼짐 · 엔진 설정'), why: tr('엔진 설정(node.yaml)에서 이미지 빌드를 껐습니다') };
  if (b.reason === 'WORKLOAD_OFF') return { tone: 'wa', text: tr('꺼짐 · 노드 역할'), why: tr('노드 설정에서 이 노드에 작업을 놓지 않게 했습니다') };
  return { tone: 'un', text: tr('알 수 없음'), why: tr('엔진에서 답을 받지 못했습니다') };
}

const PENDING = <span className="muted">{tr('아직 보고 없음')}</span>;

const pressure = (v: number) => (v < 0 ? '—' : `${v.toFixed(1)}%`);

/** 설정 한 칸: 파일의 값과 엔진이 시작할 때 읽은 값이 다르면 둘 다 보인다 */
function setting(e: DNodeEngine | undefined, pick: (s: DNodeEngine['settings']) => string) {
  if (!e) return PENDING;
  const want = pick(e.settings);
  const now = pick(e.applied);
  return want === now ? want : `${want} · ${tr('지금 적용된 값')} ${now}`;
}

/** 노드가 거절하거나 실패한 까닭 */
export function engineRefusal(r: DEngineChangeResult): string {
  const text: Record<string, string> = {
    'file-changed': tr('그 사이 설정 파일이 바뀌었습니다. 다시 읽고 저장하세요.'),
    'file-link': tr('설정 파일이 심볼릭 링크라서 고치지 않습니다.'),
    'file-unwritable': tr('설정 파일을 읽거나 쓸 수 없습니다.'),
    'file-layout': tr('설정 파일의 모양 때문에 고칠 수 없습니다. 직접 고치세요.'),
    'file-invalid': tr('설정 파일이 검사(sfcd check)를 통과하지 못합니다.'),
    value: tr('엔진이 받지 않는 값입니다.'),
    busy: tr('이 노드의 엔진을 다시 시작하는 중입니다.'),
    'restart-failed': tr('엔진이 다시 켜지지 않았습니다.'),
    failed: tr('엔진이 답하지 않았습니다.'),
    clock: tr('웹 서버와 이 노드의 시계가 1분 넘게 다릅니다.'),
    used: tr('이미 쓴 다시 시작 요청입니다. 다시 누르세요.'),
  };
  const why = text[r.code ?? ''] ?? r.code ?? '';
  return r.reason ? `${why} ${r.reason}` : why;
}

/** 대기열의 담긴 크기와 상한, 읽히기 전에 버린 줄 */
function logQueue(q: DEngineLog | undefined) {
  if (!q) return '-';
  if (q.busy) return `${tr('쓰는 중')} / ${fmtBytes(q.limit)}`;
  return (
    <>
      {fmtBytes(q.bytes)} / {fmtBytes(q.limit)}
      {q.dropped > 0 && <span className="small muted"> {tr('버림 {n}줄', { n: q.dropped })}</span>}
    </>
  );
}

/** 설정 바꾸기: node.yaml의 네 값만 고친다. 적용은 다시 시작한 뒤 */
function EngineEdit({ node, engine, done }: { node: string; engine: DNodeEngine; done: () => void }) {
  const s = engine.settings;
  const size = `${s.logSize % (1 << 20) === 0 ? `${s.logSize / (1 << 20)}MiB` : s.logSize}`;
  const [build, setBuild] = useState(s.build);
  const [quiet, setQuiet] = useState(s.quiet);
  const [wait, setWait] = useState(s.wait);
  const [queue, setQueue] = useState(size);
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState('');
  const change: DEngineChange = { action: 'save', digest: engine.fileDigest };
  if (build !== s.build) change.build = build;
  if (quiet !== s.quiet) change.quiet = quiet;
  if (wait !== s.wait) change.wait = wait;
  if (queue !== size) change.size = queue;
  const changed = Object.keys(change).length > 2;
  const save = async () => {
    setBusy(true);
    setMessage('');
    try {
      const r = await changeNodeEngine(node, change);
      if (r.code) setMessage(engineRefusal(r));
      else done();
    } catch {
      setMessage(tr('저장 결과를 받지 못했습니다. 다시 읽어 확인하세요.'));
    }
    setBusy(false);
  };
  return (
    <div className="col" style={{ gap: 8 }}>
      <label className="row" style={{ gap: 8 }}>
        <input type="checkbox" checked={build} onChange={(e) => setBuild(e.target.checked)} />
        {tr('이미지 빌드')}
      </label>
      <Field label={tr('로그 알림 대기')} hint="10ms–10s">
        <input value={quiet} onChange={(e) => setQuiet(e.target.value)} />
      </Field>
      <Field label={tr('로그 알림 최대 대기')} hint="≤ 1m">
        <input value={wait} onChange={(e) => setWait(e.target.value)} />
      </Field>
      <Field label={tr('컨테이너별 대기열 상한')} hint="256KiB–4GiB">
        <input value={queue} onChange={(e) => setQueue(e.target.value)} />
      </Field>
      {message && <div className="bn wa small">{message}</div>}
      <div>
        <button className="btn small" disabled={!changed || busy} onClick={save}>
          {tr('저장')}
        </button>
      </div>
    </div>
  );
}

/** 엔진 다시 시작: 무엇이 끊기는지 먼저 묻고, 끝날 때까지 지켜본다 */
function EngineRestart({ node, name, done }: { node: string; name: string; done: () => void }) {
  const [plan, setPlan] = useState<DEngineChangeResult>();
  const [running, setRunning] = useState(false);
  const [message, setMessage] = useState('');
  const ask = async () => {
    setMessage('');
    try {
      const r = await changeNodeEngine(node, { action: 'plan' });
      if (r.code) setMessage(engineRefusal(r));
      else setPlan(r);
    } catch {
      setMessage(tr('노드에서 답을 받지 못했습니다.'));
    }
  };
  const restart = async () => {
    setPlan(undefined);
    try {
      const r = await changeNodeEngine(node, { action: 'restart' });
      if (r.code) setMessage(engineRefusal(r));
      else setRunning(true);
    } catch {
      setMessage(tr('노드에서 답을 받지 못했습니다.'));
    }
  };
  useEffect(() => {
    if (!running) return;
    const timer = window.setInterval(async () => {
      try {
        const r = await changeNodeEngine(node, { action: 'status' });
        if (r.restarting) return;
        setRunning(false);
        setMessage(r.code ? engineRefusal(r) : tr('엔진을 다시 시작했습니다.'));
        done();
      } catch {
        // 다음 차례에 다시 묻는다
      }
    }, 2000);
    return () => window.clearInterval(timer);
  }, [running, node, done]);
  return (
    <div className="col" style={{ gap: 8 }}>
      <div>
        <button className="btn small" disabled={running} onClick={ask}>
          {running ? tr('다시 시작하는 중') : tr('엔진 다시 시작')}
        </button>
      </div>
      {message && <div className="bn info small">{message}</div>}
      {plan && (
        <ConfirmDialog title={tr('이 노드의 엔진을 다시 시작할까요?')} target={name} actionLabel={tr('다시 시작')} onConfirm={restart} onClose={() => setPlan(undefined)}>
          {tr('진행 중인 이미지 빌드 {builds}개와 열린 셸·exec {sessions}개가 끊깁니다. 컨테이너는 계속 돕니다.', { builds: plan.builds, sessions: plan.sessions })}
        </ConfirmDialog>
      )}
    </div>
  );
}

export function EngineTab({ node }: { node: NodeView }) {
  const build = engineBuild(node);
  // 크기 재기는 엔진이 오래 걸리므로 버튼을 누를 때 한 번만 한다(주기 읽기에는 넣지 않는다)
  const [disk, setDisk] = useState<{ node: string; busy?: boolean; use?: DNodeEngine['disk']; failed?: boolean }>();
  const { data, error, refresh } = usePoll((signal) => nodeEngine(node.id, false, signal), [node.id]);
  const size = disk?.node === node.id ? disk : undefined;
  const measure = async () => {
    setDisk({ node: node.id, busy: true });
    try {
      const r = await nodeEngine(node.id, true);
      setDisk({ node: node.id, use: r.disk, failed: r.diskFailed });
    } catch {
      setDisk({ node: node.id, failed: true });
    }
  };
  const e = error ? undefined : data;
  return (
    <div className="col" style={{ gap: 16 }}>
      <HelpBox terms={tr('엔진 (Seafield Engine, sfed) · 이벤트 열 (번호 붙은 엔진 이벤트) · 로그 대기열 (log queue) · 압박 (PSI, pressure) · OOM (메모리 부족 종료)')}>
        <b>{tr('이 화면은')}</b> {' '}{tr('이 노드에서 컨테이너를 돌리는 Seafield 엔진의 상태와 설정입니다. 엔진은 노드마다 하나이고 sfcd만 엔진에 접속합니다.')}</HelpBox>
      {!!error && <div className="bn info small">{tr('이 노드의 엔진 상태를 읽지 못했습니다. 노드가 응답하지 않거나, 예전 빌드이거나, 시스템 관리자가 아니면 읽을 수 없습니다.')}</div>}
      {e?.restartNeeded && <div className="bn wa small">{tr('설정 파일이 바뀌었지만 엔진은 예전 값으로 돌고 있습니다. 엔진을 다시 시작해야 적용됩니다.')}</div>}
      {e?.restartUnknown && (
        <div className="bn wa small">
          {tr('엔진을 다시 시작해야 하는지 알 수 없습니다.')} {e.restartUnknown}
        </div>
      )}
      {e?.fileUnread && <div className="bn wa small">{tr('지금 설정 파일을 읽지 못해 sfcd가 시작할 때의 설정을 보입니다.')}</div>}
      <Card title={tr('엔진 정보')}>
        <KV
          items={[
            [tr('이름 · 버전'), e ? `${e.name} · ${e.version}` : PENDING],
            [tr('API 버전'), e ? e.api : PENDING],
            [tr('부팅 ID (boot)'), e?.boot || PENDING],
            [tr('이벤트 열'), e ? `${tr('받은 번호')} ${e.event} · ${tr('처리 대기')} ${e.behind} · ${tr('빠진 구간')} ${e.gaps}` : PENDING],
            [tr('이미지 · 볼륨 · 네트워크'), e ? `${e.images} · ${e.volumes} · ${e.networks}` : PENDING],
            [
              tr('엔진 데이터 크기'),
              <span key="d">
                {size?.use
                  ? `${tr('이미지')} ${fmtBytes(size.use.images)} · ${tr('컨테이너')} ${fmtBytes(size.use.containers)} · ${tr('볼륨')} ${fmtBytes(size.use.volumes)} · ${tr('빌드 캐시')} ${fmtBytes(size.use.buildCache)} `
                  : ''}
                {size?.failed && <span className="small muted">{tr('엔진이 제때 끝내지 못했습니다.')} </span>}
                <button className="btn small" disabled={!e || size?.busy} onClick={measure}>
                  {size?.busy ? tr('재는 중') : tr('재기')}
                </button>
              </span>,
            ],
            [
              tr('빌드'),
              <span key="b">
                <Badge tone={build.tone}>{build.text}</Badge>
                {build.why && <span className="small muted"> {build.why}</span>}
                {node.build && !node.build.enabled && node.build.reason === 'WORKLOAD_OFF' && (
                  <>
                    {' '}
                    · <Link to={`/c/nodes/${encodeURIComponent(node.id)}`}>{tr('노드 상세 › 개요')}</Link>
                  </>
                )}
              </span>,
            ],
          ]}
        />
      </Card>
      <Card title={tr('엔진 설정')} actions={<span className="small muted">{tr('노드 설정(node.yaml) · 시스템 관리자')}</span>}>
        <KV
          items={[
            [tr('이미지 빌드'), setting(e, (s) => (s.build ? tr('켜짐') : tr('꺼짐')))],
            [tr('로그 알림 대기'), setting(e, (s) => s.quiet)],
            [tr('로그 알림 최대 대기'), setting(e, (s) => s.wait)],
            [tr('컨테이너별 대기열 상한'), setting(e, (s) => fmtBytes(s.logSize))],
          ]}
        />
        {e?.fileDigest && <EngineEdit key={e.fileDigest} node={node.id} engine={e} done={refresh} />}
        {e?.fileDigest && <EngineRestart key={node.id} node={node.id} name={nodeName(node.id)} done={refresh} />}
      </Card>
      <Card title={tr('메모리 · 압박 (컨테이너별)')}>
        {e ? (
          <table className="tbl">
            <thead>
              <tr>
                <th>{tr('컨테이너')}</th>
                <th>OOM</th>
                <th>CPU</th>
                <th>{tr('메모리')}</th>
                <th>IO</th>
                <th>{tr('로그 대기열')}</th>
              </tr>
            </thead>
            <tbody>
              {e.containers.map((c) => (
                <tr key={c.id}>
                  <td>{c.name}</td>
                  <td>
                    {c.oomKills}
                    {c.lastOom ? <span className="small muted"> {fmtTime(new Date(c.lastOom * 1000).toISOString())}</span> : null}
                  </td>
                  <td>{pressure(c.cpu)}</td>
                  <td>{pressure(c.memory)}</td>
                  <td>{pressure(c.io)}</td>
                  <td>{logQueue(c.log)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        ) : (
          <span className="small muted">{tr('컨테이너마다 메모리 부족 종료(OOM) 횟수와 CPU·메모리·IO 압박(PSI some avg10)을 보입니다. 엔진이 보고하면 채워집니다.')}</span>
        )}
        {e?.logsUnknown && <div className="small muted">{tr('이 엔진은 로그 대기열을 알려 주지 않습니다.')}</div>}
        {e?.logsFailed && <div className="small muted">{tr('로그 대기열을 읽지 못했습니다.')}</div>}
        {e?.logSince ? (
          <div className="small muted">
            {tr('버린 로그 줄은 엔진이 시작한 때부터 셉니다:')} {fmtTime(new Date(e.logSince * 1000).toISOString())}
          </div>
        ) : null}
        {e?.truncated && <div className="small muted">{tr('컨테이너가 많아 앞부분만 보입니다.')}</div>}
        <div className="small muted">{tr('엔진은 로그를 보관하지 않고, sfcd가 가져가 보관할 때까지만 둡니다. 상한을 넘으면 가장 오래된 줄부터 버리고, 버린 구간은 로그 화면에 ‘빠진 줄’로 보입니다.')}</div>
      </Card>
    </div>
  );
}
