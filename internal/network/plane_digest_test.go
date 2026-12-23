// SPDX-License-Identifier: Apache-2.0

package network

import (
	"net/netip"
	"testing"
)

// A node keeps its plane while the plan's source is unchanged, so the source
// must change when an endpoint is added, dropped or given another ID, and must
// not change with the order the policy was built in.
func TestPacketPolicyDigestFollowsTheEndpoints(t *testing.T) {
	owner := [32]byte{1}
	net1 := [16]byte{9}
	ep := func(id byte, addr string) Endpoint {
		return Endpoint{Owner: owner, Network: net1, ID: [16]byte{id}, Address: netip.MustParseAddr(addr)}
	}
	build := func(es ...Endpoint) [32]byte {
		p, err := NewPacketPolicy(es)
		if err != nil {
			t.Fatal(err)
		}
		return p.Digest()
	}
	a, b := ep(1, "10.9.0.2"), ep(2, "10.9.0.3")
	if build(a, b) != build(b, a) {
		t.Fatal("the digest depends on the order the policy was built in")
	}
	if build(a) == build(a, b) {
		t.Fatal("an added endpoint does not change the digest")
	}
	if build(a, b) == build(a, ep(3, "10.9.0.3")) {
		t.Fatal("another endpoint ID does not change the digest")
	}
	if build(a, b) == build(a, ep(2, "10.9.0.4")) {
		t.Fatal("another address does not change the digest")
	}
	// an IPv4 and an IPv6 address, and members split another way over two
	// networks, must not run together into one byte string
	v6 := Endpoint{Owner: owner, Network: net1, ID: [16]byte{4}, Address: netip.MustParseAddr("fd00::1")}
	if build(a, v6) == build(v6, ep(1, "10.9.0.2"), ep(5, "10.9.0.9")) {
		t.Fatal("policies of different sizes share a digest")
	}
	other := [16]byte{8}
	on := func(e Endpoint, n [16]byte, o byte) Endpoint { e.Network, e.Owner = n, [32]byte{o}; return e }
	if build(on(a, net1, 1), on(b, other, 2)) == build(on(a, net1, 2), on(b, other, 1)) {
		t.Fatal("the owners of two networks swapped without a new digest")
	}
}
