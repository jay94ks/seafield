// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// unansweredCall is a call to the leader that brought no answer: no leader,
// a timeout, a cancel or an unknown outcome.
type unansweredCall struct{ error }

func (e unansweredCall) Unwrap() error { return e.error }

// deniedCommand is a report this node's own leader refused to turn into a
// command: an answer, not a missing one.
type deniedCommand struct{ error }

func (e deniedCommand) Unwrap() error { return e.error }

// staleViewReport is a report answered ConditionFailed: the view it was
// planned from is older than the record.
type staleViewReport struct{ error }

func (e staleViewReport) Unwrap() error { return e.error }

// callFailure marks a failed leader call that brought no answer.
func callFailure(err error) error {
	var denied deniedCommand
	var management *cluster.ManagementError
	if err == nil || errors.As(err, &denied) || errors.As(err, &management) && management.Code == cluster.ReplyDenied {
		return err
	}
	return unansweredCall{err}
}

// reportRefusal marks the error of a report that did not apply.
func reportRefusal(code state.Code, err error) error {
	if code == state.ConditionFailed {
		return staleViewReport{err}
	}
	return err
}

// errOutcomeUnknown is a retirement command that was sent and brought no
// committed answer.
var errOutcomeUnknown = unansweredCall{errors.New("original retirement command outcome unknown")}

// retireTargets runs pass over an app's retirement targets. A failure that
// belongs to one target does not stop the others: the pass runs again without
// it, and the errors are reported together. A missing answer or a stale view
// ends the pass, since every further target would meet the same. at is the
// target pass was working on when it returned, or "". done reports a change
// by a pass that had no error.
func retireTargets(ctx context.Context, skip map[string]bool, at *string, pass func() (bool, error)) (done bool, err error) {
	var failed []error
	changed, err := pass()
	for err != nil && *at != "" && !skip[*at] && ctx.Err() == nil {
		var unanswered unansweredCall
		var stale staleViewReport
		if errors.As(err, &unanswered) || errors.As(err, &stale) {
			break
		}
		skip[*at] = true
		failed = append(failed, fmt.Errorf("%s: %w", *at, err))
		changed, err = pass()
	}
	done = changed && err == nil
	return done, errors.Join(append(failed, err)...)
}
