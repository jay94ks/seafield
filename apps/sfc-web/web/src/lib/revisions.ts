// SPDX-License-Identifier: Apache-2.0
// 앱 버전 기록을 읽는 것: 누가 올렸는지, 바뀐 점 한 줄, 원문 읽기. 넓은 화면과 휴대폰이 함께 쓴다.
import { useEffect, useRef, useState } from 'react';
import { ApiError } from '../api/client';
import { appSource } from '../api/endpoints';
import type { AppRevision, AppView } from '../api/types';
import { shapeOf } from './appShape';
import { lineDiff } from './diff';
import { tr } from '../i18n';

export type Origin = 'user' | 'cd' | 'incident';
/** 계약에 올린 경로 칸이 없어 작업 ID·올린 사람으로 가른다: cd-… 자동 배포, inc-…/fix-…·autofix 장애 대응 */
export const originOf = (r: AppRevision): Origin =>
  r.submitter === 'cd' || r.operation.startsWith('cd-') ? 'cd' : /^(inc|fix)-/.test(r.operation) || r.submitter.includes('autofix') ? 'incident' : 'user';
export const whoOf = (r: AppRevision) => {
  const o = originOf(r);
  return o === 'cd' ? tr('⟳ 자동 배포 {p0}', { p0: r.operation.replace(/^cd-/, '').slice(0, 7) }) : o === 'incident' ? tr('⚑ 장애 대응 · {submitter}', { submitter: r.submitter }) : r.submitter;
};
export const monthDay = (iso: string) => {
  const d = new Date(iso);
  return `${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`;
};
/** 오늘 10:41 · 어제 18:02 · 11-19 09:12 */
export function dayTime(iso: string): string {
  const d = new Date(iso);
  if (isNaN(d.getTime())) return '—';
  const hm = d.toLocaleTimeString('ko-KR', { hour: '2-digit', minute: '2-digit', hour12: false });
  const day = (x: Date) => new Date(x.getFullYear(), x.getMonth(), x.getDate()).getTime();
  const diff = Math.round((day(new Date()) - day(d)) / 86_400_000);
  const md = monthDay(iso);
  return diff === 0 ? tr('오늘 {hm}', { hm }) : diff === 1 ? tr('어제 {hm}', { hm }) : `${md} ${hm}`;
}
const tagOf = (img: string) => {
  const noDigest = img.split('@')[0];
  const last = noDigest.split('/').pop() ?? noDigest;
  return last.includes(':') ? last.split(':')[1] : last || img.replace(/.*@sha256:(.{6}).*/, '@$1');
};
/** 두 원문에서 사람이 읽을 바뀐 점 한 줄 (서비스 추가·삭제 · 이미지 · 개수), 나머지는 줄 수 */
export function changeLine(prev: string | undefined, cur: string): string {
  if (prev === undefined) return tr('처음 올린 버전');
  const a = shapeOf(prev);
  const b = shapeOf(cur);
  const out: string[] = [];
  if (a && b) {
    const before = new Map(a.services.map((x) => [x.name, x]));
    for (const s of b.services) {
      const o = before.get(s.name);
      if (!o) out.push(tr('{name} 추가', { name: s.name }));
      else {
        if (o.image !== s.image) out.push(tagOf(o.image) !== tagOf(s.image) ? tr('{name} 이미지 {p1} → {p2}', { name: s.name, p1: tagOf(o.image), p2: tagOf(s.image) }) : tr('{name} 이미지 바꿈', { name: s.name }));
        if (o.replicas !== s.replicas) out.push(tr('{name} {replicas}→{replicas2}개', { name: s.name, replicas: o.replicas, replicas2: s.replicas }));
        if (o.node !== s.node) out.push(tr('{name} 노드 {p1} → {p2}', { name: s.name, p1: o.node || tr('자동'), p2: s.node || tr('자동') }));
      }
      before.delete(s.name);
    }
    for (const n of before.keys()) out.push(tr('{n} 삭제', { n }));
  }
  if (out.length) return out.slice(0, 3).join(', ');
  const n = lineDiff(prev, cur).filter((l) => l.op !== ' ').length;
  return n ? tr('그 밖 {n}줄 바뀜', { n }) : tr('원문 같음');
}
/** sfcd가 그 버전의 원문을 갖고 있지 않다고 답한 오류. 그 밖의 오류는 다시 읽으면 될 수 있다 */
export const sourceGone = (e: unknown) => e instanceof ApiError && ['version-reclaimed', 'original-not-retained', 'not-found', 'missing'].includes(e.code);

/** 원문: 읽는 중 undefined, 회수됨 null, 읽기 실패 false */
export type Source = string | null | false | undefined;

/** 버전 원문을 한 번씩만 읽어 둔다. 읽기에 실패한 버전은 retry()가 다시 읽는다 */
export function useSources(a: AppView, versions: number[]) {
  const cache = useRef(new Map<number, Source>());
  const [, bump] = useState(0);
  const [again, setAgain] = useState(0);
  const mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);
  const key = versions.join(',');
  useEffect(() => {
    for (const v of versions) {
      if (cache.current.has(v)) continue;
      cache.current.set(v, undefined);
      appSource(a.tenant, a.app, v)
        .then((s) => cache.current.set(v, s.yaml))
        .catch((e) => cache.current.set(v, sourceGone(e) ? null : false))
        .finally(() => mounted.current && bump((x) => x + 1));
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [a.tenant, a.app, key, again]);
  const retry = () => {
    for (const [v, s] of cache.current) if (s === false) cache.current.delete(v);
    setAgain((x) => x + 1);
  };
  return Object.assign((v: number) => cache.current.get(v), { retry });
}

export const ORIGIN_CHIPS: [string, (r: AppRevision) => boolean][] = [
  [tr('사용자'), (r) => originOf(r) === 'user'],
  [tr('자동 배포'), (r) => originOf(r) === 'cd'],
  [tr('장애 대응'), (r) => originOf(r) === 'incident'],
  [tr('실패만'), (r) => r.status === 'failed'],
];
