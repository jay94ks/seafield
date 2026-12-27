// SPDX-License-Identifier: Apache-2.0

package app

import (
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// gatewayViews is a tree at revision 7 without the closed line's slots once
// removed, and one gateway that serves revision served.
type gatewayViews struct {
	node    string
	removed bool
	served  uint64
}

func (g *gatewayViews) IngressLineTeardown(state.State, string, string) (bool, uint64, error) {
	if !g.removed {
		return false, 0, nil
	}
	return true, 7, nil
}

func (g *gatewayViews) IngressAppliedNodes(state.State) (map[string]control.IngressApplied, error) {
	return map[string]control.IngressApplied{g.node: {Tree: g.served}}, nil
}

func (g *gatewayViews) IngressAppliedPending(_ state.State, revision uint64, nodes []string) ([]string, error) {
	var out []string
	for _, n := range nodes {
		if n == g.node && g.served < revision {
			out = append(out, n)
		}
	}
	return out, nil
}

// A closing line's drain is held while the tree still has its slots and while
// a live gateway serves an older tree, and released once it serves the new one.
func verifyLineTeardownWait(t *testing.T, r *Runtime, read func() state.State) {
	t.Helper()
	g := &gatewayViews{node: r.Engine().ObservedNodeID(), served: 6}
	r.views = g
	wait := func() string {
		t.Helper()
		why, err := r.lineTeardownWait(cluster.View{State: read()}, "tenant", "app")
		if err != nil {
			t.Fatal(err)
		}
		return why
	}
	if why := wait(); !strings.Contains(why, "still in the tree") {
		t.Fatal("slots still in the tree:", why)
	}
	g.removed = true
	if why := wait(); !strings.Contains(why, "do not serve tree revision 7 yet") {
		t.Fatal("a gateway behind the new tree:", why)
	}
	g.served = 7
	if why := wait(); why != "" {
		t.Fatal("the gateway serves the new tree:", why)
	}
}
