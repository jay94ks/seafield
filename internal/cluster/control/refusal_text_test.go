// SPDX-License-Identifier: Apache-2.0

package control

import (
	"testing"

	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/refusal"
)

func TestExecutionRefusalTextsKeepTheirCodes(t *testing.T) {
	prefix := refusal.ExecutionRefused.Text + ": "
	for text, want := range map[string]string{
		prefix + deployment.ErrInputs.Error():                                                      refusal.ExecutionInputs.Code,
		prefix + (&deployment.InputError{Code: refusal.WavePending.Code, Path: "k"}).Error():       refusal.WavePending.Code,
		prefix + (&deployment.InputError{Code: refusal.DependencyPending.Code, Path: "k"}).Error(): refusal.DependencyPending.Code,
		prefix + (&deployment.InputError{Code: refusal.ActivationPending.Code, Path: "k"}).Error(): refusal.ActivationPending.Code,
		prefix + (&deployment.InputError{Code: refusal.PlanBaseConflict.Code, Path: "k"}).Error():  refusal.PlanBaseConflict.Code,
	} {
		if code, ok := refusal.Lookup(text); !ok || code != want {
			t.Errorf("%q: code %q, want %q", text, code, want)
		}
	}
}
