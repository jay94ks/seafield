// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import liveDoc from '../../../../../docs/reference/web-api/56-live.md?raw';
import watchSource from '../../../../../internal/cluster/control/watch.go?raw';
import { ApiError } from '../api/client';
import type { LiveRef } from './live';
import { BOOK, acmeCertLive, appIncidentLive, loginRecordLive, ownAccountLive, webRecordLive, anyLive, bookLive, kindsLive, appLive, appsLive, certLive, certStoreLive, dashboardLive, dnsUpstreamLive, domainListLive, domainLive, incidentLive, ingressHistoryLive, ingressLive, ingressTreeLive, networkDnsLive, networksLive, nodeNamesLive, serverUsage, serversUsage, ingressBlocksLive, notificationsLive, opsLive, patchList, registriesLive, routesLive, serverLive, serversLive, standaloneLive, volumesLive , APPROVAL_REFS, approvalsLive, ingressServersLive} from './liveTopics';

type Row = { id: string; v: number };

describe('patchList', () => {
  const list: Row[] = [
    { id: 'a', v: 1 },
    { id: 'c', v: 1 },
  ];
  it('reads only the changed rows and keeps the others', async () => {
    const read: string[] = [];
    const out = await patchList(
      list,
      [{ kind: 'tenant', name: 'c' }, { kind: 'tenant', name: 'b' }, { kind: 'tenant', name: 'a', deleted: true }],
      (r) => r.id,
      async (r) => {
        read.push(r.name);
        return { id: r.name, v: 2 };
      },
    );
    expect(read).toEqual(['c', 'b']);
    expect(out).toEqual([
      { id: 'b', v: 2 },
      { id: 'c', v: 2 },
    ]);
    expect(list[1].v).toBe(1);
  });
  it('drops a row that can no longer be read', async () => {
    const out = await patchList(list, [{ kind: 'tenant', name: 'a' }], (r) => r.id, async () => {
      throw new ApiError(403, { code: 'forbidden', message: 'no' });
    });
    expect(out.map((r) => r.id)).toEqual(['c']);
  });
  it('fails on other errors so the screen reads again', async () => {
    await expect(
      patchList(list, [{ kind: 'tenant', name: 'a' }], (r) => r.id, async () => {
        throw new ApiError(500, { code: 'internal', message: 'x' });
      }),
    ).rejects.toBeInstanceOf(ApiError);
  });
});

describe('web-own topics', () => {
  it('match their own kinds, and one incident by id', () => {
    expect(opsLive.match({ kind: 'op', name: 'x' })).toBe(true);
    expect(opsLive.match({ kind: 'notification', name: 'x' })).toBe(false);
    expect(notificationsLive.match({ kind: 'notification', name: '' })).toBe(true);
    expect(incidentLive('i1').match({ kind: 'incident', name: 'i1' })).toBe(true);
    expect(incidentLive('i1').match({ kind: 'incident', name: 'i2' })).toBe(false);
    expect(incidentLive(undefined).match({ kind: 'incident', name: 'i1' })).toBe(false);
  });
});

describe('server topics', () => {
  it('match server records and reports of that server', () => {
    expect(serversLive.match({ kind: 'node-observation', name: 'n1' })).toBe(true);
    expect(serversLive.match({ kind: 'app', tenant: 't', name: 'web' })).toBe(false);
    // 이름만 쓰는 읽기는 관측·엔진 알림에는 다시 읽지 않고 노드 기록 변경에만 읽는다
    expect(nodeNamesLive.match({ kind: 'node', name: 'n1' })).toBe(true);
    expect(nodeNamesLive.match({ kind: 'node-observation', name: 'n1' })).toBe(false);
    expect(nodeNamesLive.match({ kind: 'engine.container', name: 'n1' })).toBe(false);
    // 잰 수치는 node-measured로만 오고, 구조 알림(node-observation)에는 오지 않는 조회가 따로 있다
    expect(serversLive.match({ kind: 'node-measured', name: 'n1' })).toBe(false);
    expect(serversUsage.match({ kind: 'node-measured', name: 'n1' })).toBe(true);
    expect(serversUsage.match({ kind: 'node-observation', name: 'n1' })).toBe(true);
    expect(serverUsage('n1').match({ kind: 'node-measured', name: 'n2' })).toBe(false);
    expect(serverUsage('n1').match({ kind: 'node-measured', name: 'n1' })).toBe(true);
    expect(serverLive('n1').match({ kind: 'diagnostic', name: 'n1' })).toBe(true);
    expect(serverLive('n1').match({ kind: 'node-report', name: 'n2' })).toBe(false);
    expect(dashboardLive.match({ kind: 'op', name: 'x' })).toBe(false);
    expect(dashboardLive.match({ kind: 'node-observation', name: 'n1' })).toBe(true);
  });
});

describe('tenant resource topics', () => {
  it('match records and task observations of that tenant and app', () => {
    expect(appsLive('t').match({ kind: 'app', tenant: 't', name: 'web' })).toBe(true);
    expect(appsLive('t').match({ kind: 'app', tenant: 'u', name: 'web' })).toBe(false);
    expect(appsLive('t').match({ kind: 'node-observation', tenant: 't', app: 'web', name: 'n1' })).toBe(true);
    expect(appsLive('t').match({ kind: 'node-observation', tenant: 't', name: 'n1' })).toBe(false);
    expect(appLive('t', 'web').match({ kind: 'node-observation', tenant: 't', app: 'db', name: 'n1' })).toBe(false);
    expect(appLive('t', 'web').match({ kind: 'app', tenant: 't', name: 'web' })).toBe(true);
    expect(volumesLive('t').match({ kind: 'volume', tenant: 't', name: 'data' })).toBe(true);
    expect(networksLive('t').match({ kind: 'network', name: 'sys' })).toBe(true);
    expect(networksLive(undefined).match({ kind: 'network', tenant: 't', name: 'n' })).toBe(false);
  });
  it('a route another tenant opens toward this tenant re-reads this tenant', () => {
    // sfcd names a cross-tenant route once per end tenant, with the source's name
    expect(routesLive('b').match({ kind: 'route', tenant: 'b', name: 'a/db' })).toBe(true);
    expect(routesLive('a').match({ kind: 'route', tenant: 'a', name: 'a/db' })).toBe(true);
    expect(routesLive('c').match({ kind: 'route', tenant: 'a', name: 'a/db' })).toBe(false);
    expect(routesLive('a').match({ kind: 'network', tenant: 'a', name: 'n' })).toBe(true);
    expect(routesLive(undefined).match({ kind: 'route', tenant: 'a', name: 'a/db' })).toBe(false);
  });
});

describe('standalone topic', () => {
  it('wakes on the tenant-only standalone ref and app-less container notices', () => {
    expect(standaloneLive('t').match({ kind: 'standalone', tenant: 't', name: '' })).toBe(true);
    expect(standaloneLive('t').match({ kind: 'standalone', tenant: 'u', name: '' })).toBe(false);
    expect(standaloneLive('t').match({ kind: 'engine.container', tenant: 't', name: 'n1', container: 'c1' })).toBe(true);
    expect(standaloneLive('t').match({ kind: 'engine.container', tenant: 't', app: 'web', name: 'n1', container: 'c1' })).toBe(false);
    expect(standaloneLive('t').match({ kind: 'app', tenant: 't', name: 'web' })).toBe(false);
    expect(standaloneLive(undefined).match({ kind: 'standalone', tenant: 't', name: '' })).toBe(false);
  });
});

describe('engine notices', () => {
  it('reach the server and the app of the container', () => {
    const e = { kind: 'engine.container', name: 'n1', tenant: 't', app: 'web', container: 'c1', reasons: 'die,start' };
    expect(serverLive('n1').match(e)).toBe(true);
    expect(appLive('t', 'web').match(e)).toBe(true);
    expect(appsLive('t').match(e)).toBe(true);
    expect(appLive('t', 'db').match(e)).toBe(false);
    expect(serversLive.match({ kind: 'engine.node', name: 'n1', reasons: 'lag' })).toBe(true);
  });
});

describe('cluster book topics', () => {
  it('registry refs reach only that tenant', () => {
    expect(registriesLive('a').match({ kind: 'registry', tenant: 'a', name: 'r1' })).toBe(true);
    expect(registriesLive('a').match({ kind: 'registry-maintenance', tenant: 'a', name: 'r1' })).toBe(true);
    expect(registriesLive('a').match({ kind: 'registry', tenant: 'b', name: 'r1' })).toBe(false);
  });
  it('ingress views keep their clock and wake on records and apps', () => {
    const t = ingressLive('a');
    expect(t.measured).toBe(true);
    expect(t.match({ kind: 'ingress', tenant: 'a', name: 'block/x' })).toBe(true);
    expect(t.match({ kind: 'ingress', name: 'gateway/n1' })).toBe(true);
    expect(t.match({ kind: 'ingress', tenant: 'b', name: 'host-policy' })).toBe(false);
    expect(t.match({ kind: 'app', tenant: 'a', name: 'web' })).toBe(true);
    expect(ingressHistoryLive.match({ kind: 'ingress', tenant: 'a', name: 'history' })).toBe(true);
    expect(ingressHistoryLive.match({ kind: 'ingress', tenant: 'a', name: 'block/x' })).toBe(false);
    expect(ingressTreeLive.match({ kind: 'ingress-slot', tenant: 'a', name: 's-1' })).toBe(true);
    expect(ingressTreeLive.match({ kind: 'ingress-point', name: 'm-1' })).toBe(true);
    expect(ingressTreeLive.match({ kind: 'ingress', name: 'history' })).toBe(false);
  });
  it('network DNS follows its network and that tenant\'s apps', () => {
    const t = networkDnsLive('a', 'n1');
    expect(t.match({ kind: 'dns', tenant: 'a', name: 'n1' })).toBe(true);
    expect(t.match({ kind: 'dns', tenant: 'a', name: 'n2' })).toBe(false);
    expect(t.match({ kind: 'app', tenant: 'a', name: 'web' })).toBe(true);
    expect(t.match({ kind: 'app', tenant: 'b', name: 'web' })).toBe(false);
  });
  it('certificate store', () => {
    expect(certStoreLive.measured).toBeUndefined();
    expect(certStoreLive.match({ kind: 'acme-responder', name: 'acme-responder' })).toBe(true);
    expect(certLive('id1').match({ kind: 'certificate', name: 'id1' })).toBe(true);
    expect(certLive('id1').match({ kind: 'certificate', name: 'id2' })).toBe(false);
    expect(domainListLive.measured).toBeUndefined();
    expect(domainListLive.match({ kind: 'dns-domain', name: 'shop.example', tenant: '' })).toBe(true);
    expect(domainLive('shop.example').match({ kind: 'dns-domain', name: 'shop.example' })).toBe(true);
    expect(domainLive('shop.example').match({ kind: 'dns-domain', name: 'other.example' })).toBe(false);
    expect(acmeCertLive('c1').match({ kind: 'acme-cert', name: 'c1' })).toBe(true);
    expect(acmeCertLive('c1').match({ kind: 'acme-cert', name: 'c2' })).toBe(false);
  });
});

describe('dnsUpstreamLive', () => {
  it('matches dns-upstream node observations, per tenant when given', () => {
    const r = (source: string, tenant?: string) => ({ kind: 'node-observation', name: 'node-a', source, tenant }) as LiveRef;
    expect(dnsUpstreamLive().match(r('dns-upstream'))).toBe(true);
    expect(dnsUpstreamLive().match(r('dns-upstream/shop', 'shop'))).toBe(true);
    expect(dnsUpstreamLive('shop').match(r('dns-upstream/shop', 'shop'))).toBe(true);
    expect(dnsUpstreamLive('shop').match(r('dns-upstream'))).toBe(false);
    expect(dnsUpstreamLive().match(r('container-health', 'shop'))).toBe(false);
  });
});

describe('policy book topic', () => {
  it('follows only the named books', () => {
    expect(bookLive(BOOK.egress).match({ kind: 'book', name: BOOK.egress })).toBe(true);
    expect(bookLive(BOOK.egress).match({ kind: 'book', name: BOOK.firewall })).toBe(false);
    expect(bookLive(BOOK.egress).match({ kind: 'app', tenant: 't', name: BOOK.egress })).toBe(false);
    expect(anyLive(bookLive(BOOK.egress), kindsLive('tenant')).match({ kind: 'tenant', name: 't' })).toBe(true);
  });
});

describe('web daemon record topics', () => {
  it('follows only the named web records, and an app policy only for its app', () => {
    expect(webRecordLive('notify-prefs').match({ kind: 'web-record', name: 'notify-prefs' })).toBe(true);
    expect(webRecordLive('notify-prefs').match({ kind: 'web-record', name: 'ai-usage' })).toBe(false);
    expect(webRecordLive('notify-prefs').match({ kind: 'notification', name: 'notify-prefs' })).toBe(false);
    const t = appIncidentLive('shop', 'web');
    expect(t.match({ kind: 'web-record', tenant: 'shop', name: 'app-incident/web' })).toBe(true);
    expect(t.match({ kind: 'web-record', tenant: 'shop', name: 'app-incident/api' })).toBe(false);
    expect(t.match({ kind: 'web-record', tenant: 'other', name: 'app-incident/web' })).toBe(false);
    expect(t.match({ kind: 'app', tenant: 'shop', name: 'web' })).toBe(true);
    expect(t.match({ kind: 'app', tenant: 'shop', name: 'api' })).toBe(false);
  });
});

describe('login record topic', () => {
  it('follows login records only', () => {
    expect(loginRecordLive.match({ kind: 'login-record', name: 'node-a' })).toBe(true);
    expect(loginRecordLive.match({ kind: 'own-account', name: 'alice' })).toBe(false);
  });
});

describe('own account topic', () => {
  it('follows only the own account row', () => {
    expect(ownAccountLive('alice').match({ kind: 'own-account', name: 'alice' })).toBe(true);
    expect(ownAccountLive('alice').match({ kind: 'own-account', name: 'bob' })).toBe(false);
    expect(ownAccountLive('alice').match({ kind: 'user', name: 'alice' })).toBe(false);
    expect(ownAccountLive(undefined).match({ kind: 'own-account', name: '' })).toBe(false);
  });
});

describe('ingress block list refs', () => {
  const t = ingressBlocksLive('shop');
  it('follows block changes and nodes only', () => {
    expect(t.match({ kind: 'ingress', tenant: 'shop', name: 'block/x' })).toBe(true);
    expect(t.match({ kind: 'ingress', name: 'block/x' })).toBe(true);
    expect(t.match({ kind: 'node', name: 'n' })).toBe(true);
    expect(t.match({ kind: 'ingress', tenant: 'shop', name: 'balance/a/b' })).toBe(false);
    expect(t.match({ kind: 'ingress', tenant: 'other', name: 'block/x' })).toBe(false);
    expect(t.match({ kind: 'app', tenant: 'shop', name: 'a' })).toBe(false);
  });
});

describe('ingress node card refs', () => {
  it('follows nodes, gateways and app routes only', () => {
    expect(ingressServersLive.match({ kind: 'node', name: 'n' })).toBe(true);
    expect(ingressServersLive.match({ kind: 'app', tenant: 't', name: 'a' })).toBe(true);
    expect(ingressServersLive.match({ kind: 'ingress', name: 'gateway/n' })).toBe(true);
    expect(ingressServersLive.match({ kind: 'ingress', tenant: 't', name: 'balance/a/b' })).toBe(false);
    expect(ingressServersLive.match({ kind: 'ingress', name: 'block/x' })).toBe(false);
  });
});

describe('approval refs', () => {
  // 브라우저가 받는 참조 종류: 계약 문서의 목록과 sfcd 변경 감시가 내는 것
  const kinds = new Set<string>();
  const doc = liveDoc;
  for (const line of doc.slice(doc.indexOf('`refs` 항목'), doc.indexOf('## 조회 번호')).split('\n')) {
    const head = /^- ((?:`[^`]+`·?)+)/.exec(line);
    if (head) for (const m of head[1].matchAll(/`([^`]+)`/g)) kinds.add(m[1]);
  }
  for (const m of watchSource.matchAll(/WatchKey\{Kind: "([^"]+)"/g)) kinds.add(m[1]);

  it('says for every ref kind whether it can change the approvals', () => {
    expect(kinds.size).toBeGreaterThan(30);
    expect([...kinds].filter((k) => !(k in APPROVAL_REFS))).toEqual([]);
  });

  it('reads again for a kind the table does not know', () => {
    expect(approvalsLive.match({ kind: 'something-new', name: 'x' })).toBe(true);
    expect(approvalsLive.match({ kind: 'node-observation', name: 'n' })).toBe(false);
    expect(approvalsLive.match({ kind: 'app', tenant: 't', name: 'a' })).toBe(true);
  });
});
