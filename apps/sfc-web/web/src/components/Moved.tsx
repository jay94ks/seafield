// SPDX-License-Identifier: Apache-2.0

import { Navigate, useLocation } from 'react-router-dom';
import { movedTo } from '../lib/moved';

/** 옛 주소로 들어오면 같은 화면의 새 주소로 바꿔 보낸다(뒤 경로·쿼리·조각 유지) */
export function Moved({ from, to }: { from: string; to: string }) {
  const loc = useLocation();
  const next = movedTo(loc.pathname, loc.search, loc.hash, from, to) ?? to;
  return <Navigate to={next} state={loc.state} replace />;
}
