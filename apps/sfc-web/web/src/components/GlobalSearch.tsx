// SPDX-License-Identifier: Apache-2.0

// 전체 찾기 오버레이(Ctrl/⌘+K, 캔버스 v224 StartSearch UI-10A). 열 때 내 권한으로 읽을 수 있는 목록을 모아 이름으로 찾는다.
// 찾기 전용 끝점은 없어 기존 목록 API를 묶는다. 하나가 실패해도 나머지로 찾는다.
import { loadImageCatalog } from '../lib/imageCatalog';
import { useEffect, useMemo, useRef, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import { appPath, apps, networks, nodesOverview, users, volumes } from '../api/endpoints';
import { ingress } from '../api/ingress';
import { useAuth, useSession } from '../auth/session';
import { clusterItems, tenantItems } from '../layout/TopBar';
import { extraScreens, screenHits } from '../lib/screens';
import { ingressHits, searchHits, type Hit, type HitKind } from '../lib/search';
import { HEALTH } from './ui';
import { paths } from '../lib/paths';
import { actionHits } from '../lib/actions';
import { loadRecent, saveRecent, type RecentHit } from '../lib/recent';
import { tr } from '../i18n';

const KIND_TEXT: Record<HitKind, string> = { 앱: tr('앱'), 노드: tr('노드'), 망: tr('망'), 인그레스: tr('인그레스'), '데이터 저장소': tr('데이터 저장소'), 이미지: tr('이미지'), 테넌트: tr('테넌트'), 사용자: tr('사용자'), '작업 ID': tr('작업 ID'), 화면: tr('화면'), 동작: tr('동작') };

function useHits(open: boolean) {
  const session = useSession();
  const admin = session.user.systemAdmin;
  const { tenant } = useAuth();
  const [hits, setHits] = useState<Hit[]>([]);
  const [loading, setLoading] = useState(false);
  useEffect(() => {
    if (!open) return;
    const ac = new AbortController();
    const s = ac.signal;
    const tenants = session.tenants.map((t) => t.id);
    const base: Hit[] = [
      // 화면 결과는 왼쪽 메뉴와 같은 표에서 만든다(lib/screens.ts)
      ...(admin ? screenHits(clusterItems(), tr('클러스터')) : []),
      ...(tenant ? screenHits(tenantItems(tenant), tr('테넌트 {t}', { t: tenant })) : []),
      ...extraScreens(!!admin, tenant),
      ...tenants.flatMap((t): Hit[] => [
        { kind: '테넌트', label: t, sub: session.tenants.find((x) => x.id === t)?.role === 'viewer' ? tr('읽기') : undefined, to: `/t/${encodeURIComponent(t)}/settings` },
        { kind: '화면', label: tr('테넌트 › {t} › 권한', { t }), to: `/t/${encodeURIComponent(t)}/settings` },
        { kind: '화면', label: tr('테넌트 › {t} › 허용 노드', { t }), to: `/t/${encodeURIComponent(t)}/settings/nodes` },
      ]),
      ...actionHits(
        tenants.filter((t) => session.tenants.find((x) => x.id === t)?.role !== 'viewer'),
        !!admin,
      ),
    ];
    setHits(base);
    const add = (more: Hit[]) => !s.aborted && setHits((h) => [...h, ...more]);
    // 이 실행의 남은 요청 수(취소된 실행은 화면 상태를 건드리지 않는다)
    let pending = 0;
    const job = (p: Promise<Hit[]>) => {
      pending++;
      setLoading(true);
      void p
        .then(add, () => undefined)
        .finally(() => {
          pending--;
          if (!s.aborted) setLoading(pending > 0);
        });
    };
    for (const t of tenants.slice(0, 20)) {
      job(apps(t, s).then((p) => p.items.map((a): Hit => ({ kind: '앱', label: a.app, sub: `${t} · ${(HEALTH[a.health] ?? HEALTH.unknown)[1]}`, to: appPath(t, a.app), tenant: t }))));
      job(networks(t, s).then((p) => p.items.map((n): Hit => ({ kind: '망', label: n.name, sub: tr('{t} · 노드 {length}', { t, length: n.nodes.length }), to: paths.network(t, n.name), tenant: t }))));
      job(volumes(t, s).then((p) => p.items.map((v): Hit => ({ kind: '데이터 저장소', label: v.name, sub: t, to: paths.volume(t, v.name), tenant: t }))));
      job(loadImageCatalog(t, false, s).then((c) => c.groups.flatMap((g) => (g.page?.items ?? []).flatMap((i) => (i.tags.length ? i.tags : ['']).map((tag): Hit => ({ kind: '이미지', label: tag ? `${i.repository}:${tag}` : i.repository, sub: t, to: `/t/${encodeURIComponent(t)}/images`, tenant: t, keys: g.reg.id }))))));
    }
    job(
      ingress({}, s).then((v) => ingressHits(v, !!admin)),
    );
    if (admin) {
      job(nodesOverview(s).then((o) => o.nodes.map((n): Hit => ({ kind: '노드', label: n.id, sub: n.endpoint, to: `/c/nodes/${encodeURIComponent(n.id)}` }))));
      job(users(s).then((p) => p.items.map((u): Hit => ({ kind: '사용자', label: u.username, sub: u.enabled ? undefined : tr('꺼짐'), to: '/c/users', keys: u.id }))));
    }
    return () => ac.abort();
  }, [open, admin, tenant, session.tenants]);
  return { hits, loading };
}

export function GlobalSearch({ onClose }: { onClose: () => void }) {
  const [q, setQ] = useState('');
  const [sel, setSel] = useState(0);
  const { hits, loading } = useHits(true);
  const navigate = useNavigate();
  const { setTenant, tenant: current, session } = useAuth();
  const user = session?.user.username ?? '';
  const [recent] = useState<RecentHit[]>(() => loadRecent(user, current));
  const found = useMemo(() => searchHits(hits, q), [hits, q]);
  // 비어 있으면 최근에 연 것을 보여준다(이름과 경로만 저장)
  const showingRecent = !q.trim() && recent.length > 0;
  const shown: Hit[] = showingRecent ? recent : found;
  const list = useRef<HTMLDivElement>(null);
  useEffect(() => setSel(0), [q]);
  useEffect(() => {
    list.current?.querySelector<HTMLElement>('[aria-selected="true"]')?.scrollIntoView({ block: 'nearest' });
  }, [sel]);
  const go = (h?: Hit) => {
    if (!h) return;
    if (h.tenant) setTenant(h.tenant);
    if (h.kind !== '작업 ID') saveRecent(user, h.tenant ?? current, h);
    navigate(h.to);
    onClose();
  };
  return (
    <div className="gs-back" role="presentation" onMouseDown={(e) => e.target === e.currentTarget && onClose()}>
      <div className="gs" role="dialog" aria-modal="true" aria-label={tr('전체 찾기')}>
        <div className="gs-in">
          <span className="muted" aria-hidden>
            ⌕
          </span>
          <input
            autoFocus
            value={q}
            placeholder={tr('앱·노드·망·인그레스·데이터 저장소·이미지·테넌트·사용자·작업 ID·화면')}
            aria-label={tr('찾을 이름')}
            role="combobox"
            aria-expanded={shown.length > 0}
            aria-controls="gs-list"
            onChange={(e) => setQ(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Escape') onClose();
              else if (e.key === 'ArrowDown') (e.preventDefault(), setSel((i) => Math.min(i + 1, shown.length - 1)));
              else if (e.key === 'ArrowUp') (e.preventDefault(), setSel((i) => Math.max(i - 1, 0)));
              else if (e.key === 'Enter' && !e.nativeEvent.isComposing) go(shown[sel]);
            }}
          />
          <button type="button" className="btn sm" onClick={onClose} aria-label={tr('닫기')}>
            {tr('닫기')}
          </button>
        </div>
        <div className="gs-list" id="gs-list" role="listbox" ref={list}>
          {showingRecent && <div className="gs-empty muted small">{tr('최근에 연 것')}</div>}
          {shown.map((h, i) => (
            <div key={`${h.kind}/${h.label}/${h.to}/${h.sub ?? ''}`} role="option" aria-selected={i === sel} className={`gs-row${i === sel ? ' on' : ''}`} onMouseEnter={() => setSel(i)} onMouseDown={(e) => (e.preventDefault(), go(h))}>
              <span className="muted">{KIND_TEXT[h.kind]}</span>
              <span className="gs-label">{h.label}</span>
              <span className="muted small">{h.sub}</span>
            </div>
          ))}
          {q.trim() && !shown.length && <div className="gs-empty muted small">{loading ? tr('목록을 읽는 중…') : tr('찾는 이름이 없습니다.')}</div>}
        </div>
        <div className="gs-foot muted">{tr('↑↓ 고르기 · Enter 열기 · 내 권한으로 볼 수 있는 것만')}{loading ? tr(' · 목록을 읽는 중…') : ''}</div>
      </div>
    </div>
  );
}

/** Ctrl/⌘+K로 열고 닫는다 */
export function useSearchHotkey(setOpen: (f: (o: boolean) => boolean) => void) {
  useEffect(() => {
    const on = (e: KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && !e.altKey && !e.shiftKey && e.key.toLowerCase() === 'k') {
        e.preventDefault();
        setOpen((o) => !o);
        return;
      }
      // '/'는 글을 쓰는 칸 밖에서만 (캔버스 v2 Shell 위쪽 막대)
      const el = e.target as HTMLElement | null;
      const typing = !!el && (el.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(el.tagName));
      if (e.key === '/' && !e.ctrlKey && !e.metaKey && !e.altKey && !typing) {
        e.preventDefault();
        setOpen(() => true);
      }
    };
    window.addEventListener('keydown', on);
    return () => window.removeEventListener('keydown', on);
  }, [setOpen]);
}
