// SPDX-License-Identifier: Apache-2.0

// 목업: 승인 대기 공통 목록과 결정 (docs/reference/web-api/62-approvals.md). 개발용 화면 확인에만 쓰고 운영 빌드에는 들어가지 않는다.
import type { RawResponse } from '../client';
import type { Approval } from '../../lib/approvals';

interface Ctx {
  on: (method: string, pattern: string, h: (m: string[], body: Record<string, unknown>, query: URLSearchParams) => RawResponse) => void;
  ok: (json: unknown, status?: number) => RawResponse;
  err: (status: number, code: string, message?: string, extra?: Record<string, unknown>) => RawResponse;
  me: () => { username: string; systemAdmin: boolean };
  canRead: (t: string) => boolean;
  canWrite: (t: string) => boolean;
  submit: (body: Record<string, unknown>, action: string) => RawResponse;
}

const min = 60_000;
const now = () => Date.now();
const base = (x: Partial<Approval> & Pick<Approval, 'kind' | 'id' | 'subject' | 'effect' | 'scope'>): Approval => ({
  requestedBy: 'alice',
  requestedAt: now() - 11 * min,
  expiresAt: 0,
  state: 'pending',
  deciders: [],
  proof: 'signature',
  canDecide: false,
  revision: 1000 + Math.floor(Math.random() * 1000),
  ...x,
});

let items: Approval[] | undefined;
const seed = (): Approval[] => [
  base({
    kind: 'secret-group',
    id: 'shop/php-shop/b77d210',
    scope: { level: 'app', tenant: 'shop', app: 'php-shop' },
    subject: 'php-shop 배포 · 비밀값 묶음 db-cred',
    effect: '승인하면 php-shop이 db-cred를 읽고 배포가 이어집니다.',
    deciders: [{ role: 'password' }],
    proof: 'password',
    groups: [{ realm: 'shop', group: 'db-cred', services: ['web', 'worker'] }],
  }),
  base({
    kind: 'cd-candidate',
    id: 'shop/php-shop/b77d210c4e',
    scope: { level: 'app', tenant: 'shop', app: 'php-shop' },
    subject: '자동 배포 후보 b77d210',
    effect: 'php-shop을 b77d210으로 배포합니다. qa-gate 보류: e2e 3개 실패.',
    requestedBy: 'cd',
    requestedAt: now() - 23 * min,
    deciders: [{ role: 'cd-approver', tenant: 'shop' }],
    approve: { action: 'approve-cd-candidate', payload: {} },
    deny: { action: 'reject-cd-candidate', payload: {} },
  }),
  base({
    kind: 'incident-action',
    id: 'inc-0416',
    scope: { level: 'app', tenant: 'shop', app: 'php-shop' },
    subject: '장애 대응 · inc-0416 · worker 재시작',
    effect: 'php-shop worker 컨테이너를 다시 시작합니다. 영향 낮음 · 요청 몇 초 끊김.',
    requestedBy: 'incident',
    requestedAt: now() - 2 * min,
    expiresAt: now() + 18 * min,
    deciders: [{ role: 'tenant-admin', tenant: 'shop' }],
    proof: 'signature',
  }),
  base({
    kind: 'ingress-host',
    id: 'shop/shop.example',
    scope: { level: 'tenant', tenant: 'shop' },
    subject: '인그레스 주소 shop.example /admin',
    effect: '테넌트 shop이 클러스터 도메인 아래 shop.example을 씁니다.',
    requestedBy: 'bob',
    requestedAt: now() - 120 * min,
    deciders: [{ role: 'system-admin' }],
    approve: { action: 'grant-ingress-host', payload: {} },
    deny: { action: 'deny-ingress-host', payload: {} },
  }),
  base({
    kind: 'network-route',
    id: 'shop/r-ingest',
    scope: { level: 'tenant', tenant: 'analytics' },
    subject: '테넌트 간 연결 shop → analytics (tcp 443)',
    effect: 'shop-net에서 analytics ingest:443으로 연결을 엽니다.',
    deciders: [{ role: 'tenant', tenant: 'analytics' }],
    approve: { action: 'approve-network-route', payload: {} },
    deny: { action: 'revoke-network-route', payload: {} },
  }),
  base({
    kind: 'ai-change',
    id: 'prop-7c1',
    scope: { level: 'tenant', tenant: 'shop' },
    subject: '코디네이터 제안 · shop-cache 삭제',
    effect: '쓰지 않는 shop-cache 앱을 내리고 데이터를 지웁니다. 되돌릴 수 없습니다.',
    requestedBy: 'ai',
    requestedAt: now() - 4 * min,
    deciders: [{ role: 'tenant-admin', tenant: 'shop' }],
    confirmName: 'shop-cache',
  }),
  base({
    kind: 'cd-candidate',
    id: 'shop/shop-api/4a01c9e1',
    scope: { level: 'app', tenant: 'shop', app: 'shop-api' },
    subject: '자동 배포 후보 4a01c9e',
    effect: 'shop-api를 4a01c9e로 배포합니다.',
    requestedBy: 'cd',
    deciders: [{ role: 'cd-approver', tenant: 'shop' }],
    waiting: [{ kind: 'op', op: 'op-7f3a91' }],
  }),
  base({
    kind: 'cd-candidate',
    id: 'shop/php-shop/91ab33f',
    scope: { level: 'app', tenant: 'shop', app: 'php-shop' },
    subject: '자동 배포 후보 91ab33f',
    effect: 'php-shop을 91ab33f로 배포했습니다.',
    state: 'approved',
    revision: 0,
    decision: { by: 'alice', at: now() - 3 * 60 * min },
    deciders: [{ role: 'cd-approver', tenant: 'shop' }],
  }),
];

/** 읽는 사람 기준으로 canDecide를 채운다 */
function view(ctx: Ctx, a: Approval): Approval | undefined {
  const me = ctx.me();
  const t = a.scope.tenant;
  if (a.scope.level === 'cluster' && !me.systemAdmin) return undefined;
  if (t && !ctx.canRead(t) && !me.systemAdmin) return undefined;
  let can = false;
  if (a.kind === 'ingress-host') can = me.systemAdmin;
  else if (a.kind === 'secret-group') can = !!t && ctx.canRead(t);
  else if (a.kind === 'network-route' || a.kind === 'virtual-bridge') can = !!a.deciders[0]?.tenant && ctx.canWrite(a.deciders[0].tenant);
  else can = !!t && ctx.canWrite(t);
  return { ...a, canDecide: a.state === 'pending' && can };
}

export function registerApprovals(ctx: Ctx) {
  const { on, ok, err } = ctx;
  const all = () => (items ??= seed());
  const list = (q: URLSearchParams, tenant?: string) => {
    const states = q.getAll('state');
    const kinds = q.getAll('kind');
    const want = states.length ? states : ['pending'];
    const t = tenant ?? q.get('tenant') ?? undefined;
    const out = all()
      .map((a) => view(ctx, a))
      .filter((a): a is Approval => !!a)
      .filter((a) => (want.includes('all') ? true : want.includes(a.state)))
      .filter((a) => (kinds.length ? kinds.includes(a.kind) : true))
      .filter((a) => (t ? a.scope.tenant === t : true))
      .sort((a, b) => b.requestedAt - a.requestedAt);
    return ok({ items: out, asOf: new Date().toISOString() });
  };
  on('GET', '/approvals', (_m, _b, q) => list(q));
  on('GET', '/t/:t/approvals', (m, _b, q) => {
    if (!ctx.canRead(decodeURIComponent(m[0])) && !ctx.me().systemAdmin) return err(403, 'denied', '이 테넌트가 없거나 볼 권한이 없습니다.');
    return list(q, decodeURIComponent(m[0]));
  });
  const find = (kind: string, id: string) => all().find((a) => a.kind === kind && a.id === decodeURIComponent(id));
  const done = new Map<string, RawResponse>();
  on('POST', '/approvals/:kind/:id/approve', (m, b) => {
    const a = find(m[0], m[1]);
    // 같은 opId로 다시 보내면 같은 답 (계약: 답을 잃으면 같은 opId로만 다시 보낸다)
    const again = done.get(`${m[0]}/${m[1]}/${String(b.opId)}`);
    if (again) return again;
    if (!a || a.state !== 'pending') return err(404, 'not-found', '더는 기다리는 승인이 아닙니다.');
    const v = view(ctx, a);
    if (!v?.canDecide) return err(403, 'denied', '이 승인을 결정할 권한이 없습니다.');
    if (Number(b.expected) !== a.revision) return err(409, 'approval-changed', '그사이 승인 내용이 바뀌었습니다. 다시 읽어 주세요.');
    if (a.expiresAt && a.expiresAt < now()) return err(410, 'expired', '승인 기한이 지났습니다.');
    if (a.confirmName && b.confirmName !== a.confirmName) return err(422, 'invalid', 'confirmName');
    const by = ctx.me().username;
    if (a.kind === 'secret-group') {
      const pw = (b.passwords ?? {}) as Record<string, string>;
      const keys = (a.groups ?? []).map((g) => `${g.realm}/${g.group}`);
      if (!keys.some((k) => typeof pw[k] === 'string' && pw[k])) return err(422, 'invalid', '받은 비밀번호가 이 승인의 묶음과 맞지 않습니다.');
      // 목업 규칙: 비밀번호가 'wrong'이면 틀린 비밀번호
      const groups = (a.groups ?? []).map((g) => ({ realm: g.realm, group: g.group, state: pw[`${g.realm}/${g.group}`] === 'wrong' ? 'wrong-password' : 'approved' }));
      if (groups.some((g) => g.state !== 'approved')) return ok({ kind: a.kind, id: a.id, groups });
      Object.assign(a, { state: 'approved', revision: 0, decision: { by, at: now() } });
      return ok({ kind: a.kind, id: a.id, groups });
    }
    const res = ctx.submit({ opId: b.opId, tenant: a.scope.tenant, target: a.scope.app ?? a.id }, a.approve?.action ?? `approve-${a.kind}`);
    if (res.status < 300) {
      Object.assign(a, { state: 'approved', revision: 0, decision: { by, at: now() } });
      done.set(`${m[0]}/${m[1]}/${String(b.opId)}`, res);
    }
    return res;
  });
  on('POST', '/approvals/:kind/:id/deny', (m, b) => {
    const a = find(m[0], m[1]);
    if (!a || a.state !== 'pending') return err(404, 'not-found', '더는 기다리는 승인이 아닙니다.');
    if (a.kind === 'secret-group') return err(422, 'approval-no-deny', '비밀값 묶음 승인은 거절하지 않고 배포를 취소합니다.');
    const v = view(ctx, a);
    if (!v?.canDecide) return err(403, 'denied', '이 승인을 결정할 권한이 없습니다.');
    if (Number(b.expected) !== a.revision) return err(409, 'approval-changed', '그사이 승인 내용이 바뀌었습니다. 다시 읽어 주세요.');
    const r = typeof b.reason === 'string' ? b.reason : '';
    if ([...r].length > 300) return err(422, 'invalid', 'reason');
    Object.assign(a, { state: 'denied', revision: 0, decision: { by: ctx.me().username, at: now(), ...(r ? { reason: r } : {}) } });
    return { status: 204, json: undefined };
  });
}
