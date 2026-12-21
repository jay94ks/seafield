// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"slices"

	"github.com/jay94ks/seafield/internal/access"
)

// Re-creating the Tasks whose tag moved (devel/design/image-tags.md, 5단계).
//
// A user's begin-app that names tags and keeps a Task whose observation
// carries the digest its container was made from (TaskFact.ImageDigest)
// holds every step until the deploy has resolved its tags (TagHold). When
// the resolution arrives (ResolveDeployImages), each kept Task whose tag now
// resolves to another digest is replaced, and the plan is made again as if
// Begin had known the resolution: nothing has run in between. Without such a
// Task the plan made at Begin stays.

// FeatureTagReplan is the PlanningContext feature of a begin-app entry that
// replans on moved tags (0.1.0 baseline: every begin-app entry).
const FeatureTagReplan = "tag-replan"

// FeatureIngressSharedRuntime is the PlanningContext feature of an entry that
// uses buildinfo.AppIngressSharedRuntimeV1.
const FeatureIngressSharedRuntime = "ingress-shared-runtime"

// FeatureIngressDomainPermit is the PlanningContext feature of an entry that
// uses buildinfo.AppIngressDomainPermitV1.
const FeatureIngressDomainPermit = "ingress-domain-permit"

// FeatureMemoryBudget is the PlanningContext feature of an entry that uses
// buildinfo.AppWorkloadMemoryBudgetV1: nodes that committed their hardware are
// planned against its RAM and swap budget.
const FeatureMemoryBudget = "workload-memory-budget"

// FeatureIngressGatewayGrant is the PlanningContext feature of an entry that
// uses buildinfo.AppIngressGatewayGrantV1: a node the app uses only as an
// ingress gateway is not an owner of the app's network, so it needs no
// network-ref step (it reaches the backends through the backend grant).
const FeatureIngressGatewayGrant = "ingress-gateway-grant"

// FeatureNetworkRefOwnShare is the PlanningContext feature of an entry that
// uses buildinfo.AppNetworkRefOwnShareV1: the plan keeps a network-ref step
// whose only difference is outside the owner's own share.
const FeatureNetworkRefOwnShare = "network-ref-own-share"

// FeatureGatewayStepNode is the PlanningContext feature of an entry that uses
// buildinfo.AppGatewayStepNodeV1: the plan records GatewayStep, so every
// reducer path judges a gateway-only step by StepNode.
const FeatureGatewayStepNode = "app-gateway-step-node"

// FeatureGatewayApproval is the PlanningContext feature of an entry that uses
// buildinfo.AppGatewayApprovalV1: the plan records GatewayApproval, so the
// pre-begin approval planning recompiles it with the plan's own verdicts.
const FeatureGatewayApproval = "app-gateway-approval"

// FeatureGatewayBackendGrant is the PlanningContext feature of an entry that
// uses buildinfo.AppGatewayBackendGrantV1: the ingress step of a gateway-only
// node is planned (and later resolved) as served through the owner's grant.
const FeatureGatewayBackendGrant = "app-gateway-backend-grant"

// FeatureReplaceAll is the PlanningContext feature of a plan the user asked to
// replace at once (AppPlanRequest.ReplaceAll) under buildinfo.AppReplaceAllV1.
const FeatureReplaceAll = "app-replace-all"

// FeatureIngressDefaults is the PlanningContext feature of an entry that uses
// buildinfo.AppIngressDefaultsV1: the ingress limits start at the raised
// defaults (RaisedIngressRuntime).
const FeatureIngressDefaults = "app-ingress-defaults"

// FeatureSurgeInputs is the PlanningContext feature of an entry that uses
// buildinfo.AppSurgeInputsV1: a surge wave also runs the inputs stage its
// plan creates for a Task of the wave.
const FeatureSurgeInputs = "app-surge-inputs"

// TagMoveReason is a moved Task's Change reason code.
const TagMoveReason = "IMAGE_TAG_MOVED"

type tagHold struct {
	// Previous is the execution the held deploy replaced; a re-plan begins
	// again from it.
	Previous *executionRecord
	Prune    bool
}

// TagMove is one Task the deploy replaced because its tag moved: From is
// the digest its container ran, To the deploy's resolution. Refused is the
// code that kept it running when the new plan was refused (for example
// ROLLING_DEPENDENCY_CONFLICT); the deploy then went on with the plan made
// at Begin.
type TagMove struct {
	Key, From, To string
	Refused       string `json:",omitempty"`
}

// TagMoves lists the Tasks the deploy found with a moved tag.
func (e Execution) TagMoves() []TagMove { return slices.Clone(e.d.TagMoved) }

// TagHeld reports whether the deploy holds every step for its tags.
func (e Execution) TagHeld() bool { return e.d.TagHold != nil && e.d.Images == nil }

// runningDigest is the digest a kept Task's container was made from, ""
// when it is not a kept Task naming a tag or its owner did not report one.
func (a Inventory) runningDigest(s Step) string {
	if _, ok := stepImage(s); !ok {
		return ""
	}
	at := a.claim(s.Key)
	if at < 0 {
		return ""
	}
	c := a.d.Claims[at]
	if c.Removed || c.Observation == nil || c.Observation.TaskFact == nil || !sameConfig(c, s) {
		return ""
	}
	return c.Observation.TaskFact.ImageDigest
}

// holdForTags turns begun (Begin's result for b) into a held deploy when b
// keeps a Task whose running digest is known. begun is only checked: the
// re-plan begins again from the current execution.
func (a Inventory) holdForTags(begun Inventory, c access.Catalog, ctx PlanningContext, b Blueprint, id, submitter string, epoch uint64, prune bool) (Inventory, error) {
	old, active := a.Execution()
	if !active || !slices.ContainsFunc(b.d.Steps, func(s Step) bool { return a.runningDigest(s) != "" }) {
		return begun, nil
	}
	previous, err := old.cloneAt(old.d.Revision)
	if err != nil {
		return a, err
	}
	e, err := NewExecution(b, c, ctx, id, submitter, epoch)
	if err != nil {
		return a, err
	}
	e.d.TagHold = &tagHold{Previous: &previous.d, Prune: prune}
	n, err := a.clone()
	if err != nil {
		return a, err
	}
	n.d.History = append(n.d.History, summarize(old, replacedStatus(old)))
	n.d.Active = &e.d
	return n, nil
}

// ResolveDeployImages resolves the active deploy's tags. Most deploys
// just take the resolution: next is the execution to advance to
// (Inventory.Advance). A held deploy (TagHold) with a moved Task is planned
// again with those Tasks replaced and comes back as replanned, next nil; c
// and ctx are the planning inputs of its submitter, as at Begin.
func (a Inventory) ResolveDeployImages(c access.Catalog, ctx PlanningContext, images []ImageResolution) (replanned Inventory, next *Execution, err error) {
	e, ok := a.Execution()
	if !ok {
		return a, nil, ErrInputs
	}
	resolved, err := e.ResolveImages(e.Revision(), images)
	if err != nil || e.d.TagHold == nil {
		return a, &resolved, err
	}
	b := Blueprint{e.d.Plan}
	tags := map[string]string{}
	var moves []TagMove
	for _, s := range b.d.Steps {
		from := a.runningDigest(s)
		ref, _ := stepImage(s)
		r, found := resolved.Image(ref)
		if from == "" || !found || r.Code != "" || r.Digest == "" || r.Digest == from {
			continue
		}
		tags[s.Key] = TagMoveReason + ": " + from + " -> " + r.Digest
		moves = append(moves, TagMove{Key: s.Key, From: from, To: r.Digest})
	}
	if len(tags) == 0 {
		return a, &resolved, nil
	}
	base, err := a.clone()
	if err != nil {
		return a, nil, err
	}
	last := len(base.d.History) - 1
	if last < 0 || base.d.History[last].ID != e.d.TagHold.Previous.Operation {
		return a, nil, ErrInputs
	}
	base.d.History = base.d.History[:last]
	base.d.Active = e.d.TagHold.Previous
	// The re-plan gives the verdict of the report that asks for it, which
	// carries the begin entry's feature (AppIngressSharedRuntimeV1).
	base.sharedIngress = ctx.Features[FeatureIngressSharedRuntime]
	base.d.Revision = a.d.Revision
	n, err := base.beginWith(base.d.Revision, c, ctx, b, e.d.Operation, e.d.Submitter, e.d.Epoch, e.d.TagHold.Prune, nil, true, tags)
	if err != nil {
		// The new plan is refused (a typed code): the deploy goes on with
		// the plan made at Begin and the moved Tasks keep running.
		code := "TRANSITION_REQUIRED"
		if ie, ok := err.(*InputError); ok && ie.Code != "" {
			code = ie.Code
		}
		for i := range moves {
			moves[i].Refused = code
		}
		resolved.d.TagMoved = moves
		return a, &resolved, nil
	}
	again, _ := n.Execution()
	again, err = again.cloneAt(again.d.Revision)
	if err != nil {
		return a, nil, err
	}
	again.d.Images = slices.Clone(images)
	again.d.TagMoved = moves
	n.d.Active = &again.d
	if n.d.Revision <= a.d.Revision {
		n.d.Revision = a.d.Revision + 1
	}
	return n, nil, nil
}
