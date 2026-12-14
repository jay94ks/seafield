// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

// A member the tenant no longer (or never) holds is not a node of the plan,
// but is kept as a capacity-less gateway node for a step that needs no grant
// (deployment.FeatureIngressGatewayGrant); a held member is never both.
func TestAppPlanningKeepsUnheldMembersAsGatewayNodes(t *testing.T) {
	f := managedDNSTaskCoreFixture(t)
	catalog, _ := f.p.Catalog(f.s)
	tenant, _ := catalog.Tenant("tenant")
	before, err := f.p.AppPlanning(f.s, "admin", "tenant")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := before.Nodes["node-b"]; !ok || len(before.GatewayNodes) != 0 {
		t.Fatal("a held node is not a planning node, or is also a gateway node", len(before.GatewayNodes))
	}
	f.apply("withdraw-node-b", "set-nodes", tenant.Revision, NodeChangeTo("tenant", tenant.AllowedNodes, []string{"node-a"}), state.Applied)
	ctx, err := f.p.AppPlanning(f.s, "admin", "tenant")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := ctx.Nodes["node-b"]; ok {
		t.Fatal("a node the tenant does not hold is its planning node")
	}
	g, ok := ctx.GatewayNodes["node-b"]
	if !ok || g.Capacity.CPU != 0 || g.Capacity.Memory != 0 || g.Key == ([32]byte{}) {
		t.Fatal("the unheld member is not a capacity-less gateway node", ok, g)
	}
	if _, ok := ctx.GatewayNodes["node-a"]; ok {
		t.Fatal("a held node is also a gateway node")
	}
}

// The plan's authorization loops (diff, move, delivery sync, approval,
// progress, drain, volume move) check Blueprint.StepNode(step), not
// step.Node: the shared-listener ingress step of a gateway node the tenant
// does not hold needs no grant (diff of hsim-compute on vps-1, lab
// 2026-12-14 answered a bare "denied"), while a step that needs one still
// names its node.
func TestGatewayOnlyStepNeedsNoGrantNode(t *testing.T) {
	f, _ := downCASFixture(t)
	apps, err := f.p.Apps(f.s)
	if err != nil {
		t.Fatal(err)
	}
	e, _ := apps.Execution("tenant", "first")
	encoded, _ := e.Blueprint().Encode()
	var original struct{ Input deployment.Compose }
	if json.Unmarshal(encoded, &original) != nil {
		t.Fatal("original app input")
	}
	input := original.Input
	input.Sfc.Ingress = &deployment.IngressDeclaration{Node: "node-b", Host: "hsim-sfc.cmdlet.run", Runtime: deployment.DefaultIngressRuntime}
	input.Sfc.Ingress.Backend.Service, input.Sfc.Ingress.Backend.Port, input.Sfc.Ingress.Backend.HealthPath = "web", 8080, "/readyz"
	catalog, _ := f.p.Catalog(f.s)
	tenant, _ := catalog.Tenant("tenant")
	f.apply("withdraw-node-b", "set-nodes", tenant.Revision, NodeChangeTo("tenant", tenant.AllowedNodes, []string{"node-a"}), state.Applied)
	catalog, _ = f.p.Catalog(f.s)
	ctx, err := f.p.AppPlanning(f.s, "admin", "tenant")
	if err != nil {
		t.Fatal(err)
	}
	ctx.Features[deployment.FeatureIngressDomainPermit], ctx.Features[deployment.FeatureIngressGatewayGrant] = true, true
	ctx.Gateways["node-b"] = gatewayPortConfiguration(false)
	plan, err := deployment.CompileApp(input, catalog, ctx)
	if err != nil {
		t.Fatal("gateway-only plan refused:", err)
	}
	seen := false
	for _, step := range plan.Steps() {
		if step.Node == "node-a" && catalog.Authorize("admin", "tenant", step.Action(), plan.StepNode(step)) != nil {
			t.Fatal("the session cannot authorize a held node's step", step.Kind)
		}
		if step.Node != "node-b" {
			continue
		}
		seen = true
		if catalog.Authorize("admin", "tenant", step.Action(), step.Node) == nil {
			t.Fatal("the tenant holds no grant on node-b: step.Node must not pass", step.Kind)
		}
		if catalog.Authorize("admin", "tenant", step.Action(), plan.StepNode(step)) != nil {
			t.Fatal("a gateway-only step needs no grant node", step.Kind, "StepNode=", plan.StepNode(step), "permit", plan.DomainPermit(), "grant", plan.GatewayGrant(), step.Action())
		}
	}
	if !seen {
		t.Fatal("the plan has no step on the gateway node")
	}
}
