// SPDX-License-Identifier: Apache-2.0

package app

import (
	"slices"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
)

// An isolated leader hands off only to installed voters that take work.
func TestLeadershipSuccessorsAreActiveVoters(t *testing.T) {
	c := lifecycle.Configuration{Index: 5, Members: []lifecycle.Member{
		{ID: "jay2", Key: [32]byte{2}, Voter: true},
		{ID: "jay3", Key: [32]byte{3}, Voter: true},
		{ID: "jay4", Key: [32]byte{4}, Voter: true},
		{ID: "vps1", Key: [32]byte{5}},
	}}
	topology, err := lifecycle.New([32]byte{1}, c)
	if err != nil {
		t.Fatal(err)
	}
	for _, node := range []string{"jay3", "jay4"} {
		n, _ := topology.Node(node)
		if topology, err = topology.Begin(node, "isolate-"+node, lifecycle.Isolate, n.Revision, topology.Epoch()); err != nil {
			t.Fatal(err)
		}
	}
	endpoint := func(id string) (string, bool) { return id + ":7946", id != "missing" }
	got := leadershipSuccessors(topology, "jay3", endpoint)
	if !slices.Equal(got, [][2]string{{"jay2", "jay2:7946"}}) {
		t.Fatalf("successors: %v", got)
	}
	if got := leadershipSuccessors(topology, "jay2", endpoint); len(got) != 0 {
		t.Fatalf("no active voter but self: %v", got)
	}
}
