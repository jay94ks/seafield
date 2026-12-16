// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"bytes"
	"encoding/json"
	"testing"
)

func ingressStepLimits(t *testing.T, plan Blueprint) (requests, connections int) {
	t.Helper()
	for _, s := range plan.Steps() {
		var i IngressDeclaration
		if s.Kind == "ingress" && json.Unmarshal(s.Goal, &i) == nil {
			return i.Runtime.MaxRequests, i.Runtime.MaxConnections
		}
	}
	t.Fatal("no ingress step")
	return 0, 0
}

// Without app-ingress-defaults the plan is byte-identical to the one made
// before it existed: the starting limits are the old 64 and 256.
func TestIngressDefaultsOffKeepsTheOldPlan(t *testing.T) {
	base := []string{FeatureIngressDomainPermit, FeatureIngressGatewayGrant, FeatureGatewayStepNode}
	plan, e := gatewayNodesPlan(t, gatewayNodesRaw(), base...)
	if e != nil {
		t.Fatal(e)
	}
	if plan.IngressDefaults() || plan.CarriedFeatures()[FeatureIngressDefaults] {
		t.Fatal("recorded without the feature")
	}
	if r, c := ingressStepLimits(t, plan); r != DefaultIngressRuntime.MaxRequests || c != DefaultIngressRuntime.MaxConnections {
		t.Fatalf("limits %d/%d changed without the feature", r, c)
	}
}

// With the feature the ingress starts at 256 requests and 1024 connections
// and the plan records it, deterministically.
func TestIngressDefaultsRaiseTheStartingLimits(t *testing.T) {
	features := []string{FeatureIngressDomainPermit, FeatureIngressGatewayGrant, FeatureGatewayStepNode, FeatureIngressDefaults}
	plan, e := gatewayNodesPlan(t, gatewayNodesRaw(), features...)
	if e != nil {
		t.Fatal(e)
	}
	if !plan.IngressDefaults() || !plan.CarriedFeatures()[FeatureIngressDefaults] {
		t.Fatal("the plan did not record IngressDefaults")
	}
	if r, c := ingressStepLimits(t, plan); r != RaisedMaxRequests || c != RaisedMaxConnections {
		t.Fatalf("limits %d/%d, want %d/%d", r, c, RaisedMaxRequests, RaisedMaxConnections)
	}
	again, _ := gatewayNodesPlan(t, gatewayNodesRaw(), features...)
	a, _ := plan.Encode()
	b, _ := again.Encode()
	if !bytes.Equal(a, b) {
		t.Fatal("the plan is not deterministic")
	}
}

// The tenant's ingress limit still lowers the raised start.
func TestRaisedIngressRuntimeIsLoweredByTheTenantLimit(t *testing.T) {
	r := LowerIngressRuntime(RaisedIngressRuntime(DefaultIngressRuntime), 100, 500, 0)
	if r.MaxRequests != 100 || r.MaxConnections != 500 {
		t.Fatalf("%+v", r)
	}
	if r.BufferBytes < r.MaxRequests*(64<<10) {
		t.Fatal("the buffer does not cover the requests")
	}
}
