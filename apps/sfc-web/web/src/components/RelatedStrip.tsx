// SPDX-License-Identifier: Apache-2.0

import { Link } from 'react-router-dom';
import { tr } from '../i18n';
import { RELATED_MAX, type Relation } from '../lib/relations';

/** 허브 머리 아래 '관련' 줄. 종류마다 링크 3개까지, 넘으면 '외 N개'. 관련이 없으면 줄 자체를 그리지 않는다 */
export function RelatedStrip({ relations }: { relations: Relation[] }) {
  const shown = relations.filter((r) => r.items.length > 0);
  if (shown.length === 0) return null;
  return (
    <nav className="row wrap small" aria-label={tr('관련')} style={{ gap: 12, margin: '4px 0 8px' }}>
      <span className="muted">{tr('관련')}</span>
      {shown.map((r) => (
        <span key={r.kind} className="row wrap" style={{ gap: 6 }}>
          <span className="muted">{r.kind}</span>
          {r.items.slice(0, RELATED_MAX).map((it) => (
            <Link key={it.label} to={it.to} className="chip">
              {it.label}
            </Link>
          ))}
          {r.items.length > RELATED_MAX && <span className="muted">{tr('외 {n}개', { n: r.items.length - RELATED_MAX })}</span>}
        </span>
      ))}
    </nav>
  );
}
