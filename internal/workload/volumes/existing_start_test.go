// SPDX-License-Identifier: Apache-2.0

package volumes

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/moby/moby/api/types/container"
)

// Same real DB/SDK-over-fixture boundary as initial activation. Native states
// and permits are simulated, not real Docker or authenticated quorum evidence.
func TestExistingVolumeStartRetainsOriginalGrantAcrossLostReply(t *testing.T) {
	for _, lost := range []bool{false, true} {
		f, refs := activationBatchTest(t)
		s := f.open(t)
		ctx := context.Background()
		before := "2026-11-15T01:00:00Z"
		f.http.startRuns = false
		f.http.startHook = func() error {
			f.http.exitState = &container.State{Status: container.StateExited, StartedAt: before, FinishedAt: "2026-11-15T01:00:01Z"}
			return nil
		}
		if err := s.ActivateAll(ctx, refs); err != nil {
			t.Fatal(err)
		}
		starts, _, _, _, _ := f.http.seen()
		f.http.startHook = func() error {
			f.http.exitState = &container.State{Status: container.StateExited, StartedAt: "2026-11-15T01:01:00Z", FinishedAt: "2026-11-15T01:01:01Z"}
			return nil
		}
		f.http.loseStart = lost
		markers := 0
		err := s.StartExisting(ctx, refs, f.http.value.ID, before, func() error { markers++; return nil })
		startsNow, _, _, _, _ := f.http.seen()
		if lost && err == nil || !lost && err != nil || markers != 1 || startsNow != starts+1 {
			t.Fatal("unexpected repeated Start", lost, err, markers, startsNow)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		s = f.open(t)
		if lost {
			if err := s.ActivateAll(ctx, refs); !errors.Is(err, reconcile.ErrPending) {
				t.Fatal("initial recovery consumed repeated Start grant", err)
			}
		}
		if err := s.RecoverExistingStart(ctx, refs, f.http.value.ID, before); err != nil {
			t.Fatal(err)
		}
		if f.http.starts != starts+1 || markers != 1 {
			t.Fatal("recovery sent another Start")
		}
		if err := s.InspectAll(ctx, refs, f.http.value.ID); err != nil {
			t.Fatal("repeated Start lost original ownership", err)
		}
		for _, ref := range refs {
			cp, err := s.Checkpoint(ref)
			if err != nil || cp.Starting != nil {
				t.Fatal("original grant not settled", cp, err)
			}
			native, err := f.native.View(ref.NativeKey)
			if err != nil || len(native.Consumers) != 1 {
				t.Fatal("original pin changed", native.Consumers, err)
			}
		}
		// A failed start-sent save is positive no dispatch in this call.
		stamp := f.http.exitState.StartedAt
		injected := errors.New("marker sync failed")
		if err := s.StartExisting(ctx, refs, f.http.value.ID, stamp, func() error { return injected }); !errors.Is(err, injected) || f.http.starts != starts+1 {
			t.Fatal("SDK called before marker sync", err)
		}
		if err := s.InspectAll(ctx, refs, f.http.value.ID); err != nil {
			t.Fatal("unsent grant stranded original", err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

// An engine refusal releases the grant at once; a Start whose sender is gone
// and that never ran is released by AbandonExistingStart once the native
// still shows the StartedAt from before it.
func TestExistingVolumeStartRefusedOrAbandonedReleasesGrant(t *testing.T) {
	for _, refused := range []bool{true, false} {
		f, refs := activationBatchTest(t)
		s := f.open(t)
		ctx := context.Background()
		before := "2026-11-15T01:00:00Z"
		f.http.startRuns = false
		f.http.startHook = func() error {
			f.http.exitState = &container.State{Status: container.StateExited, StartedAt: before, FinishedAt: "2026-11-15T01:00:01Z"}
			return nil
		}
		if err := s.ActivateAll(ctx, refs); err != nil {
			t.Fatal(err)
		}
		if refused {
			f.http.startHook = func() error { return errors.New("runc create failed: container with given ID already exists") }
		} else {
			f.http.startHook = nil
			f.http.loseStart = true // no answer, and the Start never ran
		}
		err := s.StartExisting(ctx, refs, f.http.value.ID, before, func() error { return nil })
		if refused != errors.Is(err, ErrStartRefused) || err == nil {
			t.Fatal("Start error", refused, err)
		}
		if !refused {
			if err = s.RecoverExistingStart(ctx, refs, f.http.value.ID, before); !errors.Is(err, reconcile.ErrPending) {
				t.Fatal("not-started Start settled as started", err)
			}
			generation := refs[0].Consumer.Generation
			if err = s.AbandonExistingStart(ctx, refs, f.http.value.ID, before, generation+1); !errors.Is(err, ErrActivation) {
				t.Fatal("another generation's grant released", err)
			}
			// It started after all: a changed StartedAt is left to Recover.
			f.http.exitState = &container.State{Status: container.StateExited, StartedAt: "2026-11-15T01:05:00Z", FinishedAt: "2026-11-15T01:05:01Z"}
			if err = s.AbandonExistingStart(ctx, refs, f.http.value.ID, before, generation); !errors.Is(err, reconcile.ErrPending) {
				t.Fatal("a started Start was abandoned", err)
			}
			for _, ref := range refs {
				if cp, err := s.Checkpoint(ref); err != nil || cp.Starting == nil {
					t.Fatal("grant released without abandon", cp, err)
				}
			}
			f.http.exitState = &container.State{Status: container.StateExited, StartedAt: before, FinishedAt: "2026-11-15T01:00:01Z"}
			if err = s.AbandonExistingStart(ctx, refs, f.http.value.ID, before, generation); err != nil {
				t.Fatal(err)
			}
		}
		for _, ref := range refs {
			cp, err := s.Checkpoint(ref)
			if err != nil || cp.Starting != nil {
				t.Fatal("grant kept", refused, cp, err)
			}
		}
		if err := s.InspectAll(ctx, refs, f.http.value.ID); err != nil {
			t.Fatal("original lost", refused, err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

// lostStartFixture leaves a sent Start with no answer, holding its grant.
func lostStartFixture(t *testing.T) (*activationFixture, *Activations, []Activation, string) {
	t.Helper()
	f, refs := activationBatchTest(t)
	s := f.open(t)
	t.Cleanup(func() { _ = s.Close() })
	ctx := context.Background()
	before := "2026-11-15T01:00:00Z"
	f.http.startRuns = false
	f.http.startHook = func() error {
		f.http.exitState = &container.State{Status: container.StateExited, StartedAt: before, FinishedAt: "2026-11-15T01:00:01Z"}
		return nil
	}
	if err := s.ActivateAll(ctx, refs); err != nil {
		t.Fatal(err)
	}
	f.http.startHook = nil
	f.http.loseStart = true
	if err := s.StartExisting(ctx, refs, f.http.value.ID, before, func() error { return nil }); err == nil {
		t.Fatal("lost Start answered")
	}
	return f, s, refs, before
}

func holdsGrant(t *testing.T, s *Activations, refs []Activation) bool {
	t.Helper()
	held := 0
	for _, ref := range refs {
		cp, err := s.Checkpoint(ref)
		if err != nil {
			t.Fatal(err)
		}
		if cp.Starting != nil {
			held++
		}
	}
	if held != 0 && held != len(refs) {
		t.Fatal("grant held on some volumes only", held)
	}
	return held != 0
}

// ReleaseLostStart touches only the Starting this Task generation's own
// consumer holds: not another generation's, not another lease's, and with
// none held it does nothing.
func TestReleaseLostStartReleasesOnlyThisConsumersGrant(t *testing.T) {
	_, s, refs, _ := lostStartFixture(t)
	generation := refs[0].Consumer.Generation
	if err := s.ReleaseLostStart(refs, generation, reconcile.EffectUnknown); !errors.Is(err, ErrActivation) {
		t.Fatal("unknown outcome accepted", err)
	}
	if err := s.ReleaseLostStart(refs, generation+1, reconcile.EffectNotApplied); err != nil || !holdsGrant(t, s, refs) {
		t.Fatal("another generation released the grant", err)
	}
	leased := slices.Clone(refs)
	for i := range leased {
		leased[i].Consumer.Lease.Token++
	}
	if err := s.ReleaseLostStart(leased, generation, reconcile.EffectNotApplied); err != nil || !holdsGrant(t, s, refs) {
		t.Fatal("another lease released the grant", err)
	}
	for range 2 { // the second finds none held: a no-op
		if err := s.ReleaseLostStart(refs, generation, reconcile.EffectNotApplied); err != nil || holdsGrant(t, s, refs) {
			t.Fatal("grant kept", err)
		}
	}
}

// Bindings that no longer describe the sent Start (stopped, closed,
// released, another native) answer ErrActivation to both recoveries; the
// container's facts then release the grant as Applied or NotApplied, and
// nothing else changes it.
func TestLostStartBindingsReleaseByContainerFacts(t *testing.T) {
	for _, moved := range []string{"stopped", "closed", "released", "other-native"} {
		for _, outcome := range []reconcile.Outcome{reconcile.EffectApplied, reconcile.EffectNotApplied, reconcile.EffectUnknown} {
			f, s, refs, before := lostStartFixture(t)
			for _, ref := range refs {
				e, err := s.entry(ref, false)
				if err != nil {
					t.Fatal(err)
				}
				e.mu.Lock()
				d := copyActivation(e.disk)
				b := &d.Bindings[bindingIndex(d, ref)]
				switch moved {
				case "stopped":
					b.StopSent = true
				case "closed":
					b.Closed = true
				case "released":
					b.Released = true
				case "other-native":
					b.NativeID = strings.Repeat("f", 64)
				}
				e.setDisk(d, e.gate)
				e.mu.Unlock()
			}
			ctx := context.Background()
			if err := s.RecoverExistingStart(ctx, refs, f.http.value.ID, before); !errors.Is(err, ErrActivation) {
				t.Fatal(moved, "recover", err)
			}
			if err := s.AbandonExistingStart(ctx, refs, f.http.value.ID, before, refs[0].Consumer.Generation); !errors.Is(err, ErrActivation) {
				t.Fatal(moved, "abandon", err)
			}
			if outcome != reconcile.EffectUnknown {
				if err := s.ReleaseLostStart(refs, refs[0].Consumer.Generation, outcome); err != nil {
					t.Fatal(moved, outcome, err)
				}
			}
			if holdsGrant(t, s, refs) != (outcome == reconcile.EffectUnknown) {
				t.Fatal(moved, outcome, "grant not settled by the container's facts")
			}
		}
	}
}
