// SPDX-License-Identifier: Apache-2.0

// 주소 칸과 주소 고르기 다이얼로그 (캔버스 v2 공통 요소 › AddressPicker).
// IP 주소와 CIDR 대역을 받는 칸은 모두 이 칸을 쓴다. 칸에 바로 써도 되고(쉼표·빈칸·줄바꿈으로 여러 개),
// '고르기'로 노드·망·자주 쓰는 대역에서 고를 수도 있다.
//
// 규칙
//  - 주소 하나는 /32 · /128을 붙여 넣는다. 범위(a-b)는 받지 않고 가장 작은 CIDR 묶음을 보여 고르게 한다.
//  - 호스트 부분이 켜진 값은 말없이 바꾸지 않는다. 대역 시작으로 맞춘 값을 보여 주고 고르게 한다.
//  - 겹침·너무 넓은 값은 칸이 정한 checks가 경고(warn) 또는 막기(block)로 알린다. 최종 검사는 클러스터가 한다.
//  - 노드·망에서 고른 것은 지금 주소를 넣는다(이름을 받는 칸이 아직 없다).

import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { createPortal } from 'react-dom';
import { Dialog } from './Dialog';
import { Badge } from './ui';
import { addrText, contains, ipString, isAddr, isAnywhere, isPrivate, lastOf, parseAddr, rangeToCidrs, sizeText, splitAddrs, type Addr } from '../lib/addr';
import { SYSTEM_CIDR, ipText } from '../lib/cidr';
import { tr } from '../i18n';

export interface AddrCheck {
  level: 'warn' | 'block';
  text: string;
}
/** 이름 있는 주소(노드·망): 고르면 cidr가 들어간다 */
export interface NamedAddr {
  group: 'node' | 'network';
  name: string;
  cidr: string;
  meta?: string;
}

const SYSTEM = `${ipText(SYSTEM_CIDR.base)}/${SYSTEM_CIDR.bits}`;

/** 기본 검사: 시스템 대역 안의 값은 막고, 모든 곳(/0)은 경고. 시스템 대역을 품는 넓은 값(10.0.0.0/8)은 그대로 둔다 */
export function defaultChecks(a: Addr): AddrCheck[] {
  const out: AddrCheck[] = [];
  const sys = parseAddr(SYSTEM) as Addr;
  if (contains(sys, a)) out.push({ level: 'block', text: tr('{sys}은(는) 시스템 대역이라 쓸 수 없습니다 (클러스터 내부 전용)', { sys: SYSTEM }) });
  if (isAnywhere(a)) out.push({ level: 'warn', text: tr('모든 곳(공개 인터넷 전체)입니다') });
  return out;
}

/** 칸에 쓴 글 하나를 검사: 맞으면 넣을 값, 아니면 이유 */
export function checkTyped(text: string, checks: (a: Addr) => AddrCheck[] = defaultChecks): { value?: string; error?: string; addr?: Addr } {
  const p = parseAddr(text);
  if (!isAddr(p)) {
    const r = rangeToCidrs(text);
    return { error: r ? tr('범위는 받지 않습니다. 고르기에서 CIDR 묶음 {n}개로 바꿔 넣으세요', { n: r.length }) : p.error };
  }
  if (p.hostSet) return { addr: p, error: tr('호스트 부분이 켜져 있습니다. 대역 시작 {fixed}(으)로 적으세요', { fixed: addrText(p) }) };
  const block = checks(p).find((c) => c.level === 'block');
  return block ? { addr: p, error: block.text } : { value: addrText(p), addr: p };
}

const RECENT = 'sfc.addr.recent';
function readRecent(): string[] {
  try {
    const v = JSON.parse(localStorage.getItem(RECENT) ?? '[]');
    return Array.isArray(v) ? v.filter((x) => typeof x === 'string').slice(0, 6) : [];
  } catch {
    return [];
  }
}
function pushRecent(vals: string[]) {
  try {
    localStorage.setItem(RECENT, JSON.stringify([...vals, ...readRecent().filter((x) => !vals.includes(x))].slice(0, 6)));
  } catch {
    // 못 남기면 최근 목록 없이 쓴다
  }
}

const COMMON: [string, () => string, boolean?][] = [
  ['0.0.0.0/0', () => tr('모든 곳 (공개 인터넷 전체 · IPv4)')],
  ['::/0', () => tr('모든 곳 (공개 인터넷 전체 · IPv6)')],
  ['10.0.0.0/8', () => tr('사설')],
  ['172.16.0.0/12', () => tr('사설')],
  ['192.168.0.0/16', () => tr('사설 · 집·사무실 망')],
  ['fc00::/7', () => tr('사설 · IPv6 ULA')],
  [SYSTEM, () => tr('시스템 대역'), true],
];

/** 쓴 값 계산: 범위 · 개수 · 종류, 고친 값, 경고 */
function Calc({ text, checks, named, onUse }: { text: string; checks: (a: Addr) => AddrCheck[]; named: NamedAddr[]; onUse: (v: string[]) => void }) {
  const p = parseAddr(text);
  if (!isAddr(p)) {
    const r = rangeToCidrs(text);
    if (r)
      return (
        <div className="note small">
          {tr('범위는 받지 않습니다. 가장 작은 CIDR 묶음 {n}개로 바꿔 넣을 수 있습니다:', { n: r.length })} <span className="mono">{r.join(', ')}</span>{' '}
          <button type="button" className="btn sm" onClick={() => onUse(r)}>
            {tr('묶음 {n}개 넣기', { n: r.length })}
          </button>
        </div>
      );
    return <div className="note er small">{p.error}</div>;
  }
  const cs = checks(p);
  const inNet = named.filter((n) => n.group === 'network').find((n) => {
    const o = parseAddr(n.cidr);
    return isAddr(o) && contains(o, p) && o.bits < p.bits;
  });
  return (
    <div className="col" style={{ gap: 6 }}>
      <dl className="kv">
        <dt>{tr('쓴 값')}</dt>
        <dd className="mono">{text.trim()}</dd>
        {p.hostSet && (
          <>
            <dt>{tr('고친 값')}</dt>
            <dd>
              <b className="mono">{addrText(p)}</b> <span className="muted small">{tr('호스트 부분이 켜져 있어 대역 시작으로 맞춤')}</span>{' '}
              <button type="button" className="btn sm" onClick={() => onUse([addrText(p)])}>
                {tr('고친 값 쓰기')}
              </button>
            </dd>
          </>
        )}
        <dt>{tr('범위')}</dt>
        <dd className="mono">
          {ipString(p.v, p.base)} – {ipString(p.v, lastOf(p))}
        </dd>
        <dt>{tr('크기')}</dt>
        <dd>
          {sizeText(p)} · /{p.bits}
        </dd>
        <dt>{tr('종류')}</dt>
        <dd>
          IPv{p.v} · {isPrivate(p) ? tr('사설') : tr('공개')}
        </dd>
      </dl>
      {inNet && (
        <div className="note wa small">
          {tr('{name}({cidr}) 안에 들어갑니다. 망 안 주소를 쓰려는 것이 맞나요?', { name: inNet.name, cidr: inNet.cidr })}{' '}
          <button type="button" className="btn sm" onClick={() => onUse([inNet.cidr])}>
            {tr('망 전체로 바꾸기')}
          </button>
        </div>
      )}
      {cs.map((c, i) => (
        <div key={i} className={`note ${c.level === 'block' ? 'er' : 'wa'} small`}>
          {c.text}
        </div>
      ))}
    </div>
  );
}

type Tab = 'common' | 'node' | 'network' | 'recent' | 'suggest';

export function AddrDialog({
  title,
  where,
  multiple,
  selected,
  named = [],
  checks = defaultChecks,
  suggest,
  onClose,
  onPick,
}: {
  title: string;
  where?: string;
  multiple?: boolean;
  selected: string[];
  named?: NamedAddr[];
  checks?: (a: Addr) => AddrCheck[];
  /** 하나만 받는 칸의 빈 대역 추천(크기 → 후보) */
  suggest?: { sizes: number[]; pick: (bits: number) => { cidr: string; note?: string; taken?: string }[] };
  onClose: () => void;
  onPick: (vals: string[]) => void;
}) {
  const [typed, setTyped] = useState('');
  const [picked, setPicked] = useState<string[]>(selected);
  const [tab, setTab] = useState<Tab>(suggest ? 'suggest' : 'common');
  const [bits, setBits] = useState(suggest?.sizes[suggest.sizes.length - 1] ?? 16);
  const recent = useMemo(readRecent, []);
  const wrap = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const el = wrap.current;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.stopPropagation();
        onClose();
      }
    };
    el?.addEventListener('keydown', onKey);
    return () => el?.removeEventListener('keydown', onKey);
  }, [onClose]);
  const why = (v: string): string | undefined => {
    const r = checkTyped(v, checks);
    return r.value ? undefined : r.error;
  };
  const add = (vals: string[]) => {
    const okVals = vals.map((v) => checkTyped(v, checks).value).filter((v): v is string => !!v);
    if (!okVals.length) return;
    if (!multiple) {
      pushRecent([okVals[0]]);
      onPick([okVals[0]]);
      return;
    }
    setPicked((p) => [...p, ...okVals.filter((v) => !p.includes(v))]);
    setTyped('');
  };
  const typedOne = splitAddrs(typed);
  const typedRes = typedOne.length === 1 ? checkTyped(typedOne[0], checks) : undefined;
  const tabs: [Tab, string, number][] = [
    ...(suggest ? ([['suggest', tr('비어 있는 대역'), 0]] as [Tab, string, number][]) : []),
    ['common', tr('자주 쓰는 대역'), COMMON.length],
    // 노드·망 묶음은 줄 것이 있을 때만
    ...(named.some((n) => n.group === 'node') ? ([['node', tr('노드'), named.filter((n) => n.group === 'node').length]] as [Tab, string, number][]) : []),
    ...(named.some((n) => n.group === 'network') ? ([['network', tr('망'), named.filter((n) => n.group === 'network').length]] as [Tab, string, number][]) : []),
    ['recent', tr('최근 쓴 것'), recent.length],
  ];
  const rows: { cidr: string; name?: string; meta?: string; off?: string }[] =
    tab === 'common'
      ? COMMON.map(([c, m, sys]) => ({ cidr: c, meta: m(), off: sys ? tr('클러스터 내부 전용') : why(c) }))
      : tab === 'recent'
        ? recent.map((c) => ({ cidr: c, off: why(c) }))
        : tab === 'suggest' && suggest
          ? suggest.pick(bits).map((s) => ({ cidr: s.cidr, name: s.taken, meta: s.note, off: s.taken ? tr('이미 쓰는 대역') : why(s.cidr) }))
          : named.filter((n) => n.group === tab).map((n) => ({ cidr: n.cidr, name: n.name, meta: n.meta, off: why(n.cidr) }));
  const okLabel = multiple ? tr('{n}개 고르기', { n: picked.length }) : typedRes?.value ? tr('{v} 고르기', { v: typedRes.value }) : tr('고르기');
  return (
    <Dialog
      title={
        <span className="row" style={{ gap: 10 }}>
          {title}
          {where && (
            <span className="muted small" style={{ fontWeight: 400 }}>
              {where}
            </span>
          )}
        </span>
      }
      width={720}
      onClose={onClose}
      footer={
        <>
          <span className="muted small grow">
            {tr('쓰고')} <span className="kbd">Enter</span> {multiple ? tr('더하기 · 붙여 넣으면 여러 줄을 한꺼번에') : tr('고르기')}
          </span>
          <button type="button" className="btn" onClick={onClose}>
            {tr('취소')}
          </button>
          <button
            type="button"
            className="btn primary"
            disabled={multiple ? false : !typedRes?.value}
            onClick={() => (multiple ? (pushRecent(picked.filter((v) => !selected.includes(v))), onPick(picked)) : typedRes?.value && add([typedRes.value]))}
          >
            {okLabel}
          </button>
        </>
      }
    >
      <div ref={wrap} className="col" style={{ gap: 10 }}>
        {multiple && picked.length > 0 && (
          <div className="row" style={{ gap: 6, flexWrap: 'wrap' }}>
            <span className="muted small">{tr('고른 것 {n}', { n: picked.length })}</span>
            {picked.map((v) => (
              <span key={v} className="chip">
                <span className="mono">{v}</span>
                <button type="button" className="chip-x" aria-label={tr('{v} 빼기', { v })} onClick={() => setPicked(picked.filter((x) => x !== v))}>
                  ✕
                </button>
              </span>
            ))}
          </div>
        )}
        <input
          className="srch mono"
          autoFocus
          value={typed}
          placeholder={suggest ? tr('대역 쓰기 (예: 10.21.0.0/16) 또는 크기 고르기') : tr('주소나 CIDR 쓰기 (예: 203.0.113.0/24, 2001:db8::/32)')}
          aria-label={tr('직접 쓰기')}
          onChange={(e) => setTyped(e.target.value)}
          onPaste={(e) => {
            if (!multiple) return;
            const vals = splitAddrs(e.clipboardData.getData('text'));
            if (vals.length > 1) {
              e.preventDefault();
              add(vals);
            }
          }}
          onKeyDown={(e) => {
            if (e.key === 'Enter') {
              e.preventDefault();
              if (typedRes?.value) add([typedRes.value]);
            }
          }}
        />
        {typedOne.length === 1 && <Calc text={typedOne[0]} checks={checks} named={named} onUse={add} />}
        {typedOne.length > 1 && (
          <div className="note small">
            {typedOne.map((v) => (
              <div key={v}>
                <span className="mono">{v}</span> · {why(v) ?? tr('맞음')}
              </div>
            ))}
            {multiple && (
              <button type="button" className="btn sm" onClick={() => add(typedOne)}>
                {tr('맞는 것 더하기')}
              </button>
            )}
          </div>
        )}
        <div className="home-tool" style={{ marginBottom: 0 }}>
          {tabs.map(([k, label, n]) => (
            <button key={k} type="button" className={`chip${tab === k ? ' on' : ''}`} aria-pressed={tab === k} onClick={() => setTab(k)}>
              {label}
              {k !== 'suggest' ? ` ${n}` : ''}
            </button>
          ))}
        </div>
        {tab === 'suggest' && suggest && (
          <div className="row" style={{ gap: 6 }}>
            <span className="muted small">{tr('크기')}</span>
            {suggest.sizes.map((b) => (
              <button key={b} type="button" className={`chip${bits === b ? ' on' : ''}`} aria-pressed={bits === b} onClick={() => setBits(b)}>
                /{b} · {sizeText(parseAddr(`10.0.0.0/${b}`) as Addr)}
              </button>
            ))}
          </div>
        )}
        <div className="lst" role="listbox" aria-multiselectable={multiple || undefined}>
          {rows.map((r) => {
            const on = multiple ? picked.includes(r.cidr) : selected.includes(r.cidr);
            return (
              <div
                key={`${r.name ?? ''}-${r.cidr}`}
                role="option"
                aria-selected={on}
                aria-disabled={!!r.off || undefined}
                className={`${on ? 'sel ' : ''}${r.off ? 'dis' : ''}`}
                onClick={() => !r.off && (!multiple ? setTyped(r.cidr) : on ? setPicked(picked.filter((x) => x !== r.cidr)) : add([r.cidr]))}
                onDoubleClick={() => !r.off && !multiple && add([r.cidr])}
              >
                <span className={multiple ? `ck${on ? ' on' : ''}` : `rd${on ? ' on' : ''}`}>{multiple && on ? '✓' : ''}</span>
                <span className="nm mono">{r.cidr}</span>
                {r.name && <Badge tone="tag">{r.name}</Badge>}
                <span className="mt">{r.off ? tr('고를 수 없음 · {why}', { why: r.off }) : r.meta ?? ''}</span>
              </div>
            );
          })}
          {rows.length === 0 && <div className="muted">{tab === 'recent' ? tr('최근 쓴 주소가 없습니다') : tr('고를 주소가 없습니다')}</div>}
        </div>
      </div>
    </Dialog>
  );
}

/** 여러 주소 칸: 칩 + 바로 쓰기 + 고르기. 비우면 none(예: 모든 곳) */
export function AddrList({
  value,
  onChange,
  where,
  named,
  checks = defaultChecks,
  none,
  disabled,
  max,
  ariaLabel,
  onTyping,
}: {
  value: string[];
  onChange: (v: string[]) => void;
  where?: string;
  named?: NamedAddr[];
  checks?: (a: Addr) => AddrCheck[];
  none?: string;
  disabled?: boolean;
  max?: number;
  ariaLabel?: string;
  /** 칸에 아직 넣지 않은 글(저장 전에 막을 때) */
  onTyping?: (text: string) => void;
}) {
  const [typed, setTyped] = useState('');
  const [open, setOpen] = useState(false);
  const typing = useRef(onTyping);
  typing.current = onTyping;
  useEffect(() => typing.current?.(typed), [typed]);
  const parts = splitAddrs(typed);
  const errs = parts.map((p) => [p, checkTyped(p, checks).error] as const).filter(([, e]) => e);
  const full = max !== undefined && value.length >= max;
  const commit = (text = typed) => {
    const vals = splitAddrs(text)
      .map((p) => checkTyped(p, checks).value)
      .filter((v): v is string => !!v && !value.includes(v));
    const bad = splitAddrs(text).filter((p) => !checkTyped(p, checks).value);
    if (vals.length) onChange([...value, ...vals].slice(0, max ?? Infinity));
    setTyped(bad.join(', '));
  };
  return (
    <>
      <span className={`addrf${disabled ? ' ro' : ''}`} role="group" aria-label={ariaLabel}>
        {value.map((v) => {
          const p = parseAddr(v);
          const named0 = named?.find((n) => n.cidr === v);
          return (
            <span key={v} className="chip" title={isAddr(p) ? `${ipString(p.v, p.base)} – ${ipString(p.v, lastOf(p))} · ${sizeText(p)}` : undefined}>
              <span className="mono">{v}</span>
              {named0 && <span className="muted small"> {named0.name}</span>}
              {!disabled && (
                <button type="button" className="chip-x" aria-label={tr('{v} 빼기', { v })} onClick={() => onChange(value.filter((x) => x !== v))}>
                  ✕
                </button>
              )}
            </span>
          );
        })}
        {disabled && value.length === 0 && none && <span className="muted small">{none}</span>}
        {!disabled && !full && (
          <input
            className="mono grow"
            aria-label={tr('주소 더하기')}
            value={typed}
            placeholder={value.length ? tr('＋ 주소') : none ?? '203.0.113.0/24'}
            onChange={(e) => setTyped(e.target.value)}
            onBlur={() => typed.trim() && commit()}
            onPaste={(e) => {
              const t = e.clipboardData.getData('text');
              if (splitAddrs(t).length > 1) {
                e.preventDefault();
                commit(t);
              }
            }}
            onKeyDown={(e) => {
              if (e.key === 'Enter' || e.key === ',') {
                e.preventDefault();
                commit();
              } else if (e.key === 'Backspace' && !typed && value.length) onChange(value.slice(0, -1));
            }}
          />
        )}
        {!disabled && (
          <button type="button" className="btn sm" onClick={() => setOpen(true)}>
            {tr('고르기')}
          </button>
        )}
      </span>
      {errs.length > 0 && (
        <span className="error small">
          {errs.map(([p, e]) => (
            <span key={p} style={{ display: 'block' }}>
              {e}
            </span>
          ))}
        </span>
      )}
      {open &&
        createPortal(
          <AddrDialog
            title={tr('주소 고르기')}
            where={where}
            multiple
            selected={value}
            named={named}
            checks={checks}
            onClose={() => setOpen(false)}
            onPick={(vals) => {
              onChange(max !== undefined ? vals.slice(0, max) : vals);
              setOpen(false);
            }}
          />,
          document.body,
        )}
    </>
  );
}

/** 하나만 받는 칸(망 대역 등). 값 옆에 범위·크기를 보여 주고 '고르기'로 빈 대역을 추천한다 */
export function AddrOne({
  value,
  onChange,
  where,
  named,
  checks = defaultChecks,
  suggest,
  disabled,
  placeholder,
  ariaLabel,
  extra,
}: {
  value: string;
  onChange: (v: string) => void;
  where?: string;
  named?: NamedAddr[];
  checks?: (a: Addr) => AddrCheck[];
  suggest?: { sizes: number[]; pick: (bits: number) => { cidr: string; note?: string; taken?: string }[] };
  disabled?: boolean;
  placeholder?: string;
  ariaLabel?: string;
  extra?: ReactNode;
}) {
  const [open, setOpen] = useState(false);
  const p = value.trim() ? parseAddr(value) : undefined;
  const info = p && isAddr(p) && !p.hostSet ? `${sizeText(p)} · ${ipString(p.v, p.base)} – ${ipString(p.v, lastOf(p))}` : undefined;
  return (
    <>
      <span className={`addrf${disabled ? ' ro' : ''}`}>
        <input className="mono grow" aria-label={ariaLabel} value={value} placeholder={placeholder} disabled={disabled} onChange={(e) => onChange(e.target.value.trim())} />
        {info && <span className="muted small">{info}</span>}
        {extra}
        {!disabled && (
          <button type="button" className="btn sm" onClick={() => setOpen(true)}>
            {tr('고르기')}
          </button>
        )}
      </span>
      {open &&
        createPortal(
          <AddrDialog
            title={tr('대역 고르기')}
            where={where}
            selected={value ? [value] : []}
            named={named}
            checks={checks}
            suggest={suggest}
            onClose={() => setOpen(false)}
            onPick={(vals) => {
              onChange(vals[0] ?? '');
              setOpen(false);
            }}
          />,
          document.body,
        )}
    </>
  );
}
