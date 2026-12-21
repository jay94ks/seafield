// SPDX-License-Identifier: Apache-2.0

package control

import (
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

// begin-app names app-gateway-step-node only when the cluster has it, so a
// build without the feature refuses an entry that carries it (unknown
// feature), and a cluster without it stamps nothing.
func TestCommandFeaturesStampGatewayStepNode(t *testing.T) {
	var p Policy
	s, _ := state.New("admin")
	cluster, _ := buildinfo.NewFeatures(buildinfo.AppGatewayStepNodeV1)
	op := UserOperation{Change: Change{Action: "begin-app"}}
	if f, err := p.CommandFeatures(op, s, cluster); err != nil || !f.Has(buildinfo.AppGatewayStepNodeV1) {
		t.Fatal("begin-app did not name the feature", err)
	}
	if f, err := p.CommandFeatures(op, s, buildinfo.Features{}); err != nil || f.Has(buildinfo.AppGatewayStepNodeV1) {
		t.Fatal("named a feature the cluster lacks", err)
	}
	if f, err := p.CommandFeatures(UserOperation{Change: Change{Action: "down-app"}}, s, cluster); err != nil || f.Has(buildinfo.AppGatewayStepNodeV1) {
		t.Fatal("down-app named a planning feature", err)
	}
}

// A replan outside begin-app takes the accepted plan's verdict, not the
// cluster's.
func TestReplanCarriesTheAcceptedPlansGatewayStep(t *testing.T) {
	f := deliveryControlFixture(t)
	const app = "source-app"
	managedDNSTaskCoreSubmit(t, f, app, deployment.ResourceKey("network-ref", "tenant", app, "lan/node-a"), true, state.Applied)
	a, err := f.p.Apps(f.s)
	if err != nil {
		t.Fatal(err)
	}
	entry := a.entries[appKey("tenant", app)]
	ctx := deployment.PlanningContext{Features: map[string]bool{deployment.FeatureGatewayStepNode: true}}
	carryDomainPermit(&ctx, entry)
	if ctx.Features[deployment.FeatureGatewayStepNode] {
		t.Fatal("a replan took the cluster's verdict, not the plan's")
	}
}
