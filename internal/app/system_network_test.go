// SPDX-License-Identifier: Apache-2.0

package app

import (
	"testing"

	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/tenancy"
)

func TestSystemNetworkStepFollowsClusterAppsAndWorkRole(t *testing.T) {
	n, err := tenancy.New([32]byte{1})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		want, work bool
		step       string
	}{
		{false, true, ""},
		{true, true, "use"},
		{true, false, ""}, // only a work server starts using it
	} {
		if got, _ := systemNetworkStep(n, nil, "node-a", c.want, c.work); got != c.step {
			t.Fatalf("unused, want=%v work=%v: %q", c.want, c.work, got)
		}
	}
	used, err := n.SetSystemUse("node-b", true)
	if err != nil {
		t.Fatal(err)
	}
	// node-b uses it but it has no members: any work server joins (and so
	// makes it); a server that is not a work server does not.
	if got, _ := systemNetworkStep(used, []string{"node-b"}, "node-a", false, true); got != "join" {
		t.Fatalf("join: %q", got)
	}
	if got, _ := systemNetworkStep(used, []string{"node-b"}, "node-a", false, false); got != "" {
		t.Fatalf("not a work server: %q", got)
	}
	// node-b left the cluster without saying it stopped: nobody joins
	if got, _ := systemNetworkStep(used, nil, "node-a", false, true); got != "" {
		t.Fatalf("removed user: %q", got)
	}
	// node-b stops while it is not a work server any more
	if got, _ := systemNetworkStep(used, []string{"node-b"}, "node-b", false, false); got != "use" {
		t.Fatalf("off: %q", got)
	}
}

// A server claims a cluster app only as a member of the system network.
// The runner rules themselves are tenancy's and control's
// (TestClusterAppRunsOnOneServer, TestClusterAppRunsOnOneServerInTheCluster).
func TestClusterAppStepWaitsForMembership(t *testing.T) {
	n, err := tenancy.New([32]byte{1})
	if err != nil {
		t.Fatal(err)
	}
	if n, err = n.SetSystemUse("node-a", true); err != nil {
		t.Fatal(err)
	}
	if step, runner := clusterAppStep(n, []string{"node-a"}, "node-a", "web"); step != "" || runner != "" {
		t.Fatalf("not a member yet: %q %q", step, runner)
	}
}

// A member that stops taking work (isolating, removing) drains its own
// membership while others still use the network, so its isolation can
// close; it joins again once it takes work (jay3, 2026-11-28).
func TestSystemMemberDrainsWhenItStopsTakingWork(t *testing.T) {
	members := []tenancy.Network{{Node: "jay2"}, {Node: "jay3"}}
	users := []string{"jay2"}
	if got, _ := systemMemberStep(members, users, users, "jay3", false, true); got != "" {
		t.Fatalf("work member stays: %q", got)
	}
	if got, _ := systemMemberStep(members, users, users, "jay3", false, false); got != "drain" {
		t.Fatalf("isolating member: %q", got)
	}
	// a user of its own network keeps it: its cluster app is still activity
	if got, _ := systemMemberStep(members, users, users, "jay2", true, false); got != "" {
		t.Fatalf("isolating user: %q", got)
	}
	draining := []tenancy.Network{{Node: "jay2"}, {Node: "jay3", Draining: true}}
	if got, _ := systemMemberStep(draining, users, users, "jay3", false, false); got != "leave" {
		t.Fatalf("drained member: %q", got)
	}
	// left; restored to work: joins again
	if got, _ := systemMemberStep(members[:1], users, users, "jay3", false, true); got != "join" {
		t.Fatalf("restored member: %q", got)
	}
	if got, _ := systemMemberStep(members[:1], users, users, "jay3", false, false); got != "" {
		t.Fatalf("isolated member joined: %q", got)
	}
}

// Without a work key a server still retires its own drained sources, but
// opens nothing while one of its sources is live.
func TestDrainOnlyNeedsEveryOwnSourceDraining(t *testing.T) {
	live := network.TunnelSpec{Owner: "a"}
	drained := network.TunnelSpec{Owner: "a", Lifecycle: schema.Lifecycle{Drain: true, Nonce: [16]byte{1}}}
	other := network.TunnelSpec{Owner: "b"}
	if !drainOnly(map[string]network.TunnelSpec{"x": drained, "y": other}, "a") {
		t.Fatal("drained source kept waiting for a work key")
	}
	if drainOnly(map[string]network.TunnelSpec{"x": drained, "y": live}, "a") {
		t.Fatal("live source applied without a work key")
	}
}
