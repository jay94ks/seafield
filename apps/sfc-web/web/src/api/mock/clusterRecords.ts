// SPDX-License-Identifier: Apache-2.0

// 도메인 레코드 Domain → Record → Slot 목업 (web-api 71). 노드는 인그레스 목업의 node-a·node-b·node-c.
import type { RawResponse } from '../client';
import type { ClusterRecord, DomainRecords, RecordKind, RecordSlot, SlotView } from '../clusterRecords';
import { TTL_DEFAULT, TTL_MAX, TTL_MIN, clampTtl, recordId, slotError } from '../clusterRecords';

type Applied = { code: number; errorCode?: string } | void;
interface Ctx {
  on: (method: string, pattern: string, h: (m: string[], body: Record<string, unknown>, q: URLSearchParams) => RawResponse | undefined) => void;
  ok: (json: unknown, status?: number) => RawResponse;
  err: (status: number, code: string, message?: string) => RawResponse;
  user: () => { id: string; username: string; systemAdmin: boolean };
  submit: (user: never, body: Record<string, unknown>, action: string, apply: () => Applied) => RawResponse;
  provider: (domain: string) => string | undefined;
}

type Stored = Omit<ClusterRecord, 'slots' | 'publish'> & { slots: RecordSlot[] };
const CHOICES = [
  { node: 'node-a', v4: ['203.0.113.10'], v6: [] as string[] },
  { node: 'node-b', v4: ['203.0.113.11'], v6: ['2001:db8::11'] },
  { node: 'node-c', v4: [] as string[], v6: [] as string[] },
];
const docs = new Map<string, { revision: number; records: Stored[]; unmanaged: DomainRecords['unmanaged'] }>([
  [
    'example.com',
    {
      revision: 7,
      records: [
        { id: 'www-a', name: 'www', kind: 'host-v4', ttl: 300, slots: [{ id: 's1', manual: true, sourceText: '203.0.113.20' }, { id: 's2', manual: false, sourceNode: 'node-a' }, { id: 's3', manual: false, sourceNode: 'node-c' }] },
        { id: 'apex-aaaa', name: '@', kind: 'host-v6', ttl: 60, slots: [{ id: 's1', manual: false, sourceNode: 'node-b' }] },
        { id: 'api-a', name: 'api', kind: 'host-v4', ttl: 300, slots: [{ id: 's1', manual: false, sourceNode: 'node-z' }] },
        { id: 'docs-cname', name: 'docs', kind: 'cname', ttl: 3600, slots: [{ id: 's1', manual: true, sourceText: 'shop.example.net.' }] },
        { id: 'apex-mx', name: '@', kind: 'mx', ttl: 300, slots: [{ id: 's1', manual: true, sourceText: 'mx1.example.com.', priority: 10 }, { id: 's2', manual: true, sourceText: 'mx2.example.com.', priority: 20 }] },
        { id: 'dmarc-txt', name: '_dmarc', kind: 'txt', ttl: 300, slots: [{ id: 's1', manual: true, sourceText: 'v=DMARC1; p=none; rua=mailto:dmarc@example.com' }] },
      ],
      unmanaged: [
        { name: 'mail', type: 'MX', ttl: 7200, values: ['10 mx.example.net.'] },
        { name: '@', type: 'NS', ttl: 86400, values: ['ns1.dns-parking.com.', 'ns2.dns-parking.com.'] },
      ],
    },
  ],
]);
const docOf = (d: string) => {
  if (!docs.has(d)) docs.set(d, { revision: 0, records: [], unmanaged: [] });
  return docs.get(d)!;
};
const fam = (k: RecordKind) => (k === 'host-v4' ? 'v4' : k === 'host-v6' ? 'v6' : undefined);
function view(k: RecordKind, s: RecordSlot): SlotView {
  if (s.manual) return { ...s, resolved: [s.sourceText ?? ''] };
  const c = CHOICES.find((x) => x.node === s.sourceNode);
  const f = fam(k);
  if (!c) return { ...s, resolved: [], unresolved: 'node-gone' };
  const a = f ? c[f] : [];
  return a.length ? { ...s, resolved: a } : { ...s, resolved: [], unresolved: 'node-no-address' };
}
const reject = (status: number, code: string, at?: string): RawResponse => ({ status, json: { error: { code, message: code }, ...(at ? { at } : {}) } });

export function registerClusterRecords({ on, ok, err, user, submit, provider }: Ctx) {
  const read = (d: string): DomainRecords => {
    const doc = docOf(d);
    const prov = provider(d);
    const admin = user().systemAdmin;
    const records = doc.records.map((r): ClusterRecord => {
      const slots = r.slots.map((s) => view(r.kind, s));
      const bad = slots.filter((s) => s.unresolved).length;
      const state = !prov ? 'no-provider' : bad === slots.length ? 'kept' : r.kind === 'mx' && r.name === '@' ? 'failed' : r.kind === 'cname' ? 'pending' : 'in-sync';
      const warnings = [...(bad && bad < slots.length ? ['some-unresolved'] : []), ...(bad === slots.length ? ['all-unresolved-kept'] : []), ...(r.ttl < 300 && prov ? ['ttl-raised'] : [])];
      return { ...r, slots, publish: { state, ttl: prov ? Math.max(r.ttl, 300) : undefined, values: slots.flatMap((s) => s.resolved), ...(warnings.length ? { warnings } : {}), ...(state === 'failed' ? { error: '공급자 오류: rate limited (429)' } : {}) } };
    });
    const rank = ['in-sync', 'pending', 'kept', 'failed'];
    const worst = records.reduce((w, r) => (rank.indexOf(r.publish!.state) > rank.indexOf(w) ? r.publish!.state : w), 'in-sync');
    return {
      domain: d,
      revision: doc.revision,
      left: false,
      owner: { kind: 'cluster' },
      records,
      publish: prov ? { state: worst as 'in-sync', provider: prov, syncedAt: Math.floor(Date.now() / 1000) - 120 } : { state: 'no-provider' },
      unmanaged: prov ? doc.unmanaged : [],
      ...(admin ? { nodeChoices: CHOICES } : {}),
    };
  };
  on('GET', '/dns/domains/:d/cluster-records', (m) => ok(read(m[0])));

  /** 한 delta 검사. 통과면 undefined */
  const check = (d: string, b: Record<string, unknown>): RawResponse | undefined => {
    const doc = docOf(d);
    if (b.expected !== undefined && b.expected !== doc.revision) return reject(409, 'DNS_RECORDS_STALE');
    const admin = user().systemAdmin;
    const slotOk = (r: { id: string; kind: RecordKind }, s: RecordSlot): RawResponse | undefined => {
      if (!s.manual && !admin) return reject(403, 'DNS_SLOT_SOURCE_NODE_ADMIN', `${r.id}/${s.id}`);
      if (slotError(r.kind, s)) return reject(422, 'DNS_RECORD_INVALID', `${r.id}/${s.id}`);
      if (!s.manual && view(r.kind, s).unresolved) return reject(422, 'DNS_SLOT_SOURCE_NO_ADDRESS', `${r.id}/${s.id}`);
      return undefined;
    };
    const op = String(b.op);
    if (op === 'record-add' || op === 'record-set') {
      const r = b.record as Stored;
      const ttl = r.ttl || TTL_DEFAULT;
      if (ttl < TTL_MIN || ttl > TTL_MAX) return reject(422, 'DNS_RECORD_TTL_RANGE', r.id);
      const others = doc.records.filter((x) => x.id !== r.id);
      if (op === 'record-add' && doc.records.some((x) => x.id === r.id)) return reject(422, 'DNS_RECORD_INVALID', r.id);
      if (op === 'record-set' && !doc.records.some((x) => x.id === r.id)) return reject(404, 'DNS_RECORD_UNKNOWN', r.id);
      if (others.some((x) => x.name === r.name && (x.kind === r.kind || x.kind === 'cname' || r.kind === 'cname'))) return reject(422, 'DNS_RECORD_CONFLICT', r.id);
      if (!r.slots.length || r.slots.length > 32 || (r.kind === 'cname' && r.slots.length !== 1)) return reject(422, 'DNS_RECORDS_FULL', r.id);
      // sfcd #1489: 저장된 칸과 비교해 새로 생기거나 SourceNode가 바뀐 칸만 관리자·주소 검사
      const prev = doc.records.find((x) => x.id === r.id);
      for (const s of r.slots) {
        const was = prev?.kind === r.kind ? prev.slots.find((x) => x.id === s.id) : undefined;
        if (!s.manual && was && !was.manual && was.sourceNode === s.sourceNode) continue;
        const e = slotOk(r, s);
        if (e) return e;
      }
      return undefined;
    }
    if (op === 'clear') return undefined;
    const r = doc.records.find((x) => x.id === b.recordId);
    if (!r) return reject(404, 'DNS_RECORD_UNKNOWN', String(b.recordId));
    if (op === 'record-remove') return undefined;
    if (op === 'slot-remove') {
      if (!r.slots.some((s) => s.id === b.slotId)) return reject(404, 'DNS_SLOT_UNKNOWN', `${r.id}/${b.slotId}`);
      if (r.slots.length === 1) return reject(422, 'DNS_RECORD_INVALID', `${r.id}/${b.slotId}`);
      return undefined;
    }
    const s = b.slot as RecordSlot;
    if (op === 'slot-add' && r.slots.length >= 32) return reject(422, 'DNS_RECORDS_FULL', r.id);
    const was = r.slots.find((x) => x.id === s.id);
    if (op === 'slot-set' && !was) return reject(404, 'DNS_SLOT_UNKNOWN', `${r.id}/${s.id}`);
    if (op === 'slot-set' && !s.manual && was && !was.manual && was.sourceNode === s.sourceNode) return undefined;
    return slotOk(r, s);
  };
  const apply = (d: string, b: Record<string, unknown>) => {
    const doc = docOf(d);
    const op = String(b.op);
    if (op === 'record-add') doc.records.push({ ...(b.record as Stored), ttl: (b.record as Stored).ttl || TTL_DEFAULT });
    else if (op === 'record-set') doc.records = doc.records.map((x) => (x.id === (b.record as Stored).id ? { ...(b.record as Stored) } : x));
    else if (op === 'record-remove') doc.records = doc.records.filter((x) => x.id !== b.recordId);
    else if (op === 'clear') doc.records = [];
    else {
      const r = doc.records.find((x) => x.id === b.recordId)!;
      if (op === 'slot-add') r.slots.push(b.slot as RecordSlot);
      else if (op === 'slot-set') r.slots = r.slots.map((x) => (x.id === (b.slot as RecordSlot).id ? (b.slot as RecordSlot) : x));
      else if (op === 'slot-remove') r.slots = r.slots.filter((x) => x.id !== b.slotId);
    }
    doc.revision++;
  };
  on('PATCH', '/dns/domains/:d/cluster-records', (m, b) => {
    const bad = check(m[0], b);
    if (bad) return bad;
    const action = String(b.op).startsWith('slot') ? `dns-${b.op}` : b.op === 'clear' ? 'dns-records-clear' : `dns-${b.op}`;
    return submit(user() as never, { ...b, target: m[0] }, action, () => apply(m[0], b));
  });
  on('POST', '/dns/domains/:d/cluster-records/plan', (m, b) => {
    const bad = check(m[0], b);
    return bad ? ok({ code: (bad.json as { error: { code: string } }).error.code, at: (bad.json as { at?: string }).at }) : ok({ revision: docOf(m[0]).revision + 1 });
  });
  on('POST', '/dns/domains/:d/cluster-records/import', (m, b) => {
    const doc = docOf(m[0]);
    const u = doc.unmanaged.find((x) => x.name === b.name && x.type === b.type);
    if (!u) return err(404, 'not-found', '공급자에 그 레코드가 없습니다.');
    if (!['A', 'AAAA', 'CNAME', 'TXT', 'MX'].includes(u.type)) return err(422, 'unsupported-type');
    if (b.expected !== undefined && b.expected !== doc.revision) return reject(409, 'DNS_RECORDS_STALE');
    const kind: RecordKind = ({ A: 'host-v4', AAAA: 'host-v6', CNAME: 'cname', TXT: 'txt', MX: 'mx' } as Record<string, RecordKind>)[u.type];
    const ttl = typeof b.ttl === 'number' && b.ttl ? b.ttl : clampTtl(u.ttl);
    if (doc.records.some((x) => x.name === u.name && (x.kind === kind || x.kind === 'cname' || kind === 'cname'))) return reject(422, 'DNS_RECORD_CONFLICT');
    const id = (b.recordId as string) || recordId(u.name, kind, doc.records.map((x) => x.id));
    const slots = u.values.map((v, i): RecordSlot => {
      if (kind !== 'mx') return { id: `s${i + 1}`, manual: true, sourceText: v };
      const [p, ...h] = v.split(' ');
      return { id: `s${i + 1}`, manual: true, sourceText: h.join(' '), priority: Number(p) };
    });
    const r = submit(user() as never, { ...b, target: m[0] }, 'dns-record-add', () => {
      doc.records.push({ id, name: u.name, kind, ttl, slots });
      doc.unmanaged = doc.unmanaged.filter((x) => x !== u);
      doc.revision++;
    });
    return ttl !== u.ttl && !b.ttl ? { ...r, json: { ...(r.json as object), warnings: ['ttl-clamped'] } } : r;
  });
  on('POST', '/dns/domains/:d/cluster-records/sync', () => (user().systemAdmin ? ok({}) : err(403, 'denied')));
}
