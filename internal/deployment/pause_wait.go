// SPDX-License-Identifier: Apache-2.0

package deployment

import "github.com/jay94ks/seafield/internal/cluster/state"

// waveNodes are the servers wave i stops, starts or replaces something on.
func (a Inventory) waveNodes(e Execution, i int) []string {
	wave := e.d.Replacement.Plan.Waves[i]
	nodes := []string{wave.Node}
	for _, ref := range wave.Targets {
		if at := a.claim(ref.Key); at >= 0 {
			nodes = append(nodes, a.d.Claims[at].Step.Node)
		}
	}
	for _, key := range wave.Tasks {
		if at := e.index(key); at >= 0 {
			nodes = append(nodes, e.d.Plan.Steps[at].Node)
		}
	}
	return nodes
}

func firstNode(nodes []string, is func(string) bool) string {
	for _, node := range nodes {
		if node != "" && is(node) {
			return node
		}
	}
	return ""
}

// NextWaveNode is the first paused server the next advance of the replacement
// would stop or start something on: the wave after an applied one, or the wave
// whose images are being fetched. "" lets the advance go.
func (a Inventory) NextWaveNode(paused func(string) bool) string {
	e, ok := a.Execution()
	if !ok || e.d.Replacement == nil {
		return ""
	}
	next := e.d.Replacement.Wave
	switch {
	case e.d.Replacement.is(phaseApplying):
		next++
	case !e.d.Replacement.is(phaseFetching):
		return ""
	}
	if next >= len(e.d.Replacement.Plan.Waves) {
		return ""
	}
	return firstNode(a.waveNodes(e, next), paused)
}

// HeldRetirementNode is the paused server that keeps the current wave's
// original on server own from being stopped, or "". A wave of which nothing
// has stopped is held as a whole; after that only a paused server holds its
// own originals.
func (a Inventory) HeldRetirementNode(own string, paused func(string) bool) string {
	if paused(own) {
		return own
	}
	e, ok := a.Execution()
	if !ok || e.d.Replacement == nil || !e.d.Replacement.is(phaseRetiring) || a.d.Retirement == nil {
		return ""
	}
	for _, target := range a.d.Retirement.Targets {
		if target.Closed {
			return ""
		}
	}
	return firstNode(a.waveNodes(e, e.d.Replacement.Wave), paused)
}

// PausedNode is a paused server the unfinished deploy waits for, or "".
func (a Inventory) PausedNode(paused func(string) bool) string {
	e, ok := a.Execution()
	if !ok || e.d.CompletedAt != 0 || e.d.Stopping || e.d.Closed {
		return ""
	}
	if node := a.NextWaveNode(paused); node != "" {
		return node
	}
	if node := a.HeldRetirementNode("", paused); node != "" {
		return node
	}
	for i, step := range e.d.Plan.Steps {
		if e.d.Stages[i].Result == nil && e.d.Stages[i].Command == nil && step.Node != "" && paused(step.Node) && e.replacementAllows(i) {
			return step.Node
		}
	}
	return ""
}

// ClaimNode is a paused server the app runs something on, or "".
func (a Inventory) ClaimNode(paused func(string) bool) string {
	nodes := make([]string, 0, len(a.d.Claims))
	for _, claim := range a.d.Claims {
		nodes = append(nodes, claim.Step.Node)
	}
	return firstNode(nodes, paused)
}

// NodeUntouched reports a server on which the deploy changes nothing: every
// step it has there leaves its object, read by object, as it is.
func (e Execution) NodeUntouched(node string, object func(string) state.Object) bool {
	for i, step := range e.d.Plan.Steps {
		if step.Node != node || e.d.Stages[i].Result != nil {
			continue
		}
		value, err := e.commandValue(i)
		if base := object(step.Key); err != nil || e.surgeTarget(i) || !base.Present || base.Value != value {
			return false
		}
	}
	return true
}
