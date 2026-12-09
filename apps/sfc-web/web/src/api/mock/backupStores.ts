// SPDX-License-Identifier: Apache-2.0

// 백업 저장소 목업 (backup-stores, devel/design/backup-stores.md). 0.1.0은 node-path 종류만 있고 s3는 0.1.1이다.
// 고정 자료: node-a·node-b의 기본 저장소(node-a/default만 기록됨, 보존 5개), node-a/disk2(shop·blog, 보존 10개, 백업 3개).
// 판정은 internal/cluster/control/backup_stores.go를 따른다: 기본 저장소는 못 지우고, 백업이 남은 저장소는 BACKUP_STORE_IN_USE,
// 시스템 디렉터리·sfcd 상태·그 노드 저장 경로 안이나 위의 경로는 BACKUP_STORE_PATH_RESERVED.
import type { RawResponse } from '../client';
import type { DBackupStore, DBackupStores } from '../dto';

interface Ctx {
  on: (method: string, pattern: string, h: (m: string[], body: Record<string, unknown>, q: URLSearchParams) => RawResponse) => void;
  ok: (json: unknown, status?: number) => RawResponse;
  err: (status: number, code: string, message?: string) => RawResponse;
  user: () => { id: string; username: string; systemAdmin: boolean };
  submit: (body: Record<string, unknown>, action: string, apply: () => { code: number; errorCode?: string } | void) => RawResponse;
  /** 이 테넌트의 데이터 저장소를 다룰 수 있는가 */
  tenant: (t: string) => boolean;
  /** 테넌트 ID 목록 */
  tenants: () => string[];
  /** 정식 멤버 노드와 그 저장 경로 */
  nodes: () => { id: string; roots: string[] }[];
}

const RESERVED = ['/bin', '/boot', '/dev', '/etc', '/lib', '/lib64', '/proc', '/run', '/sbin', '/sys', '/usr', '/var/lib/sfc', '/var/lib/sfc-storage', '/var/run'];
const within = (parent: string, child: string) => child === parent || child.startsWith(parent.replace(/\/$/, '') + '/');
const validPath = (p: string) => p.startsWith('/') && p !== '/' && !p.endsWith('/') && !/\/\.\.?(\/|$)|\/\//.test(p) && p.length <= 1024;
const validName = (s: string) => /^[a-z][a-z0-9-]{0,62}$/.test(s);
const validKeep = (k: number) => Number.isInteger(k) && k >= 0 && k <= 256;

type Row = Omit<DBackupStore, 'id'>;
const rec: { revision: number; stores: Row[] } = {
  revision: 3,
  stores: [
    { node: 'node-a', name: 'default', kind: 'node-path', default: true, recorded: true, allTenants: true, tenants: [], keep: 5, backups: 2, bytes: 21 * 2 ** 30, revision: 2, users: [{ tenant: 'shop', app: 'web', volume: 'uploads', backups: 2, bytes: 21 * 2 ** 30, last: 1764460800 }] },
    { node: 'node-a', name: 'disk2', kind: 'node-path', path: '/mnt/disk2/sfc-backups', default: false, recorded: true, allTenants: false, tenants: ['blog', 'shop'], keep: 10, backups: 3, bytes: 140 * 2 ** 30, revision: 3, users: [{ tenant: 'blog', app: 'blog', volume: 'media', backups: 1, bytes: 9 * 2 ** 30, last: 1764374400 }, { tenant: 'shop', app: 'db', volume: 'mysql-data', backups: 2, bytes: 131 * 2 ** 30, last: 1764461400 }] },
  ],
};

export function registerBackupStores({ on, ok, err, user, submit, tenant, tenants, nodes }: Ctx) {
  /** 정식 멤버마다 기본 저장소가 있다. 기록되지 않은 기본 저장소는 모든 테넌트 · 보존 개수 없음 */
  const all = (): DBackupStore[] => {
    const out: DBackupStore[] = [];
    for (const n of nodes()) {
      if (!rec.stores.some((s) => s.node === n.id && s.name === 'default')) {
        out.push({ id: `${n.id}/default`, node: n.id, name: 'default', kind: 'node-path', default: true, recorded: false, allTenants: true, tenants: [], keep: 0, backups: 0, bytes: 0, revision: 0, users: [] });
      }
    }
    for (const s of rec.stores) out.push({ ...s, id: `${s.node}/${s.name}`, tenants: [...s.tenants], users: s.users.map((u) => ({ ...u })) });
    return out.sort((a, b) => a.id.localeCompare(b.id));
  };
  const allows = (s: DBackupStore, t: string) => s.allTenants || s.tenants.includes(t);
  const kinds = [
    { kind: 'node-path' as const, available: true },
    { kind: 's3' as const, available: false, since: '0.1.1' },
  ];

  on('GET', '/backup-stores', (_m, _b, q) => {
    const t = q.get('tenant') ?? '';
    if (!t) {
      if (!user().systemAdmin) return err(403, 'denied', '시스템 관리자 권한이 필요합니다.');
      return ok({ revision: rec.revision, admin: true, kinds, stores: all() } satisfies DBackupStores);
    }
    if (!tenant(t)) return err(403, 'denied', '이 테넌트의 데이터 저장소를 다룰 권한이 없습니다.');
    // 테넌트에게는 경로·허용 테넌트·사용량을 보이지 않는다
    const stores = all()
      .filter((s) => allows(s, t))
      .map((s) => ({ ...s, path: undefined, allTenants: false, tenants: [], backups: 0, bytes: 0, users: [] }));
    return ok({ revision: rec.revision, admin: false, kinds, stores } satisfies DBackupStores);
  });

  on('POST', '/backup-stores', (_m, body) => {
    if (!user().systemAdmin) return err(403, 'denied', '시스템 관리자 권한이 필요합니다.');
    const add = body.add as Record<string, unknown> | undefined;
    const set = body.set as Record<string, unknown> | undefined;
    const remove = body.remove as Record<string, unknown> | undefined;
    if ([add, set, remove].filter(Boolean).length !== 1 || typeof body.revision !== 'number') return err(422, 'invalid', 'exactly one of add, set, remove');
    const expected = body.revision;
    const known = new Set(tenants());
    if (add) {
      if (add.kind === 's3') return err(422, 'kind-unavailable', 's3 backup stores come in 0.1.1');
      const node = String(add.node ?? '');
      const name = String(add.name ?? '');
      const path = String(add.path ?? '');
      const ts = Array.isArray(add.tenants) ? [...new Set(add.tenants.map(String))].sort() : [];
      const allT = add.allTenants === true;
      const keep = Number(add.keep ?? 0);
      if (add.kind !== 'node-path' || !validName(node) || !validName(name) || name === 'default') return err(422, 'invalid', 'add: kind node-path, node and a name other than default');
      if (!validPath(path)) return err(422, 'invalid', 'path: an absolute directory such as /mnt/disk2/backups');
      if ((allT && ts.length) || !validKeep(keep)) return err(422, 'invalid', 'allTenants or tenants, not both; keep at most 256');
      return submit({ ...body, target: `backup-store/${node}/${name}` }, 'add-backup-store', () => {
        if (expected !== rec.revision) return { code: 1, errorCode: 'result-conflict' };
        const n = nodes().find((x) => x.id === node);
        if (!n || all().some((s) => s.node === node && s.name === name) || ts.some((t) => !known.has(t))) return { code: 2, errorCode: 'CONDITION_FAILED' };
        const others = rec.stores.filter((s) => s.node === node && s.path).map((s) => s.path as string);
        if ([...RESERVED, ...n.roots, ...others].some((r) => within(r, path) || within(path, r))) return { code: 2, errorCode: 'BACKUP_STORE_PATH_RESERVED' };
        rec.revision++;
        rec.stores.push({ node, name, kind: 'node-path', path, default: false, recorded: true, allTenants: allT, tenants: ts, keep, backups: 0, bytes: 0, revision: rec.revision, users: [] });
      });
    }
    if (set) {
      const node = String(set.node ?? '');
      const name = String(set.name ?? '');
      const addT = Array.isArray(set.addTenants) ? set.addTenants.map(String) : [];
      const delT = Array.isArray(set.removeTenants) ? set.removeTenants.map(String) : [];
      const allT = typeof set.allTenants === 'boolean' ? set.allTenants : undefined;
      const keep = set.keep === undefined ? undefined : Number(set.keep);
      if (allT === undefined && !addT.length && !delT.length && keep === undefined) return err(422, 'invalid', 'set: at least one of allTenants, addTenants, removeTenants, keep');
      if (keep !== undefined && !validKeep(keep)) return err(422, 'invalid', 'keep at most 256');
      return submit({ ...body, target: `backup-store/${node}/${name}` }, 'set-backup-store', () => {
        if (expected !== rec.revision) return { code: 1, errorCode: 'result-conflict' };
        const cur = all().find((s) => s.node === node && s.name === name);
        if (!cur || addT.some((t) => !known.has(t))) return { code: 2, errorCode: 'CONDITION_FAILED' };
        rec.revision++;
        const next: Row = {
          ...cur,
          recorded: true,
          allTenants: allT ?? cur.allTenants,
          tenants: [...new Set([...cur.tenants.filter((t) => !delT.includes(t)), ...addT])].sort(),
          keep: keep ?? cur.keep,
          revision: rec.revision,
        };
        const i = rec.stores.findIndex((s) => s.node === node && s.name === name);
        if (i < 0) rec.stores.push(next);
        else rec.stores[i] = next;
      });
    }
    const node = String(remove?.node ?? '');
    const name = String(remove?.name ?? '');
    if (!name || name === 'default') return err(422, 'invalid', 'remove: node and a name other than default');
    return submit({ ...body, target: `backup-store/${node}/${name}` }, 'remove-backup-store', () => {
      if (expected !== rec.revision) return { code: 1, errorCode: 'result-conflict' };
      const i = rec.stores.findIndex((s) => s.node === node && s.name === name);
      if (i < 0) return { code: 2, errorCode: 'CONDITION_FAILED' };
      if (rec.stores[i].backups > 0) return { code: 2, errorCode: 'BACKUP_STORE_IN_USE' };
      rec.revision++;
      rec.stores.splice(i, 1);
    });
  });
}
