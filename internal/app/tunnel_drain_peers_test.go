// SPDX-License-Identifier: Apache-2.0

package app

import (
	"slices"
	"testing"

	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/schema"
)

// A member leaving the network must not hold every other member's TUN: the
// members that stay open no path to it and keep applying.
func TestLivePeersLeaveOutDrainingMembers(t *testing.T) {
	tunnels := map[string]network.TunnelSpec{
		"a": {Owner: "c/a"},
		"b": {Owner: "c/b", Lifecycle: schema.Lifecycle{Drain: true}},
		"d": {Owner: "c/d"},
	}
	owners := []string{"c/b", "c/d", "c/e"}
	got := livePeers(tunnels, owners)
	if !slices.Equal(got, []string{"c/d"}) {
		t.Fatalf("live peers = %v", got)
	}
	if !slices.Equal(owners, []string{"c/b", "c/d", "c/e"}) {
		t.Fatalf("livePeers changed its input: %v", owners)
	}
}

func TestShortOwnerKeepsTheEnd(t *testing.T) {
	if got := shortOwner("cluster/0123456789abcdef"); got != "89abcdef" {
		t.Fatal(got)
	}
	if got := shortOwner("abc"); got != "abc" {
		t.Fatal(got)
	}
}

// A removed server keeps its stranded TUN source but has no current work
// key: it is no peer, so it never holds the servers that stay.
func TestCurrentPeersLeaveOutRemovedServers(t *testing.T) {
	wires := map[string][32]byte{"node/a": {1}, "node/c": {3}}
	got := currentPeers([]string{"node/a", "node/b", "node/c"}, wires)
	if len(got) != 2 || got[0] != "node/a" || got[1] != "node/c" {
		t.Fatalf("peers = %v", got)
	}
}
