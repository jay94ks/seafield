// SPDX-License-Identifier: Apache-2.0

import { tr } from '../i18n';

/** GET /t/{t}/apps/{app}/history-status */
export interface HistoryStatus {
  supported: boolean;
  revision?: number;
  blocked?: string;
}

/** 회수할 수 없는 이유. 빈 값이면 회수할 수 있다 */
export function collectBlocked(code: string | undefined): string | undefined {
  switch (code) {
    case undefined:
    case '':
      return undefined;
    case 'ledger-not-renewed':
      return tr('클러스터의 요청 장부를 갱신한 뒤에만 기록을 회수할 수 있습니다.');
    case 'collected':
      return tr('회수할 기록이 없습니다.');
    case 'denied':
      return tr('회수할 권한이 없습니다.');
    case 'not-down':
      return tr('내린 앱의 기록만 회수할 수 있습니다.');
    case 'busy':
      return tr('배포·내리기·재시작이 끝난 뒤에 회수할 수 있습니다.');
    case 'resources-left':
      return tr('앱의 자원이 아직 남아 있습니다.');
    case 'bindings-left':
      return tr('앱이 빌려 쓰는 연결이 아직 남아 있습니다.');
    default:
      return tr('지금은 회수할 수 없습니다({code}).', { code });
  }
}
