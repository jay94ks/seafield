// SPDX-License-Identifier: Apache-2.0
import { useState } from 'react';

/** 한 번 참이 되면 계속 참 */
export function useLatch(on: boolean): boolean {
  const [seen, setSeen] = useState(on);
  if (on && !seen) setSeen(true);
  return on || seen;
}
