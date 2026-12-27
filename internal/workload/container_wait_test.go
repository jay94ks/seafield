// SPDX-License-Identifier: Apache-2.0

package workload

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"testing"

	"github.com/moby/moby/api/types/container"

	"github.com/jay94ks/seafield/internal/observability"
	"github.com/jay94ks/seafield/internal/reconcile"
)

// A container the Engine shows paused or dead is waited on with the reason
// the deploy reports, and the wait stays a pending step.
func TestPausedAndDeadContainersAreWaitedOnWithTheirReason(t *testing.T) {
	for _, tc := range []struct {
		name  string
		state container.State
		code  string
	}{
		{"paused", container.State{Status: container.StatePaused, Paused: true}, observability.CodeContainerPaused},
		{"dead", container.State{Status: container.StateDead, Dead: true}, observability.CodeContainerDead},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := makeStartFixture(t)
			f.onStart = func() error {
				s := tc.state
				f.native.State = &s
				return io.ErrUnexpectedEOF
			}
			m, err := OpenManager(filepath.Join(t.TempDir(), "workload.db"), f.engine, f.bridge)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = m.Close() }()
			if err = m.Desired("task", 1, 1, &f.spec, 4); err != nil {
				t.Fatal(err)
			}
			if err = m.Step(context.Background(), "task"); err == nil {
				t.Fatal("the lost Start reply was accepted")
			}
			err = m.Step(context.Background(), "task")
			var wait *ContainerWaitError
			if !errors.Is(err, reconcile.ErrPending) || !errors.As(err, &wait) || wait.Code != tc.code || wait.Error() == tc.code {
				t.Fatal("the wait does not say why", err)
			}
			if f.starts != 1 {
				t.Fatal("a container in this state was started again", f.starts)
			}
		})
	}
}

// A dead container is removed by the retirement that a new deploy or an app
// down brings: nothing waits on it.
func TestDeadContainerIsRemovedByItsRetirement(t *testing.T) {
	f := makeStartFixture(t)
	f.onStart = func() error {
		f.native.State = &container.State{Running: true, Status: container.StateRunning}
		return nil
	}
	m, err := OpenManager(filepath.Join(t.TempDir(), "workload.db"), f.engine, f.bridge)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = m.Close() }()
	if err = m.Desired("task", 1, 1, &f.spec, 4); err != nil {
		t.Fatal(err)
	}
	if err = m.Step(context.Background(), "task"); err != nil {
		t.Fatal(err)
	}
	f.native.State = &container.State{Status: container.StateDead, Dead: true}
	if err = m.Desired("task", 2, 1, nil, 4); err != nil {
		t.Fatal(err)
	}
	if err = m.Step(context.Background(), "task"); err != nil || f.removes != 1 || f.stops != 0 {
		t.Fatal("the dead container was not removed", err, f.removes, f.stops)
	}
}
