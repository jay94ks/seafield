// SPDX-License-Identifier: Apache-2.0

package network

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"slices"
)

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
