// SPDX-License-Identifier: Apache-2.0

// 도메인 레코드 Domain → Record → Slot (Jay 2026-12-01, sfcd #1489, web-api 71).
// 클러스터가 "이 도메인에 이런 레코드가 있어야 한다"를 기록하고, 웹 데몬이 그대로 DNS 공급자를 맞춘다.
// 레코드 = 이름 · 종류 · TTL 하나(Record마다, Jay 결정) · 칸 여러 개. 칸은 직접 적은 값(manual)이거나 노드(sourceNode, 관리자만).
// 변경은 언제나 delta 하나(op): 목록 전체를 보내지 않는다.
import { api } from './client';
import type { DOp } from './dto';

export type RecordKind = 'host-v4' | 'host-v6' | 'cname' | 'txt' | 'mx';
export const RECORD_KINDS: RecordKind[] = ['host-v4', 'host-v6', 'cname', 'txt', 'mx'];
/** 화면에 보이는 DNS 형식 */
export const KIND_TYPE: Record<RecordKind, string> = { 'host-v4': 'A', 'host-v6': 'AAAA', cname: 'CNAME', txt: 'TXT', mx: 'MX' };
export const TYPE_KIND: Record<string, RecordKind | undefined> = { A: 'host-v4', AAAA: 'host-v6', CNAME: 'cname', TXT: 'txt', MX: 'mx' };
const KIND_ID: Record<RecordKind, string> = { 'host-v4': 'a', 'host-v6': 'aaaa', cname: 'cname', txt: 'txt', mx: 'mx' };
/** 노드 칸을 쓸 수 있는 종류 */
export const nodeKind = (k: RecordKind) => k === 'host-v4' || k === 'host-v6';
export const familyOf = (k: RecordKind): 'v4' | 'v6' | undefined => (k === 'host-v4' ? 'v4' : k === 'host-v6' ? 'v6' : undefined);

export const TTL_DEFAULT = 300;
export const TTL_MIN = 5;
export const TTL_MAX = 3600;
export const MAX_SLOTS = 32;

export interface RecordSlot {
  id: string;
  manual: boolean;
  sourceText?: string;
  sourceNode?: string;
  priority?: number;
}
export interface SlotView extends RecordSlot {
  /** 게시할 값 */
  resolved: string[];
  unresolved?: 'node-gone' | 'node-no-address' | string;
}
export type PublishState = 'in-sync' | 'pending' | 'failed' | 'kept' | 'no-provider';
export interface ClusterRecord {
  id: string;
  name: string;
  kind: RecordKind;
  ttl: number;
  slots: SlotView[];
  publish?: { state: PublishState; ttl?: number; values?: string[]; warnings?: string[]; error?: string };
}
export interface NodeChoice {
  node: string;
  v4: string[];
  v6: string[];
}
export interface DomainRecords {
  domain: string;
  revision: number;
  left?: boolean;
  owner?: { kind: 'tenant' | 'cluster' | string; tenant?: string };
  records: ClusterRecord[];
  publish?: { state: PublishState; provider?: string; syncedAt?: number; error?: string };
  unmanaged: { name: string; type: string; ttl: number; values: string[] }[];
  /** 시스템 관리자에게만 */
  nodeChoices?: NodeChoice[];
}

export type RecordOp =
  | { op: 'record-add' | 'record-set'; record: { id: string; name: string; kind: RecordKind; ttl?: number; slots: RecordSlot[] } }
  | { op: 'record-remove'; recordId: string }
  | { op: 'slot-add' | 'slot-set'; recordId: string; slot: RecordSlot }
  | { op: 'slot-remove'; recordId: string; slotId: string }
  | { op: 'clear' };

const base = (domain: string) => `/dns/domains/${encodeURIComponent(domain)}/cluster-records`;
export const clusterRecordsPath = base;
export const domainRecords = (domain: string, signal?: AbortSignal) =>
  api.get<DomainRecords>(base(domain), signal).then((r) => ({ ...r, records: r.records ?? [], unmanaged: r.unmanaged ?? [] }));
/** 쓰지 않고 결과만: {revision} 또는 {code, at, why} */
export const planRecords = (domain: string, body: RecordOp & { expected?: number }) => api.post<{ revision?: number; code?: string; at?: string; why?: string }>(`${base(domain)}/plan`, body);

export interface OpReply {
  op?: DOp;
  warnings?: string[];
}
/** 바꾸기 한 건(delta). 응답은 op */
export const patchRecords = (domain: string, body: RecordOp & { opId: string; expected?: number }) => api.patch<OpReply>(base(domain), body);
/** 관리 안 됨 RRSet 하나를 이 모델로 옮긴다 */
export const importRecord = (domain: string, body: { opId: string; expected?: number; name: string; type: string; recordId?: string; ttl?: number }) => api.post<OpReply>(`${base(domain)}/import`, body);
/** 게시를 지금 다시 맞춘다(시스템 관리자) */
export const syncRecords = (domain: string) => api.post<unknown>(`${base(domain)}/sync`);
/** 거절 응답의 at(<record> 또는 <record>/<slot>) */
export const errorAt = (e: unknown): string | undefined => {
  const body = (e as { body?: { raw?: { at?: unknown }; at?: unknown; message?: unknown } })?.body;
  const at = body?.raw?.at ?? body?.at;
  if (typeof at === 'string' && at) return at;
  // 데몬이 at을 문장 앞("<record>/<slot>: …")에만 붙인 경우
  const m = typeof body?.message === 'string' ? /^([a-z0-9][a-z0-9-]{0,31}(?:\/[a-z0-9][a-z0-9-]{0,31})?): /.exec(body.message) : null;
  return m ? m[1] : undefined;
};
/** 가져오기 TTL: 5–3600으로 맞춘 값 */
export const clampTtl = (t: number) => Math.min(TTL_MAX, Math.max(TTL_MIN, Math.round(t) || TTL_DEFAULT));
export const IMPORT_TYPES = ['A', 'AAAA', 'CNAME', 'TXT', 'MX'];
/** 표 정렬: 이름 → 종류 */
export const recordOrder = (a: ClusterRecord, b: ClusterRecord) => (a.name === b.name ? RECORD_KINDS.indexOf(a.kind) - RECORD_KINDS.indexOf(b.kind) : a.name === '@' ? -1 : b.name === '@' ? 1 : a.name.localeCompare(b.name));

/** 편집 창의 변경을 delta 목록으로: 칸은 slot-add/set/remove를 먼저(마지막 칸이 비지 않게 뺄 것은 남는 칸이 있을 때만 앞에), 이름·TTL은 끝에 record-set(그때의 칸 그대로) */
export function recordOps(before: ClusterRecord | undefined, after: { id: string; name: string; kind: RecordKind; ttl: number; slots: RecordSlot[] }): RecordOp[] {
  const slots = after.slots.map(slotBody);
  if (!before) return [{ op: 'record-add', record: { ...after, slots } }];
  const orig = before.slots.map(slotBody);
  const ops: RecordOp[] = [];
  if (after.name !== before.name || after.ttl !== before.ttl) ops.push({ op: 'record-set', record: { id: before.id, name: after.name, kind: before.kind, ttl: after.ttl, slots } });
  const adds: RecordOp[] = [];
  const removes: RecordOp[] = [];
  for (const s of slots) {
    const o = orig.find((x) => x.id === s.id);
    if (!o) adds.push({ op: 'slot-add', recordId: before.id, slot: s });
    else if (JSON.stringify(o) !== JSON.stringify(s)) adds.push({ op: 'slot-set', recordId: before.id, slot: s });
  }
  for (const o of orig) if (!slots.some((s) => s.id === o.id)) removes.push({ op: 'slot-remove', recordId: before.id, slotId: o.id });
  const kept = orig.some((o) => slots.some((s) => s.id === o.id));
  return [...(kept ? [...removes, ...adds] : [...adds, ...removes]), ...ops];
}

/** 레코드 ID 규칙 (web-api 71 "ID 규칙"): <이름 부분>-<종류 부분>, 32바이트, 겹치면 -2, -3… */
export function recordId(name: string, kind: RecordKind, taken: string[] = []): string {
  const n = name.trim().toLowerCase();
  const part =
    n === '@' || n === ''
      ? 'apex'
      : n
          .replace(/^\*(?=\.|$)/, 'wildcard')
          .replace(/[._]/g, '-')
          .replace(/[^a-z0-9-]/g, '-')
          .replace(/-+/g, '-')
          .replace(/^-|-$/g, '') || 'apex';
  const tail = KIND_ID[kind];
  const make = (suffix: string) => {
    const room = 32 - tail.length - 1 - suffix.length;
    const head = part.slice(0, room).replace(/-$/, '');
    return `${head}-${tail}${suffix}`;
  };
  let id = make('');
  for (let i = 2; taken.includes(id); i++) id = make(`-${i}`);
  return id;
}
/** 칸 ID: 비어 있는 첫 s1, s2, … */
export function slotId(taken: string[]): string {
  let i = 1;
  while (taken.includes(`s${i}`)) i++;
  return `s${i}`;
}

const V4 = /^(25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)(\.(25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)){3}$/;
const isV6 = (s: string) => {
  if (!/^[0-9a-fA-F:.]+$/.test(s) || !s.includes(':')) return false;
  const dbl = s.split('::');
  if (dbl.length > 2) return false;
  const groups = s.split(':').filter((g) => g !== '');
  return groups.every((g) => /^[0-9a-fA-F]{1,4}$/.test(g) || V4.test(g)) && (dbl.length === 2 ? groups.length < 8 : groups.length === 8);
};
const HOST = /^(?=.{1,253}\.?$)([a-z0-9_]([a-z0-9-]{0,61}[a-z0-9])?\.)*[a-z0-9_]([a-z0-9-]{0,61}[a-z0-9])?\.?$/i;

/** 칸 검사. 화면 문구의 열쇠를 돌려준다(통과면 undefined) */
export function slotError(kind: RecordKind, s: RecordSlot): 'empty' | 'v4' | 'v6' | 'host' | 'txt-long' | 'priority' | 'node' | 'node-kind' | undefined {
  if (!s.manual) return !nodeKind(kind) ? 'node-kind' : s.sourceNode ? undefined : 'node';
  const t = (s.sourceText ?? '').trim();
  if (!t) return 'empty';
  if (kind === 'host-v4') return V4.test(t) ? undefined : 'v4';
  if (kind === 'host-v6') return isV6(t) ? undefined : 'v6';
  if (kind === 'txt') return new TextEncoder().encode(t).length > 2048 ? 'txt-long' : undefined;
  if (kind === 'mx' && !(Number.isInteger(s.priority) && s.priority! >= 0 && s.priority! <= 65535)) return 'priority';
  return HOST.test(t) ? undefined : 'host';
}
export const ttlError = (ttl: number) => (!Number.isInteger(ttl) || ttl < TTL_MIN || ttl > TTL_MAX ? 'range' : undefined);
/** 보낼 칸 모양: manual이면 sourceText만, 노드면 sourceNode만 */
export const slotBody = (s: RecordSlot): RecordSlot => (s.manual ? { id: s.id, manual: true, sourceText: (s.sourceText ?? '').trim(), ...(s.priority !== undefined ? { priority: s.priority } : {}) } : { id: s.id, manual: false, sourceNode: s.sourceNode });
