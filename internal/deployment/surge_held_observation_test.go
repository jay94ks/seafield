// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"crypto/ed25519"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
)

// The owner keeps reporting the running original while a surge wave waits.
// Preparing the surge target must not leave that held fact on the stage: the
// stage is no longer held, so the fact would name a stage that is not Applied
// and every later inventory advance was refused (lab qa4yaml, w14web:
// ADVANCE_INVALID_EXECUTION OBSERVATION_STAGE_NOT_APPLIED).
func TestSurgePrepareDropsHeldOriginalObservation(t *testing.T) {
	x := surgeFixture(t)
	first := ResourceKey("task", "tenant", "php-mysql", "web/"+srvA+"/r1")
	stage, _ := x.e.Stage(first)
	if !stage.Held() {
		t.Fatal("surge target not held before prepare")
	}
	old, _ := stage.HeldSource()
	fact := Observation{Cluster: x.f.cluster, Plan: x.b.Digest(), Operation: x.e.ActiveOperation(), Key: first, Native: stage.Previous.Native, Owner: stage.Previous.Step.Owner, Command: state.Digest(*old.Command), Generation: old.Result.Generation, Revision: old.Result.Revision, Sequence: 1, At: x.now, Applied: true, Healthy: true}
	fact.Signature = ed25519.Sign(x.f.na, ObservationBytes(fact))
	x.save(x.e.Observe(x.e.Revision(), fact, x.now))
	x.sync()
	if held, _ := x.e.Stage(first); held.Observation == nil {
		t.Fatal("held original fact not kept")
	}
	// Bring its dependencies (private inputs) up first, as the runtime does.
	for changed := true; changed; {
		changed = false
		for _, step := range x.b.Steps() {
			s, _ := x.e.Stage(step.Key)
			if step.Key == first || s.Command != nil || !x.e.ReplacementAllows(step.Key) {
				continue
			}
			if _, _, err := x.e.Prepare(x.f.c, x.e.Revision(), step.Key, x.shared.Object(step.Key), x.now); err != nil {
				continue
			}
			x.completeStep(step.Key)
			x.sync()
			changed = true
		}
	}
	next, _, err := x.e.Prepare(x.f.c, x.e.Revision(), first, x.shared.Object(first), x.now)
	if err != nil {
		t.Fatal(err)
	}
	if why := next.ValidateRefusal(); why != "" {
		t.Fatal("prepared surge target fails its own check:", why)
	}
	x.keep(x.a.Advance(x.a.Revision(), next, x.shared))
	x.e, _ = x.a.Execution()
	if prepared, _ := x.e.Stage(first); prepared.Observation != nil || prepared.Command == nil {
		t.Fatal("prepared target kept the original's fact", prepared.Observation)
	}
	x.completeStep(first)
	x.sync()
	applyReplacementWave(t, x)
	x.sync()
	x.observe(first, true, false)
	x.sync()
	if !x.a.ReplacementReady(x.now) {
		t.Fatal("surge wave stuck after the held fact")
	}
}
