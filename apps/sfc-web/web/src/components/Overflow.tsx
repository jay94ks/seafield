// SPDX-License-Identifier: Apache-2.0

// 글자 넘침 표기법(캔버스 v2 공통 요소 › TextOverflow). 화면마다 따로 ellipsis를 쓰지 않고 이 다섯 가지만 쓴다.
//  .tx-end  이름·제목·표 셀: 한 줄 끝 말줄임 + 전체는 툴팁
//  .tx-mid  해시·키·ID: 앞 8자…뒤 4자(접두사 sha256: 등은 세지 않음) + 복사
//  .tx-path 경로: 앞 말줄임(…/) + 툴팁
//  .tx-2l   설명·이유: 2줄 후 말줄임 + 툴팁
//  .tx-more 여러 값: "외 N개" · "N개 더 보기" · +N 칩
// IP·CIDR·포트·숫자·배지·버튼·도움말·오류·폼 라벨은 줄이지 않는다.

import type { ReactNode } from 'react';
import { tr } from '../i18n';

/** 이름·제목: 한 줄 끝 말줄임, 전체는 툴팁 */
export function TxEnd({ children, title }: { children: string; title?: string }) {
  return (
    <span className="tx-end" title={title ?? children}>
      {children}
    </span>
  );
}

/** 설명·이유: 2줄까지, 전체는 툴팁 */
export function Tx2l({ children }: { children: string }) {
  return (
    <span className="tx-2l" title={children}>
      {children}
    </span>
  );
}

/** 경로: 앞을 줄인다(끝의 파일 이름이 남는다) */
export function TxPath({ children }: { children: string }) {
  return (
    <span className="tx-path" title={children}>
      <bdi>{children}</bdi>
    </span>
  );
}

/** 해시·키·ID 글: 접두사(sha256: 등)는 두고 앞 8자…뒤 4자 */
export function midText(s: string): string {
  const m = /^([a-z0-9]+:)?(.*)$/i.exec(s)!;
  const pre = m[1] ?? '';
  const body = m[2];
  return body.length <= 13 ? s : `${pre}${body.slice(0, 8)}…${body.slice(-4)}`;
}

/** 목록 속 여러 값(글): 처음 n개와 "외 N개". 1곳이면 "외"를 쓰지 않는다 */
export function moreText(items: string[], n = 2, unit = tr('개')): string {
  if (items.length <= n) return items.join(', ');
  return tr('{list} 외 {rest}{unit}', { list: items.slice(0, n).join(', '), rest: items.length - n, unit });
}

/** 표·목록의 남은 줄: "N개 더 보기" 한 줄 링크 */
export function MoreRow({ rest, children }: { rest: number; children: (label: string) => ReactNode }) {
  if (rest <= 0) return null;
  return <div className="tx-more">{children(tr('{rest}개 더 보기', { rest }))}</div>;
}
