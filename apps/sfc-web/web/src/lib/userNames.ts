// SPDX-License-Identifier: Apache-2.0

// 작업을 올린 사람(sfcd actor "user/<계정 ID>")을 계정 이름으로 보인다(웹 검수 qa3 #5).
// 테넌트 구성원 목록으로 찾고, 시스템 관리자는 계정 목록으로도 찾는다. 못 찾으면 받은 그대로 둔다.
import { useMemo } from 'react';
import { tenantMembers, users } from '../api/endpoints';
import { useSession } from '../auth/session';
import { usePoll } from './usePoll';

/** "user/<id>" 또는 "<id>"를 이름으로. 모르는 값(cd, 자동 대응 등)은 그대로 */
export function nameOf(names: Map<string, string>, who: string | undefined): string | undefined {
  if (!who) return who;
  const id = who.startsWith('user/') ? who.slice(5) : who;
  return names.get(id) ?? names.get(who) ?? who;
}

export function useUserNames(tenant?: string): (who: string | undefined) => string | undefined {
  const admin = !!useSession().user.systemAdmin;
  const members = usePoll((s) => (tenant ? tenantMembers(tenant, s).catch(() => undefined) : Promise.resolve(undefined)), [tenant]);
  const all = usePoll((s) => (admin ? users(s).catch(() => undefined) : Promise.resolve(undefined)), [admin]);
  const names = useMemo(() => {
    const m = new Map<string, string>();
    for (const u of all.data?.items ?? []) m.set(u.id, u.username);
    for (const u of members.data?.items ?? []) m.set(u.user, u.username);
    return m;
  }, [members.data, all.data]);
  return (who) => nameOf(names, who);
}
