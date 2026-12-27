// SPDX-License-Identifier: Apache-2.0

package webd

import (
	"context"
	"os"
	"sync"
	"testing"
	"time"
)

// The writer stops by its own clock, renews without ever creating a hold, asks
// anew once the hold is gone.
func TestWriter(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	answer := WriterAnswer{Term: 3, Seq: 7}
	p := &Presence{Writer: func(_ context.Context, do string, _, _ uint64) WriterAnswer {
		mu.Lock()
		defer mu.Unlock()
		seen = append(seen, do)
		return answer
	}}
	path := serve(t, uint32(os.Getuid()), p)
	now := time.Hour
	w := &Writer{Socket: path, Clock: func() time.Duration { mu.Lock(); defer mu.Unlock(); return now }}
	set := func(a WriterAnswer, at time.Duration) {
		mu.Lock()
		defer mu.Unlock()
		answer, now = a, at
	}
	allowed := func() bool { ok, _, _, _, _ := w.Allowed(); return ok }
	if allowed() {
		t.Fatal("writing before any hold")
	}
	w.step(t.Context())
	if ok, term, seq, _, _ := w.Allowed(); !ok || term != 3 || seq != 7 {
		t.Fatal(ok, term, seq)
	}
	// Asleep over the limit.
	set(WriterAnswer{Reason: "no-quorum"}, time.Hour+WriterValid)
	if allowed() {
		t.Fatal("writing after the limit")
	}
	w.step(t.Context())
	set(WriterAnswer{Reason: "not-holder"}, time.Hour+WriterValid)
	w.step(t.Context())
	set(WriterAnswer{Reason: "held", Node: "other"}, time.Hour+WriterValid)
	w.step(t.Context())
	if ok, _, _, node, reason := w.Allowed(); ok || node != "other" || reason != "held" {
		t.Fatal(ok, node, reason)
	}
	set(WriterAnswer{Term: 4, Seq: 1}, 2*time.Hour)
	w.step(t.Context())
	mu.Lock()
	got := seen
	mu.Unlock()
	want := []string{WriterTake, WriterRenew, WriterRenew, WriterTake, WriterTake}
	if len(got) != len(want) {
		t.Fatal(got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatal(got)
		}
	}
}

// A cluster without the rule leaves sfwd as it was.
func TestWriterOff(t *testing.T) {
	w := &Writer{Socket: serve(t, uint32(os.Getuid()), &Presence{})}
	w.step(t.Context())
	if ok, _, seq, _, _ := w.Allowed(); !ok || seq != 0 {
		t.Fatal(ok, seq)
	}
}

// Without the rule, sfcd going away for a moment stops nothing.
func TestWriterOffOutlivesRestart(t *testing.T) {
	now := time.Hour
	w := &Writer{Socket: serve(t, uint32(os.Getuid()), &Presence{}), Clock: func() time.Duration { return now }}
	w.step(t.Context())
	w.Socket += ".gone"
	now += WriterValid - time.Second
	w.step(t.Context())
	if ok, _, _, _, _ := w.Allowed(); !ok {
		t.Fatal("stopped by a restart")
	}
	now += time.Second
	if ok, _, _, _, _ := w.Allowed(); ok {
		t.Fatal("still writing without any answer")
	}
}

// A context of a turn ends when the clock runs past the hold.
func TestWriterHold(t *testing.T) {
	var mu sync.Mutex
	now := time.Hour
	w := &Writer{Socket: serve(t, uint32(os.Getuid()), &Presence{Writer: func(context.Context, string, uint64, uint64) WriterAnswer {
		return WriterAnswer{Term: 1, Seq: 1}
	}}), Clock: func() time.Duration { mu.Lock(); defer mu.Unlock(); return now }}
	if _, _, ok := w.Hold(t.Context()); ok {
		t.Fatal("a turn before any hold")
	}
	w.step(t.Context())
	ctx, cancel, ok := w.Hold(t.Context())
	defer cancel()
	if !ok {
		t.Fatal("no turn")
	}
	mu.Lock()
	now += WriterValid
	mu.Unlock()
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the turn went on")
	}
}
