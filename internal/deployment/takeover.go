// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"bytes"
	"errors"
	"slices"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/schema"
)

// FeatureTakeover is the PlanningContext feature saying that a deploy with
// different content may take over a rollout that is still surging its first
// wave: nothing old has been stopped, and every command has a known result.
const FeatureTakeover = "app-deploy-takeover"

// FeatureTakeoverAddresses is the PlanningContext feature saying that a
// takeover may set the abandoned generation's address aside.
const FeatureTakeoverAddresses = "app-takeover-addresses"

// FeatureVerifyingTakeover is the PlanningContext feature saying that a deploy
// with different content may replace one that replaces nothing and has a
// result for every command it sent (app-verifying-takeover).
const FeatureVerifyingTakeover = "app-verifying-takeover"

// unverified reports an execution that replaces nothing, has not completed
// and has a result for every command it sent: it waits for health, or for a
// dependency of steps it has not sent. Nothing is being sent or held, and what
// it started is in the claims.
func (e Execution) unverified() bool {
	if status := e.Status(); status != "Verifying" && status != "Applying" || e.d.Replacement != nil {
		return false
	}
	for _, s := range e.d.Stages {
		if s.openSend() || s.Previous != nil || s.Abandoned.open() {
			return false
		}
	}
	return true
}

// supersede lets a deploy of b replace the unverified execution e, naming why
// it may not.
func (a Inventory) supersede(e Execution, b Blueprint) error {
	switch {
	case a.d.Retirement != nil:
		return inputError("ORIGINAL_OPERATION_PENDING", e.d.Operation)
	case bytes.Equal(goal(e.d.Plan.Input), goal(b.d.Input)):
		return refuseTakeover("TAKEOVER_SAME_INPUT", e.d.Operation, "the file is the same as the running deploy's: change it or take the app down and deploy again")
	}
	return nil
}

// AbandonedGeneration is the new generation a taken-over rollout had applied
// for a stage. It is kept with the stage until the owner signs that its
// native is gone; Command holds the goal bytes of that generation.
type AbandonedGeneration struct {
	// Step is the taken-over plan's step: the node and owner that run the
	// generation (the new plan may place the key elsewhere).
	Step    Step
	Command state.Command
	Result  state.Result
	// Gone is the owner's signature over the generation and its goal
	// (schema.GoneBytes); empty until the native is gone.
	Gone []byte `json:",omitempty"`
	// Cleanup is the node cleanup book revision that stands for Gone when
	// the owner left the cluster for good.
	Cleanup uint64 `json:",omitempty"`
	// Retiring marks a generation a down claimed because no newer one
	// replaced it in the object: it is drained and deleted like any other.
	Retiring bool `json:",omitempty"`
}

// open reports whether the generation is not let go yet.
func (g *AbandonedGeneration) open() bool {
	return g != nil && len(g.Gone) == 0 && g.Cleanup == 0 && !g.Retiring
}

// validAbandoned checks the stored record of an abandoned generation of s.
func validAbandoned(cluster [32]byte, s StageRecord) bool {
	g := s.Abandoned
	if g.Step.Key != s.Key || g.Command.Key != s.Key || g.Result.Code != state.Applied ||
		s.Previous == nil || g.Result.Generation == s.Previous.Result.Generation ||
		len(g.Gone) != 0 && g.Cleanup != 0 || g.Retiring && (len(g.Gone) != 0 || g.Cleanup != 0) {
		return false
	}
	return len(g.Gone) == 0 || schema.VerifyGone(g.Step.Owner, cluster, s.Key, g.Result.Generation, []byte(g.Command.Value), g.Gone) == nil
}

// takeoverRefusal is why a takeover does not apply: the InputError's code and
// what the person can do.
type takeoverRefusal struct {
	err  error
	what string
}

func (r takeoverRefusal) Error() string { return r.err.Error() + "; " + r.what }
func (r takeoverRefusal) Unwrap() error { return r.err }

// PendingRefusal is the code and path of a deploy refused because the running
// one has not finished: a refused takeover, or no takeover at all.
func PendingRefusal(err error) (string, bool) {
	var r takeoverRefusal
	if errors.As(err, &r) {
		return r.err.Error(), true
	}
	var in *InputError
	if errors.As(err, &in) && in.Code == "ORIGINAL_OPERATION_PENDING" {
		return in.Error(), true
	}
	return "", false
}

func refuseTakeover(code, path, what string) error {
	return takeoverRefusal{inputError(code, path), what}
}

// takeover reports why a deploy of b may not replace the unfinished execution
// e; nil when it may. An execution that has no replacement waves keeps
// ORIGINAL_OPERATION_PENDING.
func (a Inventory) takeover(e Execution, b Blueprint) error {
	r, op := e.d.Replacement, e.d.Operation
	switch {
	case r == nil:
		return inputError("ORIGINAL_OPERATION_PENDING", op)
	case e.d.Paused || e.d.Stopping || e.d.Closed:
		return refuseTakeover("TAKEOVER_PAUSED", op, "the running deploy is paused or stopping: resume it or take the app down")
	case !r.is(phaseSurging) && !r.is(phaseFetching) || !r.firstTaskWave() || a.d.Retirement != nil || e.d.CompletedAt != 0:
		return refuseTakeover("TAKEOVER_PAST_FIRST_WAVE", op, "the running deploy already stops old containers: wait for it or take the app down")
	}
	for _, s := range e.d.Stages {
		if s.openSend() {
			return refuseTakeover("TAKEOVER_COMMAND_UNKNOWN", s.Key, "a command of this step has no known result yet: deploy again once it has one")
		}
		if s.Abandoned.open() {
			return inputError("ABANDONED_STILL_CLOSING", s.Abandoned.Step.Node)
		}
	}
	if bytes.Equal(goal(e.d.Plan.Input), goal(b.d.Input)) {
		return refuseTakeover("TAKEOVER_SAME_INPUT", op, "the file is the same as the running deploy's: change it (an image can be named by its digest) or take the app down and deploy again")
	}
	return nil
}

// promoted reports that the takeover kept the newer generation as this
// stage's original, because listeners had moved to it, and left the older one
// behind.
func (s StageRecord) promoted() bool {
	return s.Previous != nil && s.Abandoned != nil && s.Abandoned.Result.Generation < s.Previous.Result.Generation
}

// servingNew are the new generations a takeover of e has to keep, as claims:
// a followed Task whose new generation is healthy, or that a listener already
// moved to (which cannot go back to a generation it drained), with its
// private inputs.
func (e Execution) servingNew(inputs bool) map[string]Claim {
	out := map[string]Claim{}
	keep := func(i int) {
		s := e.d.Stages[i]
		if s.Previous == nil || !e.surgeTarget(i) || s.Command == nil || !s.Command.Renew || s.Result == nil || s.Result.Code != state.Applied {
			return
		}
		c := Claim{Step: e.d.Plan.Steps[i], Command: *s.Command, Result: *s.Result, Operation: e.d.Operation, Plan: e.PlanID(), Observation: s.Observation}
		if s.Observation != nil {
			c.Native = s.Observation.Native
		}
		out[s.Key] = c
	}
	for i, s := range e.d.Stages {
		if e.d.Plan.Steps[i].Kind != "task" {
			continue
		}
		_, healthy := e.SurgeWindow(s.Key)
		moved := false
		followed := false
		for at, step := range e.d.Plan.Steps {
			if step.Kind != "ingress" || !slices.Contains(step.Identity, s.Key) {
				continue
			}
			followed = true
			moved = moved || e.surgeTask(i) && e.surgeSwitched(e.d.Plan.Steps[at].Key, i)
		}
		if !followed || !healthy && !moved {
			continue
		}
		keep(i)
		// A Task names its private inputs in Activation.
		private := e.d.Plan.Steps[i].Dependencies
		if inputs {
			private = slices.Concat(private, e.d.Plan.Steps[i].Activation)
		}
		for _, dependency := range private {
			if at := e.index(dependency.Key); at >= 0 && e.d.Plan.Steps[at].Kind == "inputs" {
				keep(at)
			}
		}
	}
	return out
}

// takingOver is a as a takeover of e plans against it: the claims of the
// generations that keep serving are the originals, and taken are the
// generations left behind.
func (a Inventory) takingOver(e Execution) (Inventory, error) {
	serving := e.servingNew(a.takeoverInputs)
	taken := abandonedBy(e)
	if len(serving) != 0 {
		claims := slices.Clone(a.d.Claims)
		for key, claim := range serving {
			at := a.claim(key)
			if at < 0 {
				return a, ErrInputs
			}
			claims[at] = claim
		}
		a.d.Claims = claims
		for key := range serving {
			old := e.d.Stages[e.index(key)].Previous
			taken[key] = AbandonedGeneration{Step: old.Step, Command: old.Command, Result: old.Result}
		}
	}
	a.taken = taken
	return a, nil
}

// promotedSources are the taken over rollouts the originals of plan come
// from, beside Previous: old itself when its new generation became an
// original, and those old already kept. With every, a container the plan
// leaves alone keeps its record too, for a later takeover that replaces it:
// at most one record per claim.
func (a Inventory) promotedSources(old Execution, plan ReplacementPlan, previous Execution, every bool) ([]*executionRecord, error) {
	stripped := func(source Execution) *executionRecord {
		record := source.d
		record.Replacement = nil
		record.Stages = slices.Clone(record.Stages)
		for i := range record.Stages {
			record.Stages[i].Previous, record.Stages[i].Abandoned, record.Stages[i].Kept = nil, nil, nil
		}
		return &record
	}
	candidates := []*executionRecord{stripped(old)}
	if old.d.Replacement != nil {
		candidates = append(candidates, old.d.Replacement.Promoted...)
	}
	var out []*executionRecord
	if every {
		keep := map[*executionRecord]bool{}
		for _, claim := range a.d.Claims {
			if claim.Removed || previous.ran(claim) {
				continue
			}
			if at := slices.IndexFunc(candidates, func(record *executionRecord) bool { return (Execution{d: *record}).sent(claim) }); at >= 0 {
				keep[candidates[at]] = true
			}
		}
		for _, record := range candidates {
			if keep[record] {
				out = append(out, record)
			}
		}
		return out, nil
	}
	for _, record := range candidates {
		source := Execution{d: *record}
		used := slices.ContainsFunc(plan.Waves, func(w ReplacementWave) bool {
			return slices.ContainsFunc(w.Targets, func(ref ObjectRef) bool {
				at, claim := source.index(ref.Key), a.claim(ref.Key)
				return at >= 0 && claim >= 0 && source.d.Stages[at].Command != nil && *source.d.Stages[at].Command == a.d.Claims[claim].Command
			})
		})
		if used {
			out = append(out, record)
		}
	}
	return out, nil
}

// sent reports whether e sent the command of claim.
func (e Execution) sent(claim Claim) bool {
	at := e.index(claim.Step.Key)
	return at >= 0 && e.d.Stages[at].Command != nil && *e.d.Stages[at].Command == claim.Command
}

// ran reports whether e ran claim's step and applied what claim holds: what
// the source of an original has to show. The command may be a later request
// than the claim's, of a deploy that left the step as it was.
func (e Execution) ran(claim Claim) bool {
	at := e.index(claim.Step.Key)
	if at < 0 {
		return false
	}
	actual, original := e.d.Stages[at], e.d.Plan.Steps[at]
	return actual.Command != nil && actual.Result != nil && actual.Result.Code == state.Applied && actual.Command.Value == claim.Command.Value && actual.Result.Revision == claim.Result.Revision && actual.Result.Generation == claim.Result.Generation && original.Kind == claim.Step.Kind && original.Node == claim.Step.Node && original.Owner == claim.Step.Owner && bytes.Equal(original.Goal, claim.Step.Goal)
}

// lostSource is the key of a replaced original whose record this rollout does
// not have: neither Previous nor a kept one sent it.
func (e Execution) lostSource() (string, bool) {
	r := e.d.Replacement
	old := Execution{d: *r.Previous}
	for _, stage := range e.d.Stages {
		if stage.Previous == nil || stage.Previous.Removed || r.claimed(old, stage.Key) {
			continue
		}
		if source := e.originalSource(e.index(stage.Key)); !source.ran(*stage.Previous) {
			return stage.Key, true
		}
	}
	return "", false
}

// older is the generation behind a promoted original while it is not let go:
// a listener that has not moved yet still drains it.
func (e Execution) older(i int) (*AbandonedGeneration, bool) {
	s := e.d.Stages[i]
	if !s.promoted() || !s.Abandoned.open() {
		return nil, false
	}
	return s.Abandoned, true
}

// AbandonedInUse names a listener step that has not yet proven it left the
// abandoned generation of key: until every listener that serves the Task
// reports the original as its backend and the abandoned one drained, the
// generation must keep running. Private inputs stay as long as a Task that
// reads them does. A listener on a node skip reports as gone does not count.
func (e Execution) AbandonedInUse(key string, skip func(owner [32]byte) bool) (string, bool) {
	at := e.index(key)
	if at < 0 || e.d.Stopping || e.d.Closed {
		return "", false
	}
	for i := range e.d.Stages {
		left, ok := e.older(i)
		if !ok || e.d.Plan.Steps[i].Kind != "task" {
			continue
		}
		task := e.d.Stages[i].Key
		reads := func(d Dependency) bool { return d.Key == key }
		if i != at && !slices.ContainsFunc(e.d.Plan.Steps[i].Dependencies, reads) && !slices.ContainsFunc(e.d.Plan.Steps[i].Activation, reads) {
			continue
		}
		previous := e.d.Stages[i].Previous.Result
		current := ObjectRef{Key: task, Generation: previous.Generation, Revision: previous.Revision}
		old := ObjectRef{Key: task, Generation: left.Result.Generation, Revision: left.Result.Revision}
		for index, step := range e.d.Plan.Steps {
			if step.Kind != "ingress" || e.d.Stages[index].Lost != nil || !slices.Contains(step.Identity, task) || skip != nil && skip(step.Owner) {
				continue
			}
			o := e.d.Stages[index].Observation
			if o == nil || !slices.Contains(o.IngressBackends, current) || !slices.Contains(o.IngressDrained, old) {
				return step.Key, true
			}
		}
	}
	return "", false
}

// TakeoverPromotes are the keys whose newer generation a takeover of the
// running deploy keeps as the original: its plan gives them a new address.
func (a Inventory) TakeoverPromotes() map[string]bool {
	e, ok := a.Execution()
	if !ok || a.d.Retirement != nil || !e.d.Replacement.is(phaseSurging) || !e.d.Replacement.firstTaskWave() {
		return nil
	}
	out := map[string]bool{}
	for key := range e.servingNew(a.takeoverInputs) {
		out[key] = true
	}
	return out
}

// unreplaced reports whether the object of the stage still holds its
// abandoned generation: the new one was not sent, or was refused.
func (s StageRecord) unreplaced() bool {
	return s.Abandoned.open() && !s.promoted() && (s.Command == nil || s.Result != nil && s.Result.Code != state.Applied)
}

// abandonedBy are the generations a takeover of e leaves behind, by key.
func abandonedBy(e Execution) map[string]AbandonedGeneration {
	out := map[string]AbandonedGeneration{}
	for i, s := range e.d.Stages {
		if e.surgeTarget(i) && s.Command != nil && s.Command.Renew && s.Result != nil && s.Result.Code == state.Applied {
			out[s.Key] = AbandonedGeneration{Step: e.d.Plan.Steps[i], Command: *s.Command, Result: *s.Result}
		}
	}
	return out
}

// FeatureTakeoverInputs is the PlanningContext feature of an entry that uses
// buildinfo.AppTakeoverInputsV1.
const FeatureTakeoverInputs = "app-takeover-inputs"

// FeatureTakeoverSources is the PlanningContext feature of an entry that uses
// buildinfo.AppTakeoverSourcesV1.
const FeatureTakeoverSources = "app-takeover-sources"

// WithTakeoverInputs returns a with the app-takeover-inputs verdict on or
// off: a takeover keeps the private inputs of a generation it keeps.
func (a Inventory) WithTakeoverInputs(on bool) Inventory {
	a.takeoverInputs = on
	return a
}

// PreviewTakeover returns a as BeginDeploy would compare b against it when the
// deploy takes the running one over, its changes naming that operation; a
// unchanged otherwise.
func (a Inventory) PreviewTakeover(b Blueprint) Inventory {
	e, ok := a.Execution()
	if ok && a.verifyingTakeover && e.unverified() {
		if a.supersede(e, b) != nil {
			return a
		}
		a.supersedes, a.cancels = true, e.d.Operation
		return a
	}
	if !ok || e.Status() == "Succeeded" || e.Status() == "Closed" || e.replaceable() || a.takeover(e, b) != nil {
		return a
	}
	n, err := a.takingOver(e)
	if err != nil {
		return a
	}
	n.cancels = e.d.Operation
	return n
}

// TakeoverFrees are the Task generations a takeover of the running deploy
// would leave behind, by key. The node closes each before it starts the next
// one, so a plan that takes over does not count them.
func (a Inventory) TakeoverFrees() map[string]uint64 {
	e, ok := a.Execution()
	if !ok || a.d.Retirement != nil || !e.d.Replacement.is(phaseSurging) || !e.d.Replacement.firstTaskWave() {
		return nil
	}
	out := map[string]uint64{}
	serving := e.servingNew(a.takeoverInputs)
	for key, left := range abandonedBy(e) {
		if _, kept := serving[key]; kept {
			continue
		}
		out[key] = left.Result.Generation
	}
	return out
}

// AbandonedAside is the abandoned generation of key whose address the object
// write of the new one may set aside (network.Book.SetAside). Its address can
// outlast the proof that it is gone.
func (e Execution) AbandonedAside(key string) (uint64, bool) {
	at := e.index(key)
	if at < 0 || !e.d.AsideAddresses || e.d.Stages[at].Abandoned == nil {
		return 0, false
	}
	return e.d.Stages[at].Abandoned.Result.Generation, true
}

// AsideAddresses reports a deploy that began with app-takeover-addresses.
func (e Execution) AsideAddresses() bool { return e.d.AsideAddresses }

// TakesOver reports that a previewed inventory (PreviewTakeover) takes a
// running deploy over.
func (a Inventory) TakesOver() bool { return a.cancels != "" }

// AbandonedOpen reports the keys whose abandoned generation is not proven
// gone yet.
func (e Execution) AbandonedOpen() []string {
	var out []string
	for _, s := range e.d.Stages {
		if s.Abandoned.open() {
			out = append(out, s.Key)
		}
	}
	return out
}

// AbandonedGone records the owner's signature that the native of the
// abandoned generation of key is gone. The same report again changes
// nothing; another generation is refused.
func (a Inventory) AbandonedGone(expected uint64, key string, generation uint64, signature []byte) (Inventory, error) {
	return a.abandonedClose(expected, key, generation, func(e Execution, old *AbandonedGeneration) error {
		if schema.VerifyGone(old.Step.Owner, a.d.Cluster, key, generation, []byte(old.Command.Value), signature) != nil {
			return inputError("ABANDONED_GONE_SIGNATURE", key)
		}
		old.Gone = bytes.Clone(signature)
		return nil
	})
}

// AbandonedLost lets the abandoned generation of key go on a node cleanup
// (book revision cleanup): its owner left the cluster and cannot sign.
func (a Inventory) AbandonedLost(expected uint64, key string, generation, cleanup uint64) (Inventory, error) {
	return a.abandonedClose(expected, key, generation, func(e Execution, old *AbandonedGeneration) error {
		if cleanup == 0 {
			return ErrInputs
		}
		old.Cleanup = cleanup
		return nil
	})
}

func (a Inventory) abandonedClose(expected uint64, key string, generation uint64, record func(Execution, *AbandonedGeneration) error) (Inventory, error) {
	e, ok := a.Execution()
	if expected != a.d.Revision || !ok {
		return a, ErrInputs
	}
	i := e.index(key)
	if i < 0 || e.d.Stages[i].Abandoned == nil {
		return a, inputError("ABANDONED_GENERATION_UNKNOWN", key)
	}
	if e.d.Stages[i].Abandoned.Result.Generation != generation {
		return a, inputError("ABANDONED_GENERATION_MISMATCH", key)
	}
	n, err := a.clone()
	if err != nil {
		return a, err
	}
	next, err := e.clone()
	if err != nil {
		return a, err
	}
	old := next.d.Stages[i].Abandoned
	wasOpen := old.open()
	if err = record(e, old); err != nil {
		return a, err
	}
	if !wasOpen {
		return a, nil
	}
	n.d.Active = &next.d
	return n, nil
}

// OpenAbandoned are the abandoned generations not let go yet, by key.
func (a Inventory) OpenAbandoned() map[string]AbandonedGeneration {
	e, ok := a.Execution()
	if !ok {
		return nil
	}
	out := map[string]AbandonedGeneration{}
	for _, s := range e.d.Stages {
		if s.Abandoned.open() {
			out[s.Key] = *s.Abandoned
		}
	}
	return out
}

// AbandonedClaim is the claim of the abandoned generation ref while it is not
// proven gone: its input binding stays with it until the owner releases it.
func (a Inventory) AbandonedClaim(ref ObjectRef) (Claim, bool) {
	e, ok := a.Execution()
	if !ok {
		return Claim{}, false
	}
	i := e.index(ref.Key)
	if i < 0 {
		return Claim{}, false
	}
	old := e.d.Stages[i].Abandoned
	if !old.open() || old.Result.Generation != ref.Generation || old.Result.Revision != ref.Revision {
		return Claim{}, false
	}
	return Claim{Step: old.Step, Command: old.Command, Result: old.Result, Operation: e.ActiveOperation(), Plan: e.PlanID()}, true
}
