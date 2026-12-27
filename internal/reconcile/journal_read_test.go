// SPDX-License-Identifier: Apache-2.0

package reconcile

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// heldDriver stays inside its native call until it is let go, as a
// container's stop does for its whole grace period.
type heldDriver struct {
	entered, leave chan struct{}
}

func (d *heldDriver) Execute(context.Context, string, Operation) (Outcome, error) {
	d.entered <- struct{}{}
	<-d.leave
	return EffectApplied, nil
}

func (d *heldDriver) Recover(context.Context, string, Operation) (Outcome, error) {
	return EffectUnknown, nil
}

func TestJournalReadersDoNotWaitForANativeCall(t *testing.T) {
	j, err := OpenJournal(filepath.Join(t.TempDir(), "module.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	want := func(key string, d Desired) {
		t.Helper()
		if err := j.Desired(key, d, 2); err != nil {
			t.Fatal(err)
		}
	}
	d := &heldDriver{entered: make(chan struct{}), leave: make(chan struct{})}
	step := func(key string, during func()) {
		t.Helper()
		done := make(chan error, 1)
		go func() { done <- j.Step(context.Background(), key, d) }()
		select {
		case <-d.entered:
		case err := <-done:
			t.Fatal("no native call", err)
		}
		if during != nil {
			read := make(chan struct{})
			go func() {
				defer close(read)
				during()
			}()
			select {
			case <-read:
			case <-time.After(5 * time.Second):
				t.Error("a reader waited for the native call")
			}
		}
		d.leave <- struct{}{}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	want("other", Desired{Revision: 1, Resource: Resource{Present: true, Generation: 1, Spec: "other"}})
	step("other", nil)
	want("task", Desired{Revision: 1, Resource: Resource{Present: true, Generation: 1, Spec: "task"}})
	for _, kind := range []Kind{Apply, Remove} {
		if kind == Remove {
			want("task", Desired{Revision: 2, Retiring: 1})
		}
		step("task", func() {
			if keys := j.Keys(); !slices.Equal(keys, []string{"other", "task"}) {
				t.Errorf("keys %v", keys)
			}
			if r, err := j.Read("other"); err != nil || !r.State.Applied.Present || r.State.Pending != nil {
				t.Errorf("other: %+v %v", r.State, err)
			}
			// The call that runs is named: its result is not taken as known.
			if r, err := j.Read("task"); err != nil || r.State.Pending == nil || r.State.Pending.Kind != kind || r.State.Applied.Present != (kind == Remove) {
				t.Errorf("task: %+v %v", r.State, err)
			}
			if rows := j.inspect("module.db"); len(rows) != 2 {
				t.Errorf("rows %v", rows)
			}
		})
	}
	if r, err := j.Read("task"); err != nil || r.State.Pending != nil || r.State.Applied.Present {
		t.Fatalf("after the calls: %+v %v", r.State, err)
	}
}
