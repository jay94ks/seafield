// SPDX-License-Identifier: Apache-2.0

package control

import (
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// planningAtThisBuild is planningFeatures as the 0.1.2.x line has it, in the
// order the features were added. A new planning feature goes at the end of
// both lists: LookupOperationResult tries only the leading parts of the list,
// so a feature put in the middle would hide the receipt of an entry written
// by a cluster that had the others but not it.
var planningAtThisBuild = []buildinfo.Feature{
	buildinfo.AppIngressSharedRuntimeV1,
	buildinfo.AppIngressDomainPermitV1,
	buildinfo.AppWorkloadMemoryBudgetV1,
	buildinfo.AppIngressGatewayGrantV1,
	buildinfo.AppNetworkRefOwnShareV1,
	buildinfo.AppGatewayStepNodeV1,
	buildinfo.AppGatewayApprovalV1,
	buildinfo.AppGatewayBackendGrantV1,
	buildinfo.AppReplaceAllV1,
	buildinfo.AppBindingNeedsV1,
	buildinfo.AppIngressDefaultsV1,
	buildinfo.AppIngressRouteSetV1,
	buildinfo.AppIngressLineCloseV1,
	buildinfo.AppFailedBaseV1,
	buildinfo.AppSurgeNeedsV1,
	buildinfo.AppDeploymentTakeoverV1,
}

func TestPlanningFeaturesGrowAtTheEnd(t *testing.T) {
	if len(planningFeatures) < len(planningAtThisBuild) {
		t.Fatalf("planningFeatures lost entries: %d, was %d", len(planningFeatures), len(planningAtThisBuild))
	}
	for at, f := range planningAtThisBuild {
		if planningFeatures[at] != f {
			t.Fatalf("planningFeatures[%d] is %v, was %v: new features go at the end of the list", at, planningFeatures[at], f)
		}
	}
}

// TestAnnouncedPlanningFeaturesLead: a cluster has only announced features, so
// the ones this build announces must be the leading part of planningFeatures
// for LookupOperationResult to find the receipt of an entry.
func TestAnnouncedPlanningFeaturesLead(t *testing.T) {
	unannounced := ""
	for _, f := range planningFeatures {
		switch {
		case !buildinfo.Own.Has(f):
			unannounced = f.String()
		case unannounced != "":
			t.Fatalf("%v is announced but listed after %s, which is not", f, unannounced)
		}
	}
}

// oldEntryFeatures is how many features an entry may name for builds up to
// 0.1.2.62 to read it. An entry above it is readable only by builds with a
// larger state.MaxCommandFeatures, so the feature that makes the count pass
// it must be one that is on only when every node has such a build.
const oldEntryFeatures = 16

// TestEntryFeaturesFitTheBound: the most features a deploy entry can carry (the
// change's own, a ledger release, and every planning feature) fit in
// state.MaxCommandFeatures, so a new feature that does not fit fails here
// before a build, not at the first deploy. Only an entry naming the takeover
// may pass what older builds read: the takeover is on only when every node
// reads more.
func TestEntryFeaturesFitTheBound(t *testing.T) {
	p := Policy{}
	for _, action := range []string{"begin-app", "standalone-up"} {
		op := UserOperation{Change: Change{Action: action}, Release: []string{"earlier"}}
		// A node up to 0.1.2.62 does not announce the late features, so a
		// cluster that still holds one agrees on the rest only.
		without := buildinfo.Own.Without(buildinfo.Late)
		if old, err := p.CommandFeatures(op, state.State{}, without); err != nil || len(old.List()) > oldEntryFeatures {
			t.Fatalf("%s entry in a cluster with older nodes names %d features (%v); builds up to 0.1.2.62 read %d. Raise oldEntryFeatures only with a feature that is on only when every node reads more", action, len(old.List()), err, oldEntryFeatures)
		}
		got, err := p.CommandFeatures(op, state.State{}, buildinfo.Own)
		if err != nil {
			t.Fatal(action, err)
		}
		n := len(got.List())
		if n > state.MaxCommandFeatures {
			t.Fatalf("%s entry names %d features, an entry holds %d", action, n, state.MaxCommandFeatures)
		}
		for _, planning := range planningFeatures {
			if buildinfo.Own.Has(planning) && !got.Has(planning) {
				t.Fatalf("%s entry does not name the planning feature %s", action, planning)
			}
		}
		if n > oldEntryFeatures && !got.Has(buildinfo.AppDeploymentTakeoverV1) {
			t.Fatalf("%s entry names %d features without the takeover; builds up to 0.1.2.62 read %d", action, n, oldEntryFeatures)
		}
		cmd := state.Command{Kind: state.Module, Key: AppsKey, Actor: "user/x", RequestID: "r", Features: got}
		if _, err := state.EncodeCommand(cmd); err != nil {
			t.Fatal(action, "does not encode:", err)
		}
	}
}

// Every entry a cluster can write is found by the receipt lookup: none, the
// change's own, and the leading parts of the planning list on top of it.
func TestReceiptFeatureSetsCoverEveryEntry(t *testing.T) {
	p := Policy{}
	op := UserOperation{Change: Change{Action: "begin-app"}, Release: []string{"earlier"}}
	sets := receiptFeatureSets(op)
	have := map[buildinfo.Features]bool{}
	for _, f := range sets {
		have[f] = true
	}
	for n := 0; n <= len(planningFeatures); n++ {
		cluster, _ := buildinfo.NewFeatures(planningFeatures[:n]...)
		got, err := p.CommandFeatures(op, state.State{}, cluster)
		if err != nil {
			t.Fatal(err)
		}
		if !have[got] {
			t.Fatalf("a cluster with the first %d planning features writes %v, which the receipt lookup does not try", n, got)
		}
	}
	if len(sets) > len(planningFeatures)+3 {
		t.Fatalf("the lookup tries %d sets for %d planning features", len(sets), len(planningFeatures))
	}
}

// A cluster has no planning feature this build does not announce, so one
// that stands before an announced one would leave a gap in the entry's set,
// and the receipt lookup, which tries leading parts, would miss the entry.
func TestAnnouncedPlanningFeaturesStandFirst(t *testing.T) {
	var unannounced buildinfo.Feature
	gap := false
	for _, f := range planningFeatures {
		if !buildinfo.Own.Has(f) {
			unannounced, gap = f, true
		} else if gap {
			t.Fatalf("planning feature %s stands after %s, which this build does not announce", f, unannounced)
		}
	}
}
