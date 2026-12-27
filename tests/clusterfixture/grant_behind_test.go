// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"testing"
	"time"
)

// A replacement whose task node renews its grant table late still fails no
// request: the gateway has the new goal before that node's table does.
func TestReplacementWithALateGrantTableFailsNoRequest(t *testing.T) {
	late := []Option{LateGrants("node-0", 3*time.Second), LateGrants("node-1", 3*time.Second)}
	s := newSwapWith(t, late, "node-0", "node-1", false)
	s.watch(true)
	for i, image := range []string{s.b, s.a, s.b} {
		id := []string{"d2", "d3", "d4"}[i]
		s.deploy(id, s.doc("platform", image, false))
	}
	s.check()
}
