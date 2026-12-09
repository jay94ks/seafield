// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/engine"
)

// ObserveRefusal names the check Observe fails, from the same rules: the
// lab jay4 case was a signed exit 255 followed by the Engine's rewrite to
// 128 for the same run, refused with no reason on every pass.
func TestObserveRefusalNamesTheFailingCheck(t *testing.T) {
	x := completionFixture(t)
	db := ResourceKey("task", "tenant", "php-mysql", "db")
	x.before(db)
	x.completeStep(db)
	x.completeStep(ResourceKey("inputs", "tenant", "php-mysql", "db"))
	first := x.observation(db, false, false)
	first.Exit = &engine.ContainerExit{Code: 255, StartedAt: 50_000_000_000, FinishedAt: 99_000_000_000}
	first = signCompletion(x, first)
	if why := x.e.ObserveRefusal(x.e.Revision(), first, x.now); why != "" {
		t.Fatal("a valid first exit was refused:", why)
	}
	x.save(x.e.Observe(x.e.Revision(), first, x.now))

	if why := x.e.ObserveRefusal(x.e.Revision(), first, x.now); why != "" {
		t.Fatal("repeating the stored fact was refused:", why)
	}
	next := first
	next.Sequence++
	next.Exit = &engine.ContainerExit{Code: 128, StartedAt: 50_000_000_000, FinishedAt: 99_000_000_000}
	next = signCompletion(x, next)
	if why := x.e.ObserveRefusal(x.e.Revision(), next, x.now); why != "EXIT_TRANSITION" {
		t.Fatal("rewritten exit of the same run named", why)
	}
	if _, err := x.e.Observe(x.e.Revision(), next, x.now); err == nil {
		t.Fatal("Observe accepted what ObserveRefusal refused")
	}
	kept := first
	kept.Sequence++
	kept = signCompletion(x, kept)
	if why := x.e.ObserveRefusal(x.e.Revision(), kept, x.now); why != "" {
		t.Fatal("the kept signed exit was refused:", why)
	}
	forged := kept
	forged.Signature = append([]byte(nil), kept.Signature...)
	forged.Signature[0] ^= 1
	if why := x.e.ObserveRefusal(x.e.Revision(), forged, x.now); why != "SIGNATURE" {
		t.Fatal("bad signature named", why)
	}
	if why := x.e.ObserveRefusal(x.e.Revision()+1, kept, x.now); why != "REVISION" {
		t.Fatal("stale revision named", why)
	}
}

// PrepareRefusal names the bare checks Prepare refuses without a code.
func TestPrepareRefusalNamesPausedAndUnknownStage(t *testing.T) {
	x := completionFixture(t)
	db := ResourceKey("task", "tenant", "php-mysql", "db")
	if why := x.e.PrepareRefusal(db); why != "" {
		t.Fatal("a fresh stage was refused:", why)
	}
	if why := x.e.PrepareRefusal("workload/task/none"); why != "NO_STAGE" {
		t.Fatal("unknown stage named", why)
	}
	for _, actor := range []string{"submitter", "alice"} {
		paused, err := x.e.Pause(x.f.c, actor, x.e.Revision(), true)
		if err != nil {
			continue
		}
		if why := paused.PrepareRefusal(db); why != "PAUSED" {
			t.Fatal("paused execution named", why)
		}
		if _, _, err := paused.Prepare(x.f.c, paused.Revision(), db, state.Object{}, x.now); err == nil {
			t.Fatal("Prepare accepted what PrepareRefusal refused")
		}
		return
	}
	t.Fatal("no fixture actor may pause")
}
