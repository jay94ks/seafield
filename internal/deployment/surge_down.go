// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/reconcile"
)

// FeatureSurgeDown is the PlanningContext feature of a down that takes the
// app down while a surge runs old and new generations side by side.
const FeatureSurgeDown = "app-surge-down"

// A retirement made with the feature closes such a key in two steps: the
// original, whose object already holds the new generation, on its owner's
// Gone alone (Superseded); then the new generation, which is claimed at that
// point, by drain, proof and delete like any other.

// WithSurgeDown returns a that makes its next retirement one that closes a
// surge's two generations.
func (a Inventory) WithSurgeDown() Inventory {
	a.surgeDown = true
	return a
}

// surgeRunning reports whether the execution has a surge wave whose originals
// are still live.
func (a Inventory) surgeRunning() bool {
	e, ok := a.Execution()
	if !ok || e.d.CompletedAt != 0 {
		return false
	}
	r := e.d.Replacement
	return r.surgeWave() && r.originalsLive()
}

// untouched reports whether the drain of t changed nothing: not sent, or
// refused.
func (t retirementTarget) untouched() bool {
	if t.Proof != nil || t.Delete != nil || t.Abandoned != 0 || len(t.Gone) != 0 {
		return false
	}
	d := t.Drain
	if d == nil {
		return false
	}
	if d.Result != nil {
		return d.Result.Code != state.Applied
	}
	return d.Journal.Pending == nil || d.Journal.Pending.Phase == reconcile.Prepared
}

// supersedeStale turns the open targets whose object has moved to a newer
// generation into Superseded ones: their drain can never apply.
func (a Inventory) supersedeStale() {
	for i, t := range a.d.Retirement.Targets {
		if !t.Closed && !t.Superseded && t.untouched() && a.supersededTarget(t.Original) {
			a.d.Retirement.Targets[i] = retirementTarget{Original: t.Original, Superseded: true}
		}
	}
}

// SurgeDownStuck reports whether a down made without the feature cannot
// finish because an object holds a newer generation than its target; the same
// down sent again then closes it.
func (a Inventory) SurgeDownStuck() bool {
	r := a.d.Retirement
	if r == nil || !r.Down || r.KeepExecution || r.Surge {
		return false
	}
	b := a
	with := *r
	with.Surge = true
	b.d.Retirement = &with
	return slices.ContainsFunc(r.Targets, func(t retirementTarget) bool {
		return !t.Closed && !t.Superseded && t.untouched() && b.supersededTarget(t.Original)
	})
}

// RestartSurgeDown converts a stuck down (SurgeDownStuck).
func (a Inventory) RestartSurgeDown(expected uint64) (Inventory, error) {
	if expected != a.d.Revision || !a.SurgeDownStuck() {
		return a, ErrInputs
	}
	n, err := a.clone()
	if err != nil {
		return a, err
	}
	n.d.Retirement.Surge = true
	return n.syncRetirement()
}

// promoteSurged claims the new generation of the key whose superseded
// original just closed, and gives it a target of its own.
func (a Inventory) promoteSurged(key string) (Inventory, error) {
	r := a.d.Retirement
	if r == nil || !r.Surge || r.KeepExecution {
		return a, nil
	}
	e, ok := a.Execution()
	if !ok {
		return a, nil
	}
	i, at, j := e.index(key), a.claim(key), a.target(key)
	if i < 0 || at < 0 || j < 0 {
		return a, ErrInputs
	}
	next, err := e.clone()
	if err != nil {
		return a, err
	}
	stage := &next.d.Stages[i]
	closed := a.d.Claims[at]
	stage.Previous = &closed
	var claim Claim
	if stage.unreplaced() {
		left := stage.Abandoned
		claim = Claim{Step: left.Step, Command: left.Command, Result: left.Result, Operation: next.d.Operation, Plan: (Blueprint{next.d.Plan}).Digest()}
		left.Retiring = true
	} else {
		claim = Claim{Step: next.d.Plan.Steps[i], Command: *stage.Command, Result: *stage.Result, Operation: next.d.Operation, Plan: (Blueprint{next.d.Plan}).Digest(), Observation: stage.Observation}
		if stage.Observation != nil {
			claim.Native = stage.Observation.Native
		}
	}
	a.d.Claims[at] = claim
	r.Targets = slices.Delete(r.Targets, j, j+1)
	a.d.Active = &next.d
	out, err := a.syncRetirement()
	if err != nil {
		return a, err
	}
	slices.SortFunc(out.d.Claims, func(x, y Claim) int { return strings.Compare(x.Step.Key, y.Step.Key) })
	return out, nil
}
