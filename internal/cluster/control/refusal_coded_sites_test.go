// SPDX-License-Identifier: Apache-2.0

package control

import (
	"fmt"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/refusal"
)

// A coded cause never changes the committed text: appRefusal commits the
// same reason for the coded error as for the bare error it wraps.
func TestCodedCausesKeepCommittedText(t *testing.T) {
	for name, tc := range map[string]struct{ bare, coded error }{
		"catalog":        {ErrCatalog, coded(refusal.ConsumerNodeLimit, ErrCatalog)},
		"binding-source": {fmt.Errorf("%w: x", ErrCatalog), bindingSourceErr(refusal.TaskInstance, "x")},
		"inputs":         {deployment.ErrInputs, deployment.ReserveCauseForTest(refusal.BindingLimit)},
	} {
		w1, c1 := appRefusal("what", tc.bare)
		w2, c2 := appRefusal("what", tc.coded)
		if c1 != state.NotMet || c2 != state.NotMet || string(w1[""]) != string(w2[""]) {
			t.Errorf("%s: texts differ: %q vs %q", name, w1[""], w2[""])
		}
		if len(w1) != 1 || len(w2) != 3 {
			t.Errorf("%s: want a code only on the coded cause, got %d and %d writes", name, len(w1), len(w2))
		}
	}
}
