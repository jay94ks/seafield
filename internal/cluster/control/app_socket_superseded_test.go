// SPDX-License-Identifier: Apache-2.0

package control

import (
	"testing"

	"github.com/jay94ks/seafield/internal/deployment"
)

// A redeploy's binding supersedes the socket's: same task key, a later
// generation or the same generation at a later revision. Anything else
// (another task, the same ref, an older one) leaves a refusal a withdrawal.
func TestSupersedesTaskOnlyALaterRefOfTheSameTask(t *testing.T) {
	old := deployment.ObjectRef{Key: "w", Generation: 2, Revision: 5}
	for _, c := range []struct {
		t    deployment.ObjectRef
		want bool
	}{
		{deployment.ObjectRef{Key: "w", Generation: 2, Revision: 6}, true},
		{deployment.ObjectRef{Key: "w", Generation: 3, Revision: 1}, true},
		{old, false},
		{deployment.ObjectRef{Key: "w", Generation: 2, Revision: 4}, false},
		{deployment.ObjectRef{Key: "w", Generation: 1, Revision: 9}, false},
		{deployment.ObjectRef{Key: "x", Generation: 3, Revision: 9}, false},
	} {
		if got := supersedesTask(c.t, old); got != c.want {
			t.Errorf("%+v over %+v: %v, want %v", c.t, old, got, c.want)
		}
	}
}
