// SPDX-License-Identifier: Apache-2.0

package control

import (
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

// begin-app and standalone-up name the planning features the cluster has;
// other actions name none, and a cluster without the feature stamps none.
func TestCommandFeaturesStampDomainPermit(t *testing.T) {
	var p Policy
	s, err0 := state.New("admin")
	if err0 != nil {
		t.Fatal(err0)
	}
	cluster, _ := buildinfo.NewFeatures(buildinfo.AppIngressDomainPermitV1)
	for _, action := range []string{"begin-app", "standalone-up"} {
		op := UserOperation{Change: Change{Action: action}}
		with, err := p.CommandFeatures(op, s, cluster)
		if err != nil || !with.Has(buildinfo.AppIngressDomainPermitV1) {
			t.Fatal(action, "did not name the feature", err)
		}
		without, err := p.CommandFeatures(op, s, buildinfo.Features{})
		if err != nil || without.Has(buildinfo.AppIngressDomainPermitV1) {
			t.Fatal(action, "named a feature the cluster lacks", err)
		}
	}
	if f, err := p.CommandFeatures(UserOperation{Change: Change{Action: "down-app"}}, s, cluster); err != nil || f.Has(buildinfo.AppIngressDomainPermitV1) {
		t.Fatal("down-app named a planning feature", err)
	}
}

// A replan outside the begin-app entry (CD sync, move plan, deploy view)
// takes the verdict its app's accepted plan was made with, whatever the
// cluster has now, so one app never gets two verdicts.
func TestReplanCarriesTheAcceptedPlansDomainPermit(t *testing.T) {
	f := deliveryControlFixture(t)
	const app = "source-app"
	managedDNSTaskCoreSubmit(t, f, app, deployment.ResourceKey("network-ref", "tenant", app, "lan/node-a"), true, state.Applied)
	a, err := f.p.Apps(f.s)
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := a.entries[appKey("tenant", app)]
	if !ok {
		t.Fatal("no app entry")
	}
	e, ok := entry.Inventory.Execution()
	if !ok || e.Blueprint().DomainPermit() {
		t.Fatal("the fixture plan was made without the feature")
	}
	ctx := deployment.PlanningContext{Features: map[string]bool{deployment.FeatureIngressDomainPermit: true}}
	carryDomainPermit(&ctx, entry)
	if ctx.Features[deployment.FeatureIngressDomainPermit] {
		t.Fatal("a replan took the cluster's verdict, not the plan's")
	}
}

func TestCommandFeaturesStampMemoryBudget(t *testing.T) {
	var p Policy
	s, _ := state.New("admin")
	cluster, _ := buildinfo.NewFeatures(buildinfo.AppWorkloadMemoryBudgetV1)
	op := UserOperation{Change: Change{Action: "begin-app"}}
	if f, err := p.CommandFeatures(op, s, cluster); err != nil || !f.Has(buildinfo.AppWorkloadMemoryBudgetV1) {
		t.Fatal("begin-app did not name the memory budget", err)
	}
	if f, err := p.CommandFeatures(op, s, buildinfo.Features{}); err != nil || f.Has(buildinfo.AppWorkloadMemoryBudgetV1) {
		t.Fatal("named a feature the cluster lacks", err)
	}
	// A replan takes the accepted plan's verdict, not the cluster's.
	f := deliveryControlFixture(t)
	const app = "source-app"
	managedDNSTaskCoreSubmit(t, f, app, deployment.ResourceKey("network-ref", "tenant", app, "lan/node-a"), true, state.Applied)
	a, _ := f.p.Apps(f.s)
	entry := a.entries[appKey("tenant", app)]
	ctx := deployment.PlanningContext{Features: map[string]bool{deployment.FeatureMemoryBudget: true}}
	carryDomainPermit(&ctx, entry)
	if ctx.Features[deployment.FeatureMemoryBudget] {
		t.Fatal("a replan took the cluster's memory budget verdict")
	}
}
