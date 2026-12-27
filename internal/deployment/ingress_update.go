// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/ingress"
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
	return ingressRuntimeUpdate(claim, step, false, false, false, false)
}

// IngressRuntimeUpdateWith is IngressRuntimeUpdate where shared (the
// ingress-shared-runtime feature) also accepts a change of only the shared
// gateway listeners: the runtime spec never reads Listeners. routeSet (the
// app-ingress-route-set feature) also accepts routes added, removed or
// reordered while every backend the ingress follows stays the same.
func IngressRuntimeUpdateWith(claim Claim, step Step, shared, routeSet bool) bool {
	return ingressRuntimeUpdate(claim, step, shared, routeSet, false, false)
}

// IngressRuntimeUpdateSet is IngressRuntimeUpdateWith where serviceSet (the
// app-ingress-service-set feature, which needs routeSet) also accepts a step
// the planner marked ServiceSet: services joined or left, the services it
// kept unchanged.
func IngressRuntimeUpdateSet(claim Claim, step Step, shared, routeSet, serviceSet, replicaSet bool) bool {
	return ingressRuntimeUpdate(claim, step, shared, routeSet, serviceSet, replicaSet)
}

func ingressRuntimeUpdate(claim Claim, step Step, shared, routeSet, serviceSet, replicaSet bool) bool {
	return len(ingressUpdateDiffs(claim, step, shared, routeSet, serviceSet, replicaSet)) == 0
}

// IngressUpdateDiffs names what keeps an ingress step from being a
// RuntimeUpdate of its claim (empty when it is one), for a refusal that says
// what differs.
func IngressUpdateDiffs(claim Claim, step Step, shared, routeSet bool) []string {
	return ingressUpdateDiffs(claim, step, shared, routeSet, false, false)
}

// IngressUpdateDiffsSet is IngressUpdateDiffs with the service-set verdict.
func IngressUpdateDiffsSet(claim Claim, step Step, shared, routeSet, serviceSet, replicaSet bool) []string {
	return ingressUpdateDiffs(claim, step, shared, routeSet, serviceSet, replicaSet)
}

func ingressUpdateDiffs(claim Claim, step Step, shared, routeSet, serviceSet, replicaSet bool) []string {
	if claim.Removed || claim.Retained || claim.Native == "" || claim.Result.Code != state.Applied || claim.Step.Kind != "ingress" || step.Kind != "ingress" || claim.Step.Key != step.Key || claim.Step.Node != step.Node || claim.Step.Owner != step.Owner {
		return []string{"the ingress has no applied native to update"}
	}
	var diffs []string
	// A step the planner marked ServiceSet may differ in the services it
	// reaches, so in the dependencies and tasks that belong to them.
	replicaSet = replicaSet && serviceSet && routeSet
	setStep := serviceSet && routeSet && serviceSetMark(&claim, step, true, replicaSet)
	if setStep {
		diffs = append(diffs, serviceSetDependencyDiffs(claim, step, replicaSet)...)
	}
	if !setStep && !bytes.Equal(goal(claim.Step.Dependencies), goal(step.Dependencies)) {
		diffs = append(diffs, "backend dependencies (a service the ingress did not reach before, or a network step)")
	}
	if !setStep && !slices.Equal(claim.Step.Identity, step.Identity) {
		diffs = append(diffs, "followed backend tasks")
	}
	if !bytes.Equal(goal(claim.Step.Activation), goal(step.Activation)) {
		diffs = append(diffs, "activation")
	}
	var original GoalCommand
	var before, after IngressDeclaration
	if json.Unmarshal([]byte(claim.Command.Value), &original) != nil || original.Kind != "ingress" || original.Node != step.Node || original.Owner != step.Owner || json.Unmarshal(original.Config, &before) != nil || json.Unmarshal(step.Goal, &after) != nil {
		return append(diffs, "the original ingress command")
	}
	listenerSame := bytes.Equal(goal(before.Listeners), goal(after.Listeners))
	handoff := len(before.Listeners) == 1 && len(after.Listeners) == 1 && before.Listeners[0].Shared == "" && after.Listeners[0].Shared != ""
	if shared && !listenerSame && allSharedListeners(before.Listeners) && allSharedListeners(after.Listeners) {
		after.Listeners = before.Listeners
		listenerSame = true
	}
	if !listenerSame && !handoff {
		diffs = append(diffs, "listeners")
	}
	if before.Node != after.Node {
		diffs = append(diffs, "node")
	}
	if before.Runtime != after.Runtime {
		diffs = append(diffs, "runtime limits")
	}
	if handoff {
		after.Listeners = before.Listeners
	}
	if routeSet {
		if (len(before.Routes) > 0) != (len(after.Routes) > 0) {
			// The backend pool's service ids differ between a single backend
			// and a list of routes.
			diffs = append(diffs, "routes against a single backend")
		}
		if setStep {
			if !sameKeptServices(before, after) {
				diffs = append(diffs, "route backends of a service the ingress keeps (port, network, health path, aliases or node)")
			}
		} else if !sameRouteSet(before, after) {
			diffs = append(diffs, "route backends (service, port, network, health path, aliases or node of a route)")
		}
		if !bytes.Equal(goal(withoutRoutes(before)), goal(withoutRoutes(after))) {
			diffs = append(diffs, "ingress settings")
		}
		return diffs
	}
	if len(before.Routes) != len(after.Routes) {
		diffs = append(diffs, "number of routes")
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
	if len(before.Routes) == len(after.Routes) && !bytes.Equal(goal(normalize(before)), goal(normalize(after))) {
		diffs = append(diffs, "routes or ingress settings")
	}
	return diffs
}

// routeBackend is what a route must keep for the ingress to stay the same
// native: the backend it reaches. Its address (host, path, ports), balance,
// weight, limits and placement are routing policy and may differ.
type routeBackend struct {
	Service    string
	Network    string
	Port       uint16
	HealthPath string
	Aliases    []string
	Node       string
}

// sameRouteSet reports whether before and after reach the same set of
// backends, whatever the number, order and addresses of their routes.
func sameRouteSet(before, after IngressDeclaration) bool {
	return slices.Equal(routeBackends(before), routeBackends(after))
}

func routeBackends(i IngressDeclaration) []string {
	var out []string
	for _, r := range IngressRoutes(i) {
		out = append(out, string(goal(routeBackend{r.Service, r.Network, r.Port, r.HealthPath, r.Aliases, r.Node})))
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// healthChangeHint tells how to change the health path of a line, which an
// update in place cannot do.
const healthChangeHint = "to change health: take the line out, deploy, then put it back with the new health"

// healthPathOnly reports routes of step that differ from the claim's in health
// paths and in no other backend field.
func healthPathOnly(claim Claim, step Step) bool {
	var original GoalCommand
	var before, after IngressDeclaration
	if json.Unmarshal([]byte(claim.Command.Value), &original) != nil || json.Unmarshal(original.Config, &before) != nil || json.Unmarshal(step.Goal, &after) != nil {
		return false
	}
	backends := func(i IngressDeclaration, health bool) []string {
		var out []string
		for _, r := range IngressRoutes(i) {
			if !health {
				r.HealthPath = ""
			}
			out = append(out, string(goal(routeBackend{r.Service, r.Network, r.Port, r.HealthPath, r.Aliases, r.Node})))
		}
		slices.Sort(out)
		return slices.Compact(out)
	}
	return !slices.Equal(backends(before, true), backends(after, true)) && slices.Equal(backends(before, false), backends(after, false))
}

// withoutRoutes is the declaration with everything that routes decide cleared:
// what is left is the ingress settings the update must keep.
func withoutRoutes(i IngressDeclaration) IngressDeclaration {
	i.Host, i.Gateway = "", ""
	i.Balance = nil
	i.Routes = nil
	i.Backend.Service, i.Backend.Network, i.Backend.Port, i.Backend.HealthPath = "", "", 0, ""
	return i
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
	if !ingressRuntimeUpdate(claim, step, true, true, true, true) || command.Key != step.Key || result.Code != state.Applied || result.Generation != claim.Result.Generation || result.Revision <= claim.Result.Revision || command.Expected != claim.Result.Revision {
		return "", false
	}
	var original, current GoalCommand
	_ = json.Unmarshal([]byte(claim.Command.Value), &original)
	if json.Unmarshal([]byte(command.Value), &current) != nil || current.Kind != "ingress" || current.Node != step.Node || current.Owner != step.Owner || !bytes.Equal(current.Config, step.Goal) || current.Lifecycle != nil || (!current.ServiceSet && (!bytes.Equal(goal(current.Dependencies), goal(original.Dependencies)) || !slices.Equal(current.Follow, original.Follow))) || current.ServiceSet != serviceSetMark(&claim, step, current.ServiceSet, current.ServiceSet) {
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

// PruneRemoved says the plan recorded app-prune-removed.
func (b Blueprint) PruneRemoved() bool { return b.d.PruneRemoved }

// SurgeDependents reports a plan made with app-surge-dependents that gave an
// unchanged dependent addresses of its own.
func (b Blueprint) SurgeDependents() bool { return b.d.SurgeDependents }

// Replaced reports a plan made with app-surge-replan that replaces Tasks
// whose goal is unchanged.
func (b Blueprint) Replaced() bool { return len(b.d.Replaced) != 0 }

// RunOnceEdges reports a plan made with app-oneshot-edge that has a completed
// edge between two Tasks.
func (b Blueprint) RunOnceEdges() bool { return b.d.RunOnceEdges }

// FeatureCDCarriedPlan is the planning context's mark of a CD plan made with
// app-cd-carried-plan.
const FeatureCDCarriedPlan = "app-cd-carried-plan"

// recordsVerdict reports a plan that records a verdict a recompile has to take
// over; route requests are carried without the mark.
func (b Blueprint) recordsVerdict() bool {
	for name, on := range b.CarriedFeatures() {
		if on && name != FeatureIngressRouteRequests && name != FeatureCDCarriedPlan {
			return true
		}
	}
	return false
}

// CarriedFeatures are the planning features the plan recorded, for a
// recompile outside its begin-app entry (the pre-begin approval planning).
func (b Blueprint) CarriedFeatures() map[string]bool {
	carried := map[string]bool{
		FeatureIngressDomainPermit: b.d.DomainPermit,
		FeatureMemoryBudget:        b.d.MemoryBudget,
		FeatureIngressGatewayGrant: b.d.GatewayGrant,
		FeatureNetworkRefOwnShare:  b.d.RefOwnShare,
		FeatureGatewayStepNode:     b.d.GatewayStep,
		FeatureGatewayApproval:     b.d.GatewayApproval,
		FeatureGatewayBackendGrant: b.d.GatewayBackendGrant,
		FeatureReplaceAll:          b.d.ReplaceAll,
		FeatureIngressDefaults:     b.d.IngressDefaults,
	}
	// Set only when recorded: a caller copies every entry over the features
	// of its entry, which has the line close of its own command.
	if b.d.PruneRemoved {
		carried[FeaturePruneRemoved], carried[FeaturePruneAsked] = true, true
	}
	if b.d.ReplicaGone {
		carried[FeatureReplicaGone] = true
	}
	if b.d.RunOnceEdges {
		carried[FeatureRunOnceEdges] = true
	}
	if b.d.IngressNone {
		carried[FeatureIngressNone] = true
	}
	if b.d.RouteRequests {
		carried[FeatureIngressRouteRequests] = true
	}
	if b.d.ErrorRules {
		carried[FeatureIngressErrorRules] = true
	}
	if b.d.IngressKeptKeys {
		carried[FeatureIngressLineClose] = true
	}
	if b.d.CDCarried {
		carried[FeatureCDCarriedPlan] = true
	}
	if len(b.d.Replaced) != 0 {
		carried[FeatureSurgeReplan] = true
	}
	if b.d.SurgeDependents {
		carried[FeatureSurgeDependents] = true
	}
	// What the plan's own input uses.
	if b.d.Input.usesWaitFor() {
		carried[FeatureWaitFor] = true
	}
	if b.d.Input.usesExitCheck() {
		carried[FeatureExitCheck] = true
	}
	return carried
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

// mapRouteLimits is c with change applied to a copy of the limits of every
// ingress line that has them; c itself is not touched.
func mapRouteLimits(c Compose, change func(IngressRouteDeclaration, *ingress.RouteLimits)) Compose {
	in := c.Sfc.Ingress
	if in == nil {
		return c
	}
	out := *in
	out.Routes = slices.Clone(in.Routes)
	for i, r := range out.Routes {
		if r.Limits == nil {
			continue
		}
		limits := *r.Limits
		change(r, &limits)
		out.Routes[i].Limits = &limits
	}
	c.Sfc.Ingress = &out
	return c
}

// withWrittenRequests is c with what its ingress lines keep about `requests`:
// with app-route-requests a line whose text writes it is marked written, and
// without the feature no line is.
func withWrittenRequests(c Compose, on bool) Compose {
	return mapRouteLimits(c, func(_ IngressRouteDeclaration, l *ingress.RouteLimits) {
		l.RequestsWritten = on && (l.RequestsGiven || l.RequestsWritten)
	})
}

// hasWrittenRequests reports whether a line of c is marked as having written
// `requests`.
func hasWrittenRequests(c Compose) bool {
	return c.Sfc.Ingress != nil && slices.ContainsFunc(c.Sfc.Ingress.Routes, func(r IngressRouteDeclaration) bool {
		return r.Limits != nil && r.Limits.RequestsWritten
	})
}

// givenRequests names the lines of c whose text writes `requests`. A JSON
// copy of c does not carry that; withGivenRequests puts it back.
func givenRequests(c Compose) map[string]bool {
	given := map[string]bool{}
	if c.Sfc.Ingress != nil {
		for _, r := range c.Sfc.Ingress.Routes {
			if r.Limits != nil && r.Limits.RequestsGiven {
				given[routeLine(r)] = true
			}
		}
	}
	return given
}

// withGivenRequests is c with the lines of given marked as writing `requests`.
func withGivenRequests(c Compose, given map[string]bool) Compose {
	if len(given) == 0 {
		return c
	}
	return mapRouteLimits(c, func(r IngressRouteDeclaration, l *ingress.RouteLimits) {
		l.RequestsGiven = l.RequestsGiven || given[routeLine(r)]
	})
}

// storedRequests is c as the app text kept in the cluster state writes it.
// Every server computes those bytes: a plan without a written `requests`
// writes every line's value, as servers without app-route-requests do, and
// only a plan with one leaves the default out of its other lines.
func storedRequests(c Compose) Compose {
	written := hasWrittenRequests(c)
	return mapRouteLimits(c, func(_ IngressRouteDeclaration, l *ingress.RouteLimits) {
		l.RequestsGiven = !written
	})
}

// plannedRequests is c, read from an app text that the cluster wrote, with
// `requests` taken from planned, the input of the plan the text was written
// from: what such a text says of it was not written by a file.
func plannedRequests(c, planned Compose) Compose {
	written := map[string]bool{}
	if planned.Sfc.Ingress != nil {
		for _, r := range planned.Sfc.Ingress.Routes {
			if r.Limits != nil && r.Limits.RequestsWritten {
				written[routeLine(r)] = true
			}
		}
	}
	return mapRouteLimits(c, func(r IngressRouteDeclaration, l *ingress.RouteLimits) {
		l.RequestsGiven, l.RequestsWritten = false, written[routeLine(r)]
	})
}

// routeLine names one ingress line: its address and its service.
func routeLine(r IngressRouteDeclaration) string {
	return fmt.Sprintf("%s|%v|%s|%s|%d", r.Host, r.Ports, r.Path, r.Service, r.Port)
}
