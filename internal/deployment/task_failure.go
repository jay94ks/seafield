// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"errors"
	"fmt"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/workload"
)

// A Task whose committed recipe can never run on its digest-pinned image
// ends its deployment as Failed. Its owner says so with one signed
// observation that carries a Failure code and no native container. Retrying
// cannot help: the goal and the image are both fixed for this operation, and
// each retry would read the image source again.
const (
	FailureProcessUser    = "PROCESS_USER"
	FailureProcessInvalid = "PROCESS_INVALID"
	FailureProcessVolume  = "PROCESS_VOLUME"
	// FailureImage*: the deploy could not resolve the Task's image tag and
	// the server has no copy it may use instead (execution_images.go).
	FailureImageUnreachable = "IMAGE_UNREACHABLE"
	FailureImageNotFound    = "IMAGE_NOT_FOUND"
	FailureImageUntrusted   = "IMAGE_UNTRUSTED"
	FailureImageDenied      = "IMAGE_DENIED"
	FailureImageRevoked     = "IMAGE_SOURCE_REVOKED"
	// FailureImageDisabled: the workspace turned the cluster registry off.
	FailureImageDisabled = "IMAGE_SOURCE_DISABLED"
	FailureImageInvalid  = "IMAGE_INVALID"
	// FailureRoot*: a root-mode Task on a server whose node.yaml does not
	// allow its tenant, or with no grant (devel/design/root-containers.md).
	FailureRootNotAllowed = "ROOT_NOT_ALLOWED"
	FailureRootNotGranted = "ROOT_NOT_GRANTED"
)

// ImageFailure is the Task failure code for an unresolved tag.
func ImageFailure(code string) string {
	switch code {
	case "UNREACHABLE":
		return FailureImageUnreachable
	case "NOT_FOUND":
		return FailureImageNotFound
	case "UNTRUSTED":
		return FailureImageUntrusted
	case "DENIED":
		return FailureImageDenied
	case "SOURCE_REVOKED":
		return FailureImageRevoked
	case "SOURCE_DISABLED":
		return FailureImageDisabled
	}
	return FailureImageInvalid
}

// PreparationFailure names a permanent Task preparation error, or "" for an
// error that a later pass may not meet (an unreachable source, a missing
// permit, a cancelled context).
func PreparationFailure(err error) string {
	switch {
	case errors.Is(err, workload.ErrProcessUser):
		return FailureProcessUser
	case errors.Is(err, workload.ErrProcessVolume):
		return FailureProcessVolume
	case errors.Is(err, workload.ErrRootNotAllowed):
		return FailureRootNotAllowed
	case errors.Is(err, workload.ErrRootNotGranted):
		return FailureRootNotGranted
	case errors.Is(err, workload.ErrProcess):
		return FailureProcessInvalid
	}
	return ""
}

func failureText(code string) string {
	switch code {
	case FailureProcessUser:
		return "the image runs as root or a named user; set the service's user: to a non-zero UID:GID"
	case FailureProcessVolume:
		return "the image declares a VOLUME the service does not mount; mount a volume or tmpfs at that path (the server log names it)"
	case FailureProcessInvalid:
		return "the image's execution configuration is invalid or unsupported (the server log says which part)"
	case FailureRootNotAllowed:
		return "this node's node.yaml containers.root does not allow root containers for the tenant"
	case FailureRootNotGranted:
		return "root containers are not granted to the tenant on this node"
	case FailureImageUnreachable:
		return "the image registry could not be reached and this server has no copy of the tag"
	case FailureImageNotFound:
		return "the registry has no such tag or image and this server has no copy of it"
	case FailureImageUntrusted:
		return "the workspace's image sources do not trust this image"
	case FailureImageDenied:
		return "the registry refused to give the image"
	case FailureImageRevoked:
		return "the image's registry source was removed or turned off"
	case FailureImageDisabled:
		return "the workspace turned off the cluster registry that serves this image"
	case FailureImageInvalid:
		return "the image reference or manifest is invalid or unsupported"
	}
	return ""
}

// validFailureObservation is the only shape a Failure fact takes: a Task
// stage of this operation, no container, nothing applied or held.
func (e Execution) validFailureObservation(i int, o Observation) bool {
	if o.Failure == "" {
		return true
	}
	s := e.d.Stages[i]
	return failureText(o.Failure) != "" && e.d.Plan.Steps[i].Kind == "task" && !s.Held() && o.Native == NeverObservedNative && !o.Applied && !o.Healthy && !o.Released && !o.Stopped && !o.Gone && !o.Retained && o.Pins == 0 && o.Exit == nil && o.TaskFact == nil && o.LogDriver == "" && o.AppChecks == nil && o.Restart == nil && o.StartedAt == 0 && len(o.IngressBackends) == 0 && len(o.IngressDrained) == 0
}

// validFailureTransition keeps a Failure final: after it the owner may only
// repeat it or, on stop, report the Task released.
func validFailureTransition(old, o Observation) bool {
	if old.Failure != "" {
		return o.Released || o.Failure == old.Failure
	}
	return o.Failure == ""
}

func stageFailed(s StageRecord) bool {
	return s.Result != nil && s.Result.Code != state.Applied || s.Observation != nil && s.Observation.Failure != ""
}

func (e Execution) failed() bool {
	for _, s := range e.d.Stages {
		if stageFailed(s) {
			return true
		}
	}
	return false
}

// Failures says, for status only, which Tasks could not start and why.
func (e Execution) Failures(limit int) []string {
	var out []string
	for i, s := range e.d.Stages {
		if s.Observation == nil || s.Observation.Failure == "" {
			continue
		}
		if len(out) == limit {
			return append(out, "...")
		}
		step := e.d.Plan.Steps[i]
		out = append(out, fmt.Sprintf("%s on %s cannot start: %s", step.Key, step.Node, failureText(s.Observation.Failure)))
	}
	return out
}

// openSend reports a stage whose command is sent or waiting to be sent: a
// pending journal entry, a resend not yet sent, or a command without a result.
// A resend that went out is history once the stage has its result.
func (s StageRecord) openSend() bool {
	return s.Journal.Pending != nil || s.Replay != nil && !s.Replay.Dispatched || s.Command != nil && !s.Noop && s.Result == nil
}

// settledFailure reports a Failed execution that nothing is still sending
// or holding: no submission without its result, no explicit resend, no
// original kept for a replacement. A new deploy of the same app may replace
// it ("fix it and deploy again"); what its applied steps created stays in
// the Inventory claims, so the new plan is diffed against it as after any
// finished deploy. A Failed execution with a send still open keeps
// ORIGINAL_OPERATION_PENDING until it settles or the app is taken down.
func (e Execution) settledFailure() bool {
	if e.d.Replacement != nil || e.Status() != "Failed" && !e.crashed() {
		return false
	}
	for _, s := range e.d.Stages {
		if s.openSend() || s.Previous != nil {
			return false
		}
	}
	return true
}

// crashed reports an execution that is not finished and has a container that
// started and then exited non-zero. The proof is only the owner's signed final
// exit fact (it changes only through a recorded restart that names it as the
// previous exit), never a report's age: an expired report holding the same exit
// is the same fact. Whether anything is still being sent is settledFailure's
// question, not this one's.
func (e Execution) crashed() bool {
	if e.d.CompletedAt != 0 || e.d.Closed || e.d.Stopping {
		return false
	}
	for _, s := range e.d.Stages {
		if o := s.Observation; o != nil && o.Exit != nil && o.Exit.Valid() && o.Exit.Code != 0 && !o.Released {
			return true
		}
	}
	return false
}

// replacedStatus is the history status of an execution a new deploy
// replaces. A settled Failed one is kept as Closed with Failed set, the
// shape history already has for a failed deploy that ended.
func replacedStatus(e Execution) string {
	if e.replaceable() {
		return "Closed"
	}
	return e.Status()
}
