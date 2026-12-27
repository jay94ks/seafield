// SPDX-License-Identifier: Apache-2.0

package workload

import (
	"github.com/jay94ks/seafield/internal/observability"
	"github.com/jay94ks/seafield/internal/reconcile"
)

// ContainerWaitError is why a step waits on a container: the Engine shows it
// paused or dead, and nothing of ours ends either. It is still a pending
// step (errors.Is reconcile.ErrPending); Code is what the server reports
// for the deploy to say.
type ContainerWaitError struct{ Code string }

func (e *ContainerWaitError) Error() string {
	switch e.Code {
	case observability.CodeContainerPaused:
		return "the container is paused; resume it on the server"
	case observability.CodeContainerDead:
		return "the container is dead (its removal failed); deploy again or take the app down"
	}
	return e.Code
}

// Is makes the wait a pending step.
func (e *ContainerWaitError) Is(target error) bool { return target == reconcile.ErrPending }

// containerWait is the reason a container in the given state is waited on,
// or reconcile.ErrPending when the state passes by itself (removing).
func containerWait(paused, dead bool) error {
	switch {
	case dead:
		return &ContainerWaitError{Code: observability.CodeContainerDead}
	case paused:
		return &ContainerWaitError{Code: observability.CodeContainerPaused}
	}
	return reconcile.ErrPending
}
