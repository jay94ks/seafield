// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
)

// Without app-gateway-backend-grant the plan is byte-identical to one made
// without the feature in the context: nothing is recorded and no step goal
// carries the mark.
func TestGatewayBackendGrantOffRecordsNothing(t *testing.T) {
	base := []string{FeatureIngressDomainPermit, FeatureIngressGatewayGrant, FeatureGatewayStepNode}
	plan, e := gatewayNodesPlan(t, gatewayNodesRaw(), base...)
	if e != nil {
		t.Fatal(e)
	}
	if plan.GatewayBackendGrant() {
		t.Fatal("recorded without the feature")
	}
	for _, s := range plan.Steps() {
		var i IngressDeclaration
		if s.Kind == "ingress" && json.Unmarshal(s.Goal, &i) == nil && i.ViaGrant {
			t.Fatal("an ingress step carries the mark without the feature")
		}
	}
}

// With the feature only the ingress step of the gateway-only node is marked.
func TestGatewayBackendGrantMarksOnlyTheGatewayOnlyIngressStep(t *testing.T) {
	plan, e := gatewayNodesPlan(t, gatewayNodesRaw(), FeatureIngressDomainPermit, FeatureIngressGatewayGrant, FeatureGatewayStepNode, FeatureGatewayBackendGrant)
	if e != nil {
		t.Fatal(e)
	}
	if !plan.GatewayBackendGrant() || !plan.CarriedFeatures()[FeatureGatewayBackendGrant] {
		t.Fatal("the plan did not record GatewayBackendGrant")
	}
	marked := 0
	for _, s := range plan.Steps() {
		var i IngressDeclaration
		if s.Kind != "ingress" || json.Unmarshal(s.Goal, &i) != nil {
			continue
		}
		if i.ViaGrant != (s.Node == "node-b") {
			t.Fatalf("ingress step on %s: ViaGrant %v", s.Node, i.ViaGrant)
		}
		if i.ViaGrant {
			marked++
		}
	}
	if marked == 0 {
		t.Fatal("no ingress step of the gateway-only node was marked")
	}
	again, e := gatewayNodesPlan(t, gatewayNodesRaw(), FeatureIngressDomainPermit, FeatureIngressGatewayGrant, FeatureGatewayStepNode, FeatureGatewayBackendGrant)
	if e != nil {
		t.Fatal(e)
	}
	a, _ := plan.Encode()
	b, _ := again.Encode()
	if !bytes.Equal(a, b) {
		t.Fatal("the plan is not deterministic: every node must compile the same bytes")
	}
}

// A plan with no gateway-only step records nothing, whatever the cluster has.
func TestGatewayBackendGrantNotRecordedWithoutGatewayStep(t *testing.T) {
	f := makeFixture(t)
	c, e := ParseCompose([]byte(strings.ReplaceAll(composeFixture, "DIGEST", strings.Repeat("a", 64))))
	if e != nil {
		t.Fatal(e)
	}
	ctx := contextFor(t, f)
	ctx.Features[FeatureIngressDomainPermit], ctx.Features[FeatureGatewayStepNode], ctx.Features[FeatureGatewayBackendGrant] = true, true, true
	plan, e := Compile(c, f.c, ctx)
	if e != nil {
		t.Fatal(e)
	}
	if plan.GatewayBackendGrant() {
		t.Fatal("recorded for a plan without a gateway-only step")
	}
}

func TestGatewayBackendGrantIsNotBaseline(t *testing.T) {
	if buildinfo.Baseline(buildinfo.AppGatewayBackendGrantV1) {
		t.Fatal("app-gateway-backend-grant is a verdict change and must not be baseline")
	}
}

// The gateway-only ingress step has no network reference or tunnel of its
// own; the network consumer demands of the plan must still be computable
// (every native/binding permit of the cluster reads them).
func TestGatewayBackendGrantPlanHasNetworkConsumerDemands(t *testing.T) {
	plan, e := gatewayNodesPlan(t, gatewayNodesRaw(), FeatureIngressDomainPermit, FeatureIngressGatewayGrant, FeatureGatewayStepNode, FeatureGatewayBackendGrant)
	if e != nil {
		t.Fatal(e)
	}
	if _, err := plan.NetworkConsumers(); err != nil {
		t.Fatalf("network consumers of the plan: %v", err)
	}
}
