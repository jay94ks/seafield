// SPDX-License-Identifier: Apache-2.0

package control

import (
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// CommandFeatures is the X10 features signed operation op uses; sfcd writes
// them into the operation's Raft entry (state.Command.Features) before
// submitting it. The 0.1.0 baseline (buildinfo.Baseline) is never named, so
// a 0.1.0 operation uses none unless its change writes a Routable kind newer
// than the baseline. s and cluster are kept for features that depend on the
// state and members at submission.
func (p Policy) CommandFeatures(op UserOperation, s state.State, cluster buildinfo.Features) (buildinfo.Features, error) {
	f, err := commandFeatures(op)
	if err == nil && op.Change.Action == "down-app" && cluster.Has(buildinfo.AppSurgeDownV1) {
		out, ok := buildinfo.NewFeatures(append(f.List(), buildinfo.AppSurgeDownV1)...)
		if !ok {
			return f, ErrRoutableFeature
		}
		return out, nil
	}
	if err != nil || op.Change.Action != "begin-app" && op.Change.Action != "standalone-up" {
		return f, err
	}
	// Every server plans an app the same way: the entry names the
	// planning features the cluster has (begin-app and standalone-up).
	list := f.List()
	for _, planning := range planningFeatures {
		if cluster.Has(planning) {
			list = append(list, planning)
		}
	}
	out, ok := buildinfo.NewFeatures(list...)
	if !ok {
		return f, ErrRoutableFeature
	}
	return out, nil
}

// planningFeatures (and state-refusal-codes, which every one of these entries
// activates) are the cluster features a begin-app or standalone-up
// entry names when the cluster has them (not baseline).
var planningFeatures = []buildinfo.Feature{buildinfo.AppIngressSharedRuntimeV1, buildinfo.AppIngressDomainPermitV1, buildinfo.AppWorkloadMemoryBudgetV1, buildinfo.AppIngressGatewayGrantV1, buildinfo.AppNetworkRefOwnShareV1, buildinfo.AppGatewayStepNodeV1, buildinfo.AppGatewayApprovalV1, buildinfo.AppGatewayBackendGrantV1, buildinfo.AppReplaceAllV1, buildinfo.AppBindingNeedsV1, buildinfo.AppIngressDefaultsV1, buildinfo.AppSurgeInputsV1, buildinfo.AppDeploymentTakeoverV1, buildinfo.StateRefusalCodesV1, buildinfo.AppFailedBaseV1, buildinfo.AppIngressRouteSetV1, buildinfo.AppIngressLineCloseV1, buildinfo.AppImageFirstV1}

// LookupOperationResult finds the receipt of user operation op, whose
// unsigned command is command. Features join the ledger digest, and the
// ones sfcd wrote depend on the state and members at submission
// (CommandFeatures), so a lookup tries each set the entry may have
// carried (receiptFeatureSets). An operation whose request is in neither the
// ledger nor the window has no receipt, whatever set it carried, so a new
// deploy returns before any set is hashed.
func (p Policy) LookupOperationResult(s state.State, op UserOperation, command state.Command) (state.Result, bool) {
	if !s.RequestKnown(command) {
		return state.Result{}, false
	}
	seen := map[buildinfo.Features]bool{}
	for _, f := range receiptFeatureSets(op) {
		if seen[f] {
			continue
		}
		seen[f] = true
		command.Features = f
		if r, ok := s.LookupResult(command); ok {
			return r, true
		}
	}
	return state.Result{}, false
}

// receiptFeatureSets are the feature sets the entry of op may have carried,
// the likeliest first: none, the change's own, and for a deploy the change's
// own with the planning features the cluster had. A cluster has a planning
// feature only when every node runs a build that has it, builds only ever
// gain planning features at the end of the list, and CommandFeatures names
// the ones the cluster has in list order, so the planning part of an entry is
// always a leading part of planningFeatures (TestPlanningFeaturesGrowAtTheEnd
// keeps the list that way). The longest comes first: a deploy on a cluster
// that has everything is the common case.
func receiptFeatureSets(op UserOperation) []buildinfo.Features {
	sets := []buildinfo.Features{{}}
	own, ownErr := commandFeatures(op)
	if ownErr == nil {
		sets = append(sets, own)
	}
	switch op.Change.Action {
	case "begin-app", "standalone-up":
		for n := len(planningFeatures); n >= 1; n-- {
			list := append(own.List(), planningFeatures[:n]...)
			if f, ok := buildinfo.NewFeatures(list...); ok {
				sets = append(sets, f)
			}
		}
	case "down-app":
		if f, ok := buildinfo.NewFeatures(append(own.List(), buildinfo.AppSurgeDownV1)...); ok {
			sets = append(sets, f)
		}
	}
	return sets
}
