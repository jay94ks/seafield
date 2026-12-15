// SPDX-License-Identifier: Apache-2.0

// 노드의 호스트 경로를 치는 칸 + '찾아보기'(폴더 선택기). 폴더 이름은 사용자가 펼칠 때만 그 노드에 물어 읽는다(폴링 없음,
// 서버가 아무것도 저장하지 않음). 노드가 답하지 못하면(옛 빌드 등) 찾아보기는 안내만 하고 직접 입력은 그대로 된다.
import { useEffect, useState } from 'react';
import { ApiError } from '../api/client';
import { nodeDirs, type DNodeDirs } from '../api/endpoints';
import { tr } from '../i18n';

/** 이름과 경로 이어 붙이기: / 아래는 /이름 */
export const joinDir = (dir: string, name: string) => (dir === '/' ? `/${name}` : `${dir}/${name}`);
export const parentDir = (dir: string) => (dir.lastIndexOf('/') <= 0 ? '/' : dir.slice(0, dir.lastIndexOf('/')));

/** 흔한 시작 자리(마운트 지점 먼저). 모두 절대 경로이고 중복은 없다 */
export function startPlaces(mounts: string[] = []): string[] {
  const own = mounts.filter((m) => m.startsWith('/') && m !== '/' && !m.startsWith('/boot') && !m.startsWith('/var/lib/docker'));
  return [...new Set([...own, '/mnt', '/srv', '/media'])];
}

/**
 * 경로가 별도 마운트 위가 아닌가(= 시스템 디스크 위). mounts가 없으면(디스크 목록을 못 읽음) 알 수 없어 false.
 * '/'의 마운트는 세지 않는다.
 */
export function onSystemDisk(path: string, mounts?: string[]): boolean {
  if (!mounts || !path.startsWith('/')) return false;
  return !mounts.some((m) => m !== '/' && (path === m || path.startsWith(`${m}/`)));
}

/** 노드가 폴더 목록을 못 준다고 답한 오류인가(503 unavailable 포함) */
const unavailable = (e: unknown) => e instanceof ApiError && (e.code === 'unavailable' || e.code === 'disconnected' || e.status === 503);

export function HostPathInput({
  node,
  value,
  onChange,
  placeholder,
  disabled,
  mounts,
  mono = true,
  id,
}: {
  node: string;
  value: string;
  onChange: (v: string) => void;
  placeholder?: string;
  disabled?: boolean;
  /** 이 노드의 마운트 지점들(추천 시작 자리와 '마운트 아님' 표시에 쓴다) */
  mounts?: string[];
  mono?: boolean;
  id?: string;
}) {
  const [open, setOpen] = useState(false);
  const [dir, setDir] = useState('');
  return (
    <span className="col" style={{ gap: 6, alignItems: 'stretch' }}>
      <span className="row" style={{ gap: 6 }}>
        <input id={id} className={mono ? 'mono' : undefined} style={{ flex: 1 }} value={value} onChange={(e) => onChange(e.target.value.trim())} placeholder={placeholder} disabled={disabled} />
        <button
          type="button"
          className="btn"
          disabled={disabled || !node}
          aria-expanded={open}
          onClick={() => {
            setOpen(!open);
            setDir(value.startsWith('/') && value !== '/' ? parentDir(value) : '');
          }}
        >
          {tr('찾아보기')}
        </button>
      </span>
      {open && <DirBrowser node={node} dir={dir} setDir={setDir} mounts={mounts} onPick={(p) => (onChange(p), setOpen(false))} />}
    </span>
  );
}

function DirBrowser({ node, dir, setDir, mounts, onPick }: { node: string; dir: string; setDir: (d: string) => void; mounts?: string[]; onPick: (p: string) => void }) {
  const [page, setPage] = useState<DNodeDirs>();
  const [err, setErr] = useState<'unavailable' | 'missing' | 'invalid' | 'other'>();
  const [loading, setLoading] = useState(false);
  // 폴더를 바꿀 때만 한 번 읽는다. '더 보기'는 다음 페이지를 이어 붙인다
  useEffect(() => {
    if (!dir) {
      setPage(undefined);
      setErr(undefined);
      return;
    }
    const ctl = new AbortController();
    setLoading(true);
    setErr(undefined);
    setPage(undefined);
    nodeDirs(node, dir, undefined, ctl.signal)
      .then((p) => !ctl.signal.aborted && setPage(p))
      .catch((e: unknown) => {
        if (ctl.signal.aborted) return;
        setErr(unavailable(e) ? 'unavailable' : e instanceof ApiError && e.code === 'missing' ? 'missing' : e instanceof ApiError && e.code === 'invalid' ? 'invalid' : 'other');
      })
      .finally(() => !ctl.signal.aborted && setLoading(false));
    return () => ctl.abort();
  }, [node, dir]);
  const loadMore = () => {
    if (!page?.next) return;
    void nodeDirs(node, dir, page.next)
      .then((p) => setPage((cur) => (cur ? { ...p, dirs: [...cur.dirs, ...p.dirs] } : p)))
      .catch(() => setErr('other'));
  };
  const crumbs = dir ? dir.split('/').filter(Boolean) : [];
  return (
    <div className="card" style={{ padding: 8, display: 'flex', flexDirection: 'column', gap: 6 }} role="group" aria-label={tr('폴더 찾아보기')}>
      <span className="row" style={{ gap: 4, flexWrap: 'wrap', alignItems: 'center' }}>
        <button type="button" className="btn small" onClick={() => setDir('')}>
          {tr('시작 자리')}
        </button>
        {dir && (
          <button type="button" className="btn small" onClick={() => setDir('/')}>
            /
          </button>
        )}
        {crumbs.map((c, i) => (
          <button key={i} type="button" className="btn small mono" onClick={() => setDir(`/${crumbs.slice(0, i + 1).join('/')}`)}>
            {c}
          </button>
        ))}
      </span>
      {!dir && (
        <span className="row" style={{ gap: 6, flexWrap: 'wrap' }}>
          {startPlaces(mounts).map((p) => (
            <button key={p} type="button" className="btn mono" onClick={() => setDir(p)}>
              {p}
            </button>
          ))}
          <button type="button" className="btn mono" onClick={() => setDir('/')}>
            /
          </button>
        </span>
      )}
      {dir && loading && <span className="muted">{tr('읽는 중…')}</span>}
      {err === 'unavailable' && <span className="hint">{tr('이 노드는 폴더 찾아보기에 답하지 못합니다(옛 버전이거나 응답이 없음). 경로를 직접 입력하세요.')}</span>}
      {err === 'missing' && <span className="hint">{tr('이 폴더는 없습니다. 상위 폴더에서 고르거나 직접 입력하세요.')}</span>}
      {err === 'invalid' && <span className="hint">{tr('이 경로는 찾아볼 수 없는 곳입니다(/proc, /sys, /dev, /run, sfcd 상태 폴더).')}</span>}
      {err === 'other' && <span className="hint">{tr('폴더 목록을 읽지 못했습니다. 경로를 직접 입력하세요.')}</span>}
      {page && (
        <>
          <ul className="plain" style={{ listStyle: 'none', margin: 0, padding: 0, maxHeight: 220, overflowY: 'auto' }}>
            {page.dirs.map((d) => (
              <li key={d.name}>
                <button type="button" className="btn ghost mono" style={{ width: '100%', justifyContent: 'flex-start' }} onClick={() => setDir(joinDir(dir, d.name))}>
                  {d.name}
                  {d.mounted ? <span className="muted"> · {tr('마운트됨')}</span> : null}
                </button>
              </li>
            ))}
            {!page.dirs.length && <li className="muted">{tr('하위 폴더가 없습니다.')}</li>}
          </ul>
          {page.truncated && <span className="hint">{tr('이 폴더는 항목이 많아 일부만 보여요. 경로를 직접 입력하세요.')}</span>}
          {page.next && (
            <button type="button" className="btn small" onClick={loadMore}>
              {tr('더 보기')}
            </button>
          )}
        </>
      )}
      {dir && (
        <span className="row" style={{ gap: 6 }}>
          <button type="button" className="btn primary" disabled={dir === '/'} onClick={() => onPick(dir)}>
            {tr('이 폴더 선택')}
          </button>
          <span className="muted">{tr('없는 하위 경로는 선택한 뒤 칸에서 이어 적으면 됩니다.')}</span>
        </span>
      )}
    </div>
  );
}

/** 시스템 디스크 위 경로 경고 + 확인(저장 경로 전용). 확인해야 다음으로 간다 */
export function SystemDiskWarn({ path, mounts, ack, onAck, disabled }: { path: string; mounts?: string[]; ack: boolean; onAck: (v: boolean) => void; disabled?: boolean }) {
  if (!path || !onSystemDisk(path, mounts)) return null;
  return (
    <div className="bn warn" role="alert">
      <div>{tr('이 경로는 따로 마운트한 디스크가 아니라 시스템 디스크 위에 있습니다. 데이터가 쌓이면 시스템 디스크가 차서 노드가 멈출 수 있습니다.')}</div>
      <label className="check">
        <input type="checkbox" checked={ack} disabled={disabled} onChange={(e) => onAck(e.target.checked)} /> {tr('알고 있습니다. 이 경로로 계속합니다')}
      </label>
    </div>
  );
}
