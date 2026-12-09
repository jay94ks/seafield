// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"time"

	"github.com/moby/moby/api/types/container"
)

// ContainerExit is a positive process observation, not a writer fence or a
// proof that separately launched execs and all descendants have terminated.
type ContainerExit struct {
	Code                  int
	StartedAt, FinishedAt int64 // Unix nanoseconds of the inspected original
}

func (e ContainerExit) Valid() bool {
	return e.Code >= 0 && e.Code <= 255 && e.StartedAt > 0 && e.FinishedAt >= e.StartedAt
}

// ContainerStartable is a native precondition only, never proof that a prior
// dispatched Start was not executed. Owners still need their original journal.
func ContainerStartable(state *container.State) bool {
	if state == nil || state.Status != container.StateCreated || state.Running || state.Paused || state.Restarting || state.Dead || state.OOMKilled || state.Pid != 0 || state.Error != "" || state.ExitCode != 0 {
		return false
	}
	for _, value := range []string{state.StartedAt, state.FinishedAt} {
		if value == "" {
			continue
		}
		when, err := time.Parse(time.RFC3339Nano, value)
		if err != nil || !when.IsZero() {
			return false
		}
	}
	return true
}

// ContainerStartFailed reports a created container whose Start failed
// before any run: the Engine kept the error (and exit code 128) but never
// set a start or finish time. No process ran, so Start may be sent again
// (lab 2026-12-07, b5a/a2: a Start that failed while its bridge had lost
// its address pool left the Task waiting forever, as ContainerStartable
// refuses a state with an error).
func ContainerStartFailed(state *container.State) bool {
	if state == nil || state.Status != container.StateCreated || state.Running || state.Paused || state.Restarting || state.Dead || state.OOMKilled || state.Pid != 0 || state.Error == "" {
		return false
	}
	for _, value := range []string{state.StartedAt, state.FinishedAt} {
		if value == "" {
			continue
		}
		when, err := time.Parse(time.RFC3339Nano, value)
		if err != nil || !when.IsZero() {
			return false
		}
	}
	return true
}

// ObserveContainerExit never turns Running=false or a default exit code into
// an execution receipt. Both Engine timestamps and the exited state are needed.
//
// State.Error does not hide an exit. The Engine sets it when a later Start
// fails (for example "runc create failed") and keeps the exited status and
// the timestamps of the last run that did execute; only a successful Start
// clears it. A Start that failed before any run leaves StartedAt zero, which
// is still refused below.
func ObserveContainerExit(state *container.State) *ContainerExit {
	if state == nil || state.Status != container.StateExited || state.Running || state.Paused || state.Restarting || state.Dead || state.OOMKilled || state.Pid != 0 || state.ExitCode < 0 || state.ExitCode > 255 {
		return nil
	}
	started, err := time.Parse(time.RFC3339Nano, state.StartedAt)
	if err != nil || started.IsZero() {
		return nil
	}
	finished, err := time.Parse(time.RFC3339Nano, state.FinishedAt)
	if err != nil || finished.IsZero() || finished.Before(started) {
		return nil
	}
	e := ContainerExit{Code: state.ExitCode, StartedAt: started.UnixNano(), FinishedAt: finished.UnixNano()}
	if !e.Valid() || !time.Unix(0, e.StartedAt).Equal(started) || !time.Unix(0, e.FinishedAt).Equal(finished) {
		return nil
	}
	return &e
}
