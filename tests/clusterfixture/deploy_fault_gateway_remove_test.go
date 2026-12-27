// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"context"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// TestDeployGatewayRemoved force-removes a dead gateway while a deploy waits
// for it, and reports whether the deploy then ends.
func TestDeployGatewayRemoved(t *testing.T) {
	if os.Getenv("SFC_DEPLOY_FAULTS") == "" {
		t.Skip("set SFC_DEPLOY_FAULTS to run the deploy fault tests")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	// A removed gateway's listener is given up for lost by app-lost-listener;
	// without it the deploy never ends.
	if !slices.Contains(buildinfo.Own.Names(), "app-lost-listener-v1") {
		t.Skip("needs feature 47 app-lost-listener")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	p := newProd(t, ctx, Gateway(secondID))
	p.secondGateway()
	version := shape{Image: "a", Second: true}
	if got := p.deploy("first", version, deployLimit); got != "first Succeeded" {
		p.report()
		t.Fatal(got)
	}
	if err := p.c.StopDaemon(3); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Second)
	version.Image = "b"
	began, removed := time.Now(), false
	p.tick = func() {
		if removed || time.Since(began) < time.Minute {
			return
		}
		removed = true
		client, session := p.c.AdminSession()
		id := p.c.Nodes[3].ID
		plan, err := client.NodeForceRemovePlan(p.ctx, p.c.Peer(0), session, control.NodeForceQuery{Node: id, Operation: "gone-gateway"})
		if err != nil || plan.Probe == nil {
			t.Fatalf("force remove plan: err=%v probe=%v blockers=%v", err, plan.Probe != nil, plan.Blockers)
		}
		p.c.Change(0, "gone-gateway", "force-remove-node", plan.Expected, control.NodeForceChange{ID: id, Operation: "gone-gateway", Epoch: plan.Epoch, Probe: *plan.Probe})
		t.Log("node 3 force-removed")
	}
	got := p.deploy("images", version, deployLimit)
	t.Log(got, "after", time.Since(began).Round(time.Second), "removed:", removed)
	p.report()
	if got == "images Succeeded" {
		return
	}
	p.tick = nil
	version.Image, version.NoFirst = "c", true
	t.Log("next deploy:", p.deploy("next", version, deployLimit))
	p.down("down")
	t.Log("after down:", p.deploy("again", version, deployLimit))
	p.report()
	t.Fatal(got)
}
