// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"slices"
	"strings"
	"testing"
)

func gatewayGrantPlan(t *testing.T, grant bool) (Inventory, Blueprint, error) {
	t.Helper()
	route := func(host, node, gateway string) IngressRouteDeclaration {
		return IngressRouteDeclaration{Host: host, Service: "web", Port: 8080, HealthPath: "/readyz", Node: node, Gateway: gateway}
	}
	var captured Compose
	inventory, _, f, ctx := replacementEditFixtureWith(t, nil, func(input Compose) { captured = input }, func(i *IngressDeclaration) {
		i.Host, i.Gateway = "", ""
		i.Backend.Service, i.Backend.Port, i.Backend.HealthPath = "", 0, ""
		i.Routes = []IngressRouteDeclaration{route("app.test", "node-a", "local")}
	})
	// A server the app only gateways on: no Task, Volume or Registry, and
	// not a member of the app's network.
	ctx.Nodes["node-g"] = ctx.Nodes["node-b"]
	ctx.Gateways["node-g"] = ctx.Gateways["node-b"]
	tenant, _ := f.c.Tenant("tenant")
	var err error
	f.c, err = f.c.SetNodes("admin", "tenant", tenant.Revision, append(slices.Clone(tenant.AllowedNodes), "node-g"))
	if err != nil {
		t.Fatal(err)
	}
	ctx.Features[FeatureIngressGatewayGrant] = grant
	captured.Sfc.Ingress.Routes = append(captured.Sfc.Ingress.Routes, route("public.test", "node-g", "external"))
	target, err := CompileApp(captured, f.c, ctx)
	return inventory, target, err
}

// With ingress-gateway-grant a route on a gateway-only server plans as Keep
// on everything plus one listener Create, and the server gets no network
// step (no network-ref), so no EXTERNAL_NETWORK_BINDING_REQUIRED either.
func TestGatewayOnlyRouteTakesNoNetworkStep(t *testing.T) {
	inventory, target, err := gatewayGrantPlan(t, true)
	if err != nil {
		t.Fatal(err)
	}
	if !target.GatewayGrant() {
		t.Fatal("the plan must record that it used the grant verdict")
	}
	for _, s := range target.Steps() {
		if s.Node == "node-g" && s.Kind != "ingress" {
			t.Fatal("the gateway-only server took a non-ingress step", s.Key, s.Kind)
		}
	}
	changes, err := inventory.changes(target, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	created := 0
	for _, c := range changes {
		if c.Action == "Create" && strings.HasSuffix(c.Key, "/http/node-g") {
			created++
		} else if c.Action != "Keep" {
			t.Fatal("an existing step changed", c.Key, c.Action, c.Reason)
		}
	}
	if created != 1 {
		t.Fatal("one listener creation expected", created)
	}
	if plan, err := inventory.DeploySurgePlan(target, false); err != nil || plan != nil {
		t.Fatal("no replacement plan expected", plan, err)
	}
}

// Without the feature the plan is the old one: the server must be a member of
// the network (EXTERNAL_NETWORK_NOT_CURRENT here) or the plan is refused.
func TestGatewayOnlyRouteUnchangedWithoutGrant(t *testing.T) {
	_, target, err := gatewayGrantPlan(t, false)
	if err == nil || target.GatewayGrant() {
		t.Fatal("without the feature the gateway-only server still needs its network binding", err)
	}
}
