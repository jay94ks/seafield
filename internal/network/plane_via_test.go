// SPDX-License-Identifier: Apache-2.0

package network

import (
	"context"
	"encoding/binary"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/sfcp"
)

type allowTransit struct{}

func (allowTransit) Relay(from, to sfcp.Identity) bool     { return true }
func (allowTransit) Accept(origin, via sfcp.Identity) bool { return true }
func (allowTransit) Carry(relay, peer sfcp.Identity, f sfcp.TransitFrame) sfcp.TransitReason {
	return sfcp.TransitUsable
}
func (allowTransit) Limits() sfcp.TransitLimits { return sfcp.TransitLimits{Rate: 1 << 30} }

// The plane takes a packet on any session of its peer that goes through a
// relay and has a current path, whichever session it sends on (each end picks
// its own relay), but only IPv4 (IPv6 over relays is postponed past 0.2.0),
// and not on a session it does not know or whose outer path is gone.
func TestThePlaneTakesIPv4OnAnyViaSessionOfThePeer(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	ids := make([]*identity.Identity, 3)
	for i := range ids {
		id, err := identity.Create(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		ids[i] = id
	}
	x, y, r := ids[0], ids[1], ids[2]
	cluster := [32]byte{7}
	net1 := NetworkID(cluster, "n")
	var mu sync.Mutex
	peers := map[sfcp.Identity]sfcp.Peer{}
	for i, id := range ids {
		k := sfcp.Identity(id.Public)
		peers[k] = sfcp.Peer{ID: []string{"x", "y", "r"}[i], Policy: sfcp.Policy{Key: k, Member: true, Tunnel: true, Report: true, Respond: true, Read: true}}
	}
	lookup := func(key sfcp.Identity) (sfcp.Peer, bool) {
		mu.Lock()
		defer mu.Unlock()
		p, ok := peers[key]
		return p, ok
	}
	mk := func(id *identity.Identity) *sfcp.Transport {
		tr, err := sfcp.NewTransport(id, cluster, lookup)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { tr.Close() })
		tr.SetTransitPolicy(allowTransit{})
		return tr
	}
	tx, ty, tr := mk(x), mk(y), mk(r)
	if err := tr.Listen("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	pr := peers[sfcp.Identity(r.Public)]
	pr.Endpoint = tr.Addr().String()
	mu.Lock()
	peers[pr.Key] = pr
	mu.Unlock()
	scope := []byte("via:n")
	for _, tp := range []*sfcp.Transport{tx, ty} {
		if err := tp.OnPath(func(context.Context, *sfcp.Session, []byte, int) error { return nil }, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := tp.Dial(ctx, pr); err != nil {
			t.Fatal(err)
		}
	}
	for tx.TransitStatus(pr.Key) != sfcp.TransitUsable || ty.TransitStatus(pr.Key) != sfcp.TransitUsable {
		if ctx.Err() != nil {
			t.Fatal("transit never became usable")
		}
		time.Sleep(50 * time.Millisecond)
	}
	px := peers[sfcp.Identity(x.Public)]
	py := peers[sfcp.Identity(y.Public)]
	// y reaches x through the relay; x has a session to y through it too.
	toX, err := ty.DialVia(ctx, px, pr)
	if err != nil {
		t.Fatal(err)
	}
	toY, err := tx.DialVia(ctx, py, pr)
	if err != nil {
		t.Fatal(err)
	}
	pathX, err := toY.ObservePath(ctx, scope, 1100)
	if err != nil {
		t.Fatal(err)
	}

	ax := Endpoint{Owner: x.Public, Network: net1, ID: [16]byte{1}, Address: netip.MustParseAddr("198.19.60.2")}
	ay := Endpoint{Owner: y.Public, Network: net1, ID: [16]byte{2}, Address: netip.MustParseAddr("198.19.60.3")}
	ay6 := Endpoint{Owner: y.Public, Network: net1, ID: [16]byte{3}, Address: netip.MustParseAddr("fd00:60::3")}
	ax6 := Endpoint{Owner: x.Public, Network: net1, ID: [16]byte{4}, Address: netip.MustParseAddr("fd00:60::2")}
	policy, err := NewPacketPolicy([]Endpoint{ax, ay, ax6, ay6})
	if err != nil {
		t.Fatal(err)
	}
	spec := TunnelSpec{Schema: 1, Owner: "owner", Network: "n", MTU: 1280, Routes: []netip.Prefix{netip.MustParsePrefix("198.19.60.0/28"), netip.MustParsePrefix("fd00:60::/64")}}
	io := newRouteMemoryIO()
	plane, err := NewPacketPlane(ctx, x.Public, net1, spec, io, PacketLimits{QueuePackets: 8, QueueBytes: 32 << 10}, PacketPlan{Policy: policy})
	if err != nil {
		t.Fatal(err)
	}
	defer plane.Stop()
	if err = tx.OnPacket(func(s *sfcp.Session, f sfcp.Frame) error { return plane.Receive(s, f) }); err != nil {
		t.Fatal(err)
	}
	// x's plan names y's relay session as an extra path, no direct session.
	plane.SetPlan(PacketPlan{Policy: policy, Peers: map[[32]byte]PacketPeer{y.Public: {Via: []PacketPath{{Session: toY, Path: pathX}}}}})

	v4 := make([]byte, 64)
	v4[0], v4[9] = 0x45, 17
	binary.BigEndian.PutUint16(v4[2:4], 64)
	copy(v4[12:16], ay.Address.AsSlice())
	copy(v4[16:20], ax.Address.AsSlice())
	v6 := make([]byte, 64)
	v6[0], v6[6] = 0x60, 17
	binary.BigEndian.PutUint16(v6[4:6], 24)
	a6, b6 := ay6.Address.As16(), ax6.Address.As16()
	copy(v6[8:24], a6[:])
	copy(v6[24:40], b6[:])
	send := func(ep Endpoint, packet []byte) {
		t.Helper()
		wire := y.Public
		frame := sfcp.Frame{Purpose: sfcp.Packet, Kind: 1, Fields: []sfcp.Field{{Tag: 1, Required: true, Value: wire[:]}, {Tag: 2, Required: true, Value: net1[:]}, {Tag: 3, Required: true, Value: ep.ID[:]}, {Tag: 4, Required: true, Value: packet}}}
		if err := toX.SendPacket(ctx, frame); err != nil {
			t.Fatal(err)
		}
	}
	expect := func(label string, want bool) {
		t.Helper()
		select {
		case got := <-io.written:
			if !want {
				t.Fatalf("%s: a packet came out: %d bytes", label, len(got))
			}
		case <-time.After(1500 * time.Millisecond):
			if want {
				t.Fatalf("%s: the packet never came out", label)
			}
		}
	}
	send(ax, v4)
	expect("IPv4 over the relay", true)
	send(ax6, v6)
	expect("IPv6 over the relay", false)
	// A session the plan does not know carries nothing.
	plane.SetPlan(PacketPlan{Policy: policy, Peers: map[[32]byte]PacketPeer{y.Public: {}}})
	send(ax, v4)
	expect("a session the plan does not know", false)
	plane.SetPlan(PacketPlan{Policy: policy, Peers: map[[32]byte]PacketPeer{y.Public: {Via: []PacketPath{{Session: toY, Path: pathX}}}}})
	send(ax, v4)
	expect("IPv4 again", true)
	// A peer that is a member of two bridged networks has a via path for each
	// and takes each network's packets on its own path only.
	netB, netC := NetworkID(cluster, "b"), NetworkID(cluster, "c")
	pathB, err := toY.ObservePath(ctx, []byte("via:b"), 1100)
	if err != nil {
		t.Fatal(err)
	}
	across := map[[16]byte]sfcp.PathPair{netB: pathB}
	both := PacketPeer{Across: across, Via: []PacketPath{{Session: toY, Path: pathX, Network: net1}, {Session: toY, Path: pathB, Network: netB}}}
	if !plane.carries(both, toY, net1) || !plane.carries(both, toY, netB) {
		t.Fatal("a bridged peer lost a network that has its via path")
	}
	if plane.carries(both, toY, netC) {
		t.Fatal("a network with no via path was carried")
	}
	own := PacketPeer{Across: across, Via: []PacketPath{{Session: toY, Path: pathX, Network: net1}}}
	if !plane.carries(own, toY, net1) || plane.carries(own, toY, netB) {
		t.Fatal("a via path carried the bridged network it was not sampled for")
	}
	any := PacketPeer{Via: []PacketPath{{Session: toY, Path: pathX}}}
	if !plane.carries(any, toY, net1) || !plane.carries(any, toY, netB) {
		t.Fatal("a via path with no network and no bridge paths must carry every network, as a direct one does")
	}
	// The relay path is gone with its outer session: not current, not taken.
	_ = tr.Close()
	for toY.PathCurrent(pathX) {
		if ctx.Err() != nil {
			t.Fatal("the path stayed current after the relay went away")
		}
		time.Sleep(20 * time.Millisecond)
	}
	send(ax, v4)
	expect("the relay is gone", false)
}
