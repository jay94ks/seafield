// SPDX-License-Identifier: Apache-2.0

package control

import (
	"slices"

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
var planningFeatures = []buildinfo.Feature{buildinfo.AppIngressSharedRuntimeV1, buildinfo.AppIngressDomainPermitV1, buildinfo.AppWorkloadMemoryBudgetV1, buildinfo.AppIngressGatewayGrantV1, buildinfo.AppNetworkRefOwnShareV1, buildinfo.AppGatewayStepNodeV1, buildinfo.AppGatewayApprovalV1, buildinfo.AppGatewayBackendGrantV1, buildinfo.AppReplaceAllV1, buildinfo.AppBindingNeedsV1, buildinfo.AppIngressDefaultsV1, buildinfo.AppSurgeInputsV1, buildinfo.StateRefusalCodesV1}

// LookupOperationResult finds the receipt of user operation op, whose
// unsigned command is command. Features join the ledger digest, and the
// ones sfcd wrote depend on the state and members at submission
// (CommandFeatures), so a lookup tries each set the entry may have
// carried: none or the change's own.
func (p Policy) LookupOperationResult(s state.State, op UserOperation, command state.Command) (state.Result, bool) {
	candidates := []buildinfo.Features{{}}
	if own, err := commandFeatures(op); err == nil {
		candidates = append(candidates, own)
	}
	if op.Change.Action == "begin-app" || op.Change.Action == "standalone-up" {
		own, _ := commandFeatures(op)
		// Any subset of the planning features the entry may have carried.
		for mask := 1; mask < 1<<len(planningFeatures); mask++ {
			list := own.List()
			for at, planning := range planningFeatures {
				if mask&(1<<at) != 0 {
					list = append(list, planning)
				}
			}
			if f, ok := buildinfo.NewFeatures(list...); ok {
				candidates = append(candidates, f)
			}
		}
	}
	for i, f := range candidates {
		if slices.Contains(candidates[:i], f) {
			continue
		}
		command.Features = f
		if r, ok := s.LookupResult(command); ok {
			return r, true
		}
	}
	return state.Result{}, false
}
