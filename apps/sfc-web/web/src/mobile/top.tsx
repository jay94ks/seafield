// SPDX-License-Identifier: Apache-2.0

// 휴대폰 화면 머리 내용 (캔버스 UI-M0 v2). 위쪽 막대는 PC와 같고, 화면이 경로·제목·부제·⋯ 동작·탭을 알려 준다. 알려 주지 않으면 주소로 정한다.
import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from 'react';
import type { ActionItem } from './Sheet';
import { tr } from '../i18n';

export interface MobileTop {
  title: ReactNode;
  sub?: ReactNode;
  /** 화면 머리 위 경로 (PC PageHeader crumbs). 없으면 하위 화면은 '‹ 위 화면'을 그린다 */
  crumb?: ReactNode;
  /** 경로 자리를 대신하는 단추 (예: 대화 목록 ☰, 상세의 ‹ 목록) */
  left?: ReactNode;
  /** 제목 오른쪽 단추 (예: 찾기 · 새 대화). ⋯ 동작 앞에 둔다 */
  right?: ReactNode;
  /** 제목 오른쪽 ⋯ 동작 */
  menu?: ActionItem[];
  /** 아래 탭 첫 화면: 경로(‹ 위 화면)를 그리지 않는다 */
  root?: boolean;
  /** 화면 머리 아래 밑줄 탭 */
  tabs?: ReactNode;
  /** 휴대폰 전용 보기만 화면 (UI-M11 ③ ④): 큰 띠 대신 '보기만 · …' 한 줄을 보이고, 화면이 스스로 읽기만 한다 */
  wide?: string;
}

type Level = 'sub' | 'page' | 'auto';
type Ctx = { top?: MobileTop; set: (level: Level, t?: MobileTop) => void };
const TopCtx = createContext<Ctx>({ set: () => undefined });

export function MobileTopProvider({ children }: { children: ReactNode }) {
  const [tops, setTops] = useState<Partial<Record<Level, MobileTop>>>({});
  const set = useCallback((level: Level, t?: MobileTop) => setTops((x) => ({ ...x, [level]: t })), []);
  const v = useMemo(() => ({ top: tops.sub ?? tops.page ?? tops.auto, set }), [tops, set]);
  return <TopCtx.Provider value={v}>{children}</TopCtx.Provider>;
}

export const useMobileTopState = () => useContext(TopCtx).top;

/**
 * 화면이 휴대폰 위쪽 막대를 정한다. deps가 바뀌면 다시 정하고, 화면을 떠나면 지운다.
 * level 'auto'는 PageHeader가 제목만 알려 줄 때 쓰고, 화면이 직접 정한 'page'가 이긴다. 탭 안 하위 화면은 'sub'로 화면 것을 덮는다.
 */
export function useMobileTop(t: MobileTop | undefined, deps: unknown[], level: Level = 'page') {
  const { set } = useContext(TopCtx);
  useEffect(() => {
    set(level, t);
    return () => set(level, undefined);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, deps);
}

// ── 주소 → 제목 (화면이 정하지 않았을 때) ──
const TITLES: [RegExp, string][] = [
  [/^\/$/, tr('대시보드')],
  [/\/approvals$/, tr('승인 대기')],
  [/^\/notifications/, tr('알림')],
  [/^\/incidents\/policy/, tr('장애 대응 정책')],
  [/^\/incidents\/guide/, tr('행동 지침')],
  [/^\/incidents\/hooks/, tr('웹훅')],
  [/^\/incidents/, tr('장애 대응')],
  [/^\/coordinator/, tr('✦ 코디네이터')],
  [/^\/account/, tr('내 계정')],
  [/^\/servers\/consensus/, tr('합의')],
  [/^\/servers/, tr('노드')],
  [/^\/deploy\/new/, tr('새 앱 배포')],
  [/^\/deploy\/archived/, tr('보관된 앱')],
  [/^\/deploy/, tr('배포된 앱')],
  [/^\/standalone/, tr('단독 컨테이너')],
  [/^\/images/, tr('이미지')],
  [/^\/shared\/networks/, tr('망 · 연결')],
  [/^\/shared\/ingress/, tr('인그레스')],
  [/^\/shared\/volumes/, tr('데이터 저장소')],
  [/^\/shared\/vault/, tr('비밀값 보관함')],
  [/^\/shared\/lifecycle/, tr('상태 검사')],
  [/^\/system\/tenants/, tr('테넌트')],
  [/^\/system\/domains/, tr('외부 도메인')],
  [/^\/system\/users/, tr('사용자')],
  [/^\/system\/ops/, tr('작업 기록')],
  [/^\/system\/audit/, tr('설정 변경 기록')],
  [/^\/system\/ai/, tr('AI 설정')],
  [/^\/system\/web/, tr('웹 앱 설정')],
  [/^\/system/, tr('시스템')],
];
export const titleFor = (path: string) => TITLES.find(([re]) => re.test(path))?.[1] ?? 'Seafield Cluster';

/** 아래 탭의 첫 화면 (v2 주소): 대시보드 · 승인 대기 · 알림 · 코디네이터. 메뉴 탭은 서랍이라 화면이 없다 */
export function tabOf(pathname: string): 'dash' | 'appr' | 'noti' | 'coord' | 'menu' {
  const seg = pathname.split('/').filter(Boolean);
  if (seg.length === 0 || (seg[0] === 'c' && seg.length === 1) || (seg[0] === 't' && seg.length === 2)) return 'dash';
  if ((seg[0] === 'c' && seg[1] === 'approvals') || (seg[0] === 't' && seg[2] === 'approvals')) return 'appr';
  if (seg[0] === 'notifications') return 'noti';
  if (seg[0] === 'coordinator') return 'coord';
  return 'menu';
}
export const isTabRoot = (pathname: string) => {
  const p = pathname.replace(/\/+$/, '') || '/';
  const t = tabOf(p);
  return t === 'dash' || (t === 'appr' && /\/approvals$/.test(p)) || p === '/notifications' || p === '/coordinator';
};

/** 하위 화면의 ‹ 위 화면이 갈 곳(v1 주소): 브라우저 기록이 없을 때 쓴다 */
export function parentOf(path: string): string {
  const seg = path.split('/').filter(Boolean);
  if (seg[0] === 'system' || seg[0] === 'shared') return seg.length > 2 ? `/${seg.slice(0, 2).join('/')}` : '/';
  if (seg[0] === 'deploy' && seg[1] === 'apps') return seg.length > 4 ? `/${seg.slice(0, 4).join('/')}` : '/deploy';
  if (seg.length <= 1) return '/';
  return `/${seg.slice(0, -1).join('/')}`;
}

/**
 * 휴대폰에서 보기만 하는 화면 (UI-M1 ④, 계획 문서 '보기만 + 넓은 화면에서 열기'). 주소는 v1이다.
 * 편집기·마법사·설정·이미지·네트워크·인그레스·사용자·테넌트다. 컨테이너 목록과 데이터는 휴대폰에서도 쓴다 (캔버스 UI-M0 v2 ② 메뉴 서랍).
 */
const WIDE_ONLY: RegExp[] = [
  /^\/deploy\/new/,
  /^\/deploy\/apps\/[^/]+\/[^/]+\/(edit|place)(\/|$)/,
  /^\/deploy\/apps\/[^/]+\/[^/]+\/c\/[^/]+\/[^/]+\/exec/,
  /^\/standalone\/new/,
  /^\/images/,
  /^\/shared\/(networks|ingress|lifecycle)/,
  /^\/system\/(tenants|domains|users|ai|web|providers)/,
];
export const isWideOnly = (path: string) => WIDE_ONLY.some((re) => re.test(path));
