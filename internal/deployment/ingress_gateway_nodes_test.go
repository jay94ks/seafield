// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/workload"
)

// gatewayNodesPlan compiles the lab shape (hsim-compute with a route on vps-1,
// 2026-12-14): the tenant holds only node-a, the gateway node-b is not in the
// planning context's tenant nodes, and the route is on shared listeners.
func gatewayNodesPlan(t *testing.T, raw string, features ...string) (Blueprint, error) {
	t.Helper()
	f := makeFixture(t)
	c, e := ParseCompose([]byte(raw))
	if e != nil {
		t.Fatal(e)
	}
	tenant, _ := f.c.Tenant("tenant")
	cat, err := f.c.SetNodes("admin", "tenant", tenant.Revision, []string{"node-a"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := contextFor(t, f)
	// What planningResources gives a member the tenant has no grant on.
	ctx.GatewayNodes = map[string]PlanningNode{"node-b": ctx.Nodes["node-b"]}
	gw := ctx.GatewayNodes["node-b"]
	gw.Capacity, gw.Used = workload.Resources{}, workload.Resources{}
	ctx.GatewayNodes["node-b"] = gw
	delete(ctx.Nodes, "node-b")
	for _, name := range features {
		ctx.Features[name] = true
	}
	return Compile(c, cat, ctx)
}

func gatewayNodesRaw() string {
	raw := strings.ReplaceAll(composeFixture, "DIGEST", strings.Repeat("a", 64))
	return strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(raw, "node: node-b", "node: node-a"), "10.240.20.10", "10.240.10.20"), "mysql-data", "mysql-local") + "x-sfc:\n  ingress:\n  - node: node-b\n    host: hsim-sfc.cmdlet.run\n    path: /\n    service: web\n    port: 8080\n    health: /readyz\n    gateway: external\n"
}

// A gateway node the tenant holds no grant on takes the shared-listener
// route with the feature, is refused without it, and the plan records it.
func TestIngressGatewayNodesTakeSharedListenerRoute(t *testing.T) {
	raw := gatewayNodesRaw()
	for _, features := range [][]string{nil, {FeatureIngressDomainPermit}, {FeatureIngressGatewayGrant}} {
		if _, e := gatewayNodesPlan(t, raw, features...); e == nil || !strings.Contains(e.Error(), "NODE_ADMISSION_REQUIRED") {
			t.Fatal("refused without both features, features", features, e)
		}
	}
	plan, e := gatewayNodesPlan(t, raw, FeatureIngressDomainPermit, FeatureIngressGatewayGrant)
	if e != nil {
		t.Fatal("gateway-only node outside the tenant's nodes refused with the features:", e)
	}
	if !plan.DomainPermit() || !plan.GatewayGrant() {
		t.Fatal("the plan does not carry both verdicts")
	}
	for _, s := range plan.Steps() {
		if s.Node == "node-b" && plan.StepNode(s) != "" {
			t.Fatal("a gateway-only step still names a grant node", s.Kind)
		}
	}
}

// Being in GatewayNodes gives no other right: a Task (or Volume, Registry)
// placed on that node is still refused, with the features on.
func TestIngressGatewayNodesGiveNoOtherPlacement(t *testing.T) {
	raw := strings.ReplaceAll(composeFixture, "DIGEST", strings.Repeat("a", 64)) + "x-sfc:\n  ingress:\n  - node: node-b\n    host: hsim-sfc.cmdlet.run\n    service: web\n    port: 8080\n    health: /readyz\n"
	// The fixture's mysql and its volume stay on node-b.
	if _, e := gatewayNodesPlan(t, raw, FeatureIngressDomainPermit, FeatureIngressGatewayGrant); e == nil || !strings.Contains(e.Error(), "NODE_ADMISSION_REQUIRED") {
		t.Fatal("a Task on a gateway node was accepted:", e)
	}
}

func TestIngressGatewayNodesIsNotBaseline(t *testing.T) {
	if buildinfo.Baseline(buildinfo.AppIngressGatewayGrantV1) {
		t.Fatal("app-ingress-gateway-grant is a verdict change and must not be baseline")
	}
}

// A draining (or cordoned) gateway node is refused for a new ingress step,
// the same as a tenant node.
func TestIngressGatewayNodesDrainingStillRefused(t *testing.T) {
	f := makeFixture(t)
	c, e := ParseCompose([]byte(gatewayNodesRaw()))
	if e != nil {
		t.Fatal(e)
	}
	tenant, _ := f.c.Tenant("tenant")
	cat, err := f.c.SetNodes("admin", "tenant", tenant.Revision, []string{"node-a"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := contextFor(t, f)
	gw := ctx.Nodes["node-b"]
	gw.Capacity, gw.Used, gw.Draining = workload.Resources{}, workload.Resources{}, true
	ctx.GatewayNodes = map[string]PlanningNode{"node-b": gw}
	delete(ctx.Nodes, "node-b")
	ctx.Features[FeatureIngressDomainPermit], ctx.Features[FeatureIngressGatewayGrant] = true, true
	if _, e := Compile(c, cat, ctx); e == nil || !strings.Contains(e.Error(), "does not take work") {
		t.Fatal("a draining gateway node was accepted:", e)
	}
}
