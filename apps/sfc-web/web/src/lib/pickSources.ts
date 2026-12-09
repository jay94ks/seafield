// SPDX-License-Identifier: Apache-2.0

// 공통 선택 다이얼로그(Selector)에 넘길 종류별 목록. 목록은 실시간으로 다시 읽는다.
// 종류별로 보이는 것·고를 수 있는 범위는 캔버스 Selector ⑦ 표를 따른다.

import { nodeName } from './nodeNames';
import { dashboard, tenantList } from '../api/endpoints';
import type { NetworkView, NodeView, StorageRoot, UserRecord } from '../api/types';
import type { PickKind, SelItem } from '../components/Selector';
import type { NamedAddr } from '../components/AddressPicker';
import { addrText, isAddr, parseAddr } from './addr';
import { PHASE } from '../components/ui';
import { useSession } from '../auth/session';
import { tr } from '../i18n';
import { ago, fmtBytes, pct } from './format';
import { serversLive, tenantsLive } from './liveTopics';
import { usePoll } from './usePoll';

export const NODE_KIND: PickKind = { noun: tr('노드'), search: tr('찾기 (이름 · 주소 · 라벨)'), recentKey: 'node' };
export const TENANT_KIND: PickKind = { noun: tr('테넌트'), search: tr('찾기 (이름)'), recentKey: 'tenant' };
export const NETWORK_KIND: PickKind = { noun: tr('망'), search: tr('찾기 (이름 · 대역 · 노드)'), recentKey: 'network' };

export const DISK_KIND: PickKind = { noun: tr('디스크'), search: tr('찾기 (장치 · 라벨 · 마운트 위치)'), recentKey: 'disk' };
export const ROOT_KIND: PickKind = { noun: tr('저장 경로'), search: tr('찾기 (노드 · 이름 · 경로)'), recentKey: 'storage-root' };

/** 저장 경로: 노드별 이름 · 경로 · 한도. withNode면 노드로 묶고 칸에 '노드 · 이름'으로 보인다. id는 기본 이름 */
export function rootItem(r: StorageRoot, opts: { id?: string; withNode?: boolean; keep?: boolean } = {}): SelItem {
  const limit = r.capacityBytes ? tr('한도 {fmtBytes}', { fmtBytes: fmtBytes(r.capacityBytes) }) : r.capacityBytes === 0 ? tr('한도 없음') : undefined;
  const disabled = opts.keep ? undefined : r.draining ? tr('비우는 중') : r.closed ? tr('닫힘') : r.allowed === false ? tr('이 테넌트에 허용 안 됨') : undefined;
  return {
    id: opts.id ?? r.name,
    label: opts.withNode ? `${nodeName(r.node)} · ${r.name}` : undefined,
    group: opts.withNode ? nodeName(r.node) : undefined,
    badges: r.isDefault ? [{ tone: 'tag', text: tr('기본') }] : undefined,
    meta: [r.path, limit].filter(Boolean).join(' · '),
    disabled,
    keywords: `${r.node} ${nodeName(r.node)} ${r.path}`,
  };
}

/** 사용자: 직접 쓰기는 아이디 형식만 본다(없는 사람은 초대 링크로) */
export const USER_KIND: PickKind = { noun: tr('사용자'), search: tr('찾기 (이름 · ID)'), recentKey: 'user', free: (t) => (/^\S{1,128}$/.test(t) ? undefined : tr('공백 없는 사용자 ID를 씁니다')) };

/** 사용자: 이름 · 최근 접속 · 권한. 꺼진 계정은 흐리게 */
export function userItems(list: UserRecord[], opts: { keep?: string } = {}): SelItem[] {
  return list.map((u): SelItem => {
    const last = u.credentials.map((c) => c.lastUsedAt).filter((x): x is string => !!x).sort().pop();
    return {
      id: u.id,
      label: u.username,
      badges: u.systemAdmin ? [{ tone: 'pr', text: tr('시스템 관리자') }] : undefined,
      meta: [last ? tr('최근 접속 {ago}', { ago: ago(last) }) : u.invite ? tr('초대 중') : tr('접속 기록 없음'), u.username !== u.id ? u.id : undefined].filter(Boolean).join(' · '),
      disabled: u.id === opts.keep || u.enabled ? undefined : tr('비활성'),
      keywords: u.id,
    };
  });
}

/** 이름만 있는 목록을 고르기 줄로. rich에 같은 id가 있으면 그 줄(상태·역할 등)을 쓴다 */
export function idItems(ids: string[], rich?: SelItem[]): SelItem[] {
  const m = new Map((rich ?? []).map((x) => [x.id, x]));
  return ids.map((id) => m.get(id) ?? { id, label: nodeName(id) !== id ? nodeName(id) : undefined });
}

/** 망: 이름 · 범위 · 대역 · 참여 노드. disabled로 고를 수 없는 이유를 붙인다(지금 값 keep은 그대로 고를 수 있게) */
export function networkItems(nets: NetworkView[], opts: { keep?: string; disabled?: (n: NetworkView) => string | undefined } = {}): SelItem[] {
  return nets.map((n): SelItem => {
    const local = n.toggles.includes('local');
    const scope = n.kind === 'tun' ? tr('노드 간 (TUN)') : tr('노드 안 (브릿지)');
    return {
      id: n.name,
      badges: local ? [{ tone: 'tag', text: tr('이 노드만') }] : undefined,
      meta: [scope, n.cidr, n.nodes.length ? n.nodes.join(', ') : tr('참여 노드 없음')].join(' · '),
      disabled: n.name === opts.keep ? undefined : opts.disabled?.(n),
      keywords: `${n.cidr} ${n.nodes.join(' ')}`,
    };
  });
}

/** 노드 목록을 고르기 줄로. keep은 지금 값(상태와 상관없이 고를 수 있게 둔다), tag는 줄마다 덧붙일 글 */
export function nodeItems(nodes: NodeView[], opts: { needWork?: boolean; needReady?: boolean; keep?: string; tag?: (n: NodeView) => string | undefined } = {}): SelItem[] {
  return nodes.map((n): SelItem => {
    const [tone, label] = PHASE[n.phase] ?? PHASE.unknown;
    const disk = n.disk ? pct(n.disk.used, n.disk.total) : undefined;
    const badges = [{ tone, text: label }, ...(disk !== undefined && disk >= 90 ? [{ tone: 'wa' as const, text: tr('디스크 {p}%', { p: disk }) }] : [])];
    const meta = [opts.tag?.(n), n.voter ? tr('투표 노드') : undefined, n.leader ? tr('리더') : undefined, disk !== undefined && disk < 90 ? tr('디스크 {p}%', { p: disk }) : undefined, n.endpoint].filter(Boolean).join(' · ');
    const disabled =
      n.id === opts.keep
        ? undefined
        : n.phase === 'joining'
          ? tr('아직 가입하지 않음')
          : n.phase === 'unknown'
            ? tr('연락 안 됨')
            : opts.needReady && n.phase !== 'ready'
              ? tr('준비되지 않은 노드')
              : opts.needWork && n.cordoned
                ? tr('새 배치 제외')
                : opts.needWork && n.admitsWork === false
                  ? tr('작업 안 받는 노드')
                  : undefined;
    // 이름을 보이고 고른 값은 내부 id(#1587). id로도 찾을 수 있게 keywords에 둔다
    return { id: n.id, label: n.name && n.name !== n.id ? n.name : undefined, badges, meta, disabled, keywords: `${n.id} ${n.endpoint ?? ''} ${n.systemAddress ?? ''}` };
  });
}

/** 노드: 이름 · 상태 · 역할 · 디스크. 테넌트를 주면 그 테넌트에 허용된 노드만. 가입 대기·연락 안 됨·새 배치 제외는 흐리게 */
export function useNodeItems(tenant?: string, opts: Parameters<typeof nodeItems>[1] = {}): { items: SelItem[] | undefined; loading: boolean; nodes: NodeView[] } {
  const d = usePoll((s) => dashboard(tenant || undefined, s), [tenant ?? ''], 0, serversLive);
  const items = d.data ? nodeItems(d.data.nodes, opts) : undefined;
  return { items, loading: d.loading, nodes: d.data?.nodes ?? [] };
}

/** 테넌트: 내가 속한 테넌트(시스템 관리자는 전체). 이름 · 내 역할 */
export function useTenantItems(): { items: SelItem[] | undefined; loading: boolean } {
  const session = useSession();
  const admin = session.user.systemAdmin;
  const q = usePoll((s) => (admin ? tenantList(s) : Promise.resolve(session.tenants)), [admin], 0, tenantsLive);
  const role = (r?: string) => (r === 'manager' ? tr('관리자') : r === 'viewer' ? tr('보기만') : r);
  const items = q.data?.map((t): SelItem => ({ id: t.id, meta: session.tenants.some((x) => x.id === t.id) ? role(session.tenants.find((x) => x.id === t.id)?.role) : tr('구성원 아님') }));
  return { items, loading: q.loading };
}

/** 노드 주소(엔드포인트의 IP)를 이름 있는 주소로. 이름(호스트명) 엔드포인트는 뺀다 */
export function nodeAddrs(nodes: NodeView[]): NamedAddr[] {
  return nodes.flatMap((n): NamedAddr[] => {
    const host = (n.endpoint ?? '').replace(/^\[?([^\]]+?)\]?:\d+$/, '$1');
    const p = host ? parseAddr(host) : undefined;
    return p && isAddr(p) ? [{ group: 'node', name: n.id, cidr: addrText(p), meta: n.endpoint }] : [];
  });
}
/** 노드 주소: 대시보드 노드에서 */
export function useNodeAddrs(): NamedAddr[] {
  const d = usePoll((s) => dashboard(undefined, s), [], 0, serversLive);
  return d.data ? nodeAddrs(d.data.nodes) : [];
}
/** 망 대역을 이름 있는 주소로 */
export const networkAddrs = (nets: NetworkView[]): NamedAddr[] => nets.map((n) => ({ group: 'network', name: n.name, cidr: n.cidr, meta: n.nodes.join(', ') }));
