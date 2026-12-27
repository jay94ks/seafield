// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// The one accepted Execution owns every wave. Previous is an original native
// claim, never an Applied result for the new target or a second executor.
type replacementExecution struct {
	Previous *executionRecord `json:",omitempty"` // immutable recipe/authority input, never scheduled as another rollout
	// Promoted are the taken over rollouts whose new generation an original
	// of this one is: its recipe and authority come from there, not from
	// Previous.
	Promoted []*executionRecord `json:",omitempty"`
	Plan     ReplacementPlan
	Wave     int
	Phase    string // replacement_phase.go
	// ClaimSource: Previous failed before it applied some of the steps this
	// rollout replaces. Those keep running what an earlier deploy applied,
	// and their claim (StageRecord.Previous) is the record of it.
	ClaimSource bool `json:",omitempty"`
	// SurgeNeeds: a surge wave also runs the steps this rollout adds that
	// its Tasks depend on (app-surge-needs).
	SurgeNeeds bool `json:",omitempty"`
	// SurgeNewListener: a surge wave does not wait for a listener this
	// rollout adds and has not sent; it is sent once the originals stopped.
	SurgeNewListener bool `json:",omitempty"`
	// HeldListenerDrain: a listener this rollout replaces in a later wave
	// releases the originals it has drained.
	HeldListenerDrain bool `json:",omitempty"`
	// SurgeFollows: those steps include the new Tasks a listener of the
	// wave also serves, since the wave waits for that listener
	// (app-verifying-takeover).
	SurgeFollows bool `json:",omitempty"`
	// SurgeIngress: a changed listener keeps its committed source
	// (StageRecord.Kept) until its step is prepared.
	SurgeIngress bool `json:",omitempty"`
	// ImageFirst: a wave that stops containers first waits in "fetching"
	// until its servers have the new images (app-image-first).
	ImageFirst bool `json:",omitempty"`
}

// claimed reports whether an original's claim stands for it alone: the
// failed deploy before this one never applied its step.
func (r *replacementExecution) claimed(old Execution, key string) bool {
	if !r.ClaimSource || !old.settledFailure() {
		return false
	}
	at := old.index(key)
	return at < 0 || old.d.Stages[at].Result == nil || old.d.Stages[at].Result.Code != state.Applied
}

type ReplacementProgress struct {
	Wave, Waves int
	Node, Phase string
}

func (e Execution) Replacement() (ReplacementProgress, bool) {
	r := e.d.Replacement
	if r == nil {
		return ReplacementProgress{}, false
	}
	return ReplacementProgress{Wave: r.Wave + 1, Waves: len(r.Plan.Waves), Node: r.Plan.Waves[r.Wave].Node, Phase: r.Phase}, true
}

// CloseWaiting names what a deploy that closes removed ingresses still
// waits for before it may stop them: the ingresses it creates or changes
// that are not healthy.
// Empty outside that wait.
func (e Execution) CloseWaiting(now uint64) []string {
	r := e.d.Replacement
	if !r.closeWave() || !r.is(phaseSurging) {
		return nil
	}
	var out []string
	for i, step := range e.d.Plan.Steps {
		// An unchanged ingress (Noop) is not this deploy's to wait for: one
		// that is unhealthy on its own must not keep a removed path open.
		if step.Kind != "ingress" || e.d.Stages[i].Noop || e.satisfies(i, Healthy, now) {
			continue
		}
		why := "it has not reported healthy"
		if o := e.d.Stages[i].Observation; o != nil && o.Failure != "" {
			why = failureText(o.Failure)
		} else if e.d.Stages[i].Result == nil {
			why = "it is not applied yet"
		}
		out = append(out, step.Key+" on "+step.Node+": "+why)
	}
	return out
}

func (e Execution) replacementRetirementID() string {
	if e.d.Replacement == nil {
		return ""
	}
	return e.replacementRetirementIDAt(e.d.Replacement.Wave)
}

func (e Execution) replacementRetirementIDAt(wave int) string {
	raw := goal(struct {
		Cluster                           [32]byte
		Tenant, App, Operation, Submitter string
		Epoch                             uint64
		Wave                              int
	}{e.d.Plan.Cluster, e.d.Plan.Tenant, e.d.Plan.App, e.d.Operation, e.d.Submitter, e.d.Epoch, wave})
	digest := sha256.Sum256(append([]byte("sfc-replacement-retire-1\x00"), raw...))
	return "roll-" + hex.EncodeToString(digest[:24])
}

func (e Execution) ReplacementAllows(key string) bool {
	i := e.index(key)
	return i >= 0 && e.replacementAllows(i)
}

// baseFollows reports whether a stage's base is what its command renews: the
// original itself, or the newer generation a taken over rollout left.
func baseFollows(base ObjectRef, original Claim, left *AbandonedGeneration) bool {
	want := original.Result
	if left != nil {
		if left.Result.Generation == original.Result.Generation {
			return false
		}
		// An older abandoned generation: the original is the newer one,
		// which the object holds.
		if left.Result.Generation > want.Generation {
			want = left.Result
		}
	}
	return base.Revision == want.Revision && base.Generation == want.Generation
}

func (e Execution) validReplacement() bool {
	r := e.d.Replacement
	if r != nil && (!r.Plan.Valid(e.d.Plan.Tenant, e.d.Plan.App) || r.Plan.BlockedCode != "" || !r.validPhase()) {
		return false
	}
	if r != nil && r.Previous != nil {
		old := Execution{d: *r.Previous}
		previous, target := old.Scope(), e.Scope()
		if old.d.Replacement != nil && old.d.Replacement.Previous != nil || old.d.CompletedAt == 0 && !old.replaceable() && !old.unverified() || old.d.Paused || old.d.Stopping || old.d.Closed || old.d.Operation == e.d.Operation || previous.Cluster != target.Cluster || previous.Tenant != target.Tenant || previous.App != target.App || previous.Deployment != target.Deployment || old.validate() != nil {
			return false
		}
	} else if r != nil && !r.is(phaseComplete) && !e.closePending() {
		return false
	}
	validator := Inventory{d: inventoryRecord{Schema: 1, Cluster: e.d.Plan.Cluster, Tenant: e.d.Plan.Tenant, App: e.d.Plan.App, Deployment: e.d.Plan.Deployment}}
	for index, stage := range e.d.Stages {
		previous := stage.Previous
		if kept := stage.Kept; kept != nil {
			step := e.d.Plan.Steps[index]
			if r == nil || !r.SurgeIngress || previous != nil || stage.Command != nil || step.Kind != "ingress" || !step.BasePresent || !validator.validClaim(*kept) || kept.Removed || kept.Retained || kept.Step.Key != stage.Key || !baseFollows(step.Base, *kept, nil) {
				return false
			}
		}
		if previous == nil {
			continue
		}
		step := e.d.Plan.Steps[index]
		if r == nil || !validator.validClaim(*previous) || previous.Step.Retain || previous.Retained || previous.Step.Key != stage.Key || !step.BasePresent || !baseFollows(step.Base, *previous, stage.Abandoned) {
			return false
		}
		if !previous.Removed && !(r.Previous != nil && r.claimed(Execution{d: *r.Previous}, stage.Key)) {
			old, ok := e.originalExecution(stage.Key)
			if !ok {
				return false
			}
			at := old.index(stage.Key)
			actual := old.d.Stages[at]
			original := old.d.Plan.Steps[at]
			if actual.Command == nil || actual.Result == nil || actual.Result.Code != state.Applied || actual.Command.Value != previous.Command.Value || actual.Result.Revision != previous.Result.Revision || actual.Result.Generation != previous.Result.Generation || original.Kind != previous.Step.Kind || original.Node != previous.Step.Node || original.Owner != previous.Step.Owner || !bytes.Equal(original.Goal, previous.Step.Goal) {
				return false
			}
		}
		found := -1
		for wave, plan := range r.Plan.Waves {
			for _, ref := range plan.Targets {
				if ref.Key == stage.Key && ref.Revision == previous.Result.Revision && ref.Generation == previous.Result.Generation {
					found = wave
				}
			}
		}
		surging := found == r.Wave && r.Plan.Waves[found].Surge && r.originalsLive()
		if found < 0 || found < r.Wave && !previous.Removed || found > r.Wave && previous.Removed || !previous.Removed && stage.Command != nil && !surging || stage.Result != nil && stage.Result.Code == state.Applied && stage.Result.Generation <= previous.Result.Generation || previous.Removed && (previous.Removal == nil || previous.Removal.ID != e.replacementRetirementIDAt(found) && !(e.d.Stopping && previous.Removal.Superseded) || !previous.Removal.Superseded && (previous.Removal.Delete.Command.Actor != e.d.Submitter || previous.Removal.Delete.Command.Epoch != e.d.Epoch) || previous.Removal.Superseded && !r.Plan.Waves[found].Surge) {
			return false
		}
	}
	if r != nil {
		for wave, plan := range r.Plan.Waves {
			for _, ref := range plan.Targets {
				if index := e.index(ref.Key); index >= 0 {
					previous := e.d.Stages[index].Previous
					if previous == nil || (wave < r.Wave || wave == r.Wave && !r.originalsLive()) && !previous.Removed {
						return false
					}
				}
			}
		}
	}
	return true
}

// originalExecution is the original execution of a Task whose original
// native still runs: held, or running next to its new generation (surge).
func (e Execution) originalExecution(key string) (Execution, bool) {
	i := e.index(key)
	if i < 0 || e.d.Stages[i].Previous == nil || e.d.Stages[i].Previous.Removed || e.d.Replacement == nil || e.d.Replacement.Previous == nil {
		return Execution{}, false
	}
	old := e.originalSource(i)
	return old, old.index(key) >= 0
}

// originalSource is the execution that applied stage i's original.
func (e Execution) originalSource(i int) Execution {
	stage := e.d.Stages[i]
	// A promoted original stays one through later takeovers, whatever they
	// leave behind it, so the command is what names its source.
	for _, record := range e.d.Replacement.Promoted {
		old := Execution{d: *record}
		if at := old.index(stage.Key); at >= 0 && old.d.Stages[at].Command != nil && *old.d.Stages[at].Command == stage.Previous.Command {
			return old
		}
	}
	return Execution{d: *e.d.Replacement.Previous}
}

func (e Execution) heldExecution(key string) (Execution, bool) {
	i := e.index(key)
	if i < 0 || !e.d.Stages[i].Held() || e.d.Replacement == nil || e.d.Replacement.Previous == nil {
		return Execution{}, false
	}
	old := e.originalSource(i)
	return old, old.index(key) >= 0
}

// HeldExecution returns an owned, read-only source of the unchanged native
// recipe/activation evidence. Its old command IDs are never submitted again.
func (e Execution) HeldExecution(key string) (Execution, bool) {
	old, ok := e.heldExecution(key)
	if !ok {
		return Execution{}, false
	}
	raw, err := json.Marshal(old.d)
	if err != nil {
		return Execution{}, false
	}
	owned, err := DecodeExecution(raw)
	return owned, err == nil
}

func (a Inventory) validReplacementInventory() bool {
	e, active := a.Execution()
	if !active || e.d.Replacement == nil {
		return a.d.Retirement == nil || !a.d.Retirement.KeepExecution
	}
	r := e.d.Replacement
	if a.d.Retirement != nil && a.d.Retirement.Down && !a.d.Retirement.KeepExecution && e.d.Stopping {
		return true
	}
	if r.is(phaseRetiring) {
		retirement := a.d.Retirement
		if retirement == nil || !retirement.KeepExecution || retirement.ID != e.replacementRetirementID() || len(retirement.Targets) != len(r.Plan.Waves[r.Wave].Targets) {
			return false
		}
		for _, target := range retirement.Targets {
			original := target.Original
			if !slices.Contains(r.Plan.Waves[r.Wave].Targets, ObjectRef{Key: original.Step.Key, Generation: original.Result.Generation, Revision: original.Result.Revision}) {
				return false
			}
		}
	} else if retirement := a.d.Retirement; retirement != nil {
		// A completed rollout remains its immutable source proof. A later
		// explicit partial retirement (for example log recreation) owns a new
		// closure journal; it must not be mistaken for an unfinished wave.
		if !r.is(phaseComplete) || e.d.CompletedAt == 0 || e.Status() != "Succeeded" || retirement.KeepExecution {
			return false
		}
	}
	for wave, plan := range r.Plan.Waves {
		for _, ref := range plan.Targets {
			if e.index(ref.Key) >= 0 || wave > r.Wave || wave == r.Wave && r.originalsLive() {
				continue
			}
			index := a.claim(ref.Key)
			if index < 0 || !a.d.Claims[index].Removed || a.d.Claims[index].Result.Generation != ref.Generation || a.d.Claims[index].Result.Revision != ref.Revision || a.d.Claims[index].Removal.ID != e.replacementRetirementIDAt(wave) {
				return false
			}
		}
	}
	return true
}

func (s StageRecord) Held() bool {
	return s.Previous != nil && !s.Previous.Removed && s.Command == nil
}

// source is the committed native an unsent stage still stands for: a held
// original, or a kept listener.
func (s StageRecord) source() *Claim {
	switch {
	case s.Held():
		return s.Previous
	case s.Command == nil:
		return s.Kept
	}
	return nil
}

// ListenerSource is HeldSource for a kept listener: it owns a view of the
// committed listener and authorizes no Prepare or Start of the new one.
func (s StageRecord) ListenerSource() (StageRecord, bool) {
	if s.Command != nil || s.Kept == nil {
		return StageRecord{}, false
	}
	raw, _ := json.Marshal(s.Kept)
	var kept Claim
	_ = json.Unmarshal(raw, &kept)
	return StageRecord{Key: s.Key, Command: &kept.Command, Result: &kept.Result, Observation: s.Observation}, true
}

// HeldListenerDrain says that a listener this rollout replaces in a later
// wave reports, and releases drained originals, as the committed one.
func (e Execution) HeldListenerDrain() bool {
	return e.d.Replacement != nil && e.d.Replacement.HeldListenerDrain
}

// HeldSource owns a view of the actual old native identity. It does not fill
// the pending target's Command/Result or authorize a target Prepare/Start.
func (s StageRecord) HeldSource() (StageRecord, bool) {
	if !s.Held() {
		return StageRecord{}, false
	}
	raw, _ := json.Marshal(s.Previous)
	var previous Claim
	_ = json.Unmarshal(raw, &previous)
	return StageRecord{Key: s.Key, Command: &previous.Command, Result: &previous.Result, Observation: s.Observation}, true
}

func (e Execution) observationStep(i int) Step {
	if original := e.d.Stages[i].source(); original != nil {
		return original.Step
	}
	return e.d.Plan.Steps[i]
}

func (e Execution) preparationBase(i int) (ObjectRef, bool) {
	step, stage := e.d.Plan.Steps[i], e.d.Stages[i]
	if previous := stage.Previous; previous != nil && previous.Removed && previous.Removal != nil && previous.Removal.Delete != nil && previous.Removal.Delete.Result != nil {
		return ObjectRef{Key: step.Key, Generation: previous.Result.Generation, Revision: previous.Removal.Delete.Result.Revision}, false
	}
	return step.Base, step.BasePresent
}

// PreparationBase is the exact CAS source used by Prepare and checkpoint
// validation. A positively removed original contributes its tombstone revision,
// while the frozen blueprint still describes the old, present native.
func (e Execution) PreparationBase(key string) (ObjectRef, bool, bool) {
	i := e.index(key)
	if i < 0 {
		return ObjectRef{}, false, false
	}
	base, present := e.preparationBase(i)
	return base, present, true
}

func (e Execution) replacementAllows(i int) bool {
	r := e.d.Replacement
	if r == nil {
		return true
	}
	step := e.d.Plan.Steps[i]
	if r.is(phaseSurging) && e.surgeTask(i) {
		// Behind a promoted original an older generation may still be running:
		// the new one is not sent until that is gone, so the three never run
		// together.
		if _, ok := e.older(i); ok {
			return false
		}
		// The new generation starts next to the original.
		return true
	}
	if e.d.Stages[i].Held() {
		return false
	}
	if e.surgeNeed(i) {
		return true
	}
	if r.originalsLive() && !(r.closeWave() && r.is(phaseSurging)) {
		// Publish the unchanged listener's drain acknowledgement before any
		// Task stop. Its unchanged producers also need their original results.
		// Prepare separately requires the exact existing noop value; selected
		// replacement sources remain Held and cannot enter this branch.
		return step.BasePresent
	}
	// A listener binds all replicas and can be prepared only after every
	// original Task has closed. Its single original request ID is not reused
	// for one new listener generation per wave.
	if step.Kind == "ingress" && len(step.Identity) == 0 && r.Wave < r.Plan.lastStopWave() {
		return false
	}
	// On a split node a target waits for its own wave only (the Targets check
	// below), and a new step that is no Task runs from the node's first wave: a
	// Task of that wave may need it.
	split := r.Plan.split()
	replaced := e.d.Stages[i].Previous != nil && !(split && r.Plan.targets(step.Key))
	added := !step.BasePresent && (step.Kind == "task" || !split || e.replacementFutureNode(i))
	for wave, plan := range r.Plan.Waves {
		if step.Node != "" && step.Node == plan.Node && wave > r.Wave && (replaced || added) {
			return false
		}
		for _, ref := range plan.Targets {
			if ref.Key == step.Key && wave > r.Wave {
				return false
			}
		}
	}
	return true
}

func (e Execution) replacementFutureNode(i int) bool {
	r := e.d.Replacement
	if r != nil && r.Plan.split() {
		// A target runs in its own wave; anything else of a node runs from the
		// node's first wave on.
		step := e.d.Plan.Steps[i]
		first := -1
		for wave, plan := range r.Plan.Waves {
			if plan.Close {
				continue
			}
			if slices.ContainsFunc(plan.Targets, func(ref ObjectRef) bool { return ref.Key == step.Key }) {
				return wave > r.Wave
			}
			if first < 0 && plan.Node == step.Node {
				first = wave
			}
		}
		return first > r.Wave
	}
	if r != nil {
		for wave, plan := range r.Plan.Waves {
			if wave > r.Wave && !plan.Close && plan.Node == e.d.Plan.Steps[i].Node {
				return true
			}
		}
	}
	return false
}

// keepListeners records the committed listener of every ingress step that
// this rollout changes and does not replace in a wave.
func (a Inventory) keepListeners(e *Execution) {
	for i, step := range e.d.Plan.Steps {
		at := a.claim(step.Key)
		if step.Kind != "ingress" || !step.BasePresent || at < 0 || e.d.Stages[i].Previous != nil {
			continue
		}
		kept := a.d.Claims[at]
		if kept.Removed || kept.Retained || kept.Lost != nil || kept.Step.Node != step.Node || kept.Step.Owner != step.Owner || !baseFollows(step.Base, kept, nil) || bytes.Equal(goal(kept.Step.Goal), goal(step.Goal)) && slices.Equal(kept.Step.Identity, step.Identity) {
			continue
		}
		e.d.Stages[i].Kept = &kept
	}
}

func (a Inventory) beginReplacement(c access.Catalog, ctx PlanningContext, b Blueprint, id, submitter string, epoch uint64, plan ReplacementPlan) (Inventory, error) {
	if !plan.Valid(a.d.Tenant, a.d.App) || plan.BlockedCode != "" {
		return a, inputError(plan.BlockedCode, plan.Blocker)
	}
	e, err := NewExecution(b, c, ctx, id, submitter, epoch)
	if err != nil {
		return a, err
	}
	e.d.ServiceSets = a.serviceSetKeys(b)
	old, active := a.Execution()
	// A settled Failed deploy is replaced like a finished one: what its
	// applied steps run is in the claims, and its never-started Tasks have no
	// native to hold.
	takingOver := active && a.taken != nil
	if !takingOver && (!active || (old.d.CompletedAt == 0 || old.Status() != "Succeeded") && !old.replaceable() && !(a.supersedes && old.unverified())) {
		return a, inputError("ORIGINAL_OPERATION_PENDING", "replacement")
	}
	old, err = old.cloneAt(old.d.Revision)
	if err != nil {
		return a, err
	}
	previousExecution := &old.d
	if takingOver {
		// The serving original stays the one the taken over rollout kept.
		previousExecution = old.d.Replacement.Previous
		for _, key := range slices.Sorted(maps.Keys(a.taken)) {
			if !plan.Waves[0].Surge || !slices.ContainsFunc(plan.Waves[0].Targets, func(ref ObjectRef) bool { return ref.Key == key }) {
				return a, refuseTakeover("TAKEOVER_KEY_NOT_REPLACED", key, "the new plan does not replace this container in its first step: keep the service in the file, or take the app down")
			}
		}
	} else if old.d.Replacement != nil {
		// A completed rollout has no held source. Retain its validated plan
		// and receipts, without accumulating previous rollouts recursively.
		old.d.Replacement.Previous = nil
	}
	e.d.Replacement = &replacementExecution{Plan: plan, Previous: previousExecution}
	if takingOver {
		promoted, err := a.promotedSources(old, plan)
		if err != nil {
			return a, err
		}
		e.d.Replacement.Promoted = promoted
	}
	e.d.Replacement.ImageFirst = ctx.Features[FeatureImageFirst] && slices.ContainsFunc(plan.Waves, func(w ReplacementWave) bool { return !w.Surge && !w.Close && len(w.Tasks) != 0 })
	e.d.Replacement.SurgeNeeds = ctx.Features[FeatureSurgeNeeds] && slices.ContainsFunc(plan.Waves, func(w ReplacementWave) bool { return w.Surge })
	e.d.Replacement.SurgeNewListener = ctx.Features[FeatureSurgeNewListener] && slices.ContainsFunc(plan.Waves, func(w ReplacementWave) bool { return w.Surge })
	e.d.Replacement.HeldListenerDrain = ctx.Features[FeatureHeldListenerDrain] && slices.ContainsFunc(plan.Waves, func(w ReplacementWave) bool {
		return !w.Close && slices.ContainsFunc(w.Targets, func(t ObjectRef) bool { return strings.HasPrefix(t.Key, "ingress/") })
	})
	e.d.Replacement.SurgeFollows = e.d.Replacement.SurgeNeeds && ctx.Features[FeatureVerifyingTakeover]
	// The rollout's originals are those of previousExecution: after a
	// takeover, the ones the taken over rollout was replacing.
	if base := (Execution{d: *previousExecution}); ctx.Features[FeatureFailedBase] && base.settledFailure() {
		// Marked only when a replaced step needs it: every other rollout
		// keeps the record it had.
		source := &replacementExecution{ClaimSource: true}
		for _, wave := range plan.Waves {
			for _, ref := range wave.Targets {
				if e.index(ref.Key) >= 0 && source.claimed(base, ref.Key) {
					e.d.Replacement.ClaimSource = true
				}
			}
		}
	}
	for _, wave := range plan.Waves {
		for _, ref := range wave.Targets {
			at := a.claim(ref.Key)
			if at < 0 || a.d.Claims[at].Removed || a.d.Claims[at].Result.Generation != ref.Generation || a.d.Claims[at].Result.Revision != ref.Revision {
				return a, ErrInputs
			}
			if index := e.index(ref.Key); index >= 0 {
				previous := a.d.Claims[at]
				if previous.Step.Retain {
					return a, inputError("ROLLING_RETAINED_PRODUCER", ref.Key)
				}
				e.d.Stages[index].Previous = &previous
				if left, ok := a.taken[ref.Key]; ok {
					e.d.Stages[index].Abandoned = &left
				}
			}
		}
	}
	// The mark is the rollout's own rule, which a plan made again keeps.
	e.d.Replacement.SurgeIngress = ctx.Features[FeatureSurgeIngress] && slices.ContainsFunc(plan.Waves, func(w ReplacementWave) bool { return w.Surge })
	if e.d.Replacement.SurgeIngress {
		a.keepListeners(&e)
	}
	n, err := a.clone()
	if err != nil {
		return a, err
	}
	if old, active := n.Execution(); active {
		summary := summarize(old, replacedStatus(old))
		if takingOver {
			summary.Status, summary.Failed = "Closed", true
		}
		n.d.History = append(n.d.History, summary)
	}
	n.d.Active = &e.d
	if plan.Waves[0].Surge || plan.appliesFirst(0) {
		if err = e.d.Replacement.enter(phaseSurging); err != nil {
			return a, err
		}
		return n, nil
	}
	if e.fetches() {
		if err = e.d.Replacement.enter(phaseFetching); err != nil {
			return a, err
		}
		return n, nil
	}
	if err = e.d.Replacement.enter(phaseRetiring); err != nil {
		return a, err
	}
	return n.startReplacementRetirement(c)
}

func (a Inventory) startReplacementRetirement(c access.Catalog) (Inventory, error) {
	e, ok := a.Execution()
	if !ok || !e.d.Replacement.is(phaseRetiring) || a.pendingSubmission() {
		return a, ErrInputs
	}
	wave := e.d.Replacement.Plan.Waves[e.d.Replacement.Wave]
	var keys []string
	for _, ref := range wave.Targets {
		at := a.claim(ref.Key)
		if at < 0 || a.d.Claims[at].Removed || a.d.Claims[at].Result.Generation != ref.Generation || a.d.Claims[at].Result.Revision != ref.Revision {
			return a, inputError("ORIGINAL_REPLACEMENT_SOURCE_CHANGED", ref.Key)
		}
		keys = append(keys, ref.Key)
	}
	selected, err := a.retirementSelection(keys, false)
	if err != nil || len(selected) != len(keys) {
		return a, inputError("ROLLING_DEPENDENCY_CONFLICT", cmpOr(wave.Node, wave.Targets[0].Key))
	}
	for key := range selected {
		if !slices.Contains(keys, key) {
			return a, inputError("ROLLING_DEPENDENCY_CONFLICT", key)
		}
	}
	return a.retire(a.Revision(), c, e.d.Plan.Actor, e.replacementRetirementID(), e.d.Submitter, e.d.Epoch, keys, false, true)
}

func (a Inventory) finishReplacementRetirement(e Execution, claimed bool) (Execution, error) {
	r := a.d.Retirement
	if r == nil || !r.KeepExecution || !e.d.Replacement.is(phaseRetiring) || r.ID != e.replacementRetirementID() {
		return e, ErrInputs
	}
	n, err := e.clone()
	if err != nil {
		return e, err
	}
	for _, target := range r.Targets {
		if !target.Closed {
			return e, ErrInputs
		}
		if index := n.index(target.Original.Step.Key); index >= 0 {
			stage := &n.d.Stages[index]
			at := a.claim(stage.Key)
			surged := n.surgeTask(index) && stage.Command != nil
			if stage.Command != nil && !surged || stage.Previous == nil || !bytes.Equal(goal(stage.Previous), goal(target.Original)) || at < 0 {
				return e, ErrInputs
			}
			closed := a.d.Claims[at]
			if claimed && surged && target.Superseded && !closed.Removed && stage.Result != nil && closed.Command == *stage.Command && closed.Result == *stage.Result {
				// The claim is the new generation's; the target keeps the
				// original and its owner's closure.
				closed = target.Original
				closed.Removed = true
				closed.Removal = &RemovalProof{ID: r.ID, Revision: r.Revision, Gone: bytes.Clone(target.Gone), Superseded: true, Abandoned: target.Abandoned}
			}
			if !closed.Removed {
				return e, ErrInputs
			}
			stage.Previous = &closed
			if !surged {
				// A held stage's observation was the original's; a surged
				// one already observes the new generation.
				stage.Observation = nil
			}
		}
	}
	if err = n.d.Replacement.enter(phaseApplying); err != nil {
		return e, err
	}
	return n, nil
}

func (a Inventory) ReplacementReady(now uint64) bool {
	e, ok := a.Execution()
	if ok && e.d.Replacement.is(phaseFetching) {
		// The leader proposes the step once the servers report the images;
		// nothing here depends on them.
		return a.d.Retirement == nil && !e.d.Paused && !e.d.Stopping && e.d.CompletedAt == 0 && !a.pendingSubmission() && now != 0
	}
	if ok && e.d.Replacement.is(phaseSurging) {
		if a.d.Retirement != nil || e.d.Paused || e.d.Stopping || e.d.CompletedAt != 0 || a.pendingSubmission() || now == 0 {
			return false
		}
		for _, stage := range e.d.Stages {
			if stage.Result != nil && stage.Result.Code != state.Applied {
				return false
			}
		}
		if e.d.Replacement.closeWave() {
			return len(e.CloseWaiting(now)) == 0
		}
		return a.surgeReady(e, now)
	}
	if !ok || !e.d.Replacement.is(phaseApplying) || a.d.Retirement != nil || e.d.Paused || e.d.Stopping || e.d.CompletedAt != 0 || a.pendingSubmission() || now == 0 {
		return false
	}
	for _, stage := range e.d.Stages {
		if stage.Result != nil && stage.Result.Code != state.Applied {
			return false
		}
	}
	wave := e.d.Replacement.Plan.Waves[e.d.Replacement.Wave]
	keys := slices.Clone(wave.Tasks)
	// A Task another wave replaces is that wave's to wait for.
	elsewhere := func(key string) bool {
		return slices.ContainsFunc(e.d.Replacement.Plan.Waves, func(w ReplacementWave) bool { return slices.Contains(w.Tasks, key) })
	}
	for _, step := range e.d.Plan.Steps {
		if wave.Node == "" {
			break // a whole replacement: the wave holds the closure itself
		}
		// A new Task of a split node waits for the node's last wave.
		later := !step.BasePresent && slices.ContainsFunc(e.d.Replacement.Plan.Waves[e.d.Replacement.Wave+1:], func(w ReplacementWave) bool { return !w.Close && w.Node == step.Node })
		if step.Kind != "task" || step.Node != wave.Node || slices.Contains(keys, step.Key) || elsewhere(step.Key) || later {
			continue
		}
		var service ComposeService
		if json.Unmarshal(step.Goal, &service) != nil {
			return false
		}
		if service.Sfc.Instance != nil {
			keys = append(keys, step.Key)
		}
	}
	for _, key := range keys {
		if index := e.index(key); index >= 0 {
			stage := e.d.Stages[index]
			if previous := stage.Previous; previous != nil && (!previous.Removed || stage.Command == nil || stage.Result == nil || stage.Result.Generation <= previous.Result.Generation) {
				return false
			}
			if !a.waveTaskReady(e, index, now) {
				return false
			}
		} else if at := a.claim(key); at < 0 || !a.d.Claims[at].Removed {
			return false
		}
	}
	for index, step := range e.d.Plan.Steps {
		if step.Kind != "ingress" || len(step.Identity) == 0 || e.d.Stages[index].Lost != nil {
			continue
		}
		// A listener this rollout adds on a server whose wave is still to
		// come is not sent yet; the wave it can be sent in waits for it.
		if e.unsentListener(index) && !e.replacementAllows(index) {
			continue
		}
		stage := e.d.Stages[index]
		// A listener that reports itself down and serves a Task a later Surge
		// wave brings up cannot list this wave's Tasks before that Task runs;
		// the Surge wave waits for the listener instead.
		if o := stage.Observation; e.d.Replacement.SurgeFollows && o != nil && !o.Healthy && e.surgeLater(step.Identity) {
			continue
		}
		for _, key := range keys {
			if !slices.Contains(step.Identity, key) {
				continue
			}
			task := e.index(key)
			if task < 0 {
				continue
			}
			result := e.d.Stages[task].Result
			if result == nil || stage.Observation == nil || !stage.Observation.AvailableAt(now) || !slices.Contains(stage.Observation.IngressBackends, ObjectRef{Key: key, Revision: result.Revision, Generation: result.Generation}) {
				return false
			}
		}
	}
	return true
}

// surgeLater reports whether a Surge wave after the current one replaces one of
// the Tasks keys.
func (e Execution) surgeLater(keys []string) bool {
	r := e.d.Replacement
	return slices.ContainsFunc(r.Plan.Waves[r.Wave+1:], func(w ReplacementWave) bool {
		return w.Surge && slices.ContainsFunc(w.Tasks, func(key string) bool { return slices.Contains(keys, key) })
	})
}

// ListenerRoutes are the Tasks a listener stage may name in its report: those
// of its step and, while the committed listener stands in for it, those the
// committed one routes to that the plan still has.
func (e Execution) ListenerRoutes(key string) []string {
	i := e.index(key)
	if i < 0 {
		return nil
	}
	return e.listenerRoutes(i)
}

// servedTasks are the Tasks the listener stage i sends requests to now: the
// committed listener's while it stands in, else those of its own step. A
// surge wave waits for the listener only about these.
func (e Execution) servedTasks(i int) []string {
	if s := e.d.Stages[i]; s.Command == nil && s.Kept != nil {
		return s.Kept.Step.Identity
	}
	return e.d.Plan.Steps[i].Identity
}

func (e Execution) listenerRoutes(i int) []string {
	routes := e.d.Plan.Steps[i].Identity
	if s := e.d.Stages[i]; s.Command == nil && s.Kept != nil {
		for _, task := range s.Kept.Step.Identity {
			if e.index(task) >= 0 && !slices.Contains(routes, task) {
				routes = append(slices.Clone(routes), task)
			}
		}
	}
	for _, ref := range e.left[e.d.Plan.Steps[i].Key] {
		if !slices.Contains(routes, ref.Key) {
			routes = append(slices.Clone(routes), ref.Key)
		}
	}
	return routes
}

// LeftRoutes are the Tasks the listener step key has left the plan without,
// each as the original a running retirement still stops. The listener may
// name such a ref in IngressDrained and nowhere else.
func (e Execution) LeftRoutes(key string) []ObjectRef { return slices.Clone(e.left[key]) }

// DeclaresService reports whether the plan's file has the service.
func (b Blueprint) DeclaresService(name string) bool {
	_, ok := b.d.Input.Services[name]
	return ok
}

// withLeftRoutes adds to e what only the Inventory knows: the Tasks a
// listener's committed claim routes to that e's plan no longer has and the
// running retirement stops. The reducer and the listener's node both read it
// from the Execution the Inventory hands out.
func (a Inventory) withLeftRoutes(e Execution) Execution {
	if a.d.Retirement == nil || !a.d.Retirement.KeepExecution {
		return e
	}
	for _, step := range e.d.Plan.Steps {
		if step.Kind != "ingress" {
			continue
		}
		at := a.claim(step.Key)
		if at < 0 {
			continue
		}
		for _, task := range a.d.Claims[at].Step.Identity {
			j := a.target(task)
			if j < 0 || e.index(task) >= 0 {
				continue
			}
			if e.left == nil {
				e.left = map[string][]ObjectRef{}
			}
			original := a.d.Retirement.Targets[j].Original.Result
			e.left[step.Key] = append(e.left[step.Key], ObjectRef{Key: task, Generation: original.Generation, Revision: original.Revision})
		}
	}
	return e
}

func (e Execution) validIngressBackends(index int, o Observation) bool {
	step := e.d.Plan.Steps[index]
	step.Identity = e.listenerRoutes(index)
	if len(o.IngressDrained) != 0 {
		if step.Kind != "ingress" || len(step.Identity) == 0 || len(o.IngressDrained) > 1024 || !o.Applied {
			return false
		}
		for at, ref := range o.IngressDrained {
			if at > 0 && o.IngressDrained[at-1].Key >= ref.Key || !slices.Contains(step.Identity, ref.Key) || slices.Contains(o.IngressBackends, ref) || !e.ingressDrainedCurrent(index, ref) {
				return false
			}
		}
	}
	if len(o.IngressBackends) == 0 {
		return true
	}
	if step.Kind != "ingress" || len(step.Identity) == 0 || len(o.IngressBackends) > 1024 || !o.Applied || !o.Healthy {
		return false
	}
	for at, ref := range o.IngressBackends {
		if at > 0 && o.IngressBackends[at-1].Key >= ref.Key || !slices.Contains(step.Identity, ref.Key) || !e.IngressBackendCurrent(ref) {
			return false
		}
	}
	return true
}

// ingressDrainedCurrent reports whether the listener stage i may name ref as
// a backend it no longer sends to.
func (e Execution) ingressDrainedCurrent(i int, ref ObjectRef) bool {
	if slices.Contains(e.left[e.d.Plan.Steps[i].Key], ref) {
		return true
	}
	task := e.index(ref.Key)
	if task < 0 {
		return false
	}
	stage := e.d.Stages[task]
	result := stage.Result
	if stage.Previous != nil && ref.Generation == stage.Previous.Result.Generation {
		result = &stage.Previous.Result
	}
	// The abandoned record stays once closed, so a report made just
	// before its Gone is still valid.
	if stage.promoted() && ref.Generation == stage.Abandoned.Result.Generation {
		result = &stage.Abandoned.Result
	}
	return result != nil && result.Code == state.Applied && ref.Generation == result.Generation && ref.Revision == result.Revision
}

// IngressBackendCurrent reports whether a listener may name ref as a
// backend it serves for this execution: the Task's applied result, or the
// original a surge keeps serving next to it. A listener leaves any other
// backend out of its report (a Task whose new step is not applied yet
// still serves; E4 install test 2026-12-07: naming it was refused, and the
// refusal stopped the owner's whole pass, so the Task never moved).
func (e Execution) IngressBackendCurrent(ref ObjectRef) bool {
	task := e.index(ref.Key)
	if task < 0 {
		return false
	}
	stage := e.d.Stages[task]
	// The surge original is the stage's own Previous: a held stage's
	// source view carries none (lab 2026-12-07: a listener reporting the
	// original of a singleton not yet started in its surge wave crashed
	// every voter here).
	previous := stage.Previous
	if stage.Held() {
		stage, _ = stage.HeldSource()
	}
	if e.surgeTask(task) && ref.Generation == previous.Result.Generation && ref.Revision == previous.Result.Revision {
		return true // the original still serves next to its new generation
	}
	if left, ok := e.older(task); ok && ref.Generation == left.Result.Generation && ref.Revision == left.Result.Revision {
		return true // draining behind a promoted original
	}
	return stage.Result != nil && stage.Result.Code == state.Applied && ref.Generation == stage.Result.Generation && ref.Revision == stage.Result.Revision
}

// IngressBackendCommand is the committed command of the Task generation a
// listener may serve as ref (IngressBackendCurrent): the stage's own, or the
// surge original's while it still serves next to its new generation. The
// Task object then holds the new generation only, so a listener that must
// acquire the original again (a restart) finds its goal here (lab
// 2026-12-08: vps1 restarted mid-surge and refused x8app's original w2,
// taking the whole listener down).
func (e Execution) IngressBackendCommand(ref ObjectRef) (state.Command, bool) {
	if !e.IngressBackendCurrent(ref) {
		return state.Command{}, false
	}
	stage := e.d.Stages[e.index(ref.Key)]
	if left, ok := e.older(e.index(ref.Key)); ok && left.Result.Generation == ref.Generation {
		return left.Command, true
	}
	if p := stage.Previous; p != nil && !p.Removed && p.Result.Generation == ref.Generation && p.Result.Revision == ref.Revision {
		return p.Command, true
	}
	if stage.Command == nil {
		return state.Command{}, false
	}
	return *stage.Command, true
}

func (e Execution) ingressAllReady(index int, o Observation) bool {
	step := e.d.Plan.Steps[index]
	if step.Kind != "ingress" || len(step.Identity) == 0 {
		return true
	}
	for _, key := range step.Identity {
		task := e.index(key)
		if task < 0 {
			return false
		}
		stage := e.d.Stages[task]
		if stage.Held() {
			stage, _ = stage.HeldSource()
		}
		if stage.Result == nil || stage.Result.Code != state.Applied || !slices.Contains(o.IngressBackends, ObjectRef{Key: key, Generation: stage.Result.Generation, Revision: stage.Result.Revision}) {
			return false
		}
	}
	return true
}

// AdvanceReplacement uses fresh facts for this original operation. It never
// resubmits an unknown request, restarts the rollout, or promotes old health.
func (a Inventory) AdvanceReplacement(expected uint64, c access.Catalog, now uint64) (Inventory, error) {
	if expected != a.Revision() || !a.ReplacementReady(now) {
		return a, inputError("REPLACEMENT_HEALTH_PENDING", "wave")
	}
	e, _ := a.Execution()
	if c.AuthorizeCleanup(e.d.Plan.Actor, a.d.Tenant, access.Deploy) != nil {
		return a, access.ErrDenied
	}
	n, err := a.clone()
	if err != nil {
		return a, err
	}
	updated, err := e.clone()
	if err != nil {
		return a, err
	}
	if updated.d.Replacement.is(phaseSurging) || updated.d.Replacement.is(phaseFetching) {
		// Every new Task serves, or every server has its images: stop the
		// originals of this wave.
		if err = updated.d.Replacement.enter(phaseRetiring); err != nil {
			return a, err
		}
		n.d.Active = &updated.d
		return n.startReplacementRetirement(c)
	}
	if updated.d.Replacement.Wave+1 == len(updated.d.Replacement.Plan.Waves) {
		if err = updated.d.Replacement.enter(phaseComplete); err != nil {
			return a, err
		}
		updated.d.Replacement.Previous = nil // all held originals positively closed
		n.d.Active = &updated.d
		return n, nil
	}
	updated.d.Replacement.Wave++
	if wave := updated.d.Replacement.Plan.Waves[updated.d.Replacement.Wave]; wave.Surge || wave.Close {
		if err = updated.d.Replacement.enter(phaseSurging); err != nil {
			return a, err
		}
		n.d.Active = &updated.d
		return n, nil
	}
	if updated.fetches() {
		if err = updated.d.Replacement.enter(phaseFetching); err != nil {
			return a, err
		}
		n.d.Active = &updated.d
		return n, nil
	}
	if err = updated.d.Replacement.enter(phaseRetiring); err != nil {
		return a, err
	}
	n.d.Active = &updated.d
	return n.startReplacementRetirement(c)
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
