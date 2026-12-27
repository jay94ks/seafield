// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"maps"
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
// Task the plan made at Begin stays, with the replacement waves Begin gave it
// (FeatureTagHoldPlan).

// FeatureTagReplan is the PlanningContext feature of a begin-app entry that
// replans on moved tags (0.1.0 baseline: every begin-app entry).
const FeatureTagReplan = "tag-replan"

// FeatureTagHoldPlan is the PlanningContext feature of a resolve-images entry
// that uses buildinfo.AppTagHoldPlanV1: a held deploy without a moved Task
// goes on with Begin's plan including its replacement waves. A held deploy
// without them writes a changed Task over its running generation, which
// validation refuses.
const FeatureTagHoldPlan = "app-tag-hold-plan"

// FeatureFailedBase is the PlanningContext feature of a begin-app or
// resolve-images entry that uses buildinfo.AppFailedBaseV1: a deploy after a
// failed one replaces a Task the failed one never applied, by its claim.
// Without it the rollout's record is refused.
const FeatureFailedBase = "app-failed-base"

// FeatureSurgeNeeds is the PlanningContext feature of a begin-app entry that
// uses buildinfo.AppSurgeNeedsV1: a surge wave also runs the new steps its
// Tasks depend on.
const FeatureSurgeNeeds = "app-surge-needs"

// FeatureSurgeNewListener is the PlanningContext feature of a begin-app entry
// that uses buildinfo.AppSurgeNewListenerV1: a surge wave does not wait for a
// listener the deploy adds and has not sent yet.
const FeatureSurgeNewListener = "app-surge-new-listener"

// FeatureHeldListenerDrain is the PlanningContext feature of a begin-app entry
// that uses buildinfo.AppHeldListenerDrainV1: a listener that waits for a later
// wave releases the originals it has drained.
const FeatureHeldListenerDrain = "app-held-gateway-report"

// FeatureSurgeIngress is the PlanningContext feature of a begin-app entry
// that may keep a changed listener's committed source during a surge.
const FeatureSurgeIngress = "app-surge-ingress"

// FeatureWaveSplit is the PlanningContext feature of a begin-app entry that
// uses buildinfo.AppWaveSplitV1: a node's Tasks that may surge do so in a wave
// of their own instead of stopping first with the others.
const FeatureWaveSplit = "app-wave-split"

// FeatureWaveSplitAdded is the PlanningContext feature of a begin-app entry
// that uses buildinfo.AppWaveSplitAddedV1: a node that gets a new Task is
// split too.
const FeatureWaveSplitAdded = "app-wave-split-added"

// FeatureIngressSharedRuntime is the PlanningContext feature of an entry that
// uses buildinfo.AppIngressSharedRuntimeV1.
const FeatureIngressSharedRuntime = "ingress-shared-runtime"

// FeatureIngressRouteSet is the PlanningContext feature of an entry that uses
// buildinfo.AppIngressRouteSetV1: routes added, removed or reordered, the
// backends the same, update the ingress in place.
const FeatureIngressRouteSet = "app-ingress-route-set"

// FeatureIngressServiceSet is the PlanningContext feature of an entry that
// uses buildinfo.AppIngressServiceSetV1: an ingress may reach other services
// than before while its native stays the same. It needs FeatureIngressRouteSet.
const FeatureIngressServiceSet = "app-ingress-service-set"

// FeatureIngressRouteRequests is the PlanningContext feature of an entry that
// uses buildinfo.AppRouteRequestsV1: a line keeps that its file wrote
// `requests`.
const FeatureIngressRouteRequests = "app-route-requests"

// FeatureIngressReplicaSet is the PlanningContext feature of an entry that
// uses buildinfo.AppIngressReplicaSetV1: an ingress may follow another set of
// Tasks of a service it keeps. It needs FeatureIngressServiceSet.
const FeatureIngressReplicaSet = "app-ingress-replica-set"

// FeatureIngressErrorRules is the PlanningContext feature of an entry that
// uses buildinfo.AppIngressErrorRulesV1: a line may write `errors`.
const FeatureIngressErrorRules = "app-error-rules"

// FeatureIngressLineClose is the PlanningContext feature of an entry that uses
// buildinfo.AppIngressLineCloseV1: an ingress that left the file is removed
// without prune.
const FeatureIngressLineClose = "app-ingress-line-close"

// FeatureIngressNone is the PlanningContext feature of an entry that uses
// buildinfo.AppMaintenanceV1: an ingress line may be `gateway: none`.
const FeatureIngressNone = "app-ingress-none"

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

// FeatureHeldReplan is the PlanningContext feature of a resolve-images entry
// that uses buildinfo.AppHeldReplanV1: the entry always takes a held deploy
// out of its hold. A plan the current state refuses is compiled again from
// the stored input; when that is refused too the deploy ends as failed and
// the execution it replaced stays the active one.
const FeatureHeldReplan = "app-held-replan"

// TagMoveReason is a moved Task's Change reason code.
const TagMoveReason = "IMAGE_TAG_MOVED"

type tagHold struct {
	// Previous is the execution the held deploy replaced; a re-plan begins
	// again from it.
	Previous *executionRecord
	Prune    bool
	// WaveSplit is the begin entry's app-wave-split, for the plan made
	// again: that one is asked for by a report, which does not carry it.
	WaveSplit bool `json:",omitempty"`
	// SurgeNeeds is the begin entry's app-surge-needs, recorded only when it
	// also names app-wave-split.
	SurgeNeeds bool `json:",omitempty"`
	// SurgeNewListener is the begin entry's app-surge-new-listener.
	SurgeNewListener bool `json:",omitempty"`
	// HeldListenerDrain is the begin entry's app-held-gateway-report.
	HeldListenerDrain bool `json:",omitempty"`
	// SurgeFollows is SurgeNeeds of an entry that also names
	// app-verifying-takeover.
	SurgeFollows bool `json:",omitempty"`
	// WaveSplitAdded is the begin entry's app-wave-split-added.
	WaveSplitAdded bool `json:",omitempty"`
	// SurgeIngress is the begin entry's app-surge-ingress, recorded only
	// when it also names app-wave-split.
	SurgeIngress bool `json:",omitempty"`
	// ImageFirst keeps the begin entry's feature for the plan made again.
	ImageFirst bool `json:",omitempty"`
	// SurgeReplan lets the plan made again surge the moved Tasks: it is
	// compiled once more with them as Replaced.
	SurgeReplan bool `json:",omitempty"`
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
	e.d.ServiceSets = a.serviceSetKeys(b)
	e.d.TagHold = &tagHold{Previous: &previous.d, Prune: prune, WaveSplit: ctx.Features[FeatureWaveSplit], SurgeNeeds: ctx.Features[FeatureWaveSplit] && ctx.Features[FeatureSurgeNeeds], SurgeNewListener: ctx.Features[FeatureSurgeNewListener], HeldListenerDrain: ctx.Features[FeatureHeldListenerDrain], SurgeReplan: ctx.Features[FeatureSurgeReplan], WaveSplitAdded: ctx.Features[FeatureWaveSplitAdded], SurgeFollows: ctx.Features[FeatureWaveSplit] && ctx.Features[FeatureSurgeNeeds] && ctx.Features[FeatureVerifyingTakeover], ImageFirst: ctx.Features[FeatureImageFirst], SurgeIngress: ctx.Features[FeatureWaveSplit] && ctx.Features[FeatureSurgeIngress]}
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
	// The plan made again keeps the rollout record's own rule.
	ctx.Features = maps.Clone(ctx.Features)
	if ctx.Features == nil {
		ctx.Features = map[string]bool{}
	}
	ctx.Features[FeatureSurgeNeeds] = e.d.Replacement != nil && e.d.Replacement.SurgeNeeds || e.d.TagHold.SurgeNeeds
	ctx.Features[FeatureSurgeNewListener] = e.d.Replacement != nil && e.d.Replacement.SurgeNewListener || e.d.TagHold.SurgeNewListener
	ctx.Features[FeatureHeldListenerDrain] = e.d.Replacement != nil && e.d.Replacement.HeldListenerDrain || e.d.TagHold.HeldListenerDrain
	ctx.Features[FeatureWaveSplit] = e.d.TagHold.WaveSplit
	ctx.Features[FeatureWaveSplitAdded] = e.d.TagHold.WaveSplitAdded
	ctx.Features[FeatureSurgeIngress] = e.d.Replacement != nil && e.d.Replacement.SurgeIngress || e.d.TagHold.SurgeIngress
	ctx.Features[FeatureImageFirst] = e.d.TagHold.ImageFirst
	// Only an entry with the feature could have replaced an unverified
	// execution, so the plan made again does too.
	if p := e.d.TagHold.Previous; p != nil && (Execution{d: *p}).unverified() {
		ctx.Features[FeatureVerifyingTakeover] = true
	}
	if e.d.Replacement != nil && e.d.Replacement.SurgeFollows || e.d.TagHold.SurgeFollows {
		ctx.Features[FeatureVerifyingTakeover] = true
	}
	ctx.Features[FeatureSurgeReplan] = e.d.TagHold.SurgeReplan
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
	held := ctx.Features[FeatureHeldReplan]
	waves := ctx.Features[FeatureTagHoldPlan] || held
	if len(tags) == 0 && !waves {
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
	base.routeSetIngress = ctx.Features[FeatureIngressRouteSet]
	base.serviceSetIngress = ctx.Features[FeatureIngressServiceSet]
	base.replicaSetIngress = ctx.Features[FeatureIngressReplicaSet]
	base.closeLines = ctx.Features[FeatureIngressLineClose]
	base.d.Revision = a.d.Revision
	// surged is the stored input compiled again with the moved Tasks replaced
	// side by side; without addresses for them there is none.
	surged, haveSurged := Blueprint{}, false
	if e.d.TagHold.SurgeReplan && len(tags) != 0 {
		wider := ctx
		wider.Replaced = map[string]bool{}
		for key := range tags {
			wider.Replaced[key] = true
		}
		if current, err := compile(b.d.Input, c, wider, nil, b.d.InputKind); err == nil && current.Replaced() {
			surged, haveSurged = b.keepOriginal(current), true
		}
	}
	begin := func(tags map[string]string) (Inventory, error) {
		if haveSurged && len(tags) != 0 {
			if n, err := base.beginWith(base.d.Revision, c, ctx, surged, e.d.Operation, e.d.Submitter, e.d.Epoch, e.d.TagHold.Prune, nil, true, tags); err == nil {
				return n, nil
			}
		}
		return base.beginWith(base.d.Revision, c, ctx, b, e.d.Operation, e.d.Submitter, e.d.Epoch, e.d.TagHold.Prune, nil, true, tags)
	}
	if held {
		if haveSurged {
			if n, err := base.beginWith(base.d.Revision, c, ctx, surged, e.d.Operation, e.d.Submitter, e.d.Epoch, e.d.TagHold.Prune, nil, true, tags); err == nil {
				return a.replanned(n, images, moves)
			}
		}
		return a.leaveHold(c, ctx, b, base, e, images, moves, tags)
	}
	if len(tags) == 0 {
		n, err := begin(nil)
		if err != nil {
			return a, nil, err
		}
		return a.replanned(n, images, nil)
	}
	n, err := begin(tags)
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
		if waves {
			if n, err = begin(nil); err != nil {
				return a, nil, err
			}
			return a.replanned(n, images, moves)
		}
		resolved.d.TagMoved = moves
		return a, &resolved, nil
	}
	return a.replanned(n, images, moves)
}

// leaveHold plans the held deploy e again from base, replacing the moved
// Tasks where it can. The plan made at Begin comes first; when the state has
// changed since (an address it chose is taken, say), the stored input is
// compiled against the current state. When nothing is accepted the deploy
// ends as failed (EndHeldDeploy).
func (a Inventory) leaveHold(c access.Catalog, ctx PlanningContext, b Blueprint, base Inventory, e Execution, images []ImageResolution, moves []TagMove, tags map[string]string) (Inventory, *Execution, error) {
	begin := func(b Blueprint, tags map[string]string) (Inventory, error) {
		return base.beginWith(base.d.Revision, c, ctx, b, e.d.Operation, e.d.Submitter, e.d.Epoch, e.d.TagHold.Prune, nil, true, tags)
	}
	current, compileErr := compile(b.d.Input, c, ctx, nil, b.d.InputKind)
	current = b.keepOriginal(current)
	var refused string
	plans := []Blueprint{b}
	if compileErr == nil && current.Digest() != b.Digest() {
		plans = append(plans, current)
	}
	sets := []map[string]string{tags}
	if len(tags) != 0 {
		sets = append(sets, nil)
	}
	for _, set := range sets {
		for _, plan := range plans {
			n, err := begin(plan, set)
			if err != nil {
				refused = refusalCode(err)
				continue
			}
			if set == nil {
				for i := range moves {
					moves[i].Refused = refused
				}
			}
			return a.replanned(n, images, moves)
		}
	}
	if compileErr != nil {
		refused = refusalCode(compileErr)
	}
	n, err := a.EndHeldDeploy(refused)
	return n, nil, err
}

func refusalCode(err error) string {
	if ie, ok := err.(*InputError); ok && ie.Code != "" {
		return ie.Code
	}
	return "TRANSITION_REQUIRED"
}

// EndHeldDeploy ends a held deploy as failed for reason: none of its steps
// has started, so the execution it replaced is the active one again and its
// containers are as they were.
func (a Inventory) EndHeldDeploy(reason string) (Inventory, error) {
	e, ok := a.Execution()
	if !ok || e.d.TagHold == nil {
		return a, ErrInputs
	}
	n, err := a.clone()
	if err != nil {
		return a, err
	}
	last := len(n.d.History) - 1
	if last < 0 || n.d.History[last].ID != e.d.TagHold.Previous.Operation {
		return a, ErrInputs
	}
	failed := summarize(e, "Closed")
	failed.Failed, failed.Reason = true, reason
	n.d.History[last] = failed
	n.d.Active = e.d.TagHold.Previous
	n.d.Revision = a.d.Revision + 1
	return n, nil
}

// replanned is n, the held deploy of a begun again, with its resolution.
func (a Inventory) replanned(n Inventory, images []ImageResolution, moves []TagMove) (Inventory, *Execution, error) {
	again, _ := n.Execution()
	again, err := again.cloneAt(again.d.Revision)
	if err != nil {
		return a, nil, err
	}
	again.d.Images = slices.Clone(images)
	again.d.TagMoved = moves
	// a's execution is the held one, with the plan the deploy began with.
	if held, ok := a.Execution(); ok && held.d.TagHold != nil && held.d.TagHold.SurgeReplan && again.Blueprint().Digest() != held.PlanID() {
		again.d.Begun = held.PlanID()
	}
	n.d.Active = &again.d
	if n.d.Revision <= a.d.Revision {
		n.d.Revision = a.d.Revision + 1
	}
	return n, nil, nil
}

// HeldPrevious is the operation of the execution a held deploy replaced.
func (e Execution) HeldPrevious() string {
	if e.d.TagHold == nil || e.d.TagHold.Previous == nil {
		return ""
	}
	return e.d.TagHold.Previous.Operation
}
