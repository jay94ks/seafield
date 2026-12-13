// SPDX-License-Identifier: Apache-2.0

package control

import (
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// A deploy entry names app-ingress-shared-runtime-v1 only when every server
// of the cluster has it, so the FSM (cmd.Uses) and the diff (cluster
// features) give a shared-listener-only ingress change the same verdict.
func TestDeployEntriesNameIngressSharedRuntimeOnlyWithClusterFeature(t *testing.T) {
	p := Policy{}
	none := buildinfo.Features{}
	for _, action := range []string{"begin-app", "standalone-up"} {
		op := UserOperation{Change: Change{Action: action}}
		if got, err := p.CommandFeatures(op, state.State{}, none); err != nil || got.Has(buildinfo.AppIngressSharedRuntimeV1) {
			t.Fatal(action, "named the feature on a cluster without it", got, err)
		}
		got, err := p.CommandFeatures(op, state.State{}, buildinfo.Own)
		if err != nil || !got.Has(buildinfo.AppIngressSharedRuntimeV1) {
			t.Fatal(action, "did not name the feature", got, err)
		}
		// The receipt lookup finds the entry whichever set it carried.
		cmd := state.Command{Kind: state.Module, Key: AppsKey}
		cmd.Features = got
		if _, ok := p.LookupOperationResult(state.State{}, op, cmd); ok {
			t.Fatal("a receipt out of an empty state")
		}
	}
	for _, action := range []string{"down-app", "begin-app-upload"} {
		if got, err := p.CommandFeatures(UserOperation{Change: Change{Action: action}}, state.State{}, buildinfo.Own); err != nil || got.Has(buildinfo.AppIngressSharedRuntimeV1) {
			t.Fatal(action, "named a deploy-only feature", got, err)
		}
	}
	if buildinfo.Baseline(buildinfo.AppIngressSharedRuntimeV1) {
		t.Fatal("a verdict change must not be baseline")
	}
}

// The resolve-images report of a held deploy carries the feature on its entry
// so the re-plan gives the begin entry's verdict; no other action may.
func TestResolveImagesReportCarriesIngressSharedRuntime(t *testing.T) {
	r := AppProgress{Schema: 1, Action: "resolve-images", RootRevision: 3, IngressShared: true}
	cmd, err := r.Command()
	if err != nil || !cmd.Uses(buildinfo.From(buildinfo.AppIngressSharedRuntimeV1)) {
		t.Fatal("resolve-images report without the feature", err)
	}
	r.IngressShared = false
	if cmd, err = r.Command(); err != nil || cmd.Uses(buildinfo.From(buildinfo.AppIngressSharedRuntimeV1)) {
		t.Fatal("feature named without IngressShared", err)
	}
}
