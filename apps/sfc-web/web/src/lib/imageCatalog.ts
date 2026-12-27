// SPDX-License-Identifier: Apache-2.0

import { externalRegistries, registries, registryImagesAll, type RegistryImagePage } from '../api/endpoints';
import type { RegistryView } from '../api/types';

/** 저장소 하나의 이미지 목록. 이미지 관리와 이미지 고르기가 같이 읽는다. */
export interface Group {
  /** 외부 저장소는 주소를 endpoint로 한 RegistryView 모양 */
  reg: RegistryView;
  external: boolean;
  page?: RegistryImagePage;
  error?: unknown;
}

const extView = (id: string, authority: string): RegistryView => ({ id, name: id, endpoint: authority, repositories: 0, active: true, revision: 0, enabled: true });

/** 테넌트가 쓰는 저장소를 모두 읽는다. unread는 읽는 노드가 없어 목록을 못 읽는 외부 저장소 주소. */
export async function loadImageCatalog(tenant: string, refresh: boolean, signal?: AbortSignal): Promise<{ groups: Group[]; unread: string[] }> {
  const [regs, exts] = await Promise.all([registries(tenant, signal), externalRegistries(tenant, signal).catch(() => ({ items: [] }))]);
  // 외부 저장소는 읽는 노드가 연결된 켜진 정의만 목록을 읽을 수 있다
  const unread = exts.items.filter((r) => !r.deleted && (!r.enabled || !r.reader || r.reader.draining)).map((r) => r.authority);
  const list: Omit<Group, 'page' | 'error'>[] = [
    ...regs.items.filter((r) => !r.deleted).map((reg) => ({ reg, external: false })),
    ...exts.items.filter((r) => !r.deleted && r.enabled && r.reader && !r.reader.draining).map((r) => ({ reg: extView(r.id, r.authority), external: true })),
  ];
  const groups = await Promise.all(
    list.map((g) =>
      registryImagesAll(tenant, g.reg.id, { external: g.external, refresh }, signal).then(
        (page): Group => ({ ...g, page }),
        (error): Group => ({ ...g, error }),
      ),
    ),
  );
  return { groups, unread };
}
