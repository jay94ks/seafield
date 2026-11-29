// SPDX-License-Identifier: Apache-2.0

// 공유 자원 › 망 › 바깥 연결 (UI-52E, 캔버스 v297 NetworkEgress). 계약 docs/reference/web-api/58-egress.md (#1066, #1075),
// 설계 devel/proposals/app-egress.md. 세 단계(클러스터·테넌트·앱) 허용의 합집합에서 어느 단계 금지든 빼고, 바꾸기는 읽은 revision +
// 항목 하나씩(add·remove)만 보낸다. 여기 검사는 서명 전에 미리 알리는 것뿐이고 판정은 sfcd(internal/netpolicy)가 한다.
import { api } from './client';
import { tr } from '../i18n';

export type EgressLevel = 'cluster' | 'tenant' | 'app';
export interface EgressFrom {
  level: EgressLevel | string;
  tenant?: string;
  app?: string;
}
export interface EgressSourced {
  entry: string;
  from: EgressFrom;
}
export interface EgressRemoved extends EgressSourced {
  deniedBy: EgressFrom;
  deny: string;
}
export interface EgressView {
  revision: number;
  own: { allow: string[]; deny: string[] };
  inherited: { allow: EgressSourced[]; deny: EgressSourced[] };
  effective: EgressSourced[];
  removed: EgressRemoved[];
  editable: boolean;
}
export interface EgressDelta {
  add?: string[];
  remove?: string[];
}

const enc = encodeURIComponent;
const arr = <T,>(x: T[] | null | undefined): T[] => x ?? [];
const norm = (r: EgressView): EgressView => ({
  ...r,
  revision: r.revision ?? 0,
  own: { allow: arr(r.own?.allow), deny: arr(r.own?.deny) },
  inherited: { allow: arr(r.inherited?.allow), deny: arr(r.inherited?.deny) },
  effective: arr(r.effective),
  removed: arr(r.removed),
  editable: !!r.editable,
});

export const EGRESS = {
  cluster: '/cluster/egress',
  tenant: (t: string) => `/t/${enc(t)}/egress`,
  app: (t: string, a: string) => `/t/${enc(t)}/apps/${enc(a)}/egress`,
};
export const egress = async (path: string, s?: AbortSignal) => norm(await api.get<EgressView>(path, s));

export const LEVEL_TEXT: Record<string, string> = { cluster: tr('클러스터'), tenant: tr('테넌트'), app: tr('앱') };
export const levelText = (f?: EgressFrom) => (f ? (LEVEL_TEXT[f.level] ?? f.level) : '');
/** 캔버스 순서: 가까운 단계부터(앱 → 테넌트 → 클러스터) */
const RANK: Record<string, number> = { app: 0, tenant: 1, cluster: 2 };
export const nearFirst = <T extends { from: EgressFrom }>(rows: T[]): T[] => [...rows].sort((a, b) => (RANK[a.from.level] ?? 3) - (RANK[b.from.level] ?? 3));

// ── 항목 해석 (internal/netpolicy entry.go · class.go와 같은 규칙, IPv4만) ──

export type EgressKind = 'addr' | 'prefix' | 'domain' | 'wildcard';
export interface EgressEntry {
  kind: EgressKind;
  /** 저장되는 꼴(소문자·끝 점 없음·퓨니코드, 대역은 그대로) */
  text: string;
  n?: number;
  bits?: number;
  /** 도메인(와일드카드는 *. 뺀 이름) */
  name?: string;
}
export const KIND_TEXT: Record<EgressKind, string> = { addr: tr('주소'), prefix: tr('대역'), domain: tr('도메인'), wildcard: tr('하위 도메인 전부') };

function ip4(s: string): number | undefined {
  const p = s.split('.');
  if (p.length !== 4 || p.some((x) => !/^\d{1,3}$/.test(x) || Number(x) > 255 || (x.length > 1 && x[0] === '0'))) return undefined;
  return p.reduce((a, x) => a * 256 + Number(x), 0);
}
const ip4Text = (n: number) => [24, 16, 8, 0].map((s) => Math.floor(n / 2 ** s) % 256).join('.');
const mask = (n: number, bits: number) => (bits === 0 ? 0 : n - (n % 2 ** (32 - bits)));

const ldh = (l: string) => l.length > 0 && l.length <= 63 && !l.startsWith('-') && !l.endsWith('-') && /^[a-z0-9-]+$/.test(l);
/** 한글 등 ASCII가 아닌 이름은 브라우저 URL 해석으로 퓨니코드(A-label)로 바꾼다. ASCII 이름은 소문자만(숫자 이름을 IPv4로 바꾸지 않게) */
function toAscii(name: string): string | undefined {
  // eslint-disable-next-line no-control-regex
  if (/^[\x00-\x7f]*$/.test(name)) return name.toLowerCase();
  if (/[\s/?#:@[\]\\%]/.test(name)) return undefined;
  try {
    return new URL(`http://${name}/`).hostname.toLowerCase();
  } catch {
    return undefined;
  }
}

/** 주소 · 대역(CIDR) · 도메인 · *.도메인. 받지 않는 값(포트, IPv6, 틀린 꼴)은 undefined */
export function parseEgress(raw: string): EgressEntry | undefined {
  const s = raw.trim();
  if (!s || s.length > 260 || /\s/.test(s)) return undefined;
  if (s.includes('/')) {
    const [a, b, ...rest] = s.split('/');
    const n = ip4(a);
    if (rest.length || n === undefined || !/^\d{1,2}$/.test(b) || Number(b) > 32) return undefined;
    const bits = Number(b);
    // 주소 부분에 호스트 비트가 있으면 sfcd가 거절한다(1.1.1.1/24)
    if (mask(n, bits) !== n) return undefined;
    return { kind: 'prefix', text: `${ip4Text(n)}/${bits}`, n, bits };
  }
  const n = ip4(s);
  if (n !== undefined) return { kind: 'addr', text: ip4Text(n), n, bits: 32 };
  if (s.includes(':')) return undefined; // 포트, IPv6
  const wild = s.startsWith('*.');
  let name = wild ? s.slice(2) : s;
  if (name.endsWith('.')) name = name.slice(0, -1);
  const ascii = name ? toAscii(name) : undefined;
  if (!ascii || ascii.length > 253) return undefined;
  const labels = ascii.split('.');
  if (labels.length < 2 || !labels.every(ldh)) return undefined;
  return { kind: wild ? 'wildcard' : 'domain', text: wild ? `*.${ascii}` : ascii, name: ascii };
}
/** 저장되는 꼴(해석하지 못하면 그대로) */
export const canonEgress = (s: string) => parseEgress(s)?.text ?? s.trim();

// 늘 막히는 대역(netpolicy.ReservedRanges, IPv4)과 클러스터만 여는 사설 대역(netpolicy.PrivateRanges)
const RESERVED = ['10.254.0.0/16', '0.0.0.0/8', '127.0.0.0/8', '169.254.0.0/16', '192.0.0.0/24', '192.0.2.0/24', '198.18.0.0/15', '198.51.100.0/24', '203.0.113.0/24', '224.0.0.0/3'];
const PRIVATE = ['10.0.0.0/8', '100.64.0.0/10', '172.16.0.0/12', '192.168.0.0/16'];
const range = (c: string) => parseEgress(c)!;
/** outer가 inner 전부를 담는가 */
const holds = (outer: EgressEntry, inner: EgressEntry) => outer.bits! <= inner.bits! && mask(inner.n!, outer.bits!) === outer.n;
/** 대역 전체가 예약·사설 대역 안이면 그 종류. 0.0.0.0/0처럼 일부만 겹치면 공개(사설·예약 목적지는 그래도 막힘) */
export function classify(e: EgressEntry): 'public' | 'private' | 'reserved' {
  if (e.n === undefined) return 'public';
  if (RESERVED.some((r) => holds(range(r), e))) return 'reserved';
  if (PRIVATE.some((r) => holds(range(r), e))) return 'private';
  return 'public';
}

export type EgressCode = 'INVALID_ENTRY' | 'PRIVATE_ENTRY' | 'RESERVED_ENTRY' | 'ENTRY_DENIED';
/** 이 단계 목록에 더할 항목 검사: 오류 코드 또는 undefined. 금지(ENTRY_DENIED)는 coveringDeny로 따로 본다 */
export function checkEgress(raw: string, level: 'cluster' | 'tenant', list: 'allow' | 'deny'): EgressCode | undefined {
  const e = parseEgress(raw);
  if (!e) return 'INVALID_ENTRY';
  if (list === 'deny') return undefined;
  const c = classify(e);
  if (c === 'reserved') return 'RESERVED_ENTRY';
  if (c === 'private' && level !== 'cluster') return 'PRIVATE_ENTRY';
  return undefined;
}

/** 금지 d가 허용 e를 다 덮는가(netpolicy Entry.Covers): 대역은 다 담을 때만, *.x는 x의 하위 이름 전부와 *.x, x는 x만 */
export function covers(deny: string, entry: string): boolean {
  const d = parseEgress(deny);
  const e = parseEgress(entry);
  if (!d || !e) return false;
  if (d.kind === 'domain') return e.kind === 'domain' && e.name === d.name;
  if (d.kind === 'wildcard') return (e.kind === 'wildcard' && e.name === d.name) || ((e.kind === 'domain' || e.kind === 'wildcard') && e.name!.endsWith(`.${d.name}`));
  if (e.n === undefined) return false;
  return holds(d, e);
}
export const coveringDeny = <T extends { entry: string }>(denies: T[], entry: string): T | undefined => denies.find((d) => covers(d.entry, entry));

/** 0.0.0.0/0: 공개 인터넷 전체 */
export const isAll = (entry: string) => parseEgress(entry)?.text === '0.0.0.0/0';

/** 다이얼로그 '알아본 종류' 줄 */
export function kindLine(e: EgressEntry): string {
  if (e.kind === 'wildcard') return tr('{wildcard} · {name} 자신은 들지 않습니다', { wildcard: KIND_TEXT.wildcard, name: e.name ?? '' });
  if (e.kind === 'domain') return tr('{domain} · 하위 이름은 들지 않습니다', { domain: KIND_TEXT.domain });
  if (e.kind === 'prefix' && e.bits === 0) return tr('{prefix} · 공개 인터넷 전체', { prefix: KIND_TEXT.prefix });
  if (e.kind === 'prefix') return tr('{prefix} · 주소 {p1}개', { prefix: KIND_TEXT.prefix, p1: (2 ** (32 - e.bits!)).toLocaleString() });
  return KIND_TEXT.addr;
}
export const kindOf = (entry: string) => {
  const e = parseEgress(entry);
  return e ? KIND_TEXT[e.kind] : '';
};

/** 계약 코드 → 화면 문구(캔버스 NetworkEgressIx '받지 않는 값') */
export function egressErrorText(code: string, deniedBy?: EgressSourced): string | undefined {
  switch (code) {
    case 'PRIVATE_ENTRY':
      return tr('사설 대역은 클러스터 단계에서만 열 수 있습니다');
    case 'RESERVED_ENTRY':
      return tr('클러스터가 쓰거나 항상 막는 대역이라 넣을 수 없습니다');
    case 'ENTRY_DENIED':
      return deniedBy ? tr('{p0} 금지 {entry}에 다 덮여 넣어도 쓰이지 않습니다', { p0: levelText(deniedBy.from), entry: deniedBy.entry }) : tr('금지 목록에 다 덮여 넣어도 쓰이지 않습니다');
    case 'INVALID_ENTRY':
      return tr('주소, 대역, 도메인, *.도메인만 받습니다. 포트는 적지 않습니다');
  }
  return undefined;
}
