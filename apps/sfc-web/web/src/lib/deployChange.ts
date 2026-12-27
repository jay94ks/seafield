// SPDX-License-Identifier: Apache-2.0
import type { AppRevision, DiffLine } from '../api/types';

/** The version a deploy operation made. */
export const versionOfOp = (revisions: AppRevision[], operation: string): number | undefined => revisions.find((r) => r.operation === operation)?.version;

/** The newest version before `to` that ran: not failed, not still going. */
export const lastGoodBefore = (revisions: AppRevision[], to: number): number | undefined =>
  revisions
    .filter((r) => r.version < to && r.status !== 'failed' && r.status !== 'running' && r.status !== 'pending')
    .reduce<number | undefined>((best, r) => (best === undefined || r.version > best ? r.version : best), undefined);

export const lineCounts = (lines: DiffLine[]) => ({ add: lines.filter((l) => l.op === '+').length, del: lines.filter((l) => l.op === '-').length });
