// SPDX-License-Identifier: Apache-2.0

package control

import "github.com/jay94ks/seafield/internal/deployment"

// carryDomainPermit gives a replan of an app the ingress-domain-permit
// verdict its accepted plan was made with, so one app never gets two
// verdicts (a CD sync, a move plan or a deploy view plans the same app
// again outside its begin-app entry).
func carryDomainPermit(ctx *deployment.PlanningContext, entry appEntry) {
	if e, ok := entry.Inventory.Execution(); ok {
		carryReading(ctx, e.Blueprint())
	}
}

// carryReading sets in ctx what a plan recorded it was made with.
func carryReading(ctx *deployment.PlanningContext, plan deployment.Blueprint) {
	if ctx.Features == nil {
		ctx.Features = map[string]bool{}
	}
	for name, on := range plan.CarriedFeatures() {
		ctx.Features[name] = on
	}
}

// carryForNewFile gives the plan of a new candidate of a CD app what the
// running plan recorded, for an entry that names app-cd-carried-plan.
// ReplaceAll is not carried: a person asks for it for one deploy.
func carryForNewFile(ctx *deployment.PlanningContext, entry appEntry, named bool) {
	if named {
		carryDomainPermit(ctx, entry)
		ctx.Features[deployment.FeatureReplaceAll] = false
		ctx.Features[deployment.FeatureCDCarriedPlan] = true
	}
}

// carryCandidate sets in ctx what the candidate plan was made with. The
// readings CarriedFeatures lists only when recorded are cleared where the
// candidate has none, so that the running plan's do not stay.
func carryCandidate(ctx *deployment.PlanningContext, plan deployment.Blueprint) {
	carryReading(ctx, plan)
	recorded := plan.CarriedFeatures()
	for _, name := range []string{deployment.FeatureRunOnceEdges, deployment.FeatureIngressNone, deployment.FeatureIngressRouteRequests, deployment.FeatureIngressErrorRules, deployment.FeatureIngressLineClose, deployment.FeatureSurgeDependents} {
		ctx.Features[name] = recorded[name]
	}
}

// carryForContinue is the reading a stopped app is started with: that of its
// candidate, where the entry names app-cd-carried-plan or the candidate is
// marked so.
func carryForContinue(ctx *deployment.PlanningContext, candidate deployment.Blueprint, named bool) {
	if named || candidate.CarriedFeatures()[deployment.FeatureCDCarriedPlan] {
		carryCandidate(ctx, candidate)
	}
}

// carryForCandidate gives a recompile of the stored candidate what that
// candidate was made with, where it is marked so.
func carryForCandidate(ctx *deployment.PlanningContext, entry appEntry) {
	if entry.Delivery == nil {
		return
	}
	if plan, ok := entry.Delivery.CandidateBlueprint(); ok && plan.CarriedFeatures()[deployment.FeatureCDCarriedPlan] {
		carryCandidate(ctx, plan)
	}
}

// carryRouteRequests keeps a line's written `requests` in the plans of a CD
// app whose running plan holds one: a commit and the continuation of a sync
// that stopped containers then compile the same plan. No other feature is
// carried here.
func carryRouteRequests(ctx *deployment.PlanningContext, entry appEntry) {
	if e, ok := entry.Inventory.Execution(); ok && e.Blueprint().CarriedFeatures()[deployment.FeatureIngressRouteRequests] {
		if ctx.Features == nil {
			ctx.Features = map[string]bool{}
		}
		ctx.Features[deployment.FeatureIngressRouteRequests] = true
	}
}
