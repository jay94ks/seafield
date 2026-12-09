// SPDX-License-Identifier: Apache-2.0

// 목업: 노드 › 보유 VPS (UI-12C, docs/reference/web-api/54-vps.md "보유 VPS (Hostinger)"). 설치 단계는 몇 초 뒤 저절로 오른다.
// API 토큰은 받기만 하고 남기지 않는다(끝 네 글자만).
import type { RawResponse } from '../client';
import type { VpsAccount } from '../vps';
import type { OwnedInstance, OwnedServer, OwnedServerStatus } from '../ownedVps';
import { supportedImage } from '../ownedVps';
import * as fx from './fixtures';
import { addProviderSource } from './providers';

type Applied = { code: number; errorCode?: string } | void;
interface Ctx {
  on: (method: string, pattern: string, h: (m: string[], body: Record<string, unknown>, q: URLSearchParams) => RawResponse | undefined) => void;
  ok: (json: unknown, status?: number) => RawResponse;
  err: (status: number, code: string, message?: string) => RawResponse;
  user: () => fx.MockUser;
  submit: (user: fx.MockUser, body: Record<string, unknown>, action: string, apply: () => Applied) => RawResponse;
}

const now = () => Math.floor(Date.now() / 1000);
const D = 86400;
const month = () => new Date().toISOString().slice(0, 7);
const st = {
  revision: 12,
  accountRevision: 3,
  accounts: [{ name: 'hostinger-main', vendor: 'hostinger', overageKRWPerGB: 0, keyHint: 'a9f2', addedBy: 'alice', addedAt: now() - 40 * D }] as VpsAccount[],
  servers: [
    { name: 'hs-fra-1', account: 'hostinger-main', instanceID: '402117', install: 'ssh', port: 7700, protect: 'exclude', phase: 'running', publicIP: '82.180.131.7', attachedBy: 'alice', attachedAt: now() - 24 * D, updatedBy: 'alice', updatedAt: now() - 24 * D },
    { name: 'hs-nl-1', account: 'hostinger-main', instanceID: '388210', install: 'manual', port: 7700, protect: 'exclude', phase: 'running', publicIP: '89.116.38.20', limit: { at: now() - 600, month: month(), mode: 'exclude', usedMB: 3_700_000, monthMB: 4_000_000, reachAt: now() + 1.2 * D }, attachedBy: 'bob', attachedAt: now() - 10 * D, updatedBy: 'bob', updatedAt: now() - 10 * D },
    { name: 'hs-us-1', account: 'hostinger-main', instanceID: '377001', install: 'existing', voter: true, protect: 'low-weight', phase: 'running', publicIP: '145.223.80.14', limit: { at: now() - 2 * D, month: month(), mode: 'low-weight', usedMB: 15_100_000, monthMB: 16_000_000, reachAt: now() - D }, attachedBy: 'alice', attachedAt: now() - 26 * D, updatedBy: 'alice', updatedAt: now() - 26 * D },
  ] as OwnedServer[],
  status: new Map<string, Omit<OwnedServerStatus, 'name' | 'updatedAt'>>([
    ['hs-fra-1', { usedMB: 3_100_000, monthMB: 8_000_000, reachAt: 0, plan: 'KVM 2', zone: 'Germany · Frankfurt', image: 'Ubuntu 24.04 LTS', instanceStatus: 'running', subscriptionStatus: 'active', expiresAt: now() + 106 * D, autoRenew: true, currency: 'USD', renewalCost: 5988 }],
    ['hs-nl-1', { usedMB: 3_700_000, monthMB: 4_000_000, reachAt: now() + 1.2 * D, plan: 'KVM 1', zone: 'Netherlands', image: 'Ubuntu 24.04 LTS', instanceStatus: 'running', subscriptionStatus: 'active', expiresAt: now() + 20 * D, currency: 'USD', renewalCost: 899 }],
    ['hs-us-1', { usedMB: 16_000_000, monthMB: 16_000_000, reachAt: 0, plan: 'KVM 4', zone: 'USA · Boston', image: 'Ubuntu 26.04 LTS', instanceStatus: 'running', subscriptionStatus: 'active', expiresAt: now() + 11 * D, currency: 'USD', renewalCost: 1799 }],
  ]),
  instances: [
    { id: '728114', plan: 'KVM 2', zone: 'Singapore', publicIP: '147.93.86.2', image: 'Ubuntu 24.04 LTS', status: 'running', expiresAt: now() + 364 * D },
    { id: '604233', plan: 'KVM 1', zone: 'India', publicIP: '82.25.104.9', image: 'Ubuntu 26.04 LTS', status: 'running', expiresAt: now() + 65 * D },
    { id: '511902', plan: 'KVM 1', zone: 'Brazil', publicIP: '', image: 'Debian 12', status: 'running', expiresAt: now() + 90 * D },
    { id: '402117', plan: 'KVM 2', zone: 'Germany · Frankfurt', publicIP: '82.180.131.7', image: 'Ubuntu 24.04 LTS', status: 'running', expiresAt: now() + 106 * D },
    { id: '388210', plan: 'KVM 1', zone: 'Netherlands', publicIP: '89.116.38.20', image: 'Ubuntu 24.04 LTS', status: 'running', expiresAt: now() + 20 * D },
    { id: '377001', plan: 'KVM 4', zone: 'USA · Boston', publicIP: '145.223.80.14', image: 'Ubuntu 26.04 LTS', status: 'running', expiresAt: now() + 11 * D },
  ] as Omit<OwnedInstance, 'attached'>[],
};

/** 설치 단계(목업): 1 읽기 → 2 확인 → 3 초대 → 4 가입 */
const steps = new Map<string, number>();
function later(name: string, ms: number, f: (s: OwnedServer) => void) {
  setTimeout(() => {
    const s = st.servers.find((x) => x.name === name);
    if (s) {
      f(s);
      st.revision++;
    }
  }, ms);
}
const stepOf = (s: OwnedServer) => (s.phase === 'failed' ? 0 : s.phase === 'running' ? 4 : steps.get(s.name) ?? 1);

addProviderSource({
  rev: () => st.accountRevision,
  list: () => st.accounts.map((a) => ({ name: a.name, vendor: a.vendor, features: ['vps-owned'], keyHint: a.keyHint ?? '', sshPublic: a.sshPublic, uses: st.servers.filter((s) => s.account === a.name).map((s) => ({ account: a.name, feature: 'vps-owned', owner: 'sfcd', ref: s.name })), addedBy: a.addedBy, addedAt: a.addedAt, updatedBy: a.updatedBy, updatedAt: a.updatedAt })),
});

export function registerOwnedVps({ on, ok, err, user, submit }: Ctx) {
  const admin = () => user().systemAdmin;
  const deny = () => err(403, 'denied', '시스템 관리자 권한이 필요합니다.');
  const cas = (b: Record<string, unknown>, rev: number): Applied => (b.expected !== undefined && Number(b.expected) !== rev ? { code: 1 } : undefined);
  const findServer = (n: string) => st.servers.find((s) => s.name === n);

  on('GET', '/system/owned-vps', () => {
    if (!admin()) return deny();
    const installSteps = Object.fromEntries(st.servers.map((s) => [s.name, stepOf(s)]));
    const servers = st.servers.flatMap((s) => {
      const x = st.status.get(s.name);
      if (!x) return [];
      return [{ name: s.name, updatedAt: now() - 120, ...x, usedMB: s.phase === 'running' ? x.usedMB : 0 }];
    });
    return ok({ revision: st.revision, accounts: st.accounts, servers: st.servers, installSteps, enrollHosts: ['sfc.example.com', 'web.example.org'], status: { leader: 'node-a', servers } });
  });
  on('GET', '/system/owned-vps/accounts/:a/instances', (m) => {
    if (!admin()) return deny();
    if (!st.accounts.some((a) => a.name === m[0])) return err(404, 'not-found', 'no such account');
    const used = new Map(st.servers.filter((s) => s.account === m[0]).map((s) => [s.instanceID, s.name]));
    return ok({ instances: st.instances.map((i) => ({ ...i, attached: used.get(i.id) })) });
  });

  // 계정
  // 계정 연결·키 교체·지우기는 외부 공급자 경로(60-providers.md). hostinger 계정만 받는다
  on('POST', '/system/providers', (_m, b) => {
    if (b.vendor !== 'hostinger') return undefined;
    if (!admin()) return deny();
    const name = String(b.name ?? '').trim();
    if (!/^[a-z0-9][a-z0-9-]{0,31}$/.test(name)) return err(422, 'invalid', 'name: 1-32 lower-case letters, digits and hyphens');
    if (b.vendor !== 'hostinger') return err(422, 'invalid', 'vendor: hostinger');
    const token = String(b.token ?? '');
    if (!token || token.length > 256) return err(422, 'invalid', 'token: 1..256 characters');
    if (st.accounts.some((a) => a.name === name)) return err(409, 'exists', 'the account already exists; replace its token instead');
    return submit(user(), { ...b, token: undefined, target: name }, 'put-vps-account', () => {
      st.accounts.push({ name, vendor: 'hostinger', overageKRWPerGB: 0, keyHint: token.slice(-4), addedBy: user().username, addedAt: now() });
      st.accountRevision++;
    });
  });
  on('POST', '/system/providers/:a/rotate-key', (m, b) => {
    const a = st.accounts.find((x) => x.name === m[0]);
    if (!a) return undefined;
    if (!admin()) return deny();
    const token = String(b.token ?? '');
    if (!token || token.length > 256) return err(422, 'invalid', 'token: 1..256 characters');
    return submit(user(), { ...b, token: undefined, target: a.name }, 'put-vps-account', () => {
      const c = cas(b, st.accountRevision);
      if (c) return c;
      Object.assign(a, { keyHint: token.slice(-4), updatedBy: user().username, updatedAt: now() });
      st.accountRevision++;
    });
  });
  on('DELETE', '/system/providers/:a', (m, b) => {
    const a = st.accounts.find((x) => x.name === m[0]);
    if (!a) return undefined;
    if (!admin()) return deny();
    if (st.servers.some((s) => s.account === a.name)) return err(409, 'in-use', 'servers of this account are attached; detach them first');
    return submit(user(), { ...b, target: a.name }, 'remove-vps-account', () => {
      const c = cas(b, st.accountRevision);
      if (c) return c;
      st.accounts.splice(st.accounts.indexOf(a), 1);
      st.accountRevision++;
    });
  });

  // 노드
  on('POST', '/system/owned-vps/servers', (_m, b) => {
    if (!admin()) return deny();
    const name = String(b.name ?? '').trim();
    const install = String(b.install ?? '');
    if (!/^[a-z0-9][a-z0-9-]{0,62}$/.test(name)) return err(422, 'invalid', 'name: a server name');
    if (!['ssh', 'manual', 'existing'].includes(install)) return err(422, 'invalid', 'install: ssh, manual or existing');
    if ((install === 'existing') !== (b.port === undefined)) return err(422, 'invalid', 'port: the SFCP port of a new server; none with existing');
    if (b.voter && install !== 'manual') return err(422, 'invalid', 'voter: only with the manual install');
    const protect = String(b.protect ?? 'exclude');
    if (protect !== 'exclude' && protect !== 'low-weight') return err(422, 'invalid', 'protect: exclude or low-weight');
    if (!st.accounts.some((a) => a.name === b.account)) return err(404, 'not-found', 'no such owned-VPS account');
    const inst = st.instances.find((i) => i.id === String(b.instanceId ?? ''));
    if (!inst) return err(422, 'invalid', 'instanceId');
    if (!supportedImage(inst.image)) return err(422, 'invalid', 'the VPS must run Ubuntu 24.04 or 26.04 LTS');
    if (st.servers.some((s) => s.name === name || s.instanceID === inst.id)) return err(409, 'exists', 'already attached');
    const member = fx.members.some((x) => x.id === name);
    if (install === 'existing' ? !member : member) return err(422, 'invalid', install === 'existing' ? 'name: not a member' : 'name: a member already uses it');
    return submit(user(), { ...b, target: name }, 'attach-owned-vps', () => {
      const c = cas(b, st.revision);
      if (c) return c;
      const existing = install === 'existing';
      st.servers.push({ name, account: String(b.account), instanceID: inst.id, install, voter: b.voter === true || undefined, port: existing ? undefined : Number(b.port), protect, phase: existing ? 'running' : 'installing', publicIP: existing ? inst.publicIP : undefined, attachedBy: user().username, attachedAt: now(), updatedBy: user().username, updatedAt: now() });
      st.status.set(name, { usedMB: 0, monthMB: 8_000_000, reachAt: 0, plan: inst.plan, zone: inst.zone, image: inst.image, instanceStatus: 'running', subscriptionStatus: 'active', expiresAt: inst.expiresAt, currency: 'USD', renewalCost: 5988 });
      st.revision++;
      if (existing) return;
      later(name, 2000, (s) => (steps.set(name, 2), (s.publicIP = inst.publicIP)));
      // 직접 설치는 사람이 명령을 실행할 때까지 오래 기다린다(목업: 40초)
      const wait = install === 'manual' ? 40_000 : 5000;
      later(name, wait, () => steps.set(name, 3));
      later(name, wait + 3000, (s) => (s.phase = 'running'));
    });
  });
  on('PATCH', '/system/owned-vps/servers/:n', (m, b) => {
    if (!admin()) return deny();
    const s = findServer(m[0]);
    if (!s) return err(404, 'not-found', 'no such owned VPS');
    const protect = b.protect === undefined ? undefined : String(b.protect);
    if (protect === undefined && b.restore !== true) return err(422, 'invalid', 'protect: exclude or low-weight; or restore: true');
    if (protect !== undefined && protect !== 'exclude' && protect !== 'low-weight') return err(422, 'invalid', 'protect: exclude or low-weight; or restore: true');
    if (b.restore === true && !s.limit) return err(409, 'not-limited', "the server's traffic is not held");
    return submit(user(), { ...b, target: s.name }, 'set-owned-vps', () => {
      const c = cas(b, st.revision);
      if (c) return c;
      if (protect) s.protect = protect;
      if (b.restore === true) {
        s.limit = undefined;
        s.restored = { at: now(), month: month(), by: user().username };
      }
      Object.assign(s, { updatedBy: user().username, updatedAt: now() });
      st.revision++;
    });
  });
  on('DELETE', '/system/owned-vps/servers/:n', (m, b) => {
    if (!admin()) return deny();
    const s = findServer(m[0]);
    if (!s) return err(404, 'not-found', 'no such owned VPS');
    return submit(user(), { ...b, target: s.name }, 'detach-owned-vps', () => {
      const c = cas(b, st.revision);
      if (c) return c;
      st.servers.splice(st.servers.indexOf(s), 1);
      st.status.delete(s.name);
      steps.delete(s.name);
      st.revision++;
    });
  });
}
