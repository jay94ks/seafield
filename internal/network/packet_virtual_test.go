// SPDX-License-Identifier: Apache-2.0

package network

import (
	"net/netip"
	"testing"
)

func TestUserOutboundAndInboundToOnlyOpenTheVirtualOwnersBranch(t *testing.T) {
	cluster := [32]byte{3}
	net := NetworkID(cluster, "n")
	local, other, v := [32]byte{1}, [32]byte{2}, [32]byte{9}
	ep := func(owner [32]byte, id byte, addr string) Endpoint {
		return Endpoint{Owner: owner, Network: net, ID: [16]byte{id}, Address: netip.MustParseAddr(addr)}
	}
	mine, theirs, user, user2 := ep(local, 1, "10.0.0.5"), ep(other, 2, "10.0.0.6"), ep(v, 3, "10.8.0.2"), ep(v, 4, "10.8.0.3")
	p, err := NewPacketPolicy([]Endpoint{mine, theirs, user, user2})
	if err != nil {
		t.Fatal(err)
	}
	serves := func(o [32]byte) bool { return o == v }

	// a user's packet to a container, here or elsewhere; never to another user
	for _, dst := range []Endpoint{mine, theirs} {
		if got, err := p.UserOutbound(v, net, 1280, ipPacket(user.Address, dst.Address)); err != nil || got != dst {
			t.Fatalf("user to %v: %v %v", dst.Address, got, err)
		}
	}
	if got, err := p.UserOutbound(v, net, 1280, ipPacket(user.Address, user2.Address)); err != nil || got != user2 {
		t.Fatal("a user cannot reach another user:", got, err)
	}
	if _, err := p.UserOutbound(v, net, 1280, ipPacket(theirs.Address, mine.Address)); err == nil {
		t.Fatal("a packet whose source is not the virtual owner's was taken as a user's")
	}

	// inbound for a container of this node is as before; for a user only
	// where this node serves the owner; a user's packet to a user too
	toMine := ipPacket(theirs.Address, mine.Address)
	if p.InboundTo(local, other, net, mine.ID, 1280, toMine, nil) != nil || p.Inbound(local, other, net, mine.ID, 1280, toMine) != nil {
		t.Fatal("a packet for this node changed")
	}
	toUser := ipPacket(theirs.Address, user.Address)
	if p.InboundTo(local, other, net, user.ID, 1280, toUser, nil) == nil {
		t.Fatal("a packet for a user was taken by a node that does not serve the owner")
	}
	if err := p.InboundTo(local, other, net, user.ID, 1280, toUser, serves); err != nil {
		t.Fatal("a node that serves the owner refused:", err)
	}
	if p.InboundTo(local, other, net, user.ID, 1280, ipPacket(theirs.Address, user.Address), func([32]byte) bool { return false }) == nil {
		t.Fatal("served by nobody but taken")
	}
	if err := p.InboundTo(local, v, net, user2.ID, 1280, ipPacket(user.Address, user2.Address), serves); err != nil {
		t.Fatal("a user's packet to another user was refused:", err)
	}
	// a packet for a container from a user's endpoint: the sender is the owner
	if err := p.InboundTo(local, v, net, mine.ID, 1280, ipPacket(user.Address, mine.Address), serves); err != nil {
		t.Fatal("a user's packet for a container here:", err)
	}
	if p.InboundTo(local, other, net, mine.ID, 1280, ipPacket(user.Address, mine.Address), serves) == nil {
		t.Fatal("a user's packet was taken from a sender that is not the virtual owner")
	}
}
