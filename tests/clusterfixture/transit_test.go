// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"context"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
)

// Real sfcd nodes on a split network: node-1 and node-2 cannot reach each
// other, node-0 reaches both. Without a permit nothing relays; once an
// administrator permits node-0 to carry the pair, the two nodes reach each
// other through it (the direct path's failure is logged once, with the
// relay); revoking the permit closes the transit sessions with their reason.
func TestTransitCarriesAPairTheNetworkSplit(t *testing.T) {
	if testing.Short() {
		t.Skip("starts real sfcd nodes")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	c := NewIsolatedIDs(t, ctx, ServerIDs(3))
	c.Block(1, 2)
	t.Cleanup(func() {
		if !t.Failed() {
			return
		}
		for _, i := range []int{0, 1, 2} {
			for _, line := range strings.Split(c.Log(i).Text(), "\n") {
				if strings.Contains(line, "transit") || strings.Contains(line, "relay") || strings.Contains(line, "sub=sfcp") {
					t.Logf("node-%d: %s", i, line)
				}
			}
		}
	})

	// Each child's startup hands one node budget to its roles; a relay's flows
	// and an ingress node's connections are charged to it.
	for _, i := range []int{1, 2} {
		i := i
		c.Wait("node budget of node-"+strconv.Itoa(i), func() bool {
			return strings.Contains(c.Log(i).Text(), "the node budget is shared by the roles")
		})
	}

	// No permit yet: the split stays, and the nodes say transit is off.
	time.Sleep(3 * time.Second)
	for _, i := range []int{1, 2} {
		if strings.Contains(c.Log(i).Text(), "using the relay") {
			t.Fatalf("node-%d used a relay before any permit", i)
		}
	}

	c.Change(0, "tp-grant", control.GrantTransitPermitAction, 0, control.TransitPermitGrant{Relay: ServerID(0), Members: []string{ServerID(1), ServerID(2)}, Rate: 1_000_000, Control: true})
	c.Wait("a child to reach the other through the relay", func() bool {
		return strings.Contains(c.Log(1).Text(), "using the relay") || strings.Contains(c.Log(2).Text(), "using the relay")
	})

	c.Change(0, "tp-revoke", control.RevokeTransitPermitAction, 1, control.TransitPermitRevoke{Relay: ServerID(0)})
	c.Wait("the transit sessions to close", func() bool {
		return strings.Contains(c.Log(1).Text(), "transit permit withdrawn") || strings.Contains(c.Log(2).Text(), "transit permit withdrawn")
	})
}
