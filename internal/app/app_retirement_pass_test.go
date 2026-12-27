// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// Three targets, the first failing: a failure of its own lets the other two
// run, a stale view or a missing answer ends the pass after that one call.
func TestRetirementPassGoesOnPastATargetsOwnFailureOnly(t *testing.T) {
	refusal := errors.New("refused")
	for name, c := range map[string]struct {
		err   error
		calls int
	}{
		"forbidden":         {reportRefusal(state.Forbidden, refusal), 3},
		"leader denies":     {callFailure(&cluster.ManagementError{Code: cluster.ReplyDenied}), 3},
		"own leader denies": {callFailure(deniedCommand{refusal}), 3},
		"local error":       {refusal, 3},
		"condition failed":  {reportRefusal(state.ConditionFailed, refusal), 1},
		"no leader":         {callFailure(errNoAppLeader), 1},
		"timeout":           {callFailure(context.DeadlineExceeded), 1},
		"transport":         {callFailure(&cluster.ManagementError{Code: "transport"}), 1},
		"outcome unknown":   {errOutcomeUnknown, 1},
	} {
		t.Run(name, func(t *testing.T) {
			skip, at, calls := map[string]bool{}, "", 0
			done, err := retireTargets(context.Background(), skip, &at, func() (bool, error) {
				for _, target := range []string{"a", "b", "c"} {
					at = target
					if skip[target] {
						continue
					}
					calls++
					if target == "a" {
						return false, c.err
					}
				}
				at = ""
				return false, nil
			})
			if calls != c.calls || done || !errors.Is(err, c.err) {
				t.Fatal(calls, done, err)
			}
		})
	}
}
