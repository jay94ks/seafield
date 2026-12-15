// SPDX-License-Identifier: Apache-2.0
import { tr } from '../i18n';
import { NAV_GROUPS, type NavGroup } from '../layout/navGroups';
import type { Hit } from './search';

// 전체 찾기의 "화면" 결과를 왼쪽 메뉴와 같은 표에서 만든다(UI P5 3/3). 이름과 묶음은 메뉴와 같고, 주소는 v2 주소다.
// 옛 v1 목록(AppShell NAV)과 손으로 만든 화면 목록은 더 쓰지 않는다.

interface Item {
  to: string;
  label: string;
  group?: NavGroup;
}

const groupTitle = (g?: NavGroup) => NAV_GROUPS.find((x) => x.id === g)?.title;

/** 메뉴 항목 → 화면 결과. sub는 "범위 · 묶음" (같은 이름이 클러스터와 테넌트에 있어서) */
export function screenHits(items: Item[], scope: string): Hit[] {
  return items.map((it): Hit => ({ kind: '화면', label: it.label, sub: [scope, groupTitle(it.group)].filter(Boolean).join(' · '), to: it.to, keys: it.to }));
}

/** 메뉴에 없는 화면(탭)과 내 것. 주소는 모두 v2다. tenant가 없으면 테넌트 탭은 넣지 않는다 */
export function extraScreens(admin: boolean, tenant: string): Hit[] {
  const out: Hit[] = [];
  const add = (scope: string, rows: [string, string][]) => rows.forEach(([label, to]) => out.push({ kind: '화면', label, sub: scope, to, keys: to }));
  if (admin)
    add(tr('클러스터'), [
      [tr('노드 › 합의 상태'), '/c/nodes/consensus'],
      [tr('노드 › 클러스터 앱'), '/c/nodes/cluster-apps'],
      [tr('노드 › VPS 관리'), '/c/nodes/vps'],
      [tr('노드 › 보유 VPS'), '/c/nodes/owned-vps'],
      [tr('도메인·인증서 › 인증서'), '/c/domains/certs'],
      [tr('기록 › 관리 변경'), '/c/log/changes'],
      [tr('기록 › 자원'), '/c/log/resources'],
      [tr('기록 › 웹'), '/c/log/web'],
      [tr('기록 › 지운 것'), '/c/log/trash'],
      [tr('설정 › AI · MCP'), '/c/settings/ai/mcp'],
      [tr('설정 › 외부 공급자'), '/c/settings/providers'],
      [tr('설정 › 접근 수명'), '/c/settings/access'],
      [tr('설정 › 백업'), '/c/settings/backup'],
      [tr('설정 › 웹 데이터 백업'), '/c/settings/backup/web'],
      [tr('설정 › 네트워크 정책'), '/c/settings/policy'],
      [tr('설정 › 외부 이름 확인'), '/c/settings/policy/upstreams'],
      [tr('설정 › 방화벽 기본값'), '/c/settings/policy/firewall'],
    ]);
  if (tenant) {
    const b = `/t/${encodeURIComponent(tenant)}`;
    add(tr('테넌트 {t}', { t: tenant }), [
      [tr('앱 › 새 앱 배포'), `${b}/apps/-/new`],
      [tr('앱 › 내린 앱'), `${b}/apps/-/archived`],
      [tr('앱 › 상태 검사'), `${b}/apps/-/lifecycle`],
      [tr('자동화 › 대응 정책'), `${b}/automation/policy`],
      [tr('자동화 › 대응 지침'), `${b}/automation/guide`],
      [tr('자동화 › 웹훅'), `${b}/automation/hooks`],
      [tr('이미지 › 이미지 올리기'), `${b}/images/upload`],
      [tr('이미지 › 저장소'), `${b}/images/registry`],
      [tr('이미지 › 이미지 신뢰'), `${b}/images/trust`],
      [tr('이미지 › 외부 저장소'), `${b}/images/external`],
      [tr('이미지 › 이미지 빌드'), `${b}/images/builds`],
      [tr('네트워크 › 도메인 이름'), `${b}/network/dns`],
      [tr('네트워크 › 외부 이름 확인 서버'), `${b}/network/upstreams`],
      [tr('네트워크 › 테넌트 간 연결'), `${b}/network/routes`],
      [tr('데이터 › 비밀값 보관함'), `${b}/data/vault`],
      [tr('기록 › 관리 변경'), `${b}/log/changes`],
      [tr('기록 › 자원'), `${b}/log/resources`],
      [tr('기록 › 웹'), `${b}/log/web`],
      [tr('기록 › 지운 것'), `${b}/log/trash`],
    ]);
  }
  add(tr('내 것'), [
    [tr('알림'), '/notifications'],
    [tr('내 계정'), '/account'],
    [tr('내 계정 › 알림 설정'), '/account/notify'],
    [tr('코디네이터'), '/coordinator'],
  ]);
  return out;
}
