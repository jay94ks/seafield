// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"context"
	"os"
	"testing"
	"time"
)

// Every full member publishes its own seal public key in the committed
// control/node-seals object (the node-seal report), each a different key.
func TestNodesPublishTheirSealKeys(t *testing.T) {
	if testing.Short() {
		t.Skip("starts real sfcd nodes")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	c := NewIsolatedIDs(t, ctx, ServerIDs(3))
	seen := map[[32]byte]int{}
	c.Wait("every node published its seal key", func() bool {
		st := c.State()
		clear(seen)
		for i, n := range c.Nodes {
			key, ok := c.Policy.NodeSealKey(st, n.Key)
			if !ok || key == ([32]byte{}) {
				return false
			}
			seen[key] = i
		}
		return true
	})
	if len(seen) != len(c.Nodes) {
		t.Fatalf("%d distinct seal keys for %d nodes", len(seen), len(c.Nodes))
	}
}
