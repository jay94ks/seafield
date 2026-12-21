// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"bytes"
	"encoding/json"
	"slices"

	"github.com/jay94ks/seafield/internal/cluster/state"
)

// CurrentIngressNative identifies the exact committed source already owned by
// an app. A later accepted plan need not have dispatched its corresponding
// stage yet. This selects an existing identity; it grants no new native effect.
func CurrentIngressNative(claim Claim, source ObjectRef, value string) (string, bool) {
	if claim.Removed || claim.Retained || claim.Native == "" || claim.Step.Kind != "ingress" || claim.Step.Key != source.Key || claim.Command.Key != source.Key || claim.Command.Delete || claim.Command.Value != value || claim.Result.Code != state.Applied || source.Generation == 0 || source.Revision == 0 || claim.Result.Generation != source.Generation || claim.Result.Revision != source.Revision {
		return "", false
	}
	var original GoalCommand
	if json.Unmarshal([]byte(value), &original) != nil || original.Schema != 1 || original.Kind != "ingress" || original.Lifecycle != nil || original.Node != claim.Step.Node || original.Owner != claim.Step.Owner || !bytes.Equal(original.Config, claim.Step.Goal) {
		return "", false
	}
	return claim.Native, true
}

// IngressRuntimeUpdate permits only routing policy over the same original
// listener and backend dependency recipe. It is not a generic hot mutation
// grant and never creates or selects a replacement native identity.
func IngressRuntimeUpdate(claim Claim, step Step) bool {
	return ingressRuntimeUpdate(claim, step, false)
}

// IngressRuntimeUpdateWith is IngressRuntimeUpdate where shared (the
// ingress-shared-runtime feature) also accepts a change of only the shared
// gateway listeners: the runtime spec never reads Listeners.
func IngressRuntimeUpdateWith(claim Claim, step Step, shared bool) bool {
	return ingressRuntimeUpdate(claim, step, shared)
}

func ingressRuntimeUpdate(claim Claim, step Step, shared bool) bool {
	if claim.Removed || claim.Retained || claim.Native == "" || claim.Result.Code != state.Applied || claim.Step.Kind != "ingress" || step.Kind != "ingress" || claim.Step.Key != step.Key || claim.Step.Node != step.Node || claim.Step.Owner != step.Owner || !bytes.Equal(goal(claim.Step.Dependencies), goal(step.Dependencies)) || !slices.Equal(claim.Step.Identity, step.Identity) || !bytes.Equal(goal(claim.Step.Activation), goal(step.Activation)) {
		return false
	}
	var original GoalCommand
	var before, after IngressDeclaration
	if json.Unmarshal([]byte(claim.Command.Value), &original) != nil || original.Kind != "ingress" || original.Node != step.Node || original.Owner != step.Owner || json.Unmarshal(original.Config, &before) != nil || json.Unmarshal(step.Goal, &after) != nil {
		return false
	}
	listenerSame := bytes.Equal(goal(before.Listeners), goal(after.Listeners))
	handoff := len(before.Listeners) == 1 && len(after.Listeners) == 1 && before.Listeners[0].Shared == "" && after.Listeners[0].Shared != ""
	if shared && !listenerSame && allSharedListeners(before.Listeners) && allSharedListeners(after.Listeners) {
		after.Listeners = before.Listeners
		listenerSame = true
	}
	if !listenerSame && !handoff || before.Node != after.Node || before.Runtime != after.Runtime || len(before.Routes) != len(after.Routes) {
		return false
	}
	normalize := func(i IngressDeclaration) IngressDeclaration {
		i.Host, i.Gateway = "", ""
		i.Balance = nil
		i.Routes = append([]IngressRouteDeclaration(nil), i.Routes...)
		for at := range i.Routes {
			i.Routes[at].Host, i.Routes[at].Path, i.Routes[at].Gateway = "", "", ""
			i.Routes[at].Balance = nil
		}
		return i
	}
	if handoff {
		after.Listeners = before.Listeners
	}
	return bytes.Equal(goal(normalize(before)), goal(normalize(after)))
}

func allSharedListeners(l []ListenerDeclaration) bool {
	for _, x := range l {
		if x.Shared == "" {
			return false
		}
	}
	return true
}

// RetainedIngressNative proves a same-generation runtime update against the
// original claim and the current accepted stage. Missing or conflicting
// evidence is an error; callers must never fall back to an arbitrary saved ID.
func RetainedIngressNative(claim Claim, step Step, command state.Command, result state.Result) (string, bool) {
	// A committed same-generation update was planned with the verdict of its
	// begin entry; this only proves the evidence, so it accepts shared listeners.
	if !ingressRuntimeUpdate(claim, step, true) || command.Key != step.Key || result.Code != state.Applied || result.Generation != claim.Result.Generation || result.Revision <= claim.Result.Revision || command.Expected != claim.Result.Revision {
		return "", false
	}
	var original, current GoalCommand
	_ = json.Unmarshal([]byte(claim.Command.Value), &original)
	if json.Unmarshal([]byte(command.Value), &current) != nil || current.Kind != "ingress" || current.Node != step.Node || current.Owner != step.Owner || !bytes.Equal(current.Config, step.Goal) || current.Lifecycle != nil || !bytes.Equal(goal(current.Dependencies), goal(original.Dependencies)) || !slices.Equal(current.Follow, original.Follow) {
		return "", false
	}
	return claim.Native, true
}

// IngressOnSharedListeners reports whether an ingress step listens only on
// the node gateway's shared listeners (none of its own), so the domain's
// owner or approval is its permit (ingress-domain-permit).
func IngressOnSharedListeners(step Step) bool {
	var i IngressDeclaration
	return step.Kind == "ingress" && json.Unmarshal(step.Goal, &i) == nil && allSharedListeners(i.Listeners)
}

// GatewayOnlyStep reports whether step is, with ingress-domain-permit, one
// the app has on a node only for ingress on shared gateway listeners: that
// ingress step, or a network step (bridge, tunnel, dns) of a node whose other
// steps are all such steps. A Task, Volume or any other step on the node
// keeps the node's AllowedNodes check.
func GatewayOnlyStep(b Blueprint, step Step) bool {
	switch step.Kind {
	case "ingress", "bridge", "tunnel", "dns":
	default:
		return false
	}
	shared := false
	for _, other := range b.Steps() {
		if other.Node != step.Node {
			continue
		}
		switch other.Kind {
		case "ingress":
			if !IngressOnSharedListeners(other) {
				return false
			}
			shared = true
		case "bridge", "tunnel", "dns":
		default:
			return false
		}
	}
	return shared
}

// DomainPermit reports whether the plan was made with ingress-domain-permit.
func (b Blueprint) DomainPermit() bool { return b.d.DomainPermit }

// MemoryBudget reports whether the plan was made with the workload memory budget.
func (b Blueprint) MemoryBudget() bool { return b.d.MemoryBudget }

// GatewayGrant reports whether the plan was made with ingress-gateway-grant
// and a gateway-only node took no network step.
func (b Blueprint) GatewayGrant() bool { return b.d.GatewayGrant }

// RefOwnShare reports whether the plan was made with network-ref-own-share.
func (b Blueprint) RefOwnShare() bool { return b.d.RefOwnShare }

// GatewayStep reports whether the plan was made with app-gateway-step-node.
func (b Blueprint) GatewayStep() bool { return b.d.GatewayStep }

// GatewayApproval reports whether the plan was made with app-gateway-approval.
func (b Blueprint) GatewayApproval() bool { return b.d.GatewayApproval }

// GatewayBackendGrant reports whether the plan was made with
// app-gateway-backend-grant.
func (b Blueprint) GatewayBackendGrant() bool { return b.d.GatewayBackendGrant }

// IngressDefaults reports whether the plan was made with app-ingress-defaults.
func (b Blueprint) IngressDefaults() bool { return b.d.IngressDefaults }

// ReplaceAll reports whether the user asked this plan to replace at once.
func (b Blueprint) ReplaceAll() bool { return b.d.ReplaceAll }

// SurgeInputs reports whether the plan was made with app-surge-inputs.
func (b Blueprint) SurgeInputs() bool { return b.d.SurgeInputs }

// CarriedFeatures are the planning features the plan recorded, for a
// recompile outside its begin-app entry (the pre-begin approval planning).
func (b Blueprint) CarriedFeatures() map[string]bool {
	return map[string]bool{
		FeatureIngressDomainPermit: b.d.DomainPermit,
		FeatureMemoryBudget:        b.d.MemoryBudget,
		FeatureIngressGatewayGrant: b.d.GatewayGrant,
		FeatureNetworkRefOwnShare:  b.d.RefOwnShare,
		FeatureGatewayStepNode:     b.d.GatewayStep,
		FeatureGatewayApproval:     b.d.GatewayApproval,
		FeatureGatewayBackendGrant: b.d.GatewayBackendGrant,
		FeatureReplaceAll:          b.d.ReplaceAll,
		FeatureIngressDefaults:     b.d.IngressDefaults,
		FeatureSurgeInputs:         b.d.SurgeInputs,
	}
}

// AuthNode is the node the progress, approval, drain and move paths check a
// step's grant on: StepNode when the plan recorded GatewayStep, else the
// step's node exactly as before the feature.
func (b Blueprint) AuthNode(s Step) string {
	if b.d.GatewayStep {
		return b.StepNode(s)
	}
	return s.Node
}

// StepNode is the node a step's AllowedNodes grant is checked on: none for
// a step of a node the app uses only for shared-listener ingress when the
// plan was made with ingress-domain-permit (the domain's owner or approval
// is the permit), else the step's node.
func (b Blueprint) StepNode(s Step) string {
	if b.d.DomainPermit && GatewayOnlyStep(b, s) {
		return ""
	}
	return s.Node
}
