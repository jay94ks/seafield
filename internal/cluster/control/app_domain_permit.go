// SPDX-License-Identifier: Apache-2.0

package control

import "github.com/jay94ks/seafield/internal/deployment"

// carryDomainPermit gives a replan of an app the ingress-domain-permit
// verdict its accepted plan was made with, so one app never gets two
// verdicts (a CD sync, a move plan or a deploy view plans the same app
// again outside its begin-app entry).
func carryDomainPermit(ctx *deployment.PlanningContext, entry appEntry) {
	if e, ok := entry.Inventory.Execution(); ok {
		ctx.Features[deployment.FeatureIngressDomainPermit] = e.Blueprint().DomainPermit()
		ctx.Features[deployment.FeatureMemoryBudget] = e.Blueprint().MemoryBudget()
	}
}
