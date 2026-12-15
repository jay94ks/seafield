// SPDX-License-Identifier: Apache-2.0

package app

import (
	"fmt"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/logsub"
)

// noteStepResult logs, once per step and result, why a step's original
// command committed a result other than Applied: the code, and the check of
// the current view that refuses the same command (local diagnostics only; the
// committed result and its text are unchanged).
func (r *Runtime) noteStepResult(s state.State, app control.AppView, step deployment.Step, cmd state.Command, result state.Result) {
	if result.Code == state.Applied {
		return
	}
	if !r.noteOnce(fmt.Sprintf("result/%s/%s/%s/%d", app.Tenant, app.App, step.Key, result.Index)) {
		return
	}
	check := r.explainStepCommand(s, cmd)
	if s.Index() > result.Index {
		// The node keeps no view at the commit's index: the replay below is on
		// a later one.
		check = "view later than commit: " + check
	}
	logsub.Infof(logsub.Engine, "app step %s on %s (op %s): its command committed code %d at index %d, revision %d (%q); refusing check on this view (index %d): %s", step.Key, step.Node, app.Operation.ID, result.Code, result.Index, result.Revision, result.Reason, s.Index(), check)
}

// noteOnce reports whether id is new, remembering it in the bounded memo that
// also holds the wait reasons (cleared at 4096 entries). The lock is held only
// for the memo, never while a command is replayed.
func (r *Runtime) noteOnce(id string) bool {
	r.appWaitMu.Lock()
	defer r.appWaitMu.Unlock()
	if _, seen := r.appWaits[id]; seen {
		return false
	}
	if r.appWaits == nil {
		r.appWaits = map[string]string{}
	}
	if len(r.appWaits) >= 4096 {
		clear(r.appWaits)
	}
	r.appWaits[id] = ""
	return true
}

// noteStepFailure logs, once per step and code, a signed preparation failure
// this owner reports (deployment.PreparationFailure).
func (r *Runtime) noteStepFailure(app control.AppView, key, code string) {
	if r.noteOnce(fmt.Sprintf("failure/%s/%s/%s/%s", app.Tenant, app.App, key, code)) {
		logsub.Infof(logsub.Engine, "app step %s (op %s): this node reports the step failed for good: %s", key, app.Operation.ID, code)
	}
}

// explainStepCommand replays cmd on a copy of s under a new request id and
// names the validation stage that refuses it, or "" when it applies.
func (r *Runtime) explainStepCommand(s state.State, cmd state.Command) string {
	p := r.controlPolicy
	cmd.RequestID += "/explain"
	stage := ""
	validate := func(before, after state.State, c state.Command) error {
		name, err := p.ValidateManagedStage(before, after, c)
		if err != nil {
			stage = name
		}
		return err
	}
	// The step's own admission (AdmitAppMutation) is skipped: on a view after
	// the commit the stage already has its result, which would only answer
	// Forbidden. What is replayed is the object write and its validation.
	admit := func(state.State, state.Command) bool { return true }
	_, result, err := state.ApplyTransactional(s, s.Index()+1, cmd, validate, p.Reduce, p.AdmitModule, admit, p.AdmitAppPatch)
	switch {
	case err != nil:
		return "REPLAY_ERROR"
	case stage != "":
		return "validate_" + stage
	case result.Code != state.Applied:
		return fmt.Sprintf("code_%d (see state.Code: 1 condition, 2 invalid, 3 conflict, 4 forbidden, 5 expired, 6 ledger)", result.Code)
	}
	return "NONE: the command applies on this view; the refusal was in the view it met (compare its index)"
}
