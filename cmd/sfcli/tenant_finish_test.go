// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/userauth"
)

func TestFinishInvalidOnlyForInvalidRefusals(t *testing.T) {
	cases := []struct {
		name   string
		result *state.Result
		err    error
		want   bool
	}{
		{"recorded invalid", &state.Result{Code: state.Invalid}, errors.New("rejected: invalid"), true},
		{"invalid before submission", nil, &userauth.Error{Code: "invalid"}, true},
		{"changed revision", &state.Result{Code: state.ConditionFailed}, errors.New("rejected"), false},
		{"ended session", nil, &userauth.Error{Code: "denied"}, false},
		{"lost connection", nil, errors.New("connection reset"), false},
	}
	for _, c := range cases {
		if got := finishInvalid(c.result, c.err); got != c.want {
			t.Error(c.name, got)
		}
	}
}
