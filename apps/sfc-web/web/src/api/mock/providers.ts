// SPDX-License-Identifier: Apache-2.0

// 외부 공급자 계정 목업 (docs/reference/web-api/60-providers.md).
// 계정은 기능마다 다른 목업 보관함에 있다(dns → mock/dns, acme → mock/acme, vps → mock/vps·ownedVps).
// 여기서는 GET을 한데 모으고, 목록 revision 하나로 expected를 확인한 뒤 dns·acme 몫은 직접, vps 몫은 다음 경로로 넘긴다.
// 키 값은 어디에도 남기지 않는다(끝 4자만).
import type { RawResponse } from '../client';
import { dnsAccountSource } from './dns';
import { acmeAccountSource } from './acme';
import type * as fx from './fixtures';

export interface ProviderSourceAccount {
  name: string;
  vendor: string;
  features: string[];
  keyHint: string;
  [k: string]: unknown;
}
export interface ProviderSource {
  rev: () => number;
  list: () => ProviderSourceAccount[];
}
const sources: ProviderSource[] = [dnsAccountSource, acmeAccountSource];
/** vps·보유 VPS 목업이 자기 계정을 GET에 보이게 한다 */
export const addProviderSource = (s: ProviderSource) => void sources.push(s);

type Handler = (m: string[], body: Record<string, unknown>, query: URLSearchParams) => RawResponse | undefined;
interface Ctx {
  on: (method: string, pattern: string, h: Handler) => void;
  ok: (json: unknown, status?: number) => RawResponse;
  err: (status: number, code: string, message?: string) => RawResponse;
  user: () => fx.MockUser;
  submit: (user: fx.MockUser, body: Record<string, unknown>, action: string, apply: () => { code: number; errorCode?: string } | void) => RawResponse;
}

const VENDORS = [
  { id: 'hostinger', features: ['dns', 'vps-owned'], key: 'token' },
  { id: 'iwinv', features: ['vps-managed'], key: 'key-pair' },
  { id: 'letsencrypt', features: ['acme'], key: 'acme' },
  { id: 'letsencrypt-staging', features: ['acme'], key: 'acme' },
];
const NAME = /^[a-z0-9][a-z0-9-]{0,31}$/;

let local = 0;
/** 목록 revision: 어느 보관함이든 바뀌면 오른다 */
const revision = () => local + sources.reduce((n, s) => n + s.rev(), 0);
const all = () => {
  const by = new Map<string, ProviderSourceAccount & { uses: unknown[] }>();
  for (const src of sources)
    for (const a of src.list()) {
      const cur = by.get(a.name);
      const uses = (a.uses as unknown[] | undefined) ?? [];
      if (!cur) by.set(a.name, { ...a, uses: [...uses] });
      else by.set(a.name, { ...a, ...cur, features: [...new Set([...cur.features, ...a.features])], uses: [...cur.uses, ...uses] });
    }
  return [...by.values()].sort((a, b) => a.name.localeCompare(b.name));
};

export function registerProviders({ on, ok, err, user, submit }: Ctx) {
  const admin = () => user().systemAdmin;
  const deny = () => err(403, 'forbidden', '시스템 관리자만 할 수 있습니다.');
  /** expected가 맞으면 지우고 다음 목업이 쓰게 한다. 틀리면 409 */
  const stale = (b: Record<string, unknown>) => {
    if (b.expected === undefined) return undefined;
    if (Number(b.expected) !== revision()) return err(409, 'stale', '그사이 공급자 계정 목록이 바뀌었습니다. 다시 읽고 하세요.');
    delete b.expected;
    return undefined;
  };

  on('GET', '/system/providers', (_m, _b, q) => {
    if (!admin()) return deny();
    const f = q.get('feature');
    return ok({ revision: revision(), accounts: all().filter((a) => !f || a.features.includes(f)), vendors: VENDORS });
  });

  on('POST', '/system/providers', (_m, b) => {
    if (!admin()) return deny();
    const name = String(b.name ?? '').trim();
    const features = Array.isArray(b.features) ? (b.features as string[]) : [];
    const vendor = VENDORS.find((v) => v.id === b.vendor);
    if (!NAME.test(name)) return err(422, 'invalid', 'name: 1-32 lower-case letters, digits and hyphens');
    if (!vendor) return err(422, 'invalid', 'vendor');
    if (!features.length || features.some((f) => !vendor.features.includes(f))) return err(422, 'invalid', 'features');
    if (features.includes('vps-managed') && features.includes('vps-owned')) return err(422, 'invalid', 'vps-managed and vps-owned are exclusive');
    if (all().some((a) => a.name === name)) return err(409, 'exists', '같은 이름의 계정이 있습니다.');
    const by = user().username;
    if (vendor.key === 'acme') {
      if (b.agreeTos !== true) return err(422, 'invalid', 'agreeTos: the CA terms must be accepted');
      return submit(user(), { ...b, accessKey: undefined, secretKey: undefined, target: name }, 'put-provider-account', () => void acmeAccountSource.add(name, vendor.id, (b.email as string) || undefined, !!b.accessKey, by));
    }
    if (!features.includes('dns')) return undefined; // vps 몫
    const token = String(b.token ?? '');
    if (!token || token.length > 256) return err(422, 'invalid', 'token: 1..256 characters');
    if (token.startsWith('bad')) return err(502, 'dns-auth-failed', '연결 시험 실패 · 401 Unauthorized');
    // hostinger에 dns와 vps-owned를 함께 켜면 목업은 dns 보관함에만 둔다
    return submit(user(), { ...b, token: undefined, target: name }, 'put-provider-account', () => void dnsAccountSource.add(name, vendor.id, token, by, Number(b.tokenExpires) || undefined));
  });

  on('POST', '/system/providers/:a/rotate-key', (m, b) => {
    if (!admin()) return deny();
    const s = stale(b);
    if (s) return s;
    if (acmeAccountSource.has(m[0])) return err(422, 'invalid', '인증 기관 계정은 키를 바꾸지 않습니다. 새로 연결하세요.');
    if (!dnsAccountSource.has(m[0])) return undefined;
    const keys = (b.keys ?? {}) as Record<string, unknown>;
    const token = String(keys.token ?? b.token ?? '');
    if (!token || token.length > 256) return err(422, 'invalid', 'token: 1..256 characters');
    if (token.startsWith('bad')) return err(502, 'dns-auth-failed', '새 토큰이 시험을 통과하지 못했습니다. 옛 토큰을 그대로 씁니다.');
    return submit(user(), { ...b, keys: undefined, token: undefined, target: m[0] }, 'put-provider-account', () => void dnsAccountSource.rotate(m[0], token, Number(b.tokenExpires) || undefined));
  });

  on('PATCH', '/system/providers/:a', (m, b) => {
    if (!admin()) return deny();
    const s = stale(b);
    if (s) return s;
    const a = all().find((x) => x.name === m[0]);
    if (!a) return err(404, 'not-found');
    const features = Array.isArray(b.features) ? (b.features as string[]) : a.features;
    const vendor = VENDORS.find((v) => v.id === a.vendor);
    if (!features.length || features.some((f) => !vendor?.features.includes(f))) return err(422, 'invalid', 'features');
    if (features.includes('vps-managed') && features.includes('vps-owned')) return err(422, 'invalid', 'vps-managed and vps-owned are exclusive');
    const off = a.features.filter((f) => !features.includes(f));
    if (off.some((f) => (a.uses as { feature: string }[]).some((u) => u.feature === f))) return err(409, 'in-use', '쓰는 곳이 남은 기능은 끌 수 없습니다.');
    if (sameSet(features, a.features) && b.tokenExpires === undefined) return err(409, 'unchanged', '바뀌는 것이 없습니다.');
    // 목업은 기능을 보관함 사이로 옮기지 않는다. 고친 것처럼 revision만 올린다
    return submit(user(), { ...b, target: a.name }, 'put-provider-account', () => void local++);
  });

  on('DELETE', '/system/providers/:a', (m, b) => {
    if (!admin()) return deny();
    const s = stale(b);
    if (s) return s;
    const src = dnsAccountSource.has(m[0]) ? dnsAccountSource : acmeAccountSource.has(m[0]) ? acmeAccountSource : undefined;
    if (!src) return undefined;
    if (src.inUse(m[0])) return err(409, 'in-use', '이 계정을 쓰는 곳이 남아 있습니다.');
    return submit(user(), { ...b, target: m[0] }, 'remove-provider-account', () => void src.remove(m[0]));
  });
}

const sameSet = (a: string[], b: string[]) => a.length === b.length && a.every((x) => b.includes(x));
