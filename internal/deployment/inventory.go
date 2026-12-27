// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"unsafe"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

type Claim struct {
	// Lost marks a listener whose node was removed by force: no one can
	// report on it any more, and it is no base for a plan.
	Lost              *Loss `json:",omitempty"`
	Removal           *RemovalProof
	RetainProof       *RetainReceipt
	Step              Step
	Command           state.Command
	Result            state.Result
	Operation         string
	Plan              [32]byte
	Native            string
	Observation       *Observation
	Retained, Removed bool
}

// NeverObservedNative stands for the native ID of a Task whose container was
// never created or observed (for example its recipe was rejected). Closure
// and address-release proofs need a non-empty ID, and both sides use this one.
const NeverObservedNative = "never-observed"

// ClosedNative is the native ID that closure proofs carry for c.
func (c Claim) ClosedNative() string {
	if c.Native == "" {
		return NeverObservedNative
	}
	return c.Native
}

type OperationSummary struct {
	Failed      bool `json:",omitempty"`
	ID, Status  string
	Plan        [32]byte
	CompletedAt uint64
	Submitter   string
	Epoch       uint64
	// Reason is the refusal code of a deploy that ended while it held for
	// its image tags (EndHeldDeploy).
	Reason string `json:",omitempty"`
}
type inventoryRecord struct {
	Schema                  uint8
	Cluster                 [32]byte
	Tenant, App, Deployment string
	Revision                uint64
	Active                  *executionRecord
	History                 []OperationSummary
	MinEpoch                map[string]uint64
	Claims                  []Claim
	Stopping                bool
	Retirement              *retirementRecord
}

// Inventory is the one app's shared ownership/operation index. It belongs in
// the same FSM transaction as its commands/results; it is not a replication
// protocol or a copy of node-local journals/data. Old operations are summarized
// only after their exact commands/results have become durable owned claims.
//
// An Inventory is an immutable value: every change works on clone() (or a
// new value) and never writes the receiver's maps or slices in place.
// control's decode memo (decodeInventoryOnce) shares one decoded Inventory
// between FSM applies, so an in-place change would make nodes' states
// diverge.
type Inventory struct {
	d inventoryRecord
	// planRunOnce is RunOnceEdges of the plan being made (never stored).
	planRunOnce bool
	// raw is the canonical encoding d was decoded from (DecodeInventory), or
	// nil. Every change works on clone(), which leaves it nil, so a set raw
	// is always Encode's output for d: Encode returns it instead of
	// marshalling the whole record again (a reduction encodes every app's
	// Inventory on each entry; lab 2026-12-09: 4% of vps1 sfcd CPU).
	raw []byte
	// sharedIngress is the ingress-shared-runtime verdict of the caller
	// (never stored): see WithIngressSharedRuntime.
	sharedIngress bool
	// routeSetIngress is the app-ingress-route-set verdict of the caller
	// (never stored): see WithIngressRouteSet.
	routeSetIngress bool
	// serviceSetIngress is the app-ingress-service-set verdict of the caller
	// (never stored): see WithIngressServiceSet.
	serviceSetIngress bool
	// replicaSetIngress is the same for app-ingress-replica-set.
	replicaSetIngress bool
	// closeLines is the app-ingress-line-close verdict of the caller (never
	// stored): see WithIngressLineClose.
	closeLines bool
	// oneShotWave is the app-one-shot-wave verdict of the caller (never
	// stored): see WithOneShotWave.
	oneShotWave bool
	// takeoverInputs is the app-takeover-inputs verdict of the caller
	// (never stored): see WithTakeoverInputs.
	takeoverInputs bool
	// bound reads the needs a Task's live binding holds (never stored): see
	// WithBoundNeeds.
	bound func(task string) (Needs, bool)
	// taken holds, while a takeover is being planned, the generations it
	// leaves behind (never stored).
	taken map[string]AbandonedGeneration
	// cancels, while such a deploy is only compared, is the operation it
	// would cancel; the changed rows name it.
	cancels string
	// verifyingTakeover is the app-verifying-takeover verdict of the caller;
	// supersedes is set while b replaces an unverified execution. Neither is
	// stored.
	verifyingTakeover, supersedes bool
	// surgeDown holds, while a down is made, that it closes a surge's two
	// generations (FeatureSurgeDown). It is not stored.
	surgeDown bool
}

// WithBoundNeeds returns a that also replaces a Task whose live binding's
// needs differ from the needs of the plan (buildinfo.AppBindingNeedsV1): a
// kept or updated-in-place Task keeps the container, and the container reads
// the old binding. A nil f turns it off.
func (a Inventory) WithBoundNeeds(f func(task string) (Needs, bool)) Inventory {
	a.bound = f
	return a
}

// WithIngressSharedRuntime returns a with the ingress-shared-runtime verdict
// on or off: a shared-listener-only ingress change is a RuntimeUpdate.
func (a Inventory) WithIngressSharedRuntime(on bool) Inventory {
	a.sharedIngress = on
	return a
}

// WithIngressRouteSet returns a with the app-ingress-route-set verdict on or
// off: an ingress whose routes were added, removed or reordered, reaching the
// same backends, is a RuntimeUpdate.
func (a Inventory) WithIngressRouteSet(on bool) Inventory {
	a.routeSetIngress = on
	return a
}

// WithIngressServiceSet returns a with the app-ingress-service-set verdict on
// or off: an ingress that reaches other services than before, the ones it
// keeps unchanged, is a RuntimeUpdate of the same native. It needs
// app-ingress-route-set.
func (a Inventory) WithIngressServiceSet(on bool) Inventory {
	a.serviceSetIngress = on
	return a
}

// WithVerifyingTakeover returns a with the app-verifying-takeover verdict on.
func (a Inventory) WithVerifyingTakeover(on bool) Inventory {
	a.verifyingTakeover = on
	return a
}

// WithIngressReplicaSet returns a with the app-ingress-replica-set verdict on.
func (a Inventory) WithIngressReplicaSet(on bool) Inventory {
	a.replicaSetIngress = on
	return a
}

// replicaSet says the replica-set verdict applies to this caller.
func (a Inventory) replicaSet() bool { return a.replicaSetIngress && a.serviceSet() }

// serviceSet says the service-set verdict applies to this caller.
func (a Inventory) serviceSet() bool { return a.serviceSetIngress && a.routeSetIngress }

// WithIngressLineClose returns a with the app-ingress-line-close verdict on or
// off: an ingress that left the file is removed with prune or without, since
// it holds no data.
func (a Inventory) WithIngressLineClose(on bool) Inventory {
	a.closeLines = on
	return a
}

// ClosingLine reports whether key is an ingress that the running deploy is
// taking down because it left the file (app-ingress-line-close): the wave
// that holds it has started to stop. Its Auto slots are not asked for any
// more, and its native goes only after the tree without them is served.
// Before that it keeps serving.
func (a Inventory) ClosingLine(key string) bool {
	e := a.d.Active
	if e == nil || e.Replacement == nil || !e.Replacement.Plan.LineClose {
		return false
	}
	r := e.Replacement
	stopping := false
	for wave, plan := range r.Plan.Waves {
		started := wave < r.Wave || wave == r.Wave && r.Phase != phaseSurging && r.Phase != phaseFetching
		stopping = stopping || started && slices.ContainsFunc(plan.Targets, func(ref ObjectRef) bool { return ref.Key == key })
	}
	if at := a.claim(key); !stopping || at < 0 || a.d.Claims[at].Step.Kind != "ingress" || a.d.Claims[at].Lost != nil {
		return false
	}
	return !slices.ContainsFunc(e.Plan.Steps, func(s Step) bool { return s.Key == key })
}

// ClosingAddresses are the tree addresses of the ingresses being closed that
// no other ingress of the app asks for.
func (a Inventory) ClosingAddresses() ([]tree.Address, error) {
	var closing []IngressDeclaration
	for _, c := range a.d.Claims {
		if c.Step.Kind != "ingress" || c.Removed || !a.ClosingLine(c.Step.Key) {
			continue
		}
		var d IngressDeclaration
		if json.Unmarshal(c.Step.Goal, &d) != nil {
			return nil, ErrInputs
		}
		closing = append(closing, d)
	}
	if len(closing) == 0 {
		return nil, nil
	}
	// Only the addresses count, so the entries' app, name and weights do not.
	wanted, err := a.IngressAutoSlots("", false)
	if err != nil {
		return nil, err
	}
	gone, err := ingressAutoSlotsOf(a.d.Tenant, a.d.App, "", closing, false)
	if err != nil {
		return nil, err
	}
	var out []tree.Address
	for _, s := range gone {
		if !slices.ContainsFunc(wanted, func(w IngressAutoSlot) bool { return w.Address.String() == s.Address.String() }) {
			out = append(out, s.Address)
		}
	}
	return out, nil
}

func NewInventory(cluster [32]byte, tenant, app, deployment string) (Inventory, error) {
	if cluster == ([32]byte{}) || !identifier(tenant) || !identifier(app) || !identifier(deployment) {
		return Inventory{}, ErrInputs
	}
	return Inventory{d: inventoryRecord{Schema: 1, Cluster: cluster, Tenant: tenant, App: app, Deployment: deployment, Revision: 1}}, nil
}
func (a Inventory) Revision() uint64 { return a.d.Revision }

// ViewKey names the records that Claims and Execution read. Every change
// clones the record (clone), so two Inventories with the same key share the
// same unchanged claims and execution, and a view made from one holds for
// the other. A different key says nothing; make the view again.
type ViewKey struct {
	active *executionRecord
	claims *Claim
	n      int
}

func (a Inventory) ViewKey() ViewKey {
	return ViewKey{a.d.Active, unsafe.SliceData(a.d.Claims), len(a.d.Claims)}
}
func (a Inventory) clone() (Inventory, error) {
	if a.d.Schema != 1 || a.d.Revision == ^uint64(0) {
		return a, ErrInputs
	}
	raw, err := json.Marshal(a.d)
	if err != nil {
		return a, err
	}
	var d inventoryRecord
	if json.Unmarshal(raw, &d) != nil {
		return a, ErrInputs
	}
	d.Revision++
	return Inventory{d: d}, nil
}
func (a Inventory) Claims() []Claim {
	raw, _ := json.Marshal(a.d.Claims)
	var out []Claim
	_ = json.Unmarshal(raw, &out)
	return out
}

// ClaimCount is len(Claims()) without the copy.
func (a Inventory) ClaimCount() int { return len(a.d.Claims) }

// ReadClaims is Claims for a caller that only reads: it returns the inventory's
// own slice (no JSON round trip per call, which idle passes paid for every
// app every few seconds). Every change clones the record before it writes
// (clone), so a slice taken here never changes under the reader, but the
// reader must not change it or anything it points to.
func (a Inventory) ReadClaims() []Claim { return a.d.Claims }

func (a Inventory) Execution() (Execution, bool) {
	if a.d.Active == nil {
		return Execution{}, false
	}
	// Execution's private record is immutable. Transitions clone before any
	// write, and public accessors copy mutable fields. Reading this view must
	// not serialize the whole plan on every policy/health query.
	return a.withLeftRoutes(Execution{d: *a.d.Active}), true
}
func (a Inventory) claim(key string) int {
	return slices.IndexFunc(a.d.Claims, func(c Claim) bool { return c.Step.Key == key })
}
func (a Inventory) scope(b Blueprint) bool {
	return a.d.Cluster == b.d.Cluster && a.d.Tenant == b.d.Tenant && a.d.App == b.d.App && a.d.Deployment == b.d.Deployment
}

type Change struct {
	Key, Action, Reason string
	Current             ObjectRef
	Retain              bool
	// Interruption, for a replaced Task, says why its service stops while
	// it is replaced (InterruptionCodes); "" when other replicas serve.
	Interruption string `json:",omitempty"`
}

// sameNetworkRefShare is sameConfig for a network-ref step whose reference
// differs from the claim's only outside the owner's own share (ownShare).
func sameNetworkRefShare(claim Claim, step Step) bool {
	var g GoalCommand
	if step.Kind != "network-ref" || json.Unmarshal([]byte(claim.Command.Value), &g) != nil || g.Kind != step.Kind || g.Node != step.Node || g.Owner != step.Owner || !bytes.Equal(goal(claim.Step.Dependencies), goal(step.Dependencies)) || !bytes.Equal(goal(claim.Step.Identity), goal(step.Identity)) || !bytes.Equal(goal(g.Activation), goal(step.Activation)) {
		return false
	}
	var old, next NetworkReference
	if json.Unmarshal(g.Config, &old) != nil || json.Unmarshal(step.Goal, &next) != nil {
		return false
	}
	return bytes.Equal(goal(old.planShare()), goal(next.planShare()))
}

func sameConfig(claim Claim, step Step) bool {
	var g GoalCommand
	return json.Unmarshal([]byte(claim.Command.Value), &g) == nil && g.Kind == step.Kind && g.Node == step.Node && g.Owner == step.Owner && bytes.Equal(g.Config, step.Goal) && bytes.Equal(goal(claim.Step.Dependencies), goal(step.Dependencies)) && bytes.Equal(goal(claim.Step.Identity), goal(step.Identity)) && bytes.Equal(goal(g.Activation), goal(step.Activation))
}

// dependentReplaced reports whether step, its own goal unchanged, is replaced
// because producer, which it depends on by dep, is replaced or (runtimeUpdate)
// updated in place. at is producer's place in step.Stable, or -1. The plan
// (changes) and the choice of fresh addresses (surgeDependents) share it.
func dependentReplaced(step, producer Step, dep Dependency, at int, runtimeUpdate, runOnce bool) bool {
	return !runtimeUpdate && !(runOnce && startOnly(dep)) || at < 0 || !stableReference(step, producer, step.Stable[at], runOnce)
}

// Changes distinguishes retained/orphaned inventory from a deletion request.
// A source fetch/parser error supplies no Blueprint and must never call this
// method with a synthetic empty application.
func (a Inventory) Changes(b Blueprint, prune bool) ([]Change, error) {
	return a.changes(b, prune, nil)
}

// changes is Changes where the Tasks in moved (key → its IMAGE_TAG_MOVED
// reason) are replaced although their config is kept: the deploy resolved
// their tag to another digest than the one their container runs
// (tag_replan.go).
func (a Inventory) changes(b Blueprint, prune bool, moved map[string]string) ([]Change, error) {
	if !a.scope(b) {
		return nil, ErrInputs
	}
	next := map[string]Step{}
	attached := map[string]taskNetworkChanges{}
	var out []Change
	for _, s := range b.d.Steps {
		next[s.Key] = s
		change := Change{Key: s.Key, Action: "Create", Retain: s.Retain}
		if i := a.claim(s.Key); i >= 0 {
			old := a.d.Claims[i]
			change.Current = ObjectRef{s.Key, old.Result.Revision, old.Result.Generation}
			if !old.Removed {
				if old.Lost != nil {
					// Nothing can update or keep a listener whose node
					// left: it is retired and made again.
					change.Action, change.Reason = "Replace", "the gateway of this listener was removed"
				} else if reason, ok := moved[s.Key]; ok && sameConfig(old, s) {
					change.Action, change.Reason = "Replace", reason
				} else if sameConfig(old, s) {
					change.Action = "Keep"
				} else if b.d.RefOwnShare && sameNetworkRefShare(old, s) {
					// Another member joined or left the network: the part of
					// the reference that is this owner's is unchanged.
					change.Action = "Keep"
				} else {
					change.Action = "Replace"
					change.Reason = "original native closure and new generation required"
					if old.Step.Node == s.Node && old.Step.Owner == s.Owner {
						if IngressRuntimeUpdateSet(old, s, a.sharedIngress, a.routeSetIngress, a.serviceSet(), a.replicaSet()) {
							change.Action = "RuntimeUpdate"
							change.Reason = "same listener (or only shared gateway listeners) and original ingress native identity"
						} else if a.routeSetIngress && s.Kind == "ingress" {
							// Say what keeps the ingress from updating in place.
							change.Reason = "original native closure and new generation required: " + strings.Join(IngressUpdateDiffsSet(old, s, a.sharedIngress, true, a.serviceSet(), a.replicaSet()), "; ") + " differ"
							if text := ServiceChangeText(old, s); a.serviceSet() && text != "" {
								change.Reason += " (this deploy: " + text + ")"
							}
							if a.verifyingTakeover && healthPathOnly(old, s) {
								// Alone, so that a refusal's length limit
								// does not cut it off.
								change.Reason = healthChangeHint
							}
						}
						if TaskAliasRuntimeUpdate(old, s) {
							change.Action = "RuntimeUpdate"
							change.Reason = "only network aliases changed: same container, managed DNS names follow"
						}
						if TaskSettingsRuntimeUpdate(old, s) {
							change.Action = "RuntimeUpdate"
							change.Reason = "only resource limits, stop grace period, readiness or labels changed: applied to the running container"
						}
						if TaskSecretSocketRuntimeUpdate(old, s) {
							change.Action = "RuntimeUpdate"
							change.Reason = "only sfev.sock secret revisions changed: grant renewed on the running container"
						}
						if c, ok := taskNetworkChange(old, s); ok {
							change.Action = "RuntimeUpdate"
							change.Reason = "only networks attached: same container, engine network connect"
							if c.detaches {
								change.Reason = "only networks attached or detached: same container, engine network connect/disconnect"
							}
							attached[s.Key] = c
						}
						switch s.Kind {
						case "dns", "namespace", "delivery", "volume":
							change.Action = "RuntimeUpdate"
							change.Reason = "same owner and current module policy required"
						}
					}
					if s.Kind == "volume" && (old.Step.Node != s.Node || old.Step.Owner != s.Owner) {
						change.Action = "MoveRequired"
						change.Reason = "D2 writer/fence/owner CAS required"
					}
				}
			}
		}
		out = append(out, change)
	}
	// A Task whose goal is kept still runs on the binding it was reserved
	// with: when the plan's needs differ (a trust or registry-source change
	// moved them), only a new generation reads the new ones.
	if a.bound != nil {
		for i := range out {
			step := next[out[i].Key]
			if step.Kind != "task" || out[i].Action != "Keep" && out[i].Action != "RuntimeUpdate" {
				continue
			}
			held, ok := a.bound(step.Key)
			if !ok {
				continue
			}
			service, err := ResourceIDFromKey("task", b.d.Tenant, b.d.App, step.Key)
			if err != nil {
				continue
			}
			planned, err := b.inputMetadata(service, held.Use.RequesterKey)
			if err != nil {
				continue
			}
			planned.Use, planned.Consumer, planned.Generation = held.Use, held.Consumer, held.Generation
			if !SameRenewedNeeds(planned, held) {
				out[i].Action, out[i].Reason = "Replace", bindingNeedsChanged
			}
		}
	}
	// A consumer's config alone is insufficient: its exact producer position
	// and any planned producer replacement/update affect its native binding.
	for changed := true; changed; {
		changed = false
		for i := range out {
			if out[i].Action != "Keep" && !(out[i].Action == "RuntimeUpdate" && (next[out[i].Key].Kind == "ingress" || next[out[i].Key].Kind == "task")) {
				continue
			}
			step := next[out[i].Key]
			old := a.d.Claims[a.claim(step.Key)]
			var g GoalCommand
			_ = json.Unmarshal([]byte(old.Command.Value), &g)
			stale := false
			for _, ref := range g.Dependencies {
				// The steps of a network detached in place are no longer
				// this Task's; the engine disconnects it from them.
				if out[i].Action == "RuntimeUpdate" && attached[step.Key].step(ref.Key) {
					continue
				}
				if producer, ok := next[ref.Key]; !ok || producer.Base != ref || !producer.BasePresent {
					if !ok || !stableReference(step, producer, ref, b.d.RunOnceEdges) {
						stale = true
					}
				}
			}
			for _, dep := range append(slices.Clone(step.Dependencies), step.Activation...) {
				// The steps of a network attached in place are new for this
				// Task; the engine connects it to them.
				if ingressIdentity(step, dep.Key) || out[i].Action == "RuntimeUpdate" && attached[step.Key].step(dep.Key) {
					continue
				}
				for _, action := range out {
					if action.Key == dep.Key && action.Action != "Keep" {
						producer := next[dep.Key]
						at := slices.IndexFunc(step.Stable, func(ref ObjectRef) bool { return ref.Key == dep.Key })
						if dependentReplaced(step, producer, dep, at, action.Action == "RuntimeUpdate", b.d.RunOnceEdges) {
							stale = true
						}
					}
				}
			}
			if stale {
				out[i].Action, out[i].Reason = "Replace", "dependency generation or desired binding changed"
				changed = true
			}
		}
	}
	for i := range out {
		if _, ok := a.taken[out[i].Key]; ok && (out[i].Action == "Keep" || out[i].Action == "RuntimeUpdate") {
			out[i].Action, out[i].Reason = "Replace", "the taken over deploy left a newer generation"
		}
		if a.cancels != "" && out[i].Action != "Keep" {
			// In the reason, which every sfcli of the release prints.
			out[i].Reason = "cancels the unfinished deploy " + a.cancels + " and takes over: " + out[i].Reason
		}
	}
	left := a.leftReplicas(b)
	for _, old := range a.d.Claims {
		if old.Removed {
			continue
		}
		if _, ok := next[old.Step.Key]; ok {
			continue
		}
		action := "KeepOrphan"
		// A lost listener has nothing left to keep.
		if prune || left[old.Step.Key] || old.Lost != nil || a.closeLines && old.Step.Kind == "ingress" {
			action = "Remove"
		}
		if old.Step.Retain {
			action = "Retain"
		}
		out = append(out, Change{Key: old.Step.Key, Action: action, Current: ObjectRef{old.Step.Key, old.Result.Revision, old.Result.Generation}, Retain: old.Step.Retain})
	}
	annotateInterruptions(b.d.Steps, b.d.Input, out)
	slices.SortFunc(out, func(x, y Change) int { return strings.Compare(x.Key, y.Key) })
	return out, nil
}

func (a Inventory) Begin(expected uint64, c access.Catalog, ctx PlanningContext, b Blueprint, id, submitter string, epoch uint64, prune bool) (Inventory, error) {
	return a.begin(expected, c, ctx, b, id, submitter, epoch, prune, nil, false)
}

// BeginDeploy is Begin for an explicit user deploy (begin-app). It also
// replaces an edited Task kept alone on its node (DeployReplacementPlan).
func (a Inventory) BeginDeploy(expected uint64, c access.Catalog, ctx PlanningContext, b Blueprint, id, submitter string, epoch uint64, prune bool) (Inventory, error) {
	n, err := a.begin(expected, c, ctx, b, id, submitter, epoch, prune, nil, true)
	if err != nil || n.d.Revision == a.d.Revision || !ctx.Features[FeatureTagReplan] {
		return n, err
	}
	return a.holdForTags(n, c, ctx, b, id, submitter, epoch, prune)
}

func (a Inventory) begin(expected uint64, c access.Catalog, ctx PlanningContext, b Blueprint, id, submitter string, epoch uint64, prune bool, moved []volumes.Binding, edits bool) (Inventory, error) {
	return a.beginWith(expected, c, ctx, b, id, submitter, epoch, prune, moved, edits, nil)
}

func (a Inventory) beginWith(expected uint64, c access.Catalog, ctx PlanningContext, b Blueprint, id, submitter string, epoch uint64, prune bool, moved []volumes.Binding, edits bool, tags map[string]string) (Inventory, error) {
	// A rollout that is stopping the containers of a wave names why it cannot
	// be taken over now.
	if old, ok := a.Execution(); ok && ctx.Features[FeatureTakeover] && expected == a.d.Revision && a.d.Retirement != nil && a.d.Retirement.KeepExecution && old.d.Operation != id {
		if err := a.takeover(old, b); err != nil {
			return a, err
		}
	}
	if expected != a.d.Revision || !a.scope(b) || a.d.Stopping || a.d.Retirement != nil || len(a.d.History) >= 127 || epoch < a.d.MinEpoch[submitter] {
		return a, ErrInputs
	}
	if ctx.Features[FeatureObservationFacts] && a.OpenOldForm() {
		// Never mix the two observation forms in one app: the run begun
		// before the activation is brought down first.
		return a, inputError("OBSERVATION_FORM_OLD", a.d.App)
	}
	a.verifyingTakeover = a.verifyingTakeover || ctx.Features[FeatureVerifyingTakeover]
	if slices.ContainsFunc(a.d.History, func(o OperationSummary) bool { return o.ID == id }) {
		return a, ErrInputs
	}

	a.takeoverInputs = ctx.Features[FeatureTakeoverInputs]
	if old, ok := a.Execution(); ok {
		if old.d.Operation == id {
			if old.PlanID() == b.Digest() && old.d.Submitter == submitter && old.d.Epoch == epoch {
				return a, nil
			}
			return a, ErrInputs
		}
		unfinished := old.Status() != "Succeeded" && old.Status() != "Closed" && !old.replaceable()
		switch {
		case ctx.Features[FeatureVerifyingTakeover] && unfinished && old.unverified():
			if err := a.supersede(old, b); err != nil {
				return a, err
			}
			a.supersedes = true
		case ctx.Features[FeatureTakeover] && unfinished:
			if err := a.takeover(old, b); err != nil {
				return a, err
			}
			n, err := a.takingOver(old)
			if err != nil {
				return a, err
			}
			a = n
		case len(old.AbandonedOpen()) != 0:
			return a, inputError("ABANDONED_STILL_CLOSING", old.d.Stages[old.index(old.AbandonedOpen()[0])].Abandoned.Step.Node)
		case unfinished:
			return a, inputError("ORIGINAL_OPERATION_PENDING", old.d.Operation)
		}
	}
	changes, err := a.changes(b, prune, tags)
	if err != nil {
		return a, err
	}
	if moved == nil {
		for _, change := range changes {
			if change.Action == "MoveRequired" {
				return a, inputError("TRANSITION_REQUIRED", change.Key)
			}
		}
		plan, err := a.replacementPlanWith(b, prune, edits, ctx.Features[FeatureTaskSurge], splitRule{ctx.Features[FeatureWaveSplit], ctx.Features[FeatureWaveSplitAdded], ctx.Features[FeatureSurgeNeeds], ctx.Features[FeatureSurgeNeeds] && ctx.Features[FeatureVerifyingTakeover]}, tags)
		if err != nil {
			return a, err
		}
		if plan != nil {
			return a.beginReplacement(c, ctx, b, id, submitter, epoch, *plan)
		}
	}
	for _, change := range changes {
		if change.Action == "MoveRequired" && moved != nil {
			old := a.d.Claims[a.claim(change.Key)]
			for _, step := range b.Steps() {
				accepted := false
				for _, binding := range moved {
					accepted = accepted || a.retainedVolumeHandoff(old, step, ctx.Volumes, binding)
				}
				if step.Key == change.Key && accepted {
					change.Action = "RuntimeUpdate"
					break
				}
			}
		}
		if change.Action == "Replace" || change.Action == "Remove" || change.Action == "MoveRequired" {
			if a.routeSetIngress && change.Action == "Replace" && strings.HasPrefix(change.Key, "ingress/") {
				// An ingress that needs a new generation with no Task changing:
				// the refusal names what differs.
				return a, inputError("TRANSITION_REQUIRED", change.Key+" ("+change.Reason+")")
			}
			return a, inputError("TRANSITION_REQUIRED", change.Key)
		}
	}
	e, err := NewExecution(b, c, ctx, id, submitter, epoch)
	if err != nil {
		return a, err
	}
	e.d.ServiceSets = a.serviceSetKeys(b)
	n, err := a.clone()
	if err != nil {
		return a, err
	}
	if n.d.Active != nil {
		old := Execution{d: *n.d.Active}
		n.d.History = append(n.d.History, summarize(old, replacedStatus(old)))
	}
	n.d.Active = &e.d
	return n, nil
}

func summarize(e Execution, status string) OperationSummary {
	return OperationSummary{ID: e.d.Operation, Status: status, Plan: e.PlanID(), CompletedAt: e.d.CompletedAt, Submitter: e.d.Submitter, Epoch: e.d.Epoch, Failed: e.failed()}
}

// OperationExpired uses only this inventory's consumed committed ledger floor.
// It proves an old request window expired, never native non-execution.
func (a Inventory) OperationExpired(submitter string, epoch uint64) bool {
	return epoch != 0 && a.d.MinEpoch[submitter] > epoch
}

// RotateWindow compacts only settled history after the existing A1 ledger has
// durably moved every original submitter to a newer epoch. Claims, native IDs,
// pins and closure proofs survive. It never invents a new epoch or rotates an
// unsettled operation merely to create space for another request.
func (a Inventory) RotateWindow(expected uint64, c access.Catalog, actor string, shared state.State) (Inventory, error) {
	if expected != a.d.Revision || a.d.Stopping || a.d.Retirement != nil || c.AuthorizeCleanup(actor, a.d.Tenant, access.Deploy) != nil {
		return a, ErrInputs
	}
	summaries := slices.Clone(a.d.History)
	if e, ok := a.Execution(); ok {
		if e.Status() != "Succeeded" && e.Status() != "Closed" {
			return a, inputError("ORIGINAL_OPERATION_PENDING", e.d.Operation)
		}
		summaries = append(summaries, summarize(e, e.Status()))
	}
	if len(summaries) == 0 {
		return a, nil
	}
	n, err := a.clone()
	if err != nil {
		return a, err
	}
	if n.d.MinEpoch == nil {
		n.d.MinEpoch = map[string]uint64{}
	}
	for _, summary := range summaries {
		epoch, ok := shared.LedgerEpoch(summary.Submitter)
		if !ok || epoch <= summary.Epoch {
			return a, inputError("COMMITTED_EPOCH_REQUIRED", summary.Submitter)
		}
		if n.d.MinEpoch[summary.Submitter] < epoch {
			n.d.MinEpoch[summary.Submitter] = epoch
		}
	}
	n.d.History, n.d.Active = nil, nil
	return n, nil
}

// sameOrExpired reports whether next is prior, or prior newly marked Expired.
func sameOrExpired(prior, next Observation) bool {
	if bytes.Equal(goal(prior), goal(next)) {
		return true
	}
	if prior.Expired || !next.Expired {
		return false
	}
	next.Expired = false
	return bytes.Equal(goal(prior), goal(next))
}

func progress(old, next Execution) bool {
	if !bytes.Equal(goal(old.d.Replacement), goal(next.d.Replacement)) {
		return false
	}
	if next.d.Revision < old.d.Revision || next.d.Operation != old.d.Operation || next.d.Submitter != old.d.Submitter || next.d.Epoch != old.d.Epoch || (Blueprint{next.d.Plan}).Digest() != (Blueprint{old.d.Plan}).Digest() || next.d.Begun != old.d.Begun || old.d.Stopping && !next.d.Stopping || old.d.Closed && !next.d.Closed || old.d.CompletedAt != 0 && (old.d.CompletedAt != next.d.CompletedAt || !bytes.Equal(goal(old.d.CompletionWitness), goal(next.d.CompletionWitness))) {
		return false
	}
	for i, prior := range old.d.Stages {
		s := next.d.Stages[i]
		if !bytes.Equal(goal(prior.Previous), goal(s.Previous)) || !bytes.Equal(goal(prior.Abandoned), goal(s.Abandoned)) || s.Command == nil && !bytes.Equal(goal(prior.Kept), goal(s.Kept)) && !(next.d.Stopping && s.Kept == nil) {
			return false
		}
		if prior.Command != nil && (s.Command == nil || *s.Command != *prior.Command) || prior.Result != nil && (s.Result == nil || *s.Result != *prior.Result) {
			return false
		}
		if prior.Replay != nil && (s.Replay == nil || s.Replay.Request == prior.Replay.Request && prior.Replay.Dispatched && !s.Replay.Dispatched || s.Replay.Request != prior.Replay.Request && !prior.Replay.Dispatched) {
			return false
		}
		// Only the dispatch of a new replay grant moves Unknown back to Dispatched.
		replayed := prior.Replay != nil && !prior.Replay.Dispatched && s.Replay != nil && s.Replay.Dispatched && s.Replay.Request == prior.Replay.Request
		if prior.Journal.Pending != nil && prior.Journal.Pending.Phase >= reconcile.Dispatched && s.Journal.Pending != nil && s.Journal.Pending.Phase < prior.Journal.Pending.Phase && !replayed {
			return false
		}
		// Preparing a held target drops the original's fact (Prepare): the
		// target's own observations start over.
		// So does stopping a deploy that keeps a listener.
		if prior.source() != nil && s.Observation == nil && (s.Command != nil || prior.Kept != nil && next.d.Stopping) {
			continue
		}
		if prior.Observation != nil && (s.Observation == nil || s.Observation.Sequence < prior.Observation.Sequence || s.Observation.Sequence == prior.Observation.Sequence && !sameOrExpired(*prior.Observation, *s.Observation)) {
			return false
		}
		if prior.Observation != nil && !s.Observation.Released && (!validInstanceTransition(*prior.Observation, *s.Observation) || !validExitTransition(*prior.Observation, *s.Observation)) {
			return false
		}
	}
	return true
}

// Advance consumes legitimate progress of the original execution. New commit
// results must be present in the authoritative A1 ledger (or an exact current
// object for a no-op). A missed/rotated lookup is not non-execution. Previously
// captured results need not be looked up again after their ledger window ends.
func (a Inventory) Advance(expected uint64, next Execution, shared state.State) (Inventory, error) {
	return a.advance(expected, next, shared, nil)
}

func (a Inventory) AdvanceWithVolumes(expected uint64, next Execution, shared state.State, current map[string]volumes.State) (Inventory, error) {
	return a.advance(expected, next, shared, current)
}

func (a Inventory) advance(expected uint64, next Execution, shared state.State, current map[string]volumes.State) (Inventory, error) {
	old, ok := a.Execution()
	switch {
	case !ok:
		return a, inputError("ADVANCE_NO_EXECUTION", "advance")
	case expected != a.d.Revision:
		return a, inputError("ADVANCE_REVISION", "advance")
	case next.validate() != nil:
		return a, inputError("ADVANCE_INVALID_EXECUTION", "advance")
	case !progress(old, next):
		return a, inputError("ADVANCE_NOT_PROGRESS", "advance")
	}
	if next.d.Revision == old.d.Revision {
		if bytes.Equal(goal(next.d), goal(old.d)) {
			return a, nil
		}
		return a, inputError("ADVANCE_GOAL_CHANGED", "advance")
	}
	n, err := a.clone()
	if err != nil {
		return a, err
	}
	for i, s := range next.d.Stages {
		if s.Result == nil {
			continue
		}
		if old.d.Stages[i].Result == nil {
			if s.Noop {
				o := shared.Object(s.Key)
				if !o.Present || o.Value != s.Command.Value || o.Revision != s.Result.Revision || o.Generation != s.Result.Generation {
					return a, inputError("ADVANCE_NOOP_RESULT", "advance")
				}
			} else {
				r, found := shared.LookupResult(*s.Command)
				if !found || r != *s.Result {
					return a, inputError("ADVANCE_RESULT_NOT_FOUND", "advance")
				}
			}
		}
		if s.Result.Code != state.Applied {
			continue
		}
		step := next.d.Plan.Steps[i]
		claim := Claim{Step: step, Command: *s.Command, Result: *s.Result, Operation: next.d.Operation, Plan: next.PlanID(), Observation: s.Observation}
		j := n.claim(s.Key)
		if j >= 0 {
			prior := n.d.Claims[j]
			if s.Noop && !prior.Removed && !prior.Retained {
				// No native mutation occurred. Keep the actual effect's original
				// command/receipt and binding provenance; the current Execution
				// separately owns its new logical step and fresh observations.
				if prior.Result != *s.Result || prior.Command.Value != s.Command.Value || prior.Step.Owner != step.Owner || prior.Step.Node != step.Node {
					return a, inputError("ORIGINAL_NOOP_SOURCE_CHANGED", s.Key)
				}
				continue
			}
			if at := a.target(s.Key); s.Noop && at >= 0 && a.d.Retirement.Targets[at].Original.Command == prior.Command && prior.Result == *s.Result {
				// The running retirement removed or retained this same original
				// effect. A later report of the Noop stage changes nothing: the
				// claim keeps the command its retirement target recorded.
				continue
			}
			rebound := false
			if prior.Step.Kind == "volume" && (prior.Step.Owner != step.Owner || prior.Step.Node != step.Node) {
				volume := current[a.d.Tenant+"/"+a.d.App+"/"+step.Key[strings.LastIndexByte(step.Key, '/')+1:]]
				for _, move := range volume.Moves() {
					rebound = rebound || a.retainedVolumeHandoff(prior, step, current, move.Binding)
				}
			}
			if claim.Result.Generation < prior.Result.Generation || claim.Result.Generation == prior.Result.Generation && claim.Result.Revision < prior.Result.Revision {
				return a, inputError("ADVANCE_GENERATION_REGRESSED", "advance")
			}
			if claim.Result.Generation != prior.Result.Generation && !prior.Removed && next.surgeTask(i) {
				// Surge: the original keeps its claim (and its stop set)
				// until the wave stops it; the new generation is claimed then.
				continue
			}
			if claim.Result.Generation != prior.Result.Generation && !prior.Removed {
				return a, inputError("ORIGINAL_GENERATION_NOT_RELEASED", s.Key)
			}
			if !prior.Removed && !rebound && (prior.Step.Node != step.Node || prior.Step.Owner != step.Owner) {
				return a, inputError("ORIGINAL_OWNER_NOT_RELEASED", s.Key)
			}
			if claim.Result.Generation == prior.Result.Generation && !rebound {
				claim.Lost = prior.Lost
				claim.Native = prior.Native
				claim.Removed = prior.Removed
				claim.Removal = prior.Removal
				if claim.Command == prior.Command {
					claim.Retained, claim.RetainProof = prior.Retained, prior.RetainProof
				}
			}
		}
		if s.Lost != nil {
			claim.Lost = s.Lost
		}
		if s.Observation != nil {
			if claim.Native != "" && claim.Native != s.Observation.Native {
				return a, inputError("NATIVE_IDENTITY_CHANGED", s.Key)
			}
			claim.Native = s.Observation.Native
			claim.Retained = claim.Retained || step.Retain && s.Observation.Released && s.Observation.Retained
		}
		if j < 0 {
			if len(n.d.Claims) >= 1024 {
				return a, inputError("ADVANCE_TOO_MANY_CLAIMS", "advance")
			}
			n.d.Claims = append(n.d.Claims, claim)
		} else {
			n.d.Claims[j] = claim
		}
	}
	slices.SortFunc(n.d.Claims, func(x, y Claim) int { return strings.Compare(x.Step.Key, y.Step.Key) })
	n.d.Active = &next.d
	// Own a clone, not an alias to a caller's decoded execution slices.
	raw, _ := json.Marshal(n.d)
	_ = json.Unmarshal(raw, &n.d)
	return n.syncRetirement()
}

// RefOwnShareUsed reports whether network-ref-own-share changes this plan's
// verdict: some step is Kept that the exact byte comparison would Replace. A
// plan that does not need it records nothing, so it stays byte-identical.
func (a Inventory) RefOwnShareUsed(b Blueprint) bool {
	with, without := b, b
	with.d.RefOwnShare, without.d.RefOwnShare = true, false
	x, err1 := a.changes(with, false, nil)
	y, err2 := a.changes(without, false, nil)
	if err1 != nil || err2 != nil || len(x) != len(y) {
		return false
	}
	for i := range x {
		if x[i].Action != y[i].Action {
			return true
		}
	}
	return false
}

// bindingNeedsChanged is the reason of a Task replaced for what it needs from
// its binding.
const bindingNeedsChanged = "the binding's needs changed: the running container reads the old ones"

// SurgeReplaced is the plan b compiled once more with addresses of their own
// for the Tasks a would replace for their binding's needs although their goal
// is what runs now, so that they surge. New addresses can make another dependent stale, so it repeats
// until none is added. Without addresses for them the plan stays.
func (a Inventory) SurgeReplaced(b Blueprint, ctx PlanningContext, compile func(PlanningContext) (Blueprint, error)) (Blueprint, error) {
	for range b.d.Steps {
		changes, err := a.Changes(b, false)
		if err != nil {
			return b, err
		}
		more := map[string]bool{}
		for _, change := range changes {
			i, j := a.claim(change.Key), slices.IndexFunc(b.d.Steps, func(s Step) bool { return s.Key == change.Key })
			if change.Reason == bindingNeedsChanged && !ctx.Replaced[change.Key] && i >= 0 && j >= 0 && b.d.Steps[j].Kind == "task" && sameConfig(a.d.Claims[i], b.d.Steps[j]) {
				more[change.Key] = true
			}
		}
		if len(more) == 0 {
			break
		}
		maps.Copy(more, ctx.Replaced)
		ctx.Replaced = more
		wide, err := compile(ctx)
		if err != nil {
			return b, err
		}
		if !wide.Replaced() {
			break
		}
		b = wide
	}
	return b, nil
}
