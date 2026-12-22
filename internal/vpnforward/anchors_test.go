// SPDX-License-Identifier: Apache-2.0

package vpnforward

import (
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/sfcp"
)

func TestAnchorsListTheCommittedCandidatesOfAppsWithANetwork(t *testing.T) {
	cluster := [32]byte{7}
	books := Books{Apps: control.VirtualApps{Apps: []control.VirtualApp{
		{Tenant: "team", App: "vpn", Network: "n1", Anchors: []string{"node-a", "node-m"}},
		{Tenant: "team", App: "none", Network: "n1"},                                // nobody can anchor it
		{Tenant: "team", App: "lost", Network: "gone", Anchors: []string{"node-a"}}, // no tunnel here
	}}}
	got := Anchors(cluster, books, func(tenant, logical string) (string, bool) { return "sfc-" + logical, logical == "n1" })
	if len(got) != 1 {
		t.Fatalf("got %d apps, want 1", len(got))
	}
	id := AppID("team", "vpn")
	if got[0].App != id || got[0].Owner != network.VirtualOwner(cluster, id) || got[0].Network != "sfc-n1" || len(got[0].Candidates) != 2 {
		t.Fatalf("anchor app: %+v", got[0])
	}
	got[0].Candidates[0] = "changed"
	if books.Apps.Apps[0].Anchors[0] != "node-a" {
		t.Fatal("the committed book was aliased")
	}
}

// A candidate is a current member listed in the declaration, by the key it is
// now seen under.
func TestStateRulesCandidateIsAListedCurrentMember(t *testing.T) {
	c := committed(t, true, "node-a")
	c.NodeOf = func(k sfcp.Identity) (string, bool) {
		switch k {
		case gA:
			return "node-a", true
		case gB:
			return "node-m", true
		}
		return "", false
	}
	r := NewStateRules(c)
	id := AppID("team", "vpn")
	if !r.Candidate(id, gB) {
		t.Fatal("a listed candidate refused")
	}
	if r.Candidate(id, gA) {
		t.Fatal("a member that is not listed was taken")
	}
	if r.Candidate(id, sfcp.Identity{99}) {
		t.Fatal("a stranger was taken")
	}
	if r.Candidate(AppID("team", "nope"), gB) {
		t.Fatal("an unknown app has candidates")
	}
}

func TestCurrentIsTheFirstReachableCandidateIncludingSelf(t *testing.T) {
	up := map[string]bool{"b": true, "c": true}
	reach := func(n string) bool { return up[n] }
	if n, ok := Current([]string{"a", "b", "c"}, "x", reach); !ok || n != "b" {
		t.Fatalf("got %q %t", n, ok)
	}
	// this node, when it is first, is current without a path
	if n, ok := Current([]string{"a", "b"}, "a", reach); !ok || n != "a" {
		t.Fatalf("self first: %q %t", n, ok)
	}
	// after the first closes, the next; when it returns, the first again
	if n, _ := Current([]string{"b", "c"}, "x", func(n string) bool { return n == "c" }); n != "c" {
		t.Fatal("did not move")
	}
	if _, ok := Current([]string{"a"}, "x", reach); ok {
		t.Fatal("an unreachable candidate was current")
	}
}
