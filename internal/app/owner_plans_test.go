// SPDX-License-Identifier: Apache-2.0

package app

import (
	"slices"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/tenancy"
)

// These stop at the plan, just before the native Bridge and TUN calls
// (R18 S6d): a held app gets neither a build nor a removal planned, and the
// other apps are planned as before.

func bridgeGoal(self [32]byte, tenant, app string) deployment.GoalResources {
	return deployment.GoalResources{Goal: deployment.GoalCommand{Tenant: tenant, App: app, Owner: self}, Bridge: &network.BridgeSpec{}}
}

func TestAppBridgePlanLeavesHeldAppAndKeepsOthers(t *testing.T) {
	self := [32]byte{1}
	projection := control.ResourceProjection{Goals: map[string]deployment.GoalResources{
		"bridge/t/a/built":   bridgeGoal(self, "t", "a"), // A's Bridge the node already has
		"bridge/t/a/missing": bridgeGoal(self, "t", "a"), // A's Bridge not built yet
		"bridge/t/b/net":     bridgeGoal(self, "t", "b"), // B's Bridge, to build or update
		"bridge/t/c/other":   bridgeGoal([32]byte{2}, "t", "c"),
	}}
	known := []string{"bridge/t/a/built", "bridge/t/stale", tenancy.ManagedNetworkSourcePrefix + "x"}

	held := heldApps{appKey{"t", "a"}: {}}
	got := appBridgePlan(self, known, projection, control.Apps{}, held)
	if want := []string{"bridge/t/b/net", "bridge/t/stale"}; !slices.Equal(got, want) {
		t.Fatalf("plan with A held = %v, want %v", got, want)
	}

	// Not held: A's built Bridge is updated and its missing one built.
	got = appBridgePlan(self, known, projection, control.Apps{}, nil)
	if want := []string{"bridge/t/a/built", "bridge/t/a/missing", "bridge/t/b/net", "bridge/t/stale"}; !slices.Equal(got, want) {
		t.Fatalf("plan without a hold = %v, want %v", got, want)
	}
}

type fakeTunnelApps struct {
	records  []control.AppView
	retiring map[appKey]bool
	steps    map[appKey][]string
}

func (f fakeTunnelApps) Records() []control.AppView { return f.records }
func (f fakeTunnelApps) Retiring(tenant, app string) bool {
	return f.retiring[appKey{tenant, app}]
}
func (f fakeTunnelApps) TunnelSteps(app control.AppView, _ [32]byte) []appTunnelStep {
	var out []appTunnelStep
	for _, key := range f.steps[appKey{app.Tenant, app.App}] {
		out = append(out, appTunnelStep{app: app, key: key})
	}
	return out
}

func TestAppTunnelPlanLeavesHeldAppAndKeepsOthers(t *testing.T) {
	apps := fakeTunnelApps{
		records:  []control.AppView{{Tenant: "t", App: "a"}, {Tenant: "t", App: "b"}, {Tenant: "t", App: "r"}},
		retiring: map[appKey]bool{{"t", "r"}: true},
		steps: map[appKey][]string{
			{"t", "a"}: {"tun/t/a"},
			{"t", "b"}: {"tun/t/b1", "tun/t/b2"},
			{"t", "r"}: {"tun/t/r"},
		},
	}
	keys := func(plan []appTunnelStep) []string {
		var out []string
		for _, s := range plan {
			out = append(out, s.key)
		}
		return out
	}
	held := heldApps{appKey{"t", "a"}: {}}
	if got, want := keys(appTunnelPlan([32]byte{1}, apps, held)), []string{"tun/t/b1", "tun/t/b2"}; !slices.Equal(got, want) {
		t.Fatalf("plan with A held = %v, want %v", got, want)
	}
	if got, want := keys(appTunnelPlan([32]byte{1}, apps, nil)), []string{"tun/t/a", "tun/t/b1", "tun/t/b2"}; !slices.Equal(got, want) {
		t.Fatalf("plan without a hold = %v, want %v", got, want)
	}
}
