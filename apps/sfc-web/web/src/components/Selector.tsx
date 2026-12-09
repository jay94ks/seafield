// SPDX-License-Identifier: Apache-2.0

// 공통 선택 다이얼로그 (캔버스 v2 공통 요소 › Selector).
// 클러스터에 있는 것(사용자·테넌트·노드·디스크·경로·이미지·망 등)을 고르는 칸은 모두 이 칸(Pick)과 이 다이얼로그를 쓴다.
// 정해진 몇 개 중 고르는 칸(필터·정렬·상태)은 지금처럼 펼침 목록으로 둔다.
//
// 규칙
//  - 칸 전체가 눌리는 곳이다. 누르거나 Enter·Space, 또는 글을 쓰기 시작하면 다이얼로그가 열리고 그 글로 찾는다.
//  - 하나 고르기: 줄을 두 번 누르거나 Enter로 바로 고르고 닫힌다. 여러 개: 고른 것이 위에 쌓이고 "N개 고르기"로 닫는다.
//  - 목록은 부르는 쪽이 실시간으로 넘긴다. 열려 있는 동안 사라진 항목은 줄을 긋고 고를 수 없다.
//  - 고를 수 없는 항목도 숨기지 않고 흐리게, 이유와 함께 보인다.
//  - 최근 고른 것 3개를 맨 위에 둔다(종류·범위마다, 이 브라우저에만). 비밀값 같은 값은 여기 오지 않는다(이름만).
//  - 직접 입력을 받는 종류만 "직접 쓰기" 줄이 생기고, 칸에 "직접 입력" 꼬리표가 붙는다. 최종 검사는 클러스터가 한다.

import { Fragment, useEffect, useMemo, useRef, useState, type KeyboardEvent as RKeyboardEvent, type ReactNode } from 'react';
import { createPortal } from 'react-dom';
import { Dialog } from './Dialog';
import { Badge, type Tone } from './ui';
import { tr } from '../i18n';
import { eulReul, iGa } from '../lib/josa';

export interface SelItem {
  /** 칸에 들어가는 값 */
  id: string;
  /** 목록에서 이름 대신 보일 글(없으면 id) */
  label?: string;
  badges?: { tone: Tone; text: string }[];
  /** 오른쪽 회색 한 줄 */
  meta?: string;
  /** 고를 수 없는 이유(있으면 흐리게) */
  disabled?: string;
  /** 위에 속한 것(노드·저장소·묶음). 있으면 묶어서 보인다 */
  group?: string;
  /** 찾기에 함께 쓰는 글(주소·라벨 등) */
  keywords?: string;
}

export interface PickKind {
  /** 무엇을 고르는지(노드·테넌트…). 칸 꼬리표와 다이얼로그 제목에 쓴다 */
  noun: string;
  /** 찾기 칸 안내 */
  search?: string;
  /** 직접 쓰기를 받으면: 쓴 글이 맞지 않는 이유(맞으면 undefined) */
  free?: (text: string) => string | undefined;
  /** 최근 고른 것을 나눠 둘 이름(종류) */
  recentKey?: string;
}

const RECENT_MAX = 3;
const recentStore = (key: string) => `sfc.pick.recent.${key}`;
function readRecent(key?: string): string[] {
  if (!key) return [];
  try {
    const v = JSON.parse(localStorage.getItem(recentStore(key)) ?? '[]');
    return Array.isArray(v) ? v.filter((x) => typeof x === 'string').slice(0, RECENT_MAX) : [];
  } catch {
    return [];
  }
}
function pushRecent(key: string | undefined, ids: string[]) {
  if (!key || !ids.length) return;
  try {
    const next = [...ids, ...readRecent(key).filter((x) => !ids.includes(x))].slice(0, RECENT_MAX);
    localStorage.setItem(recentStore(key), JSON.stringify(next));
  } catch {
    // 저장하지 못하면 최근 목록 없이 쓴다
  }
}

/**
 * 하나 고르기에서 지금 고른 줄. 고른 것(choice)은 누르기·화살표·찾기로만 바뀌고, 마우스가 지나가는 것으로는 바뀌지 않는다.
 * 고른 것이 목록에 없거나 고를 수 없으면 고른 것이 없다(단추는 꺼진다).
 */
export function chosenRow<R extends { it: { id: string }; free?: boolean }>(rows: R[], choice: string | undefined, can: (r: R) => boolean): R | undefined {
  if (choice === undefined) return undefined;
  const r = rows.find((x) => x.it.id === choice);
  return r && can(r) ? r : undefined;
}

/** 찾기 글이 바뀌면 처음 고를 수 있는 줄을 고른다. 글이 비면 창을 열 때 고른 값으로 돌아간다 */
export function choiceAfterSearch<R extends { it: { id: string } }>(rows: R[], q: string, initial: string | undefined, can: (r: R) => boolean): string | undefined {
  if (!q.trim()) return initial;
  return rows.find(can)?.it.id;
}

function matches(it: SelItem, q: string) {
  if (!q) return true;
  const s = `${it.id} ${it.label ?? ''} ${it.keywords ?? ''} ${it.group ?? ''}`.toLowerCase();
  return q
    .toLowerCase()
    .split(/\s+/)
    .filter(Boolean)
    .every((w) => s.includes(w));
}

/** 칸 하나. value가 목록에 없으면 '맞지 않는 값'(free를 받는 종류는 '직접 입력') */
export function Pick({
  kind,
  items,
  value,
  onChange,
  where,
  placeholder,
  readOnly,
  loading,
  ariaLabel,
  none,
  disabled,
}: {
  kind: PickKind;
  items: SelItem[] | undefined;
  value: string;
  onChange: (v: string) => void;
  /** 다이얼로그 머리의 위치(예: 새 빌드 컨텍스트 › 빌드 노드) */
  where?: string;
  placeholder?: string;
  readOnly?: boolean;
  loading?: boolean;
  ariaLabel?: string;
  /** 비워 둘 수 있으면 비었을 때 보일 글(예: 노드가 고름). 값이 있으면 ✕로 비운다 */
  none?: string;
  /** 지금은 바꿀 수 없음(권한이 아닌 이유: 꺼져 있음·이미 정해짐) */
  disabled?: boolean;
}) {
  const locked = readOnly || disabled;
  const [open, setOpen] = useState<string | undefined>();
  const cur = items?.find((x) => x.id === value);
  const free = !!value && !cur && !!kind.free && !kind.free(value);
  const bad = !!value && !!items && !cur && !free;
  const text = value ? (cur ? cur.label ?? cur.id : value) : none ?? placeholder ?? tr('{noun}{p} 고르세요', { noun: kind.noun, p: eulReul(kind.noun) });
  const onKey = (e: RKeyboardEvent<HTMLDivElement>) => {
    if (locked) return;
    if (e.key === 'Enter' || e.key === ' ') {
      e.preventDefault();
      setOpen('');
    } else if (e.key.length === 1 && !e.ctrlKey && !e.metaKey && !e.altKey) {
      // 칸에 글을 먼저 쓰기 시작해도 다이얼로그가 열리고 그 글로 찾는다
      e.preventDefault();
      setOpen(e.key);
    }
  };
  return (
    <>
      <div
        className={`pickf${bad ? ' bad' : ''}${locked ? ' ro' : ''}${open !== undefined ? ' on' : ''}`}
        role="button"
        tabIndex={locked ? -1 : 0}
        aria-haspopup="dialog"
        aria-label={ariaLabel ?? kind.noun}
        aria-invalid={bad || undefined}
        aria-disabled={locked || undefined}
        onClick={(e) => {
          // <label> 안(Field)에 있어도 라벨이 안쪽 첫 컨트롤(✕ 등)로 누름을 넘기지 않게 한다
          e.preventDefault();
          if (!locked) setOpen('');
        }}
        onKeyDown={onKey}
      >
        <span className={`v${value ? '' : ' ph'}`} title={value ? text : undefined}>
          {text}
          {cur?.badges?.[0] && <span className="muted"> · {cur.badges[0].text}</span>}
        </span>
        {free && <span className="tagk">{tr('직접 입력')}</span>}
        {none !== undefined && value && !locked && (
          <button
            type="button"
            className="chip-x"
            aria-label={tr('비우기 ({none})', { none })}
            title={none}
            onClick={(e) => {
              e.stopPropagation();
              onChange('');
            }}
          >
            ✕
          </button>
        )}
        <span className="tagk">{kind.noun}</span>
        {!locked && <span className="pk">{tr('고르기')}</span>}
      </div>
      {bad && <span className="error small">{tr('목록에 없는 {noun}입니다 · 지워졌거나 이름이 바뀌었습니다', { noun: kind.noun })}</span>}
      {readOnly && <span className="hint small">{tr('보기만 (권한 없음)')}</span>}
      {open !== undefined &&
        createPortal(
          <SelectDialog
            kind={kind}
            items={items}
            loading={loading}
            where={where}
            initialQuery={open}
            selected={value ? [value] : []}
            onClose={() => setOpen(undefined)}
            onPick={(ids) => {
              onChange(ids[0] ?? '');
              setOpen(undefined);
            }}
          />,
          document.body,
        )}
    </>
  );
}

/** 여러 개 고르는 칸: 고른 것은 칩, 넘치면 +N */
export function PickMany({
  kind,
  items,
  value,
  onChange,
  where,
  loading,
  max = 6,
}: {
  kind: PickKind;
  items: SelItem[] | undefined;
  value: string[];
  onChange: (v: string[]) => void;
  where?: string;
  loading?: boolean;
  max?: number;
}) {
  const [open, setOpen] = useState<string | undefined>();
  const shown = value.slice(0, max);
  return (
    <>
      <div className={`pickf${open !== undefined ? ' on' : ''}`} role="button" tabIndex={0} aria-haspopup="dialog" aria-label={kind.noun} onClick={(e) => (e.preventDefault(), setOpen(''))} onKeyDown={(e) => (e.key === 'Enter' || e.key === ' ') && (e.preventDefault(), setOpen(''))}>
        <span className={`v${value.length ? '' : ' ph'}`}>
          {value.length === 0
            ? tr('{noun}{p} 고르세요', { noun: kind.noun, p: eulReul(kind.noun) })
            : shown.map((v) => (
                <span key={v} className="chip" style={{ marginRight: 4, height: 24 }}>
                  <span className="mono">{v}</span>
                  <button
                    type="button"
                    className="chip-x"
                    aria-label={tr('{v} 빼기', { v })}
                    onClick={(e) => {
                      e.stopPropagation();
                      onChange(value.filter((x) => x !== v));
                    }}
                  >
                    ✕
                  </button>
                </span>
              ))}
          {value.length > max && <span className="chip tx-more">+{value.length - max}</span>}
        </span>
        <span className="tagk">{kind.noun}</span>
        <span className="pk">{tr('고르기')}</span>
      </div>
      {open !== undefined &&
        createPortal(
          <SelectDialog
            kind={kind}
            items={items}
            loading={loading}
            where={where}
            multiple
            initialQuery={open}
            selected={value}
            onClose={() => setOpen(undefined)}
            onPick={(ids) => {
              onChange(ids);
              setOpen(undefined);
            }}
          />,
          document.body,
        )}
    </>
  );
}

type Filter = 'all' | 'ok' | 'no';

export function SelectDialog({
  kind,
  items,
  loading,
  where,
  multiple,
  initialQuery = '',
  selected,
  onClose,
  onPick,
}: {
  kind: PickKind;
  items: SelItem[] | undefined;
  loading?: boolean;
  where?: string;
  multiple?: boolean;
  initialQuery?: string;
  selected: string[];
  onClose: () => void;
  onPick: (ids: string[]) => void;
}) {
  const [q, setQ] = useState(initialQuery);
  const [filter, setFilter] = useState<Filter>('all');
  const [picked, setPicked] = useState<string[]>(selected);
  const [cursor, setCursor] = useState(0);
  // 하나 고르기에서 고른 줄(동그라미·단추·Enter가 모두 이것을 쓴다). 창을 열 때는 지금 값
  const [choice, setChoice] = useState<string | undefined>(selected[0]);
  const recent = useMemo(() => readRecent(kind.recentKey), [kind.recentKey]);
  // 열려 있는 동안 본 항목: 그 사이 사라지면 줄을 긋는다
  const seen = useRef(new Map<string, SelItem>());
  for (const it of items ?? []) seen.current.set(it.id, it);
  const live = new Set((items ?? []).map((x) => x.id));
  const gone = [...seen.current.values()].filter((x) => !live.has(x.id));
  const all = [...(items ?? []), ...gone];
  const okCount = (items ?? []).filter((x) => !x.disabled).length;
  const visible = all.filter((x) => matches(x, q) && (filter === 'all' || (filter === 'ok' ? !x.disabled && live.has(x.id) : !!x.disabled || !live.has(x.id))));
  const trimmed = q.trim();
  const freeErr = kind.free && trimmed && !all.some((x) => x.id === trimmed) ? kind.free(trimmed) : undefined;
  const freeRow = kind.free && trimmed && !all.some((x) => x.id === trimmed) ? { id: trimmed, err: freeErr } : undefined;
  const recentRows = !q && filter === 'all' ? recent.map((id) => all.find((x) => x.id === id)).filter((x): x is SelItem => !!x) : [];
  // 키보드로 움직이는 순서: 직접 쓰기 · 최근 · 나머지
  const rows: { it: SelItem; free?: boolean; err?: string; recent?: boolean }[] = [
    ...(freeRow ? [{ it: { id: freeRow.id }, free: true, err: freeRow.err }] : []),
    ...recentRows.map((it) => ({ it, recent: true })),
    ...visible.map((it) => ({ it })),
  ];
  const can = (r: (typeof rows)[number]) => (r.free ? !r.err : !r.it.disabled && live.has(r.it.id));
  const choose = (r: (typeof rows)[number] | undefined, close: boolean) => {
    if (!r || !can(r)) return;
    if (!multiple) {
      pushRecent(kind.recentKey, [r.it.id]);
      onPick([r.it.id]);
      return;
    }
    setPicked((p) => (p.includes(r.it.id) ? p.filter((x) => x !== r.it.id) : [...p, r.it.id]));
    if (close) {
      pushRecent(kind.recentKey, [r.it.id]);
    }
  };
  const wrap = useRef<HTMLDivElement>(null);
  useEffect(() => {
    // 다른 창 안에서 열려도 Esc는 이 창만 닫는다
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
  useEffect(() => setCursor((c) => Math.min(c, Math.max(0, rows.length - 1))), [rows.length]);
  // 찾기 글이 바뀌면 처음 고를 수 있는 줄로(Enter 한 번으로 고르게)
  const firstQ = useRef(true);
  useEffect(() => {
    if (firstQ.current && !initialQuery) {
      firstQ.current = false;
      return;
    }
    firstQ.current = false;
    if (!multiple) setChoice(choiceAfterSearch(rows, q, selected[0], can));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [q]);
  const move = (n: number) => {
    setCursor(n);
    if (!multiple && rows[n]) setChoice(rows[n].it.id);
  };
  const onKey = (e: RKeyboardEvent<HTMLInputElement>) => {
    if (e.key === 'ArrowDown') {
      e.preventDefault();
      move(Math.min(rows.length - 1, cursor + 1));
    } else if (e.key === 'ArrowUp') {
      e.preventDefault();
      move(Math.max(0, cursor - 1));
    } else if (e.key === 'Enter') {
      e.preventDefault();
      choose(multiple ? rows[cursor] : cur, true);
    }
  };
  const cur = multiple ? rows[cursor] : chosenRow(rows, choice, can);
  const okLabel = multiple ? tr('{n}개 고르기', { n: picked.length }) : cur?.free ? tr('직접 쓴 값 고르기') : cur && can(cur) ? tr('{name} 고르기', { name: cur.it.label ?? cur.it.id }) : tr('고르기');
  const renderRow = (r: (typeof rows)[number], i: number): ReactNode => {
    const isGone = !r.free && !live.has(r.it.id);
    const dis = !can(r);
    const on = multiple ? picked.includes(r.it.id) : !!cur && cur.it.id === r.it.id && !!cur.free === !!r.free;
    return (
      <div
        key={`${r.free ? 'free' : r.recent ? 'r' : 'a'}-${r.it.id}`}
        role="option"
        aria-selected={on}
        aria-disabled={dis || undefined}
        className={`${r.free ? 'free ' : ''}${i === cursor ? 'hov ' : ''}${on ? 'sel ' : ''}${dis ? 'dis' : ''}`}
        onClick={() => (multiple ? (setCursor(i), choose(r, false)) : !dis && move(i))}
        onDoubleClick={() => choose(r, true)}
      >
        <span className={multiple ? `ck${on ? ' on' : ''}` : `rd${on ? ' on' : ''}`}>{multiple && on ? '✓' : ''}</span>
        <span className="nm" style={isGone ? { textDecoration: 'line-through' } : undefined}>
          {r.it.label ?? r.it.id}
        </span>
        {r.free && <span className="tagk free">{tr('직접 쓰기')}</span>}
        {r.it.badges?.map((b, k) => (
          <Badge key={k} tone={b.tone}>
            {b.text}
          </Badge>
        ))}
        <span className="mt">{r.free ? r.err ?? tr('형식 맞음 · 저장할 때 클러스터가 다시 검사합니다') : isGone ? tr('고를 수 없음 · 열어 둔 사이 없어졌습니다') : r.it.disabled ? tr('고를 수 없음 · {why}', { why: r.it.disabled }) : r.it.meta ?? ''}</span>
      </div>
    );
  };
  // 위에 속한 것이 있으면 묶어서 보인다
  const groups = new Map<string, number[]>();
  const base = (freeRow ? 1 : 0) + recentRows.length;
  visible.forEach((it, k) => {
    const g = it.group ?? '';
    groups.set(g, [...(groups.get(g) ?? []), base + k]);
  });
  return (
    <Dialog
      title={
        <span className="row" style={{ gap: 10 }}>
          {multiple ? tr('{noun} 고르기 · 여러 개', { noun: kind.noun }) : tr('{noun} 고르기', { noun: kind.noun })}
          {where && <span className="muted small" style={{ fontWeight: 400 }}>{where}</span>}
        </span>
      }
      width={720}
      onClose={onClose}
      footer={
        <>
          <span className="muted small grow">
            <span className="kbd">↑</span> <span className="kbd">↓</span> {tr('움직이기')} · <span className="kbd">Enter</span> {tr('고르기')} · <span className="kbd">Esc</span> {tr('닫기')}
          </span>
          <button type="button" className="btn" onClick={onClose}>
            {tr('취소')}
          </button>
          <button type="button" className="btn primary" disabled={multiple ? false : !cur || !can(cur)} onClick={() => (multiple ? (pushRecent(kind.recentKey, picked), onPick(picked)) : choose(cur, true))}>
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
          className="srch"
          autoFocus
          value={q}
          placeholder={kind.search ?? tr('찾기')}
          aria-label={tr('찾기')}
          aria-controls="sel-list"
          onChange={(e) => (setQ(e.target.value), setCursor(0))}
          onKeyDown={onKey}
        />
        <div className="home-tool" style={{ marginBottom: 0 }}>
          {(
            [
              ['all', tr('전체 {n}', { n: (items ?? []).length })],
              ['ok', tr('고를 수 있음 {n}', { n: okCount })],
              ['no', tr('고를 수 없음 {n}', { n: (items ?? []).length - okCount + gone.length })],
            ] as [Filter, string][]
          ).map(([k, label]) => (
            <button key={k} type="button" className={`chip${filter === k ? ' on' : ''}`} aria-pressed={filter === k} onClick={() => (setFilter(k), setCursor(0))}>
              {label}
            </button>
          ))}
          <span className="grow" />
          <span className="muted small">{loading ? tr('불러오는 중…') : tr('실시간')}</span>
        </div>
        <div className="lst" id="sel-list" role="listbox" aria-multiselectable={multiple || undefined}>
          {freeRow && renderRow(rows[0], 0)}
          {recentRows.length > 0 && <div className="grp">{tr('최근 고른 것')}</div>}
          {recentRows.map((_, k) => renderRow(rows[(freeRow ? 1 : 0) + k], (freeRow ? 1 : 0) + k))}
          {[...groups.entries()].map(([g, idx]) => (
            <Fragment key={`g-${g}`}>
              {(g || recentRows.length > 0 || freeRow) && <div className="grp">{g || tr('모든 {noun}', { noun: kind.noun })}</div>}
              {idx.map((i) => renderRow(rows[i], i))}
            </Fragment>
          ))}
          {rows.length === 0 && <div className="muted">{items === undefined ? tr('불러오는 중…') : tr('맞는 {noun}{p} 없습니다', { noun: kind.noun, p: iGa(kind.noun) })}</div>}
        </div>
      </div>
    </Dialog>
  );
}
