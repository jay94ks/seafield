// SPDX-License-Identifier: Apache-2.0

package app

import (
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/ingress"
)

// A surge original stays proven drained after the listener dropped it, for as
// long as the listener serves the new generation and keeps nothing of the old.
func TestListenerDroppedSurgeOriginalStaysDrained(t *testing.T) {
	const key = "workload/task/shop/web/gw/n/r1"
	stage := deployment.StageRecord{Previous: &deployment.Claim{Result: state.Result{Generation: 7, Revision: 9}}, Result: &state.Result{Generation: 12, Revision: 12}}
	row := func(generation uint64) ingress.BackendObservation {
		return ingress.BackendObservation{Task: key, Generation: generation, Revision: generation}
	}
	taken := func(change func(*deployment.AbandonedGeneration)) deployment.StageRecord {
		s := stage
		s.Abandoned = &deployment.AbandonedGeneration{Result: state.Result{Generation: 3, Revision: 4}}
		change(s.Abandoned)
		return s
	}
	open := taken(func(*deployment.AbandonedGeneration) {})
	retiring := taken(func(g *deployment.AbandonedGeneration) { g.Retiring = true })
	closed := taken(func(g *deployment.AbandonedGeneration) { g.Gone = []byte{1} })
	cleaned := taken(func(g *deployment.AbandonedGeneration) { g.Cleanup = 2 })
	rows := func(generations ...uint64) (out []ingress.BackendObservation) {
		for _, g := range generations {
			out = append(out, row(g))
		}
		return
	}
	for _, c := range []struct {
		name         string
		stage        deployment.StageRecord
		served, held []uint64
		want         uint64 // generation proven drained, 0 for none
	}{
		{"surge original dropped, new one serving", stage, []uint64{12}, []uint64{12}, 7},
		{"surge original still held", stage, []uint64{12}, []uint64{7, 12}, 0},
		{"new one not serving yet", stage, nil, nil, 0},
		{"abandoned open", open, []uint64{12}, []uint64{12}, 3},
		{"abandoned retiring", retiring, []uint64{12}, []uint64{12}, 3},
		{"abandoned open and still held", open, []uint64{12}, []uint64{3, 12}, 0},
		{"abandoned closed, original dropped", closed, []uint64{12}, []uint64{12}, 7},
		{"abandoned cleaned up, original dropped", cleaned, []uint64{12}, []uint64{12}, 7},
		{"abandoned closed, original still held", closed, []uint64{12}, []uint64{7, 12}, 0},
	} {
		left, ok := leftGeneration(c.stage, key, ingress.Observation{Ready: true, Backends: rows(c.served...), HeldBackends: rows(c.held...)})
		if ok != (c.want != 0) || ok && left.Generation != c.want {
			t.Errorf("%s: drained=%v generation=%d, want %d", c.name, ok, left.Generation, c.want)
		}
	}
}
