// SPDX-License-Identifier: Apache-2.0

// app.yaml이 범위 없이 부르는 비밀값·묶음 이름 (캔버스 v2 TenantAppSecrets '이름 찾는 순서').
// top-level secrets, 서비스 secrets, x-sfc.secrets.from · env[].source · socket. group/X는 묶음 X다.
// app/ · tenant/ · cluster/ 접두어가 붙은 참조는 그 한 곳만 보므로 찾는 순서 표에 넣지 않는다.
import YAML from 'yaml';

export interface SecretRef {
  name: string;
  group: boolean;
}

const FIXED = /^(app|tenant|cluster)\//;
const obj = (x: unknown): Record<string, unknown> => (x && typeof x === 'object' && !Array.isArray(x) ? (x as Record<string, unknown>) : {});

export function secretRefs(yaml: string | undefined): SecretRef[] {
  if (!yaml) return [];
  let doc: Record<string, unknown>;
  try {
    doc = obj(YAML.parse(yaml));
  } catch {
    return [];
  }
  const out = new Map<string, SecretRef>();
  const add = (raw: unknown, group = false) => {
    if (typeof raw !== 'string' || !raw || FIXED.test(raw)) return;
    const g = group || raw.startsWith('group/');
    const name = raw.replace(/^group\//, '');
    if (name && !name.includes('/')) out.set(`${g ? 'g' : 's'}:${name}`, { name, group: g });
  };
  for (const k of Object.keys(obj(doc.secrets))) add(k);
  for (const raw of Object.values(obj(doc.services))) {
    const s = obj(raw);
    if (Array.isArray(s.secrets)) for (const it of s.secrets) add(typeof it === 'string' ? it : obj(it).source);
    const xs = obj(obj(s['x-sfc']).secrets);
    if (Array.isArray(xs.from)) for (const it of xs.from) add(it);
    if (Array.isArray(xs.socket)) for (const it of xs.socket) add(it);
    if (Array.isArray(xs.env)) for (const it of xs.env) add(obj(it).source);
  }
  return [...out.values()].sort((a, b) => a.name.localeCompare(b.name) || Number(a.group) - Number(b.group));
}

export type BindingWay = 'file' | 'env' | 'from' | 'socket';
/** 서비스가 비밀값을 받는 줄 하나 (캔버스 v2 TenantAppSecrets ‘서비스가 받는 비밀값’) */
export interface SecretBinding {
  service: string;
  way: BindingWay;
  /** 받는 이름: 파일 경로 · 환경 변수 이름. from · 소켓은 비어 있음 */
  as?: string;
  /** app.yaml에 적힌 이름(범위 접두어 · group/ 그대로) */
  source: string;
  /** 범위 없이 찾는 이름이면 그 이름(찾는 순서 표와 맞춰 봄) */
  ref?: SecretRef;
}

/** 상대 target은 /run/secrets/ 아래 (docs/reference/secret-delivery.md ‘파일’) */
const filePath = (target: string) => (target.startsWith('/') ? target : `/run/secrets/${target}`);

export function secretBindings(yaml: string | undefined): SecretBinding[] {
  if (!yaml) return [];
  let doc: Record<string, unknown>;
  try {
    doc = obj(YAML.parse(yaml));
  } catch {
    return [];
  }
  const out: SecretBinding[] = [];
  const refOf = (raw: string): SecretRef | undefined => {
    if (FIXED.test(raw)) return undefined;
    const group = raw.startsWith('group/');
    const name = raw.replace(/^group\//, '');
    return name && !name.includes('/') ? { name, group } : undefined;
  };
  for (const [service, raw] of Object.entries(obj(doc.services)).sort(([a], [b]) => a.localeCompare(b))) {
    const s = obj(raw);
    const push = (way: BindingWay, source: unknown, as?: string) => {
      if (typeof source === 'string' && source) out.push({ service, way, source, ...(as ? { as } : {}), ref: refOf(source) });
    };
    if (Array.isArray(s.secrets))
      for (const it of s.secrets) {
        const src = typeof it === 'string' ? it : obj(it).source;
        const target = typeof it === 'string' ? it : (obj(it).target ?? src);
        push('file', src, typeof target === 'string' ? filePath(target) : undefined);
      }
    const xs = obj(obj(s['x-sfc']).secrets);
    if (Array.isArray(xs.env)) for (const it of xs.env) push('env', obj(it).source, typeof obj(it).name === 'string' ? (obj(it).name as string) : undefined);
    if (Array.isArray(xs.from)) for (const it of xs.from) push('from', it);
    if (Array.isArray(xs.socket)) for (const it of xs.socket) push('socket', it);
  }
  return out;
}
