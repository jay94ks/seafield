// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"testing"

	"github.com/moby/moby/api/types/container"
)

func TestStartableIsOnlyNeverStartedCreatedAndNotAClosureWitness(t *testing.T) {
	created := container.State{Status: container.StateCreated, StartedAt: "0001-01-01T00:00:00Z", FinishedAt: "0001-01-01T00:00:00Z"}
	if !ContainerStartable(&created) || ObserveContainerExit(&created) != nil {
		t.Fatal("never-started state confused with terminal execution")
	}
	for _, change := range []func(*container.State){
		func(s *container.State) { s.Status = container.StateExited },
		func(s *container.State) { s.Status = container.StateDead },
		func(s *container.State) { s.Status = "" },
		func(s *container.State) { s.StartedAt = "2026-11-14T01:00:00Z" },
		func(s *container.State) { s.FinishedAt = "2026-11-14T01:00:00Z" },
		func(s *container.State) { s.StartedAt = "bad timestamp" },
		func(s *container.State) { s.Error = "start error" },
		func(s *container.State) { s.Running = true },
		func(s *container.State) { s.Paused = true },
		func(s *container.State) { s.Restarting = true },
		func(s *container.State) { s.OOMKilled = true },
		func(s *container.State) { s.Pid = 1 },
		func(s *container.State) { s.ExitCode = 1 },
	} {
		changed := created
		change(&changed)
		if ContainerStartable(&changed) {
			t.Fatal("ambiguous/terminal native became a new Start precondition")
		}
	}
	if ContainerStartable(nil) {
		t.Fatal("missing state is not created")
	}
}

// A Start that fails after an earlier run leaves State.Error set and keeps the
// exited status and the last run's timestamps (dockerd also turns a zero
// ExitCode into 128). That is still the exit of the last run; a failed first
// Start has no run and is not an exit.
func TestFailedStartKeepsLastRunExit(t *testing.T) {
	failed := container.State{Status: container.StateExited, Error: "runc create failed: container with given ID already exists", ExitCode: 128, StartedAt: "2026-11-30T13:35:32.02435155Z", FinishedAt: "2026-11-30T21:24:17.293895684Z"}
	got := ObserveContainerExit(&failed)
	if got == nil || got.Code != 128 || ContainerStartable(&failed) {
		t.Fatal("failed restart hid the last run's exit", got)
	}
	first := container.State{Status: container.StateCreated, Error: failed.Error, ExitCode: 128, StartedAt: "0001-01-01T00:00:00Z", FinishedAt: "0001-01-01T00:00:00Z"}
	if ObserveContainerExit(&first) != nil {
		t.Fatal("a failed first Start became an exit")
	}
	first.Status = container.StateExited
	if ObserveContainerExit(&first) != nil {
		t.Fatal("an exit without a run was observed")
	}
}
