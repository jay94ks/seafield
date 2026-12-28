// SPDX-License-Identifier: Apache-2.0

package control

import (
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	checker "github.com/jay94ks/seafield/internal/workload/lifecycle"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

// CommandFeatures is the X10 features signed operation op uses; sfcd writes
// them into the operation's Raft entry (state.Command.Features) before
// submitting it. The 0.1.0 baseline (buildinfo.Baseline) is never named, so
// a 0.1.0 operation uses none unless its change writes a Routable kind newer
// than the baseline. s and cluster are kept for features that depend on the
// state and members at submission.
func (p Policy) CommandFeatures(op UserOperation, s state.State, cluster buildinfo.Features) (buildinfo.Features, error) {
	f, err := commandFeatures(op)
	if err == nil && refusesVolumeWithReason(op.Change.Action) {
		// A fixed registration can need both, so they go into one list.
		list := f.List()
		if cluster.Has(buildinfo.StateRefusalCodesV1) {
			list = append(list, buildinfo.StateRefusalCodesV1)
		}
		if op.Change.Action == "register-fixed-volume" && cluster.Has(buildinfo.AppDeletedNameReuseV1) && p.createsOverDeletedVolume(s, op) {
			list = append(list, buildinfo.AppDeletedNameReuseV1)
		}
		out, ok := buildinfo.NewFeatures(list...)
		if !ok {
			return f, ErrRoutableFeature
		}
		return out, nil
	}
	if err == nil && cluster.Has(buildinfo.AppTenantNameReuseV1) && p.createsOverDeleted(s, op) {
		out, ok := buildinfo.NewFeatures(append(f.List(), buildinfo.AppTenantNameReuseV1)...)
		if !ok {
			return f, ErrRoutableFeature
		}
		return out, nil
	}
	if err == nil && op.Change.Action == "finish-tenant-retirement" && cluster.Has(buildinfo.AppTenantFinishBooksV1) {
		out, ok := buildinfo.NewFeatures(append(f.List(), buildinfo.AppTenantFinishBooksV1)...)
		if !ok {
			return f, ErrRoutableFeature
		}
		return out, nil
	}
	if err == nil && cluster.Has(buildinfo.AppDeletedNameReuseV1) && (p.putsOverDeletedRegistry(s, op) || p.createsOverDeletedVolume(s, op)) {
		out, ok := buildinfo.NewFeatures(append(f.List(), buildinfo.AppDeletedNameReuseV1)...)
		if !ok {
			return f, ErrRoutableFeature
		}
		return out, nil
	}
	if err == nil && op.Change.Action == "down-app" && cluster.Has(buildinfo.AppSurgeDownV1) {
		out, ok := buildinfo.NewFeatures(append(f.List(), buildinfo.AppSurgeDownV1)...)
		if !ok {
			return f, ErrRoutableFeature
		}
		return out, nil
	}
	if err == nil && plansCDFile(op.Change.Action) && cluster.Has(buildinfo.AppCDCarriedPlanV1) {
		out, ok := buildinfo.NewFeatures(append(f.List(), buildinfo.AppCDCarriedPlanV1)...)
		if !ok {
			return f, ErrRoutableFeature
		}
		return out, nil
	}
	if err == nil && op.Change.Action == "resume-app-step" && cluster.Has(buildinfo.AppDeploymentTakeoverV1) {
		out, ok := buildinfo.NewFeatures(append(f.List(), buildinfo.AppDeploymentTakeoverV1)...)
		if !ok {
			return f, ErrRoutableFeature
		}
		return out, nil
	}
	if err == nil && setsExitPolicy(op) && cluster.Has(buildinfo.AppExitCheckV1) {
		out, ok := buildinfo.NewFeatures(append(f.List(), buildinfo.AppExitCheckV1)...)
		if !ok {
			return f, ErrRoutableFeature
		}
		return out, nil
	}
	if err == nil && op.Change.Action == "restart-task" && cluster.Has(buildinfo.AppKeptTaskStartV1) {
		out, ok := buildinfo.NewFeatures(append(f.List(), buildinfo.AppKeptTaskStartV1)...)
		if !ok {
			return f, ErrRoutableFeature
		}
		return out, nil
	}
	if err == nil && op.Change.Action == "publish-build-zip" && cluster.Has(buildinfo.AppFolderBuildV1) {
		out, ok := buildinfo.NewFeatures(append(f.List(), buildinfo.AppFolderBuildV1)...)
		if !ok {
			return f, ErrRoutableFeature
		}
		return out, nil
	}
	if err == nil && cluster.Has(buildinfo.AppRegistryServerIDV1) && RegistryNeedsServerID(op) {
		out, ok := buildinfo.NewFeatures(append(f.List(), buildinfo.AppRegistryServerIDV1)...)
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

// plansCDFile reports the user changes that plan a CD app's file anew.
func plansCDFile(action string) bool {
	switch action {
	case "replan-app", "configure-app-cd", "override-app", "release-app-override", "put-app-local-services", "clear-app-local-services":
		return true
	}
	return false
}

// refusesVolumeWithReason reports the volume changes whose refusals have
// reasons of their own under buildinfo.StateRefusalCodesV1.
func refusesVolumeWithReason(action string) bool {
	return action == "register-fixed-volume" || action == "set-volume-capacity"
}

// setsExitPolicy reports whether op sets a lifecycle policy that allows a
// probe only an exit check has.
func setsExitPolicy(op UserOperation) bool {
	var q checker.TenantPolicy
	return op.Change.Action == "set-lifecycle-policy" && canonical(op.Change.Payload, &q) == nil && q.UsesExit()
}

// planningFeatures are the cluster features a begin-app or standalone-up
// entry names when the cluster has them (not baseline).
var planningFeatures = []buildinfo.Feature{buildinfo.AppIngressSharedRuntimeV1, buildinfo.AppIngressDomainPermitV1, buildinfo.AppWorkloadMemoryBudgetV1, buildinfo.AppIngressGatewayGrantV1, buildinfo.AppNetworkRefOwnShareV1, buildinfo.AppGatewayStepNodeV1, buildinfo.AppGatewayApprovalV1, buildinfo.AppGatewayBackendGrantV1, buildinfo.AppReplaceAllV1, buildinfo.AppBindingNeedsV1, buildinfo.AppIngressDefaultsV1, buildinfo.AppIngressRouteSetV1, buildinfo.AppIngressLineCloseV1, buildinfo.AppFailedBaseV1, buildinfo.AppSurgeNeedsV1, buildinfo.AppDeploymentTakeoverV1, buildinfo.AppIngressServiceSetV1, buildinfo.AppReplicaServerIDV1, buildinfo.AppOneShotEdgeV1, buildinfo.AppWaveSplitV1, buildinfo.AppImageFirstV1, buildinfo.AppSurgeIngressV1, buildinfo.AppWaveSplitAddedV1, buildinfo.AppTakeoverAddressesV1, buildinfo.AppMaintenanceV1, buildinfo.AppSurgeDependentsV1, buildinfo.AppRouteRequestsV1, buildinfo.AppIngressDefaultsKeptV1, buildinfo.AppSurgeNewListenerV1, buildinfo.AppHeldReplanV1, buildinfo.AppWaitForV1, buildinfo.AppExitCheckV1, buildinfo.AppHeldListenerDrainV1, buildinfo.StateRefusalCodesV1, buildinfo.AppPauseWaitV1, buildinfo.AppIngressErrorRulesV1, buildinfo.AppPruneRemovedV1, buildinfo.AppSurgeReplanV1, buildinfo.AppTakeoverInputsV1, buildinfo.AppSecretScopePinsV1, buildinfo.AppIngressReplicaSetV1, buildinfo.AppReplicaGoneV1, buildinfo.AppVerifyingTakeoverV1, buildinfo.AppTakeoverSourcesV1}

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
	if plansCDFile(op.Change.Action) {
		if f, ok := buildinfo.NewFeatures(append(own.List(), buildinfo.AppCDCarriedPlanV1)...); ok {
			sets = append(sets, f)
		}
	}
	switch op.Change.Action {
	case "begin-app", "standalone-up":
		for n := len(planningFeatures); n >= 1; n-- {
			list := append(own.List(), planningFeatures[:n]...)
			if f, ok := buildinfo.NewFeatures(list...); ok {
				sets = append(sets, f)
			}
		}
	case "create-tenant":
		if f, ok := buildinfo.NewFeatures(append(own.List(), buildinfo.AppTenantNameReuseV1)...); ok {
			sets = append(sets, f)
		}
	case "finish-tenant-retirement":
		if f, ok := buildinfo.NewFeatures(append(own.List(), buildinfo.AppTenantFinishBooksV1)...); ok {
			sets = append(sets, f)
		}
	case "put-registry":
		if f, ok := buildinfo.NewFeatures(append(own.List(), buildinfo.AppRegistryServerIDV1)...); ok && RegistryNeedsServerID(op) {
			sets = append(sets, f)
		}
		if f, ok := buildinfo.NewFeatures(append(own.List(), buildinfo.AppDeletedNameReuseV1)...); ok {
			sets = append(sets, f)
		}
	case "begin-volume-create":
		if f, ok := buildinfo.NewFeatures(append(own.List(), buildinfo.AppDeletedNameReuseV1)...); ok {
			sets = append(sets, f)
		}
	case "register-fixed-volume":
		if f, ok := buildinfo.NewFeatures(append(own.List(), buildinfo.StateRefusalCodesV1)...); ok {
			sets = append(sets, f)
		}
		if f, ok := buildinfo.NewFeatures(append(own.List(), buildinfo.StateRefusalCodesV1, buildinfo.AppDeletedNameReuseV1)...); ok {
			sets = append(sets, f)
		}
	case "set-volume-capacity":
		if f, ok := buildinfo.NewFeatures(append(own.List(), buildinfo.StateRefusalCodesV1)...); ok {
			sets = append(sets, f)
		}
	case "down-app":
		if f, ok := buildinfo.NewFeatures(append(own.List(), buildinfo.AppSurgeDownV1)...); ok {
			sets = append(sets, f)
		}
	case "set-lifecycle-policy":
		if f, ok := buildinfo.NewFeatures(append(own.List(), buildinfo.AppExitCheckV1)...); ok && setsExitPolicy(op) {
			sets = append(sets, f)
		}
	case "restart-task":
		if f, ok := buildinfo.NewFeatures(append(own.List(), buildinfo.AppKeptTaskStartV1)...); ok {
			sets = append(sets, f)
		}
	case "resume-app-step":
		if f, ok := buildinfo.NewFeatures(append(own.List(), buildinfo.AppDeploymentTakeoverV1)...); ok {
			sets = append(sets, f)
		}
	}
	return sets
}

// RegistryNeedsServerID reports whether op puts a registry on a server whose
// id starts with a digit (AppRegistryServerIDV1).
func RegistryNeedsServerID(op UserOperation) bool {
	var q RegistryPut
	return op.Change.Action == "put-registry" && canonical(op.Change.Payload, &q) == nil && startsWithDigit(q.Spec.Node)
}

func startsWithDigit(s string) bool { return s != "" && s[0] >= '0' && s[0] <= '9' }

// putsOverDeletedRegistry reports whether op puts a registry under the name
// of a deleted one.
func (p Policy) putsOverDeletedRegistry(s state.State, op UserOperation) bool {
	var q RegistryPut
	if op.Change.Action != "put-registry" || canonical(op.Change.Payload, &q) != nil {
		return false
	}
	book, err := p.Registries(s)
	if err != nil {
		return false
	}
	entry, ok := book.Entry(q.Spec.Tenant, q.Spec.ID)
	return ok && entry.Deleted
}

// createsOverDeletedVolume reports whether op takes the name of a deleted
// Volume in a way that needs the retired list or a new generation.
func (p Policy) createsOverDeletedVolume(s state.State, op UserOperation) bool {
	var scope volumes.Scope
	switch op.Change.Action {
	case "begin-volume-create":
		var q VolumeCreate
		if canonical(op.Change.Payload, &q) != nil {
			return false
		}
		scope = q.Scope
	case "register-fixed-volume":
		var q VolumeFixedRegister
		if canonical(op.Change.Payload, &q) != nil {
			return false
		}
		scope = q.Scope
	default:
		return false
	}
	v, err := p.Volumes(s)
	if err != nil {
		return false
	}
	if op.Change.Action == "begin-volume-create" {
		return v.replaceableByCreation(scope)
	}
	old, ok := v.entries[volumeKey(scope)]
	return ok && old.State.Deleted() && v.backupNames(old.State.Scope())
}

// FixedNameNeedsNewerBuild says why a fixed registration that was given no
// AppDeletedNameReuseV1 must not be proposed, or "": over a deleted Volume
// with backup records its entry would leave the volume book unreadable. The
// serving server checks it before proposing; the reducer does not.
func (p Policy) FixedNameNeedsNewerBuild(s state.State, op UserOperation, features buildinfo.Features) string {
	if op.Change.Action != "register-fixed-volume" || features.Has(buildinfo.AppDeletedNameReuseV1) || !p.createsOverDeletedVolume(s, op) {
		return ""
	}
	return "the deleted volume has backups; its name can be taken again once every server has deleted-name-reuse"
}
