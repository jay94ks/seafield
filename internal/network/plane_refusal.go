// SPDX-License-Identifier: Apache-2.0

package network

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"slices"
)

// Refused is a plane's refusal of a user's packet with the one fixed reason
// (never packet bytes, addresses or keys). It is an ErrPolicy, so every caller
// that tests for the policy refusal still does.
type Refused struct{ Reason string }

func (e *Refused) Error() string { return e.Reason }

// Is makes a Refused an ErrPolicy.
func (e *Refused) Is(target error) bool { return target == ErrPolicy }

// The reasons InjectUser refuses a user's packet for.
const (
	RefusedNoPlan       = "the plane has no plan for the packet yet, or it is stopping"
	RefusedNotServed    = "the source address is no user of a virtual app this node serves"
	RefusedSourceMoved  = "the packet's source is not the address the user was given"
	RefusedBadPacket    = "the packet is not a plain IPv4 or IPv6 packet"
	RefusedTooLarge     = "the packet is larger than the network's size"
	RefusedDstUnknown   = "the destination is no endpoint of the network's packet policy"
	RefusedDstOutside   = "the destination is not one this app's users may reach"
	RefusedGate         = "the plane's gate does not allow the packet"
	RefusedNoPath       = "no path is open to the node of the destination"
	RefusedNoAnchorKnow = "no anchor is known for the virtual owner"
	RefusedNoCurrent    = "no current path to an anchor candidate"
)

// userRefusal says why UserOutbound refused: the first test that fails, in the
// order of the policy's own check.
func (p PacketPolicy) userRefusal(virtual [32]byte, network [16]byte, mtu int, packet []byte) *Refused {
	src, dst, err := PacketAddresses(packet)
	if err != nil {
		return &Refused{RefusedBadPacket}
	}
	if mtu < 1280 || len(packet) > mtu {
		return &Refused{RefusedTooLarge}
	}
	a, source := p.byAddress[src]
	b, target := p.byAddress[dst]
	switch {
	case !source || a.Owner != virtual:
		return &Refused{RefusedNotServed}
	case !target:
		return &Refused{RefusedDstUnknown}
	case !p.crosses(network, a.Network, b.Network):
		return &Refused{RefusedDstOutside}
	}
	return &Refused{RefusedDstOutside}
}

// Digest is a hash of everything the policy decides on: its endpoints, the
// open bridges and the members of each network. Equal policies have equal
// digests, whatever order they were built in; a node that keeps a plane only
// while its source is unchanged must include it, or an added endpoint (a
// user's address) never reaches the plane.
func (p PacketPolicy) Digest() [32]byte {
	h := sha256.New()
	// every variable part is written with its count or length, so two policies
	// whose parts would otherwise run together hash differently
	count := func(n int) {
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], uint64(n))
		h.Write(b[:])
	}
	addrs := p.Addresses()
	count(len(addrs))
	for _, a := range addrs {
		e := p.byAddress[a]
		raw, _ := a.MarshalBinary()
		count(len(raw))
		h.Write(raw)
		h.Write(e.Owner[:])
		h.Write(e.Network[:])
		h.Write(e.ID[:])
	}
	pairs := make([][2][16]byte, 0, len(p.bridged))
	for pair := range p.bridged {
		pairs = append(pairs, pair)
	}
	slices.SortFunc(pairs, func(a, b [2][16]byte) int {
		return bytes.Compare(append(a[0][:], a[1][:]...), append(b[0][:], b[1][:]...))
	})
	count(len(pairs))
	for _, pair := range pairs {
		h.Write(pair[0][:])
		h.Write(pair[1][:])
	}
	nets := make([][16]byte, 0, len(p.members))
	for n := range p.members {
		nets = append(nets, n)
	}
	slices.SortFunc(nets, func(a, b [16]byte) int { return bytes.Compare(a[:], b[:]) })
	count(len(nets))
	for _, n := range nets {
		h.Write(n[:])
		owners := make([][32]byte, 0, len(p.members[n]))
		for o := range p.members[n] {
			owners = append(owners, o)
		}
		slices.SortFunc(owners, func(a, b [32]byte) int { return bytes.Compare(a[:], b[:]) })
		count(len(owners))
		for _, o := range owners {
			h.Write(o[:])
		}
	}
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}
