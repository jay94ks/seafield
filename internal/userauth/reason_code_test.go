// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/refusal"
)

// A NotMet receipt shows the code it carries; an older one gets the code its
// committed text is registered under; anything else shows no code.
func TestReasonCodeOfAReceipt(t *testing.T) {
	text := refusal.AppExecutionNotRunning.Text
	for name, tc := range map[string]struct {
		r    state.Result
		want string
	}{
		"carried":       {state.Result{Code: state.NotMet, Reason: text, ReasonCode: "OTHER_CODE"}, "OTHER_CODE"},
		"older receipt": {state.Result{Code: state.NotMet, Reason: text}, refusal.AppExecutionNotRunning.Code},
		"unknown text":  {state.Result{Code: state.NotMet, Reason: "something new"}, ""},
		"not a NotMet":  {state.Result{Code: state.Invalid, Reason: text}, ""},
		"no reason":     {state.Result{Code: state.NotMet}, ""},
	} {
		if got := ReasonCode(tc.r); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}
