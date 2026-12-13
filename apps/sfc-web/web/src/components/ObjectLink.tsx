// SPDX-License-Identifier: Apache-2.0

import { Link } from 'react-router-dom';
import { nodeName } from '../lib/nodeNames';
import { opObject } from '../lib/objectLink';

/** 작업의 대상. 어느 객체인지 확실하면 그 화면으로 가는 링크, 아니면 예전처럼 글만 */
export function OpTarget({ op, className }: { op: { action: string; tenant?: string; target?: string }; className?: string }) {
  const ref = opObject(op);
  const raw = op.target ?? '';
  // 'node/<id>'는 id 부분만 노드 이름으로 보인다
  const text = raw.startsWith('node/') ? nodeName(raw.slice(5)) : nodeName(raw);
  if (!raw) return null;
  if (!ref) return <span className={className ?? 'muted'}>{text}</span>;
  return (
    <Link to={ref.to} className={className ?? 'muted'}>
      {text}
    </Link>
  );
}
