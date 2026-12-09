// SPDX-License-Identifier: Apache-2.0

package network

import (
	"encoding/binary"
	"net/netip"
	"testing"
)

// An open virtual bridge lets a packet go between the two networks' endpoints
// and nowhere else; without it the two networks stay apart.
func TestPacketPolicyAcrossAnOpenBridge(t *testing.T) {
	x, y := [32]byte{1}, [32]byte{2}
	a, b, c := [16]byte{0xa}, [16]byte{0xb}, [16]byte{0xc}
	ex := Endpoint{Owner: x, Network: a, ID: [16]byte{1}, Address: netip.MustParseAddr("10.1.0.2")}
	ey := Endpoint{Owner: y, Network: b, ID: [16]byte{2}, Address: netip.MustParseAddr("10.2.0.2")}
	ez := Endpoint{Owner: y, Network: c, ID: [16]byte{3}, Address: netip.MustParseAddr("10.3.0.2")}
	packet := func(src, dst Endpoint) []byte {
		p := make([]byte, 1280)
		p[0] = 0x45
		binary.BigEndian.PutUint16(p[2:4], 1280)
		copy(p[12:16], src.Address.AsSlice())
		copy(p[16:20], dst.Address.AsSlice())
		return p
	}
	apart, err := NewPacketPolicy([]Endpoint{ex, ey, ez})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := apart.Outbound(x, a, 1280, packet(ex, ey)); err == nil {
		t.Fatal("crossed two networks without a bridge")
	}
	if apart.Inbound(y, x, b, ey.ID, 1280, packet(ex, ey)) == nil {
		t.Fatal("took a packet from another network without a bridge")
	}
	// the pair is unordered
	bridged, err := NewPacketPolicy([]Endpoint{ex, ey, ez}, BridgedNetworks{b, a})
	if err != nil {
		t.Fatal(err)
	}
	if target, err := bridged.Outbound(x, a, 1280, packet(ex, ey)); err != nil || target != ey {
		t.Fatal("A to B:", target, err)
	}
	if bridged.Inbound(y, x, b, ey.ID, 1280, packet(ex, ey)) != nil {
		t.Fatal("B did not take A's packet")
	}
	if target, err := bridged.Outbound(y, b, 1280, packet(ey, ex)); err != nil || target != ex {
		t.Fatal("B to A (the reply):", target, err)
	}
	if bridged.Inbound(x, y, a, ex.ID, 1280, packet(ey, ex)) != nil {
		t.Fatal("A did not take B's reply")
	}
	// C is in neither side; a plane still sends only its own endpoints, and
	// a receiver takes a packet only into its own network
	if _, err := bridged.Outbound(x, a, 1280, packet(ex, ez)); err == nil {
		t.Fatal("A reached C")
	}
	if _, err := bridged.Outbound(x, c, 1280, packet(ex, ey)); err == nil {
		t.Fatal("A to B sent as C's plane")
	}
	if bridged.Inbound(y, x, c, ey.ID, 1280, packet(ex, ey)) == nil {
		t.Fatal("A to B taken into C's plane")
	}
	// A server in both networks sends its A endpoint's packet through its B
	// plane, and a receiver in both takes one for its B endpoint on its A
	// plane: its kernel hands it across.
	if target, err := bridged.Outbound(x, b, 1280, packet(ex, ey)); err != nil || target != ey {
		t.Fatal("own A endpoint through the B plane", err)
	}
	if bridged.Inbound(y, x, a, ey.ID, 1280, packet(ex, ey)) != nil {
		t.Fatal("own B endpoint through the A plane")
	}
	// The frame names the receiver's plane: the destination's network,
	// unless the receiver is in the sender's network too.
	if got := bridged.FrameNetwork(a, ey); got != b {
		t.Fatal("frame to a member of B only", got)
	}
	ya := Endpoint{Owner: y, Network: a, ID: [16]byte{4}, Address: netip.MustParseAddr("10.1.0.3")}
	both, err := NewPacketPolicy([]Endpoint{ex, ey, ez, ya}, BridgedNetworks{a, b})
	if err != nil {
		t.Fatal(err)
	}
	if got := both.FrameNetwork(a, ey); got != a {
		t.Fatal("frame to a member of both", got)
	}
	for _, bad := range []BridgedNetworks{{a, a}, {a, [16]byte{}}} {
		if _, err := NewPacketPolicy([]Endpoint{ex, ey}, bad); err == nil {
			t.Fatal("accepted", bad)
		}
	}

	// A server in both networks is no relay: it takes a packet only for its
	// own endpoint and sends only its own, bridge open or not.
	z := [32]byte{5}
	za := Endpoint{Owner: z, Network: a, ID: [16]byte{5}, Address: netip.MustParseAddr("10.1.0.9")}
	xb := Endpoint{Owner: x, Network: b, ID: [16]byte{6}, Address: netip.MustParseAddr("10.2.0.9")}
	for _, bridges := range [][]BridgedNetworks{nil, {{a, b}}} {
		relay, err := NewPacketPolicy([]Endpoint{ex, xb, ey, za}, bridges...)
		if err != nil {
			t.Fatal(err)
		}
		// z (A) to y (B) through x, which is in both
		if relay.Inbound(x, z, a, ey.ID, 1280, packet(za, ey)) == nil || relay.Inbound(x, z, b, ey.ID, 1280, packet(za, ey)) == nil {
			t.Fatal("x took a packet for another server's endpoint", bridges)
		}
		if _, err := relay.Outbound(x, b, 1280, packet(za, ey)); err == nil {
			t.Fatal("x sent another server's packet on", bridges)
		}
		// x's own A endpoint to y's B endpoint: only with the bridge open
		if _, err := relay.Outbound(x, b, 1280, packet(ex, ey)); (err == nil) != (len(bridges) == 1) {
			t.Fatal("own packet across, bridge open:", len(bridges) == 1, err)
		}
	}
}
