// SPDX-License-Identifier: Apache-2.0
import { Link } from 'react-router-dom';
import { appRevisions, appSource } from '../api/endpoints';
import { tr } from '../i18n';
import { lastGoodBefore, lineCounts, versionOfOp } from '../lib/deployChange';
import { lineDiff } from '../lib/diff';
import { paths } from '../lib/paths';
import { usePoll } from '../lib/usePoll';

/**
 * What a version changed against the last one that ran before it, with a link
 * to the comparison. The version is named, or is the one `operation` made.
 * Nothing shows where there is no earlier version to compare with.
 */
export function VersionChange({ tenant, app, version, operation, lead }: { tenant: string; app: string; version?: number; operation?: string; lead?: string }) {
  const q = usePoll(
    async (s) => {
      const revisions = await appRevisions(tenant, app, s);
      const to = version ?? (operation ? versionOfOp(revisions.items, operation) : undefined);
      const from = to === undefined ? undefined : lastGoodBefore(revisions.items, to);
      if (to === undefined || from === undefined) return null;
      // A reclaimed source leaves the comparison link without line counts.
      const sources = await Promise.all([appSource(tenant, app, from, s), appSource(tenant, app, to, s)]).catch(() => undefined);
      return { from, to, counts: sources && lineCounts(lineDiff(sources[0].yaml, sources[1].yaml)) };
    },
    [tenant, app, version, operation],
    0,
  );
  const v = q.data;
  if (!v) return null;
  return (
    <span className="row small" style={{ gap: 8 }}>
      {lead && <span>{lead}</span>}
      <span>
        {tr('버전 {from} → {to}', { from: v.from, to: v.to })}
        {v.counts && <> · {tr('+{add} −{del}줄', v.counts)}</>}
      </span>
      <Link to={paths.appCompare(tenant, app, v.from, v.to)}>{tr('차이 보기')}</Link>
    </span>
  );
}
