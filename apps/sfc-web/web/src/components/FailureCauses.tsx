// SPDX-License-Identifier: Apache-2.0

// 노드 '맞추기 실패'의 원인 한 줄(#1038 failureCauses): "vt/vt-bk-pull · 이미지 잘못됨", "jay3 연결 대기". 앱이면 앱 상세, 기다리는 노드면 그 노드로 간다.
import { Link } from 'react-router-dom';
import { causeLink, causeText } from '../api/endpoints';
import type { DFailureCause } from '../api/dto';
import { tr } from '../i18n';

export function FailureCauses({ causes, max = 3, stop }: { causes?: DFailureCause[]; max?: number; /** 카드 안 링크가 카드 클릭으로 번지지 않게 */ stop?: boolean }) {
  if (!causes?.length) return null;
  const shown = causes.slice(0, max);
  return (
    <span className="small" style={{ display: 'inline-flex', flexWrap: 'wrap', gap: '2px 10px', textAlign: 'left', whiteSpace: 'normal' }}>
      <span className="muted">{tr('원인')}</span>
      {shown.map((c, i) => {
        const to = causeLink(c);
        const text = causeText(c);
        return to ? (
          <Link key={i} to={to} onClick={stop ? (e) => e.stopPropagation() : undefined}>
            {text}
          </Link>
        ) : (
          <span key={i}>{text}</span>
        );
      })}
      {causes.length > shown.length && <span className="muted">{tr('외 {n}건', { n: causes.length - shown.length })}</span>}
    </span>
  );
}
