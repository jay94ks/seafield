// SPDX-License-Identifier: Apache-2.0

package control

import (
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

// The first deployment of an adopted app plans one stop of the old containers
// on the adopted node; an app that was not adopted plans none.
func TestAdoptedAppPlansTheOldContainerStop(t *testing.T) {
	owner := strings.Repeat("a", 64) + "/" + strings.Repeat("b", 64)
	f := managedDNSTaskCoreFixture(t)
	d := AppAdoptionData{Tenant: "tenant", App: "kept", Document: adoptAppDocument("kept"), DefaultNode: "node-a"}
	f.apply("adopt-node", AdoptNodeAction, 0, nodeAdoption(t, NodeAdoptionData{Name: "node-a", OldOwners: []string{owner}, OldNodeID: "00000000000000a1"}, 3), state.Applied)
	plan := func() []deployment.Step {
		t.Helper()
		raw, err := f.p.AppPlanArtifactWith(f.s, f.session, 10, "tenant", AppPlanRequest{Document: []byte(d.Document), Project: "kept", Deployment: "kept", Node: "node-a"}, AppPlanOptions{})
		if err != nil {
			t.Fatal("plan:", err)
		}
		b, err := deployment.DecodeBlueprint(raw)
		if err != nil {
			t.Fatal(err)
		}
		var out []deployment.Step
		for _, s := range b.Steps() {
			if s.Kind == "stop-old" {
				out = append(out, s)
			}
		}
		return out
	}
	if got := plan(); len(got) != 0 {
		t.Fatalf("an app that was not adopted stops old containers: %+v", got)
	}
	f.apply("adopt", AdoptAppAction, 0, uploadAppItem(t, f, "item", d), state.Applied)
	got := plan()
	if len(got) != 1 || got[0].Key != deployment.ResourceKey("stop-old", "tenant", "kept", "node-a") || !strings.Contains(string(got[0].Goal), owner) {
		t.Fatalf("stop steps: %+v", got)
	}
	// The quorum accepts the deployment with the step in it.
	entry := deployAdopted(t, f, "kept", d.Document, "up", state.Applied)
	execution, running := entry.Inventory.Execution()
	if !running || !slices.ContainsFunc(execution.Steps(), func(s deployment.Step) bool { return s.Kind == "stop-old" }) {
		t.Fatal("the accepted deployment lost the stop step")
	}
}
