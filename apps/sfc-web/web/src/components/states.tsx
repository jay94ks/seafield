// SPDX-License-Identifier: Apache-2.0

import { useEffect, useState, type ReactNode } from 'react';
import { ApiError } from '../api/client';
import type { Loaded } from '../lib/usePoll';
import { hhmmss } from '../lib/format';
import { ERROR_TEXT } from '../lib/reasonText';
import { tr } from '../i18n';

export function Skeleton({ rows = 4 }: { rows?: number }) {
  return (
    <div className="skeleton" aria-busy="true" aria-label={tr('불러오는 중')}>
      {Array.from({ length: rows }, (_, i) => (
        <i key={i} style={{ width: `${90 - ((i * 13) % 30)}%` }} />
      ))}
    </div>
  );
}

/** ㉘ 빈 상태: 처음 / 조건 결과 없음 / 권한·범위 */
export function Empty({ kind = 'first', title, children, action }: { kind?: 'first' | 'filtered' | 'scope'; title: ReactNode; children?: ReactNode; action?: ReactNode }) {
  return (
    <div className="state" data-kind={kind}>
      <b>{title}</b>
      {children && <span>{children}</span>}
      {action}
    </div>
  );
}

const CODE_TEXT: Record<string, string> = {
  denied: tr('권한이 없거나 대상이 없습니다'),
  'fixed-path-outside-root': tr('그 경로는 고른 저장 경로 밖입니다. 저장 경로 아래 하위 경로를 적으세요'),
  'fixed-path-invalid': tr('경로는 이 테넌트 폴더 아래의 정리된 상대 경로여야 합니다(.. 안 됨, 영문·숫자·.·-·_, 8단까지)'),
  'fixed-path-not-absolute': tr('저장 경로를 읽을 수 없어 전체 경로(/로 시작)를 적어야 합니다'),
  'registry-unreachable': tr('저장소에 닿지 못했습니다. 저장소 앱이 도는 노드가 정상인지 확인하세요'),
  'vault-not-initialized': tr('이 테넌트의 보관함이 아직 없습니다. 데이터 › 보관함에서 \'보관함 만들기\'로 먼저 만드세요'),
  'key-login-disabled': tr('이 웹 앱은 개인 키 로그인을 꺼 두었습니다. 비밀번호나 토큰으로 로그인하세요'),
  invalid: tr('입력이 맞지 않습니다'),
  rejected: tr('sfcd가 실행 전에 거절했습니다'),
  'invalid-certificate': tr('sfcd가 체인이나 키를 받지 않았습니다'),
  unavailable: tr('지금은 클러스터가 응답할 수 없습니다(합의 없음 등)'),
  unknown: tr('결과를 확인하지 못했습니다'),
  expired: tr('요청 보존 시간이 지났습니다'),
  'not-leader': tr('리더가 아닌 노드가 받았습니다'),
  'ledger-full': tr('요청 기록 공간이 부족합니다'),
  'session-expired': tr('세션이 만료됐습니다'),
  'not-session-issuer': tr('이 노드는 로그인을 발급하지 않습니다(투표 노드가 아님)'),
  disconnected: tr('sfcd 연결이 끊겼습니다'),
  'op-conflict': tr('같은 작업 ID에 다른 내용이 보내졌습니다'),
  'condition-failed': tr('그사이 버전이 바뀌었습니다'),
  csrf: tr('요청 확인 헤더가 없습니다'),
  'not-found': tr('찾지 못했습니다'),
  exists: tr('같은 이름의 파일이 이미 있습니다'),
  'limit-user-temp': tr('내 임시 단독 컨테이너 수가 상한(8개)에 닿았습니다'),
  'limit-tenant': tr('테넌트 단독 컨테이너 수가 상한(32개)에 닿았습니다'),
  'limit-node': tr('이 노드의 단독 컨테이너 수가 상한(노드당 64개)에 닿았습니다. 다른 노드를 고르세요'),
  HOST_PORT_CONFLICT: tr('이 노드에서 이미 쓰는 노드 포트입니다. 다른 포트를 적거나 비워서 노드가 고르게 하세요'),
  'host-port-conflict': tr('이 노드에서 이미 쓰는 노드 포트입니다. 다른 포트를 적거나 비워서 노드가 고르게 하세요'),
  INVALID_PUBLISHED_PORTS: tr('ports 값을 읽을 수 없습니다(컨테이너 포트·노드 포트·받을 주소·프로토콜 tcp/udp)'),
  'volume-file-unknown': tr('처리 결과를 확인하지 못했습니다. 다시 보내면 같은 작업으로 이어 갑니다'),
  'volume-file-mismatch': tr('받은 파일이 웹 서버가 알려 준 길이·digest와 맞지 않습니다'),
  transport: tr('웹 서버에 연결하지 못했습니다'),
  'bad-request': tr('요청 모양이 맞지 않습니다'),
  'confirm-mismatch': tr('확인용 입력이 맞지 않습니다'),
  'ticket-expired': tr('로그인 확인 시간이 지났습니다. 처음부터 다시 해 주세요'),
  settled: tr('이미 결과가 확정된 작업입니다'),
  'system-range': tr('10.254.0.0/16은 시스템 망(sfc-system)이 쓰는 대역이라 쓸 수 없습니다'),
  'bad-payload': tr('입력한 칸이 이 동작의 형식과 맞지 않습니다. 없는 칸이 있거나, 통째로 바꾸는 칸이 빠졌습니다'),
  'system-range-overlap': tr('시스템 망(sfc-system) 대역과 겹쳐 sfcd가 거절했습니다. 시스템 망 대역이 바뀌었을 수 있으니 다른 CIDR을 고르세요'),
  'cursor-expired': tr('목록 위치가 만료됐습니다. 처음부터 다시 읽어 주세요'),
  missing: tr('찾지 못했습니다'),
  unsupported: tr('아직 지원하지 않는 기능입니다'),
  timeout: tr('응답 시간이 지났습니다'),
  'digest-mismatch': tr('미리보기 뒤 app.yaml이 바뀌었습니다. 다시 미리보기 해 주세요'),
  'upload-missing': tr('이어 올릴 업로드가 사라졌습니다. 새로 배포해 주세요'),
  job: tr('배포 묶음에는 결과 조회·재개가 없습니다'),
  'archive-keys': tr('클러스터 키와 관리자 키가 둘 다 있어야 보관할 수 있습니다'),
  'no-app': tr('앱에 딸린 데이터 저장소만 할 수 있습니다'),
};

/** code invalid에 sfcd가 붙인 inputCode(정의 검사 규칙) → 알아듣기 쉬운 문장 */
const INPUT_CODE_TEXT: Record<string, string> = {
  PLACEMENT_REQUIRED: tr('노드를 골라 주세요. 실행할 노드가 정해지지 않았습니다'),
  EXPLICIT_ATTACHMENTS_REQUIRED: tr('networks는 목록이 아니라 {망 이름: {}} 꼴로 적어 주세요'),
  NETWORK_BINDING_REQUIRED: tr('이 테넌트에 없는 망을 썼습니다. 망 이름을 확인해 주세요'),
  VOLUME_BINDING_REQUIRED: tr('이 테넌트에 없는 데이터 저장소를 썼습니다. 이름을 확인해 주세요'),
  SECRET_BINDING_REQUIRED: tr('이 테넌트에 없는 비밀 값을 썼습니다. 이름을 확인해 주세요'),
  RESOURCE_BUDGET_REQUIRED: tr('CPU·메모리 상한을 정하지 못했습니다. 이 노드에서 테넌트가 쓸 수 있는 자원이 없는지 확인해 주세요'),
  NODE_CAPACITY: tr('이 노드에 남은 CPU·메모리가 모자랍니다. 상한을 줄이거나 다른 노드를 골라 주세요'),
  UNSUPPORTED_FIELD: tr('받지 않는 칸이 있습니다'),
  ROOT_GRANT_REQUIRED: tr('이 노드에서 이 테넌트는 root 컨테이너를 쓸 수 없습니다. 관리자 허가가 필요합니다'),
  NONROOT_USER_REQUIRED: tr('사용자 UID·GID 0은 root로 실행에서만 쓸 수 있습니다'),
  INGRESS_GATEWAY_REQUIRED: tr('게이트웨이가 켜진 노드에 배치(placement)를 두거나, 그 노드의 게이트웨이를 켜 주세요'),
  NODE_ADMISSION_REQUIRED: tr('노드가 지금 일을 받지 못하거나(드레인 중·이름 재사용) 이 테넌트의 허용 노드에 없습니다. 둘 다 확인해 주세요'),
  LOG_CURSOR_CAPACITY: tr('이 노드에서 이어 읽고 있는 로그가 너무 많습니다. 최대 10분 뒤에 다시 읽어 주세요'),
  LOG_WINDOW_LIMIT: tr('로그가 한 번에 읽을 수 있는 양을 넘습니다. 줄 수를 줄이거나 시간 범위를 좁혀 주세요'),
  CURSOR_EXPIRED: tr('이어 읽을 위치가 만료됐습니다. 처음부터 다시 읽어 주세요'),
};

export function errorText(e: unknown): { code: string; title: string; message: string } {
  if (e instanceof ApiError) {
    const input = e.code === 'invalid' && e.body.inputCode ? INPUT_CODE_TEXT[e.body.inputCode] : undefined;
    // sfcd 까닭 코드(대문자)를 데몬이 HTTP 오류로 바로 주면 op 까닭과 같은 문장(qa4: POST /t/{t}/volumes 422 VOLUME_LIMIT_MISSING)
    const reason = /^[A-Z][A-Z0-9_]+$/.test(e.code) ? ERROR_TEXT[e.code] : undefined;
    return { code: e.code, title: input ?? CODE_TEXT[e.code] ?? reason ?? tr('요청을 처리하지 못했습니다'), message: e.body.message ?? '' };
  }
  const m = (e as Error)?.message ?? String(e);
  // 화면이 직접 '없음'을 알린 경우(예: 이 앱이 없거나 볼 권한이 없음)는 화면 오류가 아니라 사실 그대로 보인다.
  if ((e as Error)?.name === 'NotFound') return { code: 'not-found', title: m || CODE_TEXT['not-found'], message: '' };
  return { code: 'client', title: tr('화면 오류'), message: m };
}

const HANGUL = /[\uac00-\ud7a3]/;

/** 오류 띠 본문 줄: 사용자 문장만. 코드와 영어 원문은 '자세히'로 보낸다. */
export function errorLine(e: unknown): string {
  const t = errorText(e);
  return t.message && t.message !== t.title && HANGUL.test(t.message) ? `${t.title} · ${t.message}` : t.title;
}

/** ㉚ 오류 띠: 무엇이·왜(코드)·기준 시각·다음 행동, 원문은 '자세히' */
export function ErrorBand({ error, what = tr('불러오지 못했습니다'), onRetry, at }: { error: unknown; what?: string; onRetry?: () => void; at?: Date }) {
  const t = errorText(error);
  const raw = tr('코드: {code}\n{p1}', { code: t.code, p1: error instanceof ApiError ? JSON.stringify(error.body, null, 2) : t.message });
  return (
    <div className="errband" role="alert">
      <span className="title">{what}</span>
      <span>
        {errorLine(error)}
        {at ? <span className="muted"> · {tr('{time} 기준', { time: hhmmss(at) })}</span> : null}
      </span>
      <div className="row">
        {onRetry && (
          <button type="button" className="btn sm" onClick={onRetry}>
            {tr('다시 시도')}</button>
        )}
        <details>
          <summary className="small muted">{tr('자세히')}</summary>
          <pre className="mono">{raw}</pre>
        </details>
      </div>
    </div>
  );
}

/** 불러오는 중 · 오류 · 내용을 같은 틀로. 다시 읽는 동안은 내용을 유지하고 진행 막대를 보인다. */
/** 비면 숨는 카드가 읽기에 실패했을 때. 조용히 사라지지 않고 다시 읽기를 둔다 */
export function FailedCard({ title, error, onRetry }: { title: string; error: unknown; onRetry: () => void }) {
  return (
    <section className="card">
      <h2>{title}</h2>
      <ErrorBand error={error} what={tr('읽지 못했습니다')} onRetry={onRetry} />
    </section>
  );
}

export function Load<T>({ q, children, what, rows }: { q: Loaded<T>; children: (data: T) => ReactNode; what?: string; rows?: number }) {
  const [slow, setSlow] = useState(false);
  useEffect(() => {
    if (!q.loading) {
      setSlow(false);
      return;
    }
    const t = setTimeout(() => setSlow(true), 10_000);
    return () => clearTimeout(t);
  }, [q.loading]);

  if (q.data === undefined) {
    if (q.error) return <ErrorBand error={q.error} what={what} onRetry={q.refreshByUser} />;
    return (
      <div className="col">
        <Skeleton rows={rows} />
        {slow && <span className="small muted">{tr('응답을 10초 넘게 기다리고 있습니다(sfcd 조회).')}</span>}
      </div>
    );
  }
  return (
    <>
      {q.manual && <div className="progress-line" aria-hidden="true" />}
      {q.error ? <ErrorBand error={q.error} what={tr('다시 읽지 못해 이전 내용을 보여 줍니다')} onRetry={q.refreshByUser} at={q.asOf} /> : null}
      {children(q.data)}
    </>
  );
}
