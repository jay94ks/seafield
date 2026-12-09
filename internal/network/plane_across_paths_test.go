// SPDX-License-Identifier: Apache-2.0

package network

import (
	"bytes"
	"context"
	"encoding/binary"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// Lab B5 (2026-12-07): server X is the member of n1, server Y the member of
// both n2 and n3, and n1 is bridged to each. Y's n2 and n3 TUNs each open
// their own path to X over the one real SFCP session, and X's n1 plane sends
// a packet only on the path of its destination's network and takes one only
// on the path of its source's network: with the n3 path missing, a1 and a3
// do not reach each other over the n2 path. With both paths, a1 reaches a2
// and a3 both ways, and n2 and n3 (never bridged to each other) stay apart.
func TestAcrossPathsOnePerBridgedNetwork(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	x, err := identity.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	y, err := identity.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cluster := [32]byte{9}
	n1, n2, n3 := NetworkID(cluster, "n1"), NetworkID(cluster, "n2"), NetworkID(cluster, "n3")
	endpoint := func(owner [32]byte, network [16]byte, id byte, address string) Endpoint {
		return Endpoint{Owner: owner, Network: network, ID: [16]byte{id}, Address: netip.MustParseAddr(address)}
	}
	a1 := endpoint(x.Public, n1, 1, "198.19.50.2")
	a2 := endpoint(y.Public, n2, 2, "198.19.51.2")
	a3 := endpoint(y.Public, n3, 3, "198.19.53.2")
	policy := func(endpoints []Endpoint, bridges ...BridgedNetworks) PacketPolicy {
		p, err := NewPacketPolicy(endpoints, bridges...)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	// each network's view: its endpoints and those of the networks bridged to it
	p1 := policy([]Endpoint{a1, a2, a3}, BridgedNetworks{n1, n2}, BridgedNetworks{n1, n3})
	p2 := policy([]Endpoint{a1, a2}, BridgedNetworks{n1, n2})
	p3 := policy([]Endpoint{a1, a3}, BridgedNetworks{n1, n3})

	peers := map[sfcp.Identity]sfcp.Peer{sfcp.Identity(x.Public): {ID: "x", Policy: sfcp.Policy{Key: sfcp.Identity(x.Public), Member: true, Tunnel: true}}, sfcp.Identity(y.Public): {ID: "y", Policy: sfcp.Policy{Key: sfcp.Identity(y.Public), Member: true, Tunnel: true}}}
	lookup := func(key sfcp.Identity) (sfcp.Peer, bool) { p, ok := peers[key]; return p, ok }
	client, err := sfcp.NewTransport(x, cluster, lookup)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	server, err := sfcp.NewTransport(y, cluster, lookup)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	scope12, scope13 := []byte("across:n1:n2"), []byte("across:n1:n3")
	var mu sync.Mutex
	accepted := map[string]PacketPeer{}
	if err = server.OnPath(func(_ context.Context, _ *sfcp.Session, scope []byte, mtu int) error {
		if mtu != 1280 || !bytes.Equal(scope, scope12) && !bytes.Equal(scope, scope13) {
			return ErrPolicy
		}
		return nil
	}, func(s *sfcp.Session, p sfcp.PathPair) error {
		local, _ := p.Samples()
		mu.Lock()
		accepted[string(local.Scope)] = PacketPeer{Session: s, Path: p}
		mu.Unlock()
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	spec := func(network string, routes ...string) TunnelSpec {
		s := TunnelSpec{Schema: 1, Owner: "owner", Network: network, MTU: 1280}
		for _, r := range routes {
			s.Routes = append(s.Routes, netip.MustParsePrefix(r))
		}
		return s
	}
	limits := PacketLimits{QueuePackets: 8, QueueBytes: 32 << 10}
	io1, io2, io3 := newRouteMemoryIO(), newRouteMemoryIO(), newRouteMemoryIO()
	// X's n1 plane starts with the n2 path only (the n3 path refused)
	plane1, err := NewPacketPlane(ctx, x.Public, n1, spec("n1", "198.19.51.0/28", "198.19.53.0/28"), io1, limits, PacketPlan{Policy: p1})
	if err != nil {
		t.Fatal(err)
	}
	defer plane1.Stop()
	// Y's planes route n3 and n2 too: only the policy keeps them apart
	plane2, err := NewPacketPlane(ctx, y.Public, n2, spec("n2", "198.19.50.0/28", "198.19.53.0/28"), io2, limits, PacketPlan{Policy: p2})
	if err != nil {
		t.Fatal(err)
	}
	defer plane2.Stop()
	plane3, err := NewPacketPlane(ctx, y.Public, n3, spec("n3", "198.19.50.0/28", "198.19.51.0/28"), io3, limits, PacketPlan{Policy: p3})
	if err != nil {
		t.Fatal(err)
	}
	defer plane3.Stop()
	if err = client.OnPacket(func(s *sfcp.Session, f sfcp.Frame) error { return plane1.Receive(s, f) }); err != nil {
		t.Fatal(err)
	}
	if err = server.OnPacket(func(s *sfcp.Session, f sfcp.Frame) error {
		for _, p := range []*PacketPlane{plane2, plane3} {
			if p.Accepts(s, f) {
				return p.Receive(s, f)
			}
		}
		return ErrPolicy
	}); err != nil {
		t.Fatal(err)
	}
	if err = server.Listen("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	target := peers[sfcp.Identity(y.Public)]
	target.Endpoint = server.Addr().String()
	session, err := client.Dial(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	pair12, err := session.ObservePath(ctx, scope12, 1280)
	if err != nil {
		t.Fatal("n1-n2 path", err)
	}
	mu.Lock()
	back12 := accepted[string(scope12)]
	mu.Unlock()
	if back12.Session == nil {
		t.Fatal("Y did not accept the n1-n2 path")
	}
	plane1.SetPlan(PacketPlan{Policy: p1, Peers: map[[32]byte]PacketPeer{y.Public: {Session: session, Path: pair12, Across: map[[16]byte]sfcp.PathPair{n2: pair12}}}})
	plane2.SetPlan(PacketPlan{Policy: p2, Peers: map[[32]byte]PacketPeer{x.Public: {Session: back12.Session, Path: back12.Path, Across: map[[16]byte]sfcp.PathPair{n1: back12.Path}}}})

	packet := func(src, dst Endpoint) []byte {
		p := make([]byte, 64)
		p[0] = 0x45
		binary.BigEndian.PutUint16(p[2:4], 64)
		p[9] = 17
		copy(p[12:16], src.Address.AsSlice())
		copy(p[16:20], dst.Address.AsSlice())
		return p
	}
	ios := map[*routeMemoryIO]string{io1: "x/n1", io2: "y/n2", io3: "y/n3"}
	// send writes src→dst into from's TUN and wants it out of want's TUN
	// only (nil: out of none).
	send := func(label string, from, want *routeMemoryIO, src, dst Endpoint) {
		t.Helper()
		p := packet(src, dst)
		from.read <- p
		deadline := time.After(time.Second)
		if want == nil {
			deadline = time.After(300 * time.Millisecond)
		}
		for {
			select {
			case got := <-io1.written:
				if want != io1 || !bytes.Equal(got, p) {
					t.Fatalf("%s: came out of x/n1", label)
				}
				return
			case got := <-io2.written:
				if want != io2 || !bytes.Equal(got, p) {
					t.Fatalf("%s: came out of y/n2", label)
				}
				return
			case got := <-io3.written:
				if want != io3 || !bytes.Equal(got, p) {
					t.Fatalf("%s: came out of y/n3", label)
				}
				return
			case <-deadline:
				if want != nil {
					t.Fatalf("%s: never came out of %s", label, ios[want])
				}
				return
			}
		}
	}
	send("a1 to a2", io1, io2, a1, a2)
	send("a2 to a1", io2, io1, a2, a1)
	// without its own path, n3 is not carried over the n2 path
	send("a1 to a3 without the n3 path", io1, nil, a1, a3)

	pair13, err := session.ObservePath(ctx, scope13, 1280)
	if err != nil {
		t.Fatal("n1-n3 path", err)
	}
	mu.Lock()
	back13 := accepted[string(scope13)]
	mu.Unlock()
	if back13.Session != back12.Session {
		t.Fatal("the two paths are not on the one session")
	}
	plane1.SetPlan(PacketPlan{Policy: p1, Peers: map[[32]byte]PacketPeer{y.Public: {Session: session, Path: pair12, Across: map[[16]byte]sfcp.PathPair{n2: pair12, n3: pair13}}}})
	plane3.SetPlan(PacketPlan{Policy: p3, Peers: map[[32]byte]PacketPeer{x.Public: {Session: back13.Session, Path: back13.Path, Across: map[[16]byte]sfcp.PathPair{n1: back13.Path}}}})
	if !plane1.PathReady() || !plane2.PathReady() || !plane3.PathReady() {
		t.Fatal("a plane is not ready with every path open")
	}
	send("a1 to a3", io1, io3, a1, a3)
	send("a3 to a1", io3, io1, a3, a1)
	send("a1 to a2 still", io1, io2, a1, a2)
	send("a2 to a1 still", io2, io1, a2, a1)
	// n2 and n3 are not bridged to each other: neither Y's planes nor X's
	// n1 plane carry a packet between them
	send("a2 to a3", io2, nil, a2, a3)
	send("a3 to a2", io3, nil, a3, a2)
	// X's n1 plane takes a frame only into n1 (a frame from a2 to a3 tagged
	// n1 is refused on receive)
	frame := sfcp.Frame{Purpose: sfcp.Packet, Kind: 1, Fields: []sfcp.Field{{Tag: 1, Required: true, Value: y.Public[:]}, {Tag: 2, Required: true, Value: n1[:]}, {Tag: 3, Required: true, Value: a3.ID[:]}, {Tag: 4, Required: true, Value: packet(a2, a3)}}}
	if plane1.Accepts(session, frame) {
		t.Fatal("x/n1 took a2 to a3")
	}
	// a path is checked against its own network: with the n3 path's entry
	// pointing at n2's, X's plane holds no path for n3
	plane1.SetPlan(PacketPlan{Policy: p1, Peers: map[[32]byte]PacketPeer{y.Public: {Session: session, Path: pair13, Across: map[[16]byte]sfcp.PathPair{n2: pair12}}}})
	send("a1 to a3 with only n2's path named", io1, nil, a1, a3)
	select {
	case got := <-io3.written:
		t.Fatal("late packet out of y/n3", got)
	default:
	}
}
