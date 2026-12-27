// SPDX-License-Identifier: Apache-2.0

import { ErrorBand } from './states';
import { tr } from '../i18n';

/** 긴급 차단 창은 바로 열린다. 인그레스 목록이 아직 없으면 읽는 중인지, 읽지 못했는지를 창 안에 보인다 */
export function BlockListState({ error, onRetry }: { error: unknown; onRetry: () => void }) {
  if (error) return <ErrorBand error={error} what={tr('인그레스 목록을 읽지 못했습니다. 출발지 차단은 목록 없이 걸 수 있습니다')} onRetry={onRetry} />;
  return (
    <div className="note small" role="status">
      {tr('인그레스 목록을 읽는 중입니다. 출발지 차단은 지금 걸 수 있습니다.')}
    </div>
  );
}
