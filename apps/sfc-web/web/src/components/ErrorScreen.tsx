// SPDX-License-Identifier: Apache-2.0

// 오류 화면(캔버스 v2 '공통 · 오류 화면'). 클러스터 캐릭터 SD 그림 + 코드 + 제목 + 설명 + 원인 + 단추.
// 앱 안(밝은 바탕, 그림 200px)과 틀 밖(어두운 남색 전체 화면, 그림 220px, 맨 아래 SEAFIELD CLUSTER) 두 모양이다.
// 틀 밖 모양은 인그레스 기본 오류 페이지(internal/errorpage)와 같다.
import type { ReactNode } from 'react';
import goddess from '../assets/brand/goddess-sd-512.webp';

export function ErrorScreen({
  code,
  title,
  children,
  why,
  actions,
  details,
  full = false,
  size,
  image,
}: {
  /** 큰 글씨 코드(404, 503, '오류'). 없으면 그림과 안내만 */
  code?: string;
  title: ReactNode;
  children?: ReactNode;
  /** 작은 원인 줄(요청한 주소 등) */
  why?: ReactNode;
  actions?: ReactNode;
  /** 접힌 '자세히'에 둘 내용 */
  details?: { summary: string; body: ReactNode };
  /** 틀 밖 전체 화면(어두운 남색) */
  full?: boolean;
  /** 그림 크기(px). 기본: 앱 안 200, 전체 화면 220 */
  size?: number;
  /** 그림 파일(상태 코드별 그림, assets/brand/http). 없으면 기본 SD 그림 */
  image?: string;
}) {
  const px = size ?? (full ? 220 : 200);
  const box = (
    <div className="eb">
      <img className="sd" src={image ?? goddess} width={px} height={px} alt="" draggable={false} style={{ width: px, height: px }} />
      {code && <div className="ecode">{code}</div>}
      <h2>{title}</h2>
      {children && <p>{children}</p>}
      {why && <span className="why">{why}</span>}
      {details && (
        <details className="det">
          <summary>{details.summary}</summary>
          {details.body}
        </details>
      )}
      {actions && <div className="acts">{actions}</div>}
      {full && <div className="brand">SEAFIELD CLUSTER</div>}
    </div>
  );
  return full ? (
    <div className="err-full" role="alert">
      {box}
    </div>
  ) : (
    box
  );
}
