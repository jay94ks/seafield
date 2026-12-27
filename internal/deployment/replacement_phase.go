// SPDX-License-Identifier: Apache-2.0

package deployment

import "sync"

// Phases of a rolling replacement. The stored value is the string itself
// (replacementExecution.Phase), so these names are a stored format.
//
//	(start) -> surging | fetching | retiring
//	fetching -> retiring          every server of the wave has its new images
//	surging  -> retiring           every new Task of the wave serves
//	retiring -> applying           the wave's originals are closed
//	applying -> surging | fetching | retiring the next wave
//	applying -> complete           the last wave
const (
	phaseSurging  = "surging"
	phaseFetching = "fetching"
	phaseRetiring = "retiring"
	phaseApplying = "applying"
	phaseComplete = "complete"
)

// replacementPhaseEdges is every allowed phase change; "" is the start.
var replacementPhaseEdges = map[[2]string]bool{
	{"", phaseSurging}:             true,
	{"", phaseRetiring}:            true,
	{phaseSurging, phaseRetiring}:  true,
	{"", phaseFetching}:            true,
	{phaseApplying, phaseFetching}: true,
	{phaseFetching, phaseRetiring}: true,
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
	case phaseFetching:
		return r.ImageFirst && !r.Plan.Waves[r.Wave].Surge && !r.Plan.Waves[r.Wave].Close
	case phaseSurging:
		return r.Plan.Waves[r.Wave].Surge || r.Plan.appliesFirst(r.Wave)
	case phaseComplete:
		return r.Wave+1 == len(r.Plan.Waves)
	}
	return false
}

// closeWave reports whether the current wave is the Close wave.
func (r *replacementExecution) closeWave() bool {
	return r != nil && r.Wave >= 0 && r.Wave < len(r.Plan.Waves) && r.Plan.Waves[r.Wave].Close
}

// firstTaskWave reports that no Task wave of the rollout is behind it: the
// current wave is the first, or follows the Close wave in front, which stopped
// only what left the file. A new deploy may still take such a rollout over.
func (r *replacementExecution) firstTaskWave() bool {
	return r != nil && (r.Wave == 0 || r.Wave == 1 && len(r.Plan.Waves) > 1 && r.Plan.Waves[0].Close)
}

// appliesFirst reports whether wave i is the Close wave at the end, which
// starts in "surging".
func (p ReplacementPlan) appliesFirst(i int) bool {
	return p.Waves[i].Close && i+1 == len(p.Waves)
}

// lastStopWave is the last wave that is not a Close wave, -1 if none.
func (p ReplacementPlan) lastStopWave() int {
	for i := len(p.Waves) - 1; i >= 0; i-- {
		if !p.Waves[i].Close {
			return i
		}
	}
	return -1
}

// closePending reports a deploy that only waits for its ingresses to become
// healthy before it closes the removed ones: nothing is being stopped or
// sent, so a new deploy of the app may take its place.
func (e Execution) closePending() bool {
	r := e.d.Replacement
	if !r.closeWave() || !r.is(phaseSurging) || e.d.Paused || e.d.Stopping || e.d.Closed || e.d.CompletedAt != 0 {
		return false
	}
	for _, s := range e.d.Stages {
		if s.openSend() {
			return false
		}
	}
	return true
}

// replaceable reports an unfinished deploy a new one may take the place of.
func (e Execution) replaceable() bool { return e.settledFailure() || e.closePending() }

// originalsLive reports whether the current wave's originals may still
// run: the wave is surging next to them or stopping them.
func (r *replacementExecution) originalsLive() bool {
	return r != nil && (r.Phase == phaseSurging || r.Phase == phaseFetching || r.Phase == phaseRetiring)
}

// is reports the phase; a nil replacement is in none.
func (r *replacementExecution) is(phase string) bool {
	return r != nil && r.Phase == phase
}
