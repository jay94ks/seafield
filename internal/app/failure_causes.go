// SPDX-License-Identifier: Apache-2.0

package app

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/netpolicy"
	"github.com/jay94ks/seafield/internal/observability"
	"github.com/jay94ks/seafield/internal/registryclient"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/workload"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

// appFailure is one app's failed workload step inside a reconciliation
// pass: the joined pass error keeps one per app so the host report can say
// which app failed and on what (observability.Cause), not only the step.
type appFailure struct {
	tenant, app, kind, task string
	err                     error
}

func (e *appFailure) Error() string {
	return fmt.Sprintf("app %s/%s %s %s: %v", e.tenant, e.app, e.kind, e.task, e.err)
}
func (e *appFailure) Unwrap() error { return e.err }

// nodeFailure marks a pass as failed for the server itself, not for one app:
// the report keeps a cause without an app for it.
type nodeFailure struct{ code string }

func (e *nodeFailure) Error() string { return e.code }

// rootFailure marks the storage step failed because the disk of one storage
// root is not there: only the volumes on that root wait.
type rootFailure struct {
	root string
	err  error
}

func (e *rootFailure) Error() string { return e.err.Error() }
func (e *rootFailure) Unwrap() error { return e.err }

// The codes of nodeFailure.
const (
	codeAllAppsFailed     = "ALL_APPS_FAILED"
	codeEngineUnavailable = "ENGINE_UNAVAILABLE"
)

// causeCode is the short symbolic code of err when one of its causes
// carries one; "" when none does.
func causeCode(err error) string {
	var reg *registryclient.Error
	var policy *netpolicy.Error
	var peer *sfcp.PeerUnreachableError
	var wait *workload.ContainerWaitError
	switch {
	case errors.As(err, &wait):
		return wait.Code
	case errors.Is(err, volumes.ErrActivation):
		return observability.CodeVolumeUnavailable
	case errors.As(err, &reg) && reg.Code != "":
		return reg.Code
	case errors.As(err, &policy):
		return policy.Code
	case errors.As(err, &peer):
		return "PEER_UNREACHABLE"
	case err != nil && strings.Contains(err.Error(), "no space left on device"):
		// The engine answers only the text of its error.
		return observability.CodeDiskFull
	}
	return ""
}

// failureCauses lists what each failed step of err failed on, in order,
// without duplicates and at most observability.MaxCauses. A step with no
// finer cause still gets one Cause naming only the step.
func failureCauses(err error) []observability.Cause {
	var out []observability.Cause
	add := func(c observability.Cause) {
		if len(out) < observability.MaxCauses && !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	var inStep func(step string, err error) bool
	// inStep adds the app failures and peer waits under one step and
	// reports whether it found any.
	inStep = func(step string, err error) bool {
		switch e := err.(type) {
		case nil:
			return false
		case *appFailure:
			add(observability.Cause{Step: step, Code: causeCode(e.err), Tenant: e.tenant, App: e.app, Task: e.task})
			return true
		case *rootFailure:
			add(observability.Cause{Step: step, Code: observability.CodeStorageRootUnavailable, Task: e.root})
			return true
		case *nodeFailure:
			add(observability.Cause{Step: step, Code: e.code})
			return true
		case *sfcp.PeerUnreachableError:
			add(observability.Cause{Step: step, Code: "PEER_UNREACHABLE", Node: e.Peer})
			return true
		case interface{ Unwrap() []error }:
			found := false
			var rest []error
			for _, x := range e.Unwrap() {
				if inStep(step, x) {
					found = true
				} else if x != nil {
					rest = append(rest, x)
				}
			}
			// A branch with no finer cause beside ones that have one is a
			// failure of its own: it must not read as theirs.
			if found {
				for _, x := range rest {
					add(observability.Cause{Step: step, Code: causeCode(x)})
				}
			}
			return found
		case interface{ Unwrap() error }:
			return inStep(step, e.Unwrap())
		}
		return false
	}
	var walk func(error)
	walk = func(err error) {
		switch e := err.(type) {
		case nil:
		case *stepError:
			if !inStep(e.name, e.err) {
				add(observability.Cause{Step: e.name, Code: causeCode(e.err)})
			}
		case interface{ Unwrap() []error }:
			for _, x := range e.Unwrap() {
				walk(x)
			}
		case interface{ Unwrap() error }:
			walk(e.Unwrap())
		}
	}
	walk(err)
	// A cause the report would refuse must never cost the whole report
	// (host, disks, devices): clean what can be cleaned, drop the rest.
	clean := out[:0]
	for _, c := range out {
		c.Task = shortTask(c.Tenant, c.App, c.Task)
		if c.Code != "" && !observability.ValidCode(c.Code) {
			c.Code = ""
		}
		if c.Node != "" && !lifecycle.ValidID(c.Node) {
			continue
		}
		if c.Valid() && !slices.Contains(clean, c) {
			clean = append(clean, c)
		}
	}
	return clean
}

// maxTask bounds Cause.Task; the report allows 128.
const maxTask = 96

// shortTask is the part of a workload step key that names the task: the
// key without its "workload/<kind>/<tenant>/<app>/" prefix, cut to maxTask.
func shortTask(tenant, app, key string) string {
	if parts := strings.SplitN(key, "/", 5); len(parts) == 5 && parts[0] == "workload" && parts[2] == tenant && parts[3] == app {
		key = parts[4]
	}
	if len(key) > maxTask {
		key = key[:maxTask]
		for !utf8.ValidString(key) {
			key = key[:len(key)-1]
		}
	}
	return key
}
