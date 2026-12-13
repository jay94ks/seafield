// SPDX-License-Identifier: Apache-2.0

package main

import (
	"net/netip"
	"testing"

	"github.com/jay94ks/seafield/internal/tenancy"
)

func TestOnlyJoinsWarnsStopOnlyWhenAMemberChanges(t *testing.T) {
	pool := func(gw string) []tenancy.Subnet {
		return []tenancy.Subnet{{Prefix: netip.MustParsePrefix("10.9.0.0/24"), Gateway: netip.MustParseAddr(gw)}}
	}
	cur := &netState{Members: []netMember{{Source: tenancy.Network{Node: "a", Pools: pool("10.9.0.1")}}}}
	spec := func(nodes ...tenancy.TUNNode) *networkSpec { return &networkSpec{Members: nodes} }
	a := tenancy.TUNNode{Node: "a", Pools: pool("10.9.0.1")}
	b := tenancy.TUNNode{Node: "b", Pools: pool("10.9.0.1")}
	if !onlyJoins(cur, spec(a, b)) {
		t.Fatal("adding a member is a join")
	}
	if onlyJoins(cur, spec(a)) {
		t.Fatal("no new member is not a join")
	}
	if onlyJoins(cur, spec(b, tenancy.TUNNode{Node: "c", Pools: pool("10.9.0.1")})) {
		t.Fatal("removing a member is not a join")
	}
	odd := tenancy.TUNNode{Node: "b", Pools: pool("10.9.0.1")}
	odd.Pools[0].MTU = 1280
	cur.Members[0].Source.Pools[0].MTU = 1400
	a.Pools[0].MTU, b.Pools[0].MTU = 1400, 1400
	if !onlyJoins(cur, spec(a, b)) {
		t.Fatal("a join with the network's MTU is a join")
	}
	if onlyJoins(cur, spec(a, odd)) {
		t.Fatal("a join with another MTU goes the fenced path and must warn")
	}
	cur.Members[0].Source.Draining = true
	if onlyJoins(cur, spec(a, b)) {
		t.Fatal("a draining member is not a join")
	}
	cur.Members[0].Source.Draining = false
	moved := tenancy.TUNNode{Node: "a", Pools: pool("10.9.0.2")}
	if onlyJoins(cur, spec(moved, b)) {
		t.Fatal("a join that also changes an existing member's address must warn")
	}
}
