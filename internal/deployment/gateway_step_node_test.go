// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
)

// Without app-gateway-step-node the plan records nothing and every reducer
// path judges the gateway step by its own node, exactly as before.
func TestGatewayStepNodeOffKeepsTheOldVerdict(t *testing.T) {
	plan, e := gatewayNodesPlan(t, gatewayNodesRaw(), FeatureIngressDomainPermit, FeatureIngressGatewayGrant)
	if e != nil {
		t.Fatal(e)
	}
	if plan.GatewayStep() {
		t.Fatal("the plan recorded GatewayStep without the feature")
	}
	for _, s := range plan.Steps() {
		if s.Node == "node-b" && plan.AuthNode(s) != "node-b" {
			t.Fatal("feature off: a gateway step is judged by", plan.AuthNode(s))
		}
	}
}

// With the feature the gateway step is judged by StepNode (no grant node);
// a node-a step keeps its node, and a Task on the gateway node stays refused
// at compile (TestIngressGatewayNodesGiveNoOtherPlacement).
func TestGatewayStepNodeOnJudgesByStepNode(t *testing.T) {
	plan, e := gatewayNodesPlan(t, gatewayNodesRaw(), FeatureIngressDomainPermit, FeatureIngressGatewayGrant, FeatureGatewayStepNode)
	if e != nil {
		t.Fatal(e)
	}
	if !plan.GatewayStep() {
		t.Fatal("the plan did not record GatewayStep")
	}
	gateway, other := 0, 0
	for _, s := range plan.Steps() {
		switch s.Node {
		case "node-b":
			gateway++
			if plan.AuthNode(s) != "" {
				t.Fatal("a gateway step still names a grant node", s.Kind)
			}
		default:
			other++
			if plan.AuthNode(s) != s.Node {
				t.Fatal("a held node's step lost its grant node", s.Kind)
			}
		}
	}
	if gateway == 0 || other == 0 {
		t.Fatal("fixture shape", gateway, other)
	}
}

// A plan with no gateway-only step records nothing, whatever the cluster has.
func TestGatewayStepNodeNotRecordedWithoutGatewayStep(t *testing.T) {
	f := makeFixture(t)
	c, e := ParseCompose([]byte(strings.ReplaceAll(composeFixture, "DIGEST", strings.Repeat("a", 64))))
	if e != nil {
		t.Fatal(e)
	}
	ctx := contextFor(t, f)
	ctx.Features[FeatureIngressDomainPermit], ctx.Features[FeatureGatewayStepNode] = true, true
	plan, e := Compile(c, f.c, ctx)
	if e != nil {
		t.Fatal(e)
	}
	if plan.GatewayStep() {
		t.Fatal("GatewayStep recorded for a plan without a gateway-only step")
	}
}

func TestGatewayStepNodeIsNotBaseline(t *testing.T) {
	if buildinfo.Baseline(buildinfo.AppGatewayStepNodeV1) {
		t.Fatal("app-gateway-step-node is a verdict change and must not be baseline")
	}
}

// app-gateway-approval is recorded only with a recorded GatewayStep, and the
// carried features give a recompile outside begin-app the plan's own verdicts.
func TestGatewayApprovalRecordAndCarriedFeatures(t *testing.T) {
	off, e := gatewayNodesPlan(t, gatewayNodesRaw(), FeatureIngressDomainPermit, FeatureIngressGatewayGrant, FeatureGatewayStepNode)
	if e != nil || off.GatewayApproval() {
		t.Fatal("recorded without the feature", e)
	}
	on, e := gatewayNodesPlan(t, gatewayNodesRaw(), FeatureIngressDomainPermit, FeatureIngressGatewayGrant, FeatureGatewayStepNode, FeatureGatewayApproval)
	if e != nil || !on.GatewayApproval() {
		t.Fatal("not recorded with the feature", e)
	}
	// Without GatewayStep (feature off) the approval feature records nothing.
	none, e := gatewayNodesPlan(t, gatewayNodesRaw(), FeatureIngressDomainPermit, FeatureIngressGatewayGrant, FeatureGatewayApproval)
	if e != nil || none.GatewayApproval() {
		t.Fatal("recorded without GatewayStep", e)
	}
	carried := on.CarriedFeatures()
	for _, name := range []string{FeatureIngressDomainPermit, FeatureIngressGatewayGrant, FeatureGatewayStepNode, FeatureGatewayApproval} {
		if !carried[name] {
			t.Fatal("not carried:", name)
		}
	}
	if len(none.CarriedFeatures()) != len(carried) {
		t.Fatal("the carried set changes with the plan")
	}
}

func TestGatewayApprovalIsNotBaseline(t *testing.T) {
	if buildinfo.Baseline(buildinfo.AppGatewayApprovalV1) {
		t.Fatal("app-gateway-approval is a verdict change and must not be baseline")
	}
}
