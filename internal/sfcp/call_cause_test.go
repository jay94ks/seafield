// SPDX-License-Identifier: Apache-2.0

package sfcp

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestCallCauseNamesWhatWasRefused(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		want string
	}{
		"reply refused with a reason": {&CallError{Stage: "admit", Err: refuseAdmission(AdmitFeatureMissing)}, "call admit: " + AdmitFeatureMissing},
		"reply does not match":        {&CallError{Stage: "validate", Err: ErrAdmission}, "call validate: the reply does not belong to the request"},
	} {
		got := CallCause(tc.err)
		if !errors.Is(got, ErrAdmission) || !strings.HasPrefix(got.Error(), ErrAdmission.Error()) || !strings.Contains(got.Error(), tc.want) {
			t.Errorf("%s: %q", name, got)
		}
	}
	if err := errors.New("boom"); CallCause(&CallError{Stage: "send", Err: err}) != err {
		t.Error("a transport failure is returned as it is")
	}
}

// A call the caller gave up on (timeout, signal) is not an admission refusal.
func TestCallCauseKeepsCancellation(t *testing.T) {
	for _, stage := range []string{"open", "send", "receive"} {
		if got := CallCause(&CallError{Stage: stage, Err: context.Canceled}); !errors.Is(got, context.Canceled) || errors.Is(got, ErrAdmission) {
			t.Errorf("%s: %v", stage, got)
		}
	}
}
