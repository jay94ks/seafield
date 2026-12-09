// SPDX-License-Identifier: Apache-2.0

// 주소 선택기(캔버스 v2 AddressPicker)가 쓰는 IP·CIDR 계산. IPv4·IPv6를 같은 모양(BigInt)으로 다룬다.
// 받는 값: 주소 하나(자동으로 /32 · /128), CIDR. 범위(a-b)는 받지 않고 가장 작은 CIDR 묶음을 보여 준다.

import { tr } from '../i18n';

export interface Addr {
  v: 4 | 6;
  /** 대역 시작(호스트 부분을 지운 값) */
  base: bigint;
  bits: number;
  /** 쓴 값에 호스트 부분이 켜져 있었다(base는 맞춘 값) */
  hostSet: boolean;
  /** 쓴 값에 /가 없었다(주소 하나) */
  single: boolean;
}

const width = (v: 4 | 6) => (v === 4 ? 32 : 128);

function v4(s: string): bigint | undefined {
  const p = s.split('.');
  if (p.length !== 4 || p.some((x) => !/^\d{1,3}$/.test(x) || Number(x) > 255 || (x.length > 1 && x.startsWith('0')))) return undefined;
  return p.reduce((n, x) => (n << 8n) | BigInt(Number(x)), 0n);
}

function v6(s: string): bigint | undefined {
  if (!/^[0-9a-fA-F:.]+$/.test(s)) return undefined;
  let tail4: bigint | undefined;
  // ::ffff:1.2.3.4 같은 IPv4 꼬리
  const dot = s.lastIndexOf(':');
  if (s.includes('.')) {
    tail4 = v4(s.slice(dot + 1));
    if (tail4 === undefined) return undefined;
    s = `${s.slice(0, dot + 1)}0:0`;
  }
  const halves = s.split('::');
  if (halves.length > 2) return undefined;
  const part = (h: string) => (h === '' ? [] : h.split(':'));
  const head = part(halves[0]);
  const tail = halves.length === 2 ? part(halves[1]) : [];
  if ([...head, ...tail].some((g) => !/^[0-9a-fA-F]{1,4}$/.test(g))) return undefined;
  const fill = 8 - head.length - tail.length;
  if (halves.length === 2 ? fill < 1 : fill !== 0) return undefined;
  const groups = [...head, ...Array(halves.length === 2 ? fill : 0).fill('0'), ...tail];
  let n = groups.reduce((acc, g) => (acc << 16n) | BigInt(parseInt(g, 16)), 0n);
  if (tail4 !== undefined) n = (n & ~0xffffffffn) | tail4;
  return n;
}

const mask = (v: 4 | 6, bits: number) => {
  const w = width(v);
  return bits === 0 ? 0n : ((1n << BigInt(bits)) - 1n) << BigInt(w - bits);
};

/** 주소 하나 또는 CIDR. 틀리면 이유 */
export function parseAddr(text: string): Addr | { error: string } {
  const s = text.trim();
  const m = /^([^/\s]+)(?:\/(\d{1,3}))?$/.exec(s);
  if (!m) return { error: tr('{s}은(는) IP 주소나 CIDR가 아닙니다', { s }) };
  const ip = m[1];
  const v: 4 | 6 = ip.includes(':') ? 6 : 4;
  const n = v === 4 ? v4(ip) : v6(ip);
  if (n === undefined) {
    if (v === 4 && /^[\d.]+$/.test(ip) && ip.split('.').length === 4) return { error: tr('{ip}은(는) IPv4 주소가 아닙니다 (칸마다 0–255)', { ip }) };
    return { error: tr('{s}은(는) IP 주소나 CIDR가 아닙니다', { s }) };
  }
  const single = m[2] === undefined;
  const bits = single ? width(v) : Number(m[2]);
  if (!single && (String(bits) !== m[2] || bits > width(v))) return { error: tr('/{bits}은(는) IPv{v}에서 쓸 수 없습니다 (0–{w})', { bits: m[2], v, w: width(v) }) };
  const base = n & mask(v, bits);
  return { v, base, bits, hostSet: base !== n, single };
}

export const isAddr = (x: Addr | { error: string }): x is Addr => !('error' in x);

export function ipString(v: 4 | 6, n: bigint): string {
  if (v === 4) return [24n, 16n, 8n, 0n].map((s) => Number((n >> s) & 255n)).join('.');
  const g = Array.from({ length: 8 }, (_, i) => Number((n >> BigInt((7 - i) * 16)) & 0xffffn));
  // 가장 긴 0 묶음(2개 이상)을 ::로
  let best = -1;
  let len = 0;
  for (let i = 0; i < 8; ) {
    if (g[i] !== 0) {
      i++;
      continue;
    }
    let j = i;
    while (j < 8 && g[j] === 0) j++;
    if (j - i > len && j - i > 1) [best, len] = [i, j - i];
    i = j;
  }
  const hex = (a: number[]) => a.map((x) => x.toString(16)).join(':');
  return best < 0 ? hex(g) : `${hex(g.slice(0, best))}::${hex(g.slice(best + len))}`;
}

/** 대역 표기(맞춘 값). 주소 하나도 /32 · /128을 붙인다 */
export const addrText = (a: Addr) => `${ipString(a.v, a.base)}/${a.bits}`;
export const lastOf = (a: Addr) => a.base | ((1n << BigInt(width(a.v) - a.bits)) - 1n);
export const sizeOf = (a: Addr) => 1n << BigInt(width(a.v) - a.bits);

/** 개수: 크면 2^n으로 */
export function sizeText(a: Addr): string {
  const n = width(a.v) - a.bits;
  return n > 32 ? tr('2^{n}개', { n }) : tr('{n}개', { n: sizeOf(a).toLocaleString('ko-KR') });
}

const PRIVATE: string[] = ['10.0.0.0/8', '172.16.0.0/12', '192.168.0.0/16', '100.64.0.0/10', '127.0.0.0/8', '169.254.0.0/16', 'fc00::/7', 'fe80::/10', '::1/128'];
export const contains = (outer: Addr, inner: Addr) => outer.v === inner.v && outer.bits <= inner.bits && (inner.base & mask(outer.v, outer.bits)) === outer.base;
export const overlapsAddr = (a: Addr, b: Addr) => contains(a, b) || contains(b, a);
export const isPrivate = (a: Addr) => PRIVATE.some((p) => contains(parseAddr(p) as Addr, a));
export const isAnywhere = (a: Addr) => a.bits === 0;

/** 범위 a-b를 가장 작은 CIDR 묶음으로. 틀리면 undefined */
export function rangeToCidrs(text: string): string[] | undefined {
  const m = /^\s*([^\s-]+)\s*-\s*([^\s-]+)\s*$/.exec(text);
  if (!m) return undefined;
  const a = parseAddr(m[1]);
  const b = parseAddr(m[2]);
  if (!isAddr(a) || !isAddr(b) || !a.single || !b.single || a.v !== b.v || a.base > b.base) return undefined;
  const w = width(a.v);
  const out: string[] = [];
  let cur = a.base;
  while (cur <= b.base && out.length < 64) {
    let bits = w;
    // cur에서 시작해 b를 넘지 않는 가장 큰 블록
    while (bits > 0) {
      const nb = bits - 1;
      const size = 1n << BigInt(w - nb);
      if ((cur & (size - 1n)) !== 0n || cur + size - 1n > b.base) break;
      bits = nb;
    }
    out.push(`${ipString(a.v, cur)}/${bits}`);
    cur += 1n << BigInt(w - bits);
  }
  // 64묶음을 넘는 범위(넓은 IPv6)는 잘라 보이지 않고 받지 않는다
  return cur <= b.base ? undefined : out;
}

/** 쉼표·빈칸·줄바꿈으로 나눈 여러 값 */
export const splitAddrs = (text: string) => text.split(/[\s,]+/).filter(Boolean);
