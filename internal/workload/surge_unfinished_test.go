// SPDX-License-Identifier: Apache-2.0

package workload

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/moby/moby/api/types/container"
)

// refusedApply stands for a command that lost the permit it needs.
type refusedApply struct{}

var errRefusedApply = errors.New("current app read denied")

func (refusedApply) Execute(context.Context, string, reconcile.Operation) (reconcile.Outcome, error) {
	return 0, errRefusedApply
}
func (refusedApply) Recover(context.Context, string, reconcile.Operation) (reconcile.Outcome, error) {
	return 0, errRefusedApply
}

// unfinished is a manager whose generation 1 has a dispatched Apply nobody
// permits any more.
func unfinished(t *testing.T, f *startFixture) *Manager {
	t.Helper()
	m, err := OpenManager(filepath.Join(t.TempDir(), "workload.db"), f.engine, f.bridge)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	m.driver.Authority = func(context.Context, string, reconcile.Operation) error { return errRefusedApply }
	if err = m.Desired("task", 5, 1, &f.spec, 8); err != nil {
		t.Fatal(err)
	}
	if err = m.journal.Step(context.Background(), "task", refusedApply{}); !errors.Is(err, errRefusedApply) {
		t.Fatal(err)
	}
	return m
}

// An Apply that left a container and cannot finish is moved aside and turned
// round, and the next generation can take the key.
func TestStepAbandonedTurnsAnApplyWithAContainerRound(t *testing.T) {
	f := makeStartFixture(t)
	m := unfinished(t, f)
	ctx := context.Background()
	f.listItems = []container.Summary{{ID: f.native.ID}}
	parked, err := m.StepAbandoned(ctx, "task", 1)
	if err != nil || !parked {
		t.Fatal("not parked:", parked, err)
	}
	// The Task object may not have moved past the revision the Apply had.
	if err = m.RetireParked(ctx, "task", 5, 1); err != nil {
		t.Fatal(err)
	}
	// The fixture's list does not follow the removal.
	f.listItems = nil
	if gone, err := m.ParkedGone(ctx, "task", 1); err != nil || !gone {
		t.Fatal("not gone", gone, err)
	}
	if err = m.Desired("task", 6, 2, &f.spec, 8); err != nil {
		t.Fatal("the next generation is refused:", err)
	}
}

// An Apply that never made a container is settled as not applied from what the
// engine shows, without a create and without a permit.
func TestStepAbandonedSettlesAnApplyWithoutAContainer(t *testing.T) {
	f := makeStartFixture(t)
	m := unfinished(t, f)
	f.gone = true
	parked, err := m.StepAbandoned(context.Background(), "task", 1)
	if parked || err != nil || f.creates != 0 {
		t.Fatal("not settled:", parked, err, f.creates)
	}
	r, err := m.View("task")
	if err != nil || !NeverStarted(r, 1) {
		t.Fatal("the create is still on record:", r.State.Pending, err)
	}
	if err = m.ParkNeverStarted("task", 1); err != nil {
		t.Fatal(err)
	}
	if err = m.RetireParked(context.Background(), "task", 5, 1); err != nil {
		t.Fatal(err)
	}
	if gone, err := m.ParkedGone(context.Background(), "task", 1); err != nil || !gone {
		t.Fatal("not gone", gone, err)
	}
}
