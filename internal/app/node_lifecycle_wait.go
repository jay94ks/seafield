// SPDX-License-Identifier: Apache-2.0

package app

import (
	"github.com/jay94ks/seafield/internal/logsub"
	"strings"

	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
)

// noteLifecycleWait logs, once per change, what an isolation or removal is
// waiting for. Without it a node that still owns work waited silently and
// looked stuck (jay3, 2026-11-28).
func (r *Runtime) noteLifecycleWait(operation, scope string, a lifecycle.Activity, sources []string) {
	key := operation + "/" + scope
	r.lifecycleWaitMu.Lock()
	defer r.lifecycleWaitMu.Unlock()
	if r.lifecycleWait[key] == a {
		return
	}
	if r.lifecycleWait == nil {
		r.lifecycleWait = map[string]lifecycle.Activity{}
	}
	r.lifecycleWait[key] = a
	from := ""
	if len(sources) != 0 {
		from = " from " + strings.Join(sources, ", ")
	}
	logsub.Infof(logsub.Members, "node %s waits for this server's %s activity to end: resources=%d flows=%d writers=%d leases=%d cd-jobs=%d%s", operation, scope, a.Resources, a.Flows, a.Writers, a.Leases, a.CDJobs, from)
}
