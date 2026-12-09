// SPDX-License-Identifier: Apache-2.0

package deployment

import "sync"

// Phases of a rolling replacement. The stored value is the string itself
// (replacementExecution.Phase), so these names are a stored format.
//
//	(start) -> surging | retiring
//	surging  -> retiring           every new Task of the wave serves
//	retiring -> applying           the wave's originals are closed
//	applying -> surging | retiring the next wave (surge or not)
//	applying -> complete           the last wave
const (
	phaseSurging  = "surging"
	phaseRetiring = "retiring"
	phaseApplying = "applying"
	phaseComplete = "complete"
)

// replacementPhaseEdges is every allowed phase change; "" is the start.
var replacementPhaseEdges = map[[2]string]bool{
	{"", phaseSurging}:             true,
	{"", phaseRetiring}:            true,
	{phaseSurging, phaseRetiring}:  true,
	{phaseRetiring, phaseApplying}: true,
	{phaseApplying, phaseSurging}:  true,
	{phaseApplying, phaseRetiring}: true,
	{phaseApplying, phaseComplete}: true,
}

// replacementPhaseSeen records the edges taken, for the test that every
// edge is exercised (replacement_phase_test.go). Nil outside tests.
var replacementPhaseSeen *sync.Map

// enter moves r to next. A change the table does not allow, or one that
// breaks the phase's invariant, leaves r as it was and reports ErrInputs.
func (r *replacementExecution) enter(next string) error {
	edge := [2]string{r.Phase, next}
	if !replacementPhaseEdges[edge] {
		return ErrInputs
	}
	previous := r.Phase
	r.Phase = next
	if !r.validPhase() {
		r.Phase = previous
		return ErrInputs
	}
	if replacementPhaseSeen != nil {
		replacementPhaseSeen.Store(edge, true)
	}
	return nil
}

// validPhase checks the phase against the plan: a known phase, surging
// only on a Surge wave, complete only on the last wave.
func (r *replacementExecution) validPhase() bool {
	if r.Wave < 0 || r.Wave >= len(r.Plan.Waves) {
		return false
	}
	switch r.Phase {
	case phaseRetiring, phaseApplying:
		return true
	case phaseSurging:
		return r.Plan.Waves[r.Wave].Surge
	case phaseComplete:
		return r.Wave+1 == len(r.Plan.Waves)
	}
	return false
}

// originalsLive reports whether the current wave's originals may still
// run: the wave is surging next to them or stopping them.
func (r *replacementExecution) originalsLive() bool {
	return r != nil && (r.Phase == phaseSurging || r.Phase == phaseRetiring)
}

// is reports the phase; a nil replacement is in none.
func (r *replacementExecution) is(phase string) bool {
	return r != nil && r.Phase == phase
}
