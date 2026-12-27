// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/jay94ks/seafield/internal/workload"
)

// FeatureTaskSurge is the PlanningContext feature saying that every server
// can run two generations of one Task side by side. Without it no wave is
// planned as a surge.
const FeatureTaskSurge = "task-surge"

// FeatureSurgeDependents is the PlanningContext feature of an entry that uses
// buildinfo.AppSurgeDependentsV1: an unchanged Task that is replaced because of
// what it depends on gets addresses of its own too.
const FeatureSurgeDependents = "app-surge-dependents"

// Surge phase: a Surge wave starts in "surging", where the new generation of
// each of its Tasks is prepared and started while the original keeps
// running. It moves to "retiring" (stop the originals) once every new Task
// is healthy and every listener serving it has drained the original, then to
// "applying" and the next wave as before.

// surgeWave reports whether wave may run its Tasks twice for a while: each
// target is a replaced Task, or a Task's private inputs, that stays on its
// server and owner; a Task has no interruption other than SINGLE_INSTANCE
// (which surge lifts) and mounts no Volume (a second consumer is not
// provided for yet).
func (a Inventory) surgeWave(wave ReplacementWave, steps map[string]Step, changes map[string]Change) bool {
	if len(wave.Tasks) == 0 {
		return false
	}
	for _, ref := range wave.Targets {
		step, present := steps[ref.Key]
		at := a.claim(ref.Key)
		if !present || at < 0 || step.Kind != "task" && step.Kind != "inputs" {
			return false
		}
		claim := a.d.Claims[at]
		if claim.Step.Node != step.Node || claim.Step.Owner != step.Owner || claim.Step.Retain {
			return false
		}
		if step.Kind == "inputs" {
			continue
		}
		if change := changes[ref.Key]; change.Action != "Replace" || change.Interruption != "" && change.Interruption != InterruptSingleInstance {
			return false
		}
		var service, original ComposeService
		if json.Unmarshal(step.Goal, &service) != nil || json.Unmarshal(claim.Step.Goal, &original) != nil || len(service.Volumes) != 0 {
			return false
		}
		// Both generations are attached at once, so the new one needs
		// addresses of its own.
		for alias, attachment := range service.Networks {
			old := original.Networks[alias]
			if attachment.IPv4 != "" && attachment.IPv4 == old.IPv4 || attachment.IPv6 != "" && attachment.IPv6 == old.IPv6 {
				return false
			}
		}
	}
	return true
}

// surgeTarget reports whether stage i is a target of a Surge wave of this
// rollout (its command renews the object's generation).
func (e Execution) surgeTarget(i int) bool {
	r := e.d.Replacement
	if r == nil {
		return false
	}
	key := e.d.Stages[i].Key
	for _, wave := range r.Plan.Waves {
		if wave.Surge && slices.ContainsFunc(wave.Targets, func(ref ObjectRef) bool { return ref.Key == key }) {
			return true
		}
	}
	return false
}

func (r *replacementExecution) surgeWave() bool {
	return r != nil && r.Wave >= 0 && r.Wave < len(r.Plan.Waves) && r.Plan.Waves[r.Wave].Surge
}

// surgeTask reports whether stage i is a target (a Task or its private
// inputs) of the current Surge wave whose original still runs.
func (e Execution) surgeTask(i int) bool {
	r := e.d.Replacement
	if !r.surgeWave() || !r.originalsLive() {
		return false
	}
	stage := e.d.Stages[i]
	previous := stage.Previous
	return previous != nil && !previous.Removed && slices.ContainsFunc(r.Plan.Waves[r.Wave].Targets, func(ref ObjectRef) bool { return ref.Key == stage.Key })
}

// surgeNeed reports a step this rollout adds that a Task of the current Surge
// wave depends on or activates with, directly or through other steps. The new
// generation cannot start before it, so it runs while the originals are still
// live (app-surge-needs). With SurgeFollows the same holds for a new Task
// that a listener of the wave also serves, and for what that depends on.
func (e Execution) surgeNeed(i int) bool {
	r := e.d.Replacement
	if r == nil || !r.SurgeNeeds || !r.is(phaseSurging) || !r.surgeWave() || e.d.Stages[i].Previous != nil || e.d.Plan.Steps[i].BasePresent {
		return false
	}
	seen := make([]bool, len(e.d.Stages))
	var queue []int
	for at := range e.d.Stages {
		if e.surgeTask(at) {
			queue = append(queue, at)
		}
	}
	if r.SurgeFollows {
		for _, at := range e.listenerAdds() {
			if at == i {
				return true
			}
			seen[at] = true
			queue = append(queue, at)
		}
	}
	for len(queue) != 0 {
		at := queue[0]
		queue = queue[1:]
		for _, dependency := range slices.Concat(e.d.Plan.Steps[at].Dependencies, e.d.Plan.Steps[at].Activation) {
			next := e.index(dependency.Key)
			if next == i {
				return true
			}
			if next >= 0 && !seen[next] {
				seen[next] = true
				queue = append(queue, next)
			}
		}
	}
	return false
}

// listenerAdds are the stages of the Tasks this rollout adds that a listener
// serving a Task of the current Surge wave serves too.
func (e Execution) listenerAdds() []int {
	var out []int
	for l, step := range e.d.Plan.Steps {
		if step.Kind != "ingress" || e.d.Stages[l].Lost != nil {
			continue
		}
		served := e.servedTasks(l)
		if !slices.ContainsFunc(served, func(key string) bool {
			at := e.index(key)
			return at >= 0 && e.surgeTask(at)
		}) {
			continue
		}
		for _, key := range served {
			if at := e.index(key); at >= 0 && e.d.Stages[at].Previous == nil && !e.d.Plan.Steps[at].BasePresent {
				out = append(out, at)
			}
		}
	}
	return out
}

// addedBySurge reports a claim that this surge wave's rollout added: it runs
// on the new generations, so it does not keep an original from stopping.
func (a Inventory) addedBySurge(key string) bool {
	e, ok := a.Execution()
	if !ok {
		return false
	}
	r := e.d.Replacement
	if r == nil || !r.SurgeNeeds || !r.surgeWave() || !r.originalsLive() {
		return false
	}
	i := e.index(key)
	return i >= 0 && e.d.Stages[i].Previous == nil && !e.d.Plan.Steps[i].BasePresent
}

// SurgeWindow reports the original generation of a Task while its new
// generation runs next to it: the Task is in the current Surge wave, the
// original has not been stopped yet, and the new generation is Applied and
// last observed healthy. Listeners serve both while it holds and drain the
// original (IngressDrained) before the wave stops it.
func (e Execution) SurgeWindow(key string) (ObjectRef, bool) {
	i := e.index(key)
	if i < 0 || !e.surgeTask(i) {
		return ObjectRef{}, false
	}
	stage := e.d.Stages[i]
	previous := stage.Previous
	if stage.Command == nil || stage.Result == nil || stage.Result.Code != state.Applied || stage.Result.Generation <= previous.Result.Generation {
		return ObjectRef{}, false
	}
	if o := stage.Observation; o == nil || !o.Applied || !o.Healthy || o.Expired || o.Released || o.Stopped || o.Gone || o.Generation != stage.Result.Generation {
		return ObjectRef{}, false
	}
	return ObjectRef{Key: key, Generation: previous.Result.Generation, Revision: previous.Result.Revision}, true
}

// HeldExecutionAt is HeldExecution for one exact generation: it returns the
// original execution while the original native of that generation still
// runs, including during a surge after the new generation was sent.
func (e Execution) HeldExecutionAt(key string, generation uint64) (Execution, bool) {
	i := e.index(key)
	if i < 0 || e.d.Replacement == nil || e.d.Replacement.Previous == nil {
		return Execution{}, false
	}
	previous := e.d.Stages[i].Previous
	if previous == nil || previous.Removed || previous.Result.Generation != generation {
		return Execution{}, false
	}
	if !e.d.Stages[i].Held() && !e.surgeTask(i) {
		return Execution{}, false
	}
	old := e.originalSource(i)
	if old.index(key) < 0 {
		return Execution{}, false
	}
	raw, err := json.Marshal(old.d)
	if err != nil {
		return Execution{}, false
	}
	owned, err := DecodeExecution(raw)
	return owned, err == nil
}

// WithOneShotWave returns a with the app-one-shot-wave verdict on or off: a
// wave takes a Task other services wait to complete as ready once it exited
// with 0.
func (a Inventory) WithOneShotWave(on bool) Inventory {
	a.oneShotWave = on
	return a
}

// waveTaskReady reports whether Task step i is ready for its wave to go on.
func (a Inventory) waveTaskReady(e Execution, i int, now uint64) bool {
	if a.oneShotWave && e.d.Plan.Steps[i].Completion == Completed {
		return e.satisfies(i, Completed, now)
	}
	return e.satisfies(i, Healthy, now)
}

// unsentListener reports whether step i is a listener this rollout adds that
// is not sent while the originals run. It serves nothing to drain, and it is
// sent once they stopped, so the wave does not wait for its report.
func (e Execution) unsentListener(i int) bool {
	r, stage := e.d.Replacement, e.d.Stages[i]
	return r != nil && r.SurgeNewListener && e.d.Plan.Steps[i].Kind == "ingress" && !e.d.Plan.Steps[i].BasePresent && stage.Command == nil && stage.Kept == nil && stage.Previous == nil && !e.surgeNeed(i)
}

// surgeReady reports whether a surging wave may stop its originals: every
// new Task is healthy now and every listener that serves it already sends
// to the new generation and has drained the original.
func (a Inventory) surgeReady(e Execution, now uint64) bool {
	if len(e.AbandonedOpen()) != 0 {
		return false
	}
	wave := e.d.Replacement.Plan.Waves[e.d.Replacement.Wave]
	for _, key := range wave.Tasks {
		i := e.index(key)
		if i < 0 {
			return false
		}
		if a.oneShotWave && e.d.Plan.Steps[i].Completion == Completed {
			// No listener serves a Task that ran and exited.
			stage := e.d.Stages[i]
			if stage.Previous == nil || stage.Result == nil || stage.Result.Generation <= stage.Previous.Result.Generation || !a.waveTaskReady(e, i, now) {
				return false
			}
			continue
		}
		previous, ok := e.SurgeWindow(key)
		if !ok || !e.satisfies(i, Healthy, now) {
			return false
		}
		result := e.d.Stages[i].Result
		current := ObjectRef{Key: key, Generation: result.Generation, Revision: result.Revision}
		for index, step := range e.d.Plan.Steps {
			if step.Kind != "ingress" || e.d.Stages[index].Lost != nil || e.unsentListener(index) || !slices.Contains(e.servedTasks(index), key) {
				continue
			}
			o := e.d.Stages[index].Observation
			if o == nil || !o.AvailableAt(now) || !slices.Contains(o.IngressBackends, current) || !slices.Contains(o.IngressDrained, previous) {
				return false
			}
		}
	}
	return true
}

// SurgeWaiting names what the current Surge wave still waits for before its
// originals stop: a new Task that is not healthy, or a listener that does not
// serve it yet or still has requests on the original. Empty outside that wait.
func (e Execution) SurgeWaiting(now uint64) []string {
	r := e.d.Replacement
	if !r.surgeWave() || !r.is(phaseSurging) || r.closeWave() {
		return nil
	}
	var out []string
	for i, step := range e.d.Plan.Steps {
		// One without a result is still to be sent; Waiting names its step.
		if step.Kind != "task" || !e.surgeTask(i) || e.d.Stages[i].Result == nil {
			continue
		}
		if step.Completion == Completed {
			if !e.satisfies(i, Completed, now) {
				out = append(out, step.Key+" on "+step.Node+": it has not finished")
			}
			continue
		}
		previous, ok := e.SurgeWindow(step.Key)
		if !ok || !e.satisfies(i, Healthy, now) {
			out = append(out, step.Key+" on "+step.Node+": the new container is not healthy yet")
			continue
		}
		result := e.d.Stages[i].Result
		current := ObjectRef{Key: step.Key, Generation: result.Generation, Revision: result.Revision}
		for index, listener := range e.d.Plan.Steps {
			if listener.Kind != "ingress" || e.d.Stages[index].Lost != nil || e.unsentListener(index) || !slices.Contains(e.servedTasks(index), step.Key) {
				continue
			}
			why := ""
			switch o := e.d.Stages[index].Observation; {
			case o == nil || !o.AvailableAt(now):
				why = "has no current report"
			case !slices.Contains(o.IngressBackends, current):
				why = "does not serve the new container yet"
			case !slices.Contains(o.IngressDrained, previous):
				why = "still has requests on the old container"
			default:
				continue
			}
			out = append(out, fmt.Sprintf("%s on %s: ingress %s on %s %s", step.Key, step.Node, listener.Key, listener.Node, why))
		}
	}
	return out
}

// supersededTarget reports whether claim c is the original of a target of
// the current Surge wave whose new generation already holds the object:
// stopping it touches only its native, never the object.
func (a Inventory) supersededTarget(c Claim) bool {
	e, ok := a.Execution()
	if !ok || a.d.Retirement == nil || !a.d.Retirement.KeepExecution && !a.d.Retirement.Surge {
		return false
	}
	i := e.index(c.Step.Key)
	if i < 0 || !e.surgeTask(i) {
		return false
	}
	stage := e.d.Stages[i]
	if stage.unreplaced() {
		return stage.Abandoned.Result.Generation > c.Result.Generation && stage.Previous.Result == c.Result
	}
	return stage.Command != nil && stage.Command.Renew && stage.Result != nil && stage.Result.Code == state.Applied && stage.Result.Generation > c.Result.Generation && stage.Previous.Result == c.Result
}

// supersededDrain is what the owner's Gone signature covers for a
// superseded original: the drain value an ordinary retirement would have
// written, so the proof shape stays schema.GoneBytes over it.
func supersededDrain(cluster [32]byte, id string, revision uint64, c Claim) []byte {
	var g GoalCommand
	_ = json.Unmarshal([]byte(c.Command.Value), &g)
	g.Lifecycle = &schema.Lifecycle{Drain: true, Nonce: retirementNonce(cluster, id+"/"+string(goal(revision)), c.Step.Key, c.Result.Generation)}
	return goal(g)
}

// SupersededDrain is the value a node signs (schema.GoneBytes) once the
// superseded original of key has stopped and gone; false when key is not
// such a target.
func (a Inventory) SupersededDrain(key string) ([]byte, bool) {
	j := a.target(key)
	if j < 0 || !a.d.Retirement.Targets[j].Superseded {
		return nil, false
	}
	return supersededDrain(a.d.Cluster, a.d.Retirement.ID, a.d.Retirement.Revision, a.d.Retirement.Targets[j].Original), true
}

// SupersededGone closes a superseded original on its owner's signature
// that the native of that generation is gone.
func (a Inventory) SupersededGone(expected uint64, key string, signature []byte) (Inventory, error) {
	j := a.target(key)
	if expected != a.d.Revision || j < 0 || !a.canRetire(key) {
		return a, ErrInputs
	}
	t := a.d.Retirement.Targets[j]
	c := t.Original
	if !t.Superseded || t.Closed || t.Abandoned != 0 || schema.VerifyGone(c.Step.Owner, a.d.Cluster, key, c.Result.Generation, supersededDrain(a.d.Cluster, a.d.Retirement.ID, a.d.Retirement.Revision, c), signature) != nil {
		return a, ErrInputs
	}
	n, err := a.clone()
	if err != nil {
		return a, err
	}
	target := &n.d.Retirement.Targets[j]
	target.Gone, target.Closed = bytes.Clone(signature), true
	i := n.claim(key)
	n.d.Claims[i].Removed = true
	n.d.Claims[i].Removal = &RemovalProof{ID: n.d.Retirement.ID, Revision: n.d.Retirement.Revision, Gone: bytes.Clone(signature), Superseded: true}
	return n.promoteSurged(key)
}

// SupersededReservations are the reservations of the surged originals that
// still run: an open Superseded Task target holds its original need under
// workload.ParkedKey until its Gone closes it. Surge respects the quota
// (Jay 2026-11-28), so both generations count while they run side by side.
// The caller counts one only once the Task object holds a newer generation;
// before that the object's own reservation is still the original's.
func (a Inventory) SupersededReservations() []tenancy.Reservation {
	if a.d.Retirement == nil {
		return nil
	}
	var out []tenancy.Reservation
	for _, t := range a.d.Retirement.Targets {
		c := t.Original
		if !t.Superseded || t.Closed || c.Step.Kind != "task" || c.Result.Generation == 0 {
			continue
		}
		var g GoalCommand
		if json.Unmarshal([]byte(c.Command.Value), &g) != nil {
			continue
		}
		need, err := stepNeed(Step{Kind: "task", Goal: g.Config})
		if err != nil || need == (workload.Resources{}) {
			continue
		}
		out = append(out, tenancy.Reservation{Key: workload.ParkedKey(c.Step.Key, c.Result.Generation), Tenant: g.Tenant, Node: g.Node, Owner: g.Owner, Generation: c.Result.Generation, Revision: max(c.Result.Revision, c.Result.Generation), Need: need})
	}
	return out
}

// surgeFreshAddresses lists the Tasks of b that a surge may replace on the
// same server: a changed goal that is no in-place update, with no Volumes.
// Their automatic addresses are chosen anew so the new generation can start
// next to the original (surgeWave refuses a shared address).
func surgeFreshAddresses(b Blueprint, ctx PlanningContext) map[string]bool {
	out := map[string]bool{}
	for _, step := range b.d.Steps {
		g, ok := surgeCandidate(ctx, step)
		// A generation a takeover keeps as the original runs beside the new
		// one even when the goal is the same.
		promoted := ctx.Promoted[step.Key]
		if !ok || !promoted && bytes.Equal(g.Config, step.Goal) {
			continue
		}
		if !promoted && (taskAliasOnly(g, step) || taskSocketOnly(g, step) || taskSettingsOnly(g, step)) {
			continue
		}
		if _, ok := taskNetworkGoalChange(g, step); ok {
			continue
		}
		out[step.Key] = true
	}
	return out
}

// FeatureSurgeReplan is the PlanningContext feature of an entry that uses
// buildinfo.AppSurgeReplanV1: a Task replaced although its goal is unchanged,
// because its tag moved or what it needs from a binding changed, surges too.
const FeatureSurgeReplan = "app-surge-replan"

// compileReplaced is the plan b with addresses of their own also for the
// Tasks of ctx.Replaced and what depends on them. Every one of them has to be a
// Task of the plan a surge could run twice.
func compileReplaced(c Compose, policy access.Catalog, ctx PlanningContext, move *VolumeMovePlacement, inputKind string, b Blueprint, fresh map[string]bool) (Blueprint, error) {
	seeds, keys := maps.Clone(fresh), slices.Sorted(maps.Keys(ctx.Replaced))
	for _, key := range keys {
		i := slices.IndexFunc(b.d.Steps, func(s Step) bool { return s.Key == key })
		if i < 0 {
			return Blueprint{}, ErrInputs
		}
		if _, ok := surgeCandidate(ctx, b.d.Steps[i]); !ok {
			return Blueprint{}, ErrInputs
		}
		seeds[key] = true
	}
	all := seeds
	if ctx.Features[FeatureSurgeDependents] {
		all = surgeDependents(b, ctx, seeds)
	}
	ctx.FreshAddresses = all
	wide, err := compileOnce(c, policy, ctx, move, inputKind)
	if err != nil {
		return Blueprint{}, err
	}
	wide.d.Replaced, wide.d.SurgeDependents = keys, len(all) > len(seeds)
	return wide, nil
}

// surgeCandidate is the running goal of a Task step that a surge could run
// twice: it stays on its server and owner and mounts no Volume.
func surgeCandidate(ctx PlanningContext, step Step) (GoalCommand, bool) {
	current := ctx.Current[step.Key]
	var g GoalCommand
	var service ComposeService
	if step.Kind != "task" || !current.Present || json.Unmarshal([]byte(current.Value), &g) != nil || g.Kind != "task" || g.Lifecycle != nil || g.Node != step.Node || g.Owner != step.Owner || json.Unmarshal(step.Goal, &service) != nil || len(service.Volumes) != 0 {
		return GoalCommand{}, false
	}
	return g, true
}

// surgeDependents is fresh plus the Tasks that are replaced although their own
// goal is unchanged: those that depend, directly or through other steps, on a
// Task in fresh or on inputs whose goal changed (app-surge-dependents).
// Without addresses of their own they would stop first, and take the Task
// they depend on with them.
func surgeDependents(b Blueprint, ctx PlanningContext, fresh map[string]bool) map[string]bool {
	steps := map[string]Step{}
	replaced := maps.Clone(fresh)
	for _, step := range b.d.Steps {
		steps[step.Key] = step
		current := ctx.Current[step.Key]
		var g GoalCommand
		if step.Kind == "inputs" && current.Present && json.Unmarshal([]byte(current.Value), &g) == nil && !bytes.Equal(g.Config, step.Goal) {
			replaced[step.Key] = true
		}
	}
	out := maps.Clone(fresh)
	for changed := true; changed; {
		changed = false
		for _, step := range b.d.Steps {
			if replaced[step.Key] || !ctx.Current[step.Key].Present {
				continue
			}
			for _, dep := range slices.Concat(step.Dependencies, step.Activation) {
				if !replaced[dep.Key] || ingressIdentity(step, dep.Key) {
					continue
				}
				at := slices.IndexFunc(step.Stable, func(ref ObjectRef) bool { return ref.Key == dep.Key })
				if !dependentReplaced(step, steps[dep.Key], dep, at, false, b.d.RunOnceEdges) {
					continue
				}
				replaced[step.Key], changed = true, true
				if _, ok := surgeCandidate(ctx, step); ok {
					out[step.Key] = true
				}
				break
			}
		}
	}
	return out
}

// RunningOriginals are the committed objects of the Task originals whose
// native may still run next to a newer generation, by Task key: a replaced
// stage's original not yet removed (held or surging), and a superseded
// original whose retirement has not closed. The caller keeps the ones whose
// Task object now holds a newer generation. Packets still reach such an
// original until it is gone (x8app 2026-12-08: the ingress kept sending to
// the surged original and its address had left every packet policy).
func (a Inventory) RunningOriginals() map[string]state.Object {
	out := map[string]state.Object{}
	add := func(c Claim) {
		if c.Removed || c.Step.Kind != "task" || c.Command.Key != c.Step.Key || c.Result.Generation == 0 {
			return
		}
		// A stage keeps its own copy of the original; the inventory's claim
		// is the one marked removed.
		if i := a.claim(c.Step.Key); i >= 0 && a.d.Claims[i].Removed && a.d.Claims[i].Result.Generation == c.Result.Generation {
			return
		}
		o := state.Object{Present: true, Value: c.Command.Value, Generation: c.Result.Generation, Revision: max(c.Result.Revision, c.Result.Generation)}
		if old, exists := out[c.Step.Key]; !exists || old.Generation < o.Generation {
			out[c.Step.Key] = o
		}
	}
	if e, ok := a.Execution(); ok {
		for _, stage := range e.d.Stages {
			if stage.Previous != nil {
				add(*stage.Previous)
			}
		}
		// Behind a promoted original the object holds that original, and the
		// generation still running beside it is the older abandoned one.
		for i, stage := range e.d.Stages {
			if left, ok := e.older(i); ok && left.Step.Kind == "task" {
				out[stage.Key] = state.Object{Present: true, Value: left.Command.Value, Generation: left.Result.Generation, Revision: max(left.Result.Revision, left.Result.Generation)}
			}
		}
	}
	if a.d.Retirement != nil {
		for _, t := range a.d.Retirement.Targets {
			if t.Superseded && !t.Closed {
				add(t.Original)
			}
		}
	}
	return out
}
