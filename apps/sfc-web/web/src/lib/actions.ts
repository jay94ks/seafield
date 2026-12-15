// SPDX-License-Identifier: Apache-2.0
import { tr } from '../i18n';
import { paths } from './paths';
import type { Hit } from './search';
import type { MenuItem } from '../components/Menu';

// 이동만 하는 동작의 한 표(UI P4). 전체 찾기의 "동작" 결과가 이 표를 쓰고, 허브 머리 메뉴도 같은 표에서 고르게 된다.
// 여기 있는 것은 화면을 여는 것뿐이다. 변경 요청은 각 화면의 확인 절차를 거치므로 이 표에 넣지 않는다.

export interface NavAction {
  id: string;
  label: (p: { tenant: string }) => string;
  sub: string;
  to: (p: { tenant: string }) => string;
  /** 테넌트 안에서 배포 권한이 있어야 하는 동작 */
  deploy?: boolean;
  /** 테넌트를 먼저 고르고 연다 */
  perTenant?: boolean;
  admin?: boolean;
}

export const NAV_ACTIONS: NavAction[] = [
  { id: 'deploy-new', label: ({ tenant }) => tr('{t}에 앱 배포…', { t: tenant }), sub: tr('배포 마법사'), to: () => '/deploy/new', deploy: true, perTenant: true },
  { id: 'image-upload', label: () => tr('이미지 올리기…'), sub: tr('이미지 관리'), to: () => '/images/upload' },
  { id: 'image-build', label: () => tr('이미지 빌드 보기'), sub: tr('이미지 관리'), to: () => '/images/builds' },
  { id: 'archived', label: () => tr('내린 앱 보기'), sub: tr('배포'), to: () => '/deploy/archived' },
];

/** 내가 쓸 수 있는 동작 결과. deployTenants는 앱을 배포할 수 있는 테넌트 */
export function actionHits(deployTenants: string[], admin: boolean): Hit[] {
  const out: Hit[] = [];
  for (const a of NAV_ACTIONS) {
    if (a.admin && !admin) continue;
    if (a.perTenant) {
      if (a.deploy) for (const tenant of deployTenants) out.push({ kind: '동작', label: a.label({ tenant }), sub: a.sub, to: a.to({ tenant }), tenant });
    } else out.push({ kind: '동작', label: a.label({ tenant: '' }), sub: a.sub, to: a.to({ tenant: '' }) });
  }
  return out;
}

/** 허브 머리 메뉴의 이동 항목. 대화 상자를 여는 항목은 각 화면이 그대로 둔다 */
export type HubKind = 'network' | 'volume';
export interface HubNavAction {
  id: string;
  label: string;
  to: (p: { tenant: string; name: string }) => string;
}

export const HUB_NAV_ACTIONS: Record<HubKind, HubNavAction[]> = {
  network: [{ id: 'network-dns', label: tr('도메인 이름 설정'), to: (p) => paths.networkDns(p.tenant, p.name) }],
  volume: [{ id: 'volume-ops', label: tr('백업 · 복원 · 이관 보기'), to: (p) => `${paths.volume(p.tenant, p.name)}/ops` }],
};

/** 허브 메뉴에 넣을 이동 항목. 같은 표에서 골라 화면마다 따로 쓰지 않는다 */
export function hubNavItems(kind: HubKind, p: { tenant: string; name: string }, go: (to: string) => void): MenuItem[] {
  return HUB_NAV_ACTIONS[kind].map((a) => ({ label: a.label, onSelect: () => go(a.to(p)) }));
}
