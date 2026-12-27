// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"crypto/ed25519"
	"testing"

	"github.com/jay94ks/seafield/internal/schema"
)

// A down in the second surge wave: the first wave's new generation is already
// the claim, and only the running wave's keys close in two steps.
func TestDownInALaterSurgeWave(t *testing.T) {
	x := surgeFixture(t)
	first := ResourceKey("task", "tenant", "php-mysql", "web/"+srvA+"/r1")
	second := ResourceKey("task", "tenant", "php-mysql", "web/"+srvB+"/r1")
	applyReplacementWave(t, x)
	x.observe(first, true, false)
	x.sync()
	x.keep(x.a.AdvanceReplacement(x.a.Revision(), x.f.c, x.now))
	x.e, _ = x.a.Execution()
	closeSurgeWave(t, x)
	x.keep(x.a.AdvanceReplacement(x.a.Revision(), x.f.c, x.now))
	x.e, _ = x.a.Execution()
	if x.e.d.Replacement.Phase != phaseSurging || x.e.d.Replacement.Wave != 1 {
		t.Fatal("second wave did not surge")
	}
	applyReplacementWave(t, x)
	plain, err := x.a.Retire(x.a.Revision(), x.f.c, "alice", "down", "submitter", 1, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if plain.d.Retirement.Surge || !plain.SurgeDownStuck() {
		t.Fatal("a down without the feature is not seen as stuck")
	}
	x.keep(x.a.WithSurgeDown().Retire(x.a.Revision(), x.f.c, "alice", "down", "submitter", 1, nil, true))
	superseded := map[string]bool{}
	for _, target := range x.a.d.Retirement.Targets {
		if target.Superseded {
			superseded[target.Original.Step.Key] = true
		}
	}
	if !superseded[second] || superseded[first] {
		t.Fatal("superseded", superseded)
	}
	value, ok := x.a.SupersededDrain(second)
	if !ok {
		t.Fatal("no drain value")
	}
	at := x.a.target(second)
	generation := x.a.d.Retirement.Targets[at].Original.Result.Generation
	x.keep(x.a.SupersededGone(x.a.Revision(), second, ed25519.Sign(x.f.nb, schema.GoneBytes(x.f.cluster, second, generation, value))))
	at = x.a.target(second)
	if at < 0 {
		t.Fatal("the new generation has no target")
	}
	target := x.a.d.Retirement.Targets[at]
	if target.Superseded || target.Drain == nil || target.Original.Result.Generation <= generation {
		t.Fatalf("new generation target %+v", target)
	}
	if _, err := DecodeInventory(goal(x.a.d)); err != nil {
		t.Fatal("stored inventory does not decode", err)
	}
}
