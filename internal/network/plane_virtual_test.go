// SPDX-License-Identifier: Apache-2.0

package network

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/sfcp"
)

type virtualRig struct {
	x, m1, m2              *PacketPlane
	ioX, io1, io2          *routeMemoryIO
	sx, s1, s2             *sfcp.Session // X's session toward... see link
	xTo1, xTo2             PacketPeer    // X's view of M1 and M2
	m1ToX, m2ToX           PacketPeer
	m1To2, m2To1           PacketPeer // the direct session between the candidates
	keyX, key1, key2, vk   [32]byte
	policy                 PacketPolicy
	container, user, user2 Endpoint
	got1, got2             *delivered
	plans                  func(current1, current2 [32]byte, serve1, serve2 bool, cand map[[32]byte]PacketPeer)
}

type delivered struct {
	mu    sync.Mutex
	l     [][]byte
	reply func([]byte) []byte // what Deliver sends back, when set
}

func (d *delivered) setReply(f func([]byte) []byte) {
	d.mu.Lock()
	d.reply = f
	d.mu.Unlock()
}

func (d *delivered) take(b []byte) []byte {
	d.mu.Lock()
	d.l = append(d.l, bytes.Clone(b))
	reply := d.reply
	d.mu.Unlock()
	if reply != nil {
		return reply(b)
	}
	return nil
}
func (d *delivered) n() int { d.mu.Lock(); defer d.mu.Unlock(); return len(d.l) }

func ipPacket(src, dst netip.Addr) []byte {
	p := make([]byte, 64)
	p[0] = 0x45
	binary.BigEndian.PutUint16(p[2:4], 64)
	p[9] = 17
	copy(p[12:16], src.AsSlice())
	copy(p[16:20], dst.AsSlice())
	return p
}

// newVirtualRig runs three real planes over real SFCP sessions: X holds a
// container, M1 and M2 are committed anchor candidates of a VPN app whose
// users are endpoints of the app's virtual owner.
func newVirtualRig(t *testing.T) *virtualRig {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	ids := make([]*identity.Identity, 3)
	for i := range ids {
		var err error
		if ids[i], err = identity.Create(t.TempDir()); err != nil {
			t.Fatal(err)
		}
	}
	r := &virtualRig{keyX: ids[0].Public, key1: ids[1].Public, key2: ids[2].Public}
	cluster := [32]byte{9}
	net := NetworkID(cluster, "n")
	r.vk = VirtualOwner(cluster, [32]byte{1})
	ep := func(owner [32]byte, id byte, addr string) Endpoint {
		return Endpoint{Owner: owner, Network: net, ID: [16]byte{id}, Address: netip.MustParseAddr(addr)}
	}
	r.container, r.user, r.user2 = ep(r.keyX, 1, "10.0.0.5"), ep(r.vk, 2, "10.8.0.2"), ep(r.vk, 3, "10.8.0.3")
	var err error
	if r.policy, err = NewPacketPolicy([]Endpoint{r.container, r.user, r.user2}); err != nil {
		t.Fatal(err)
	}
	peers := map[sfcp.Identity]sfcp.Peer{}
	for i, id := range ids {
		peers[sfcp.Identity(id.Public)] = sfcp.Peer{ID: string(rune('x' + i)), Policy: sfcp.Policy{Key: sfcp.Identity(id.Public), Member: true, Tunnel: true}}
	}
	lookup := func(key sfcp.Identity) (sfcp.Peer, bool) { p, ok := peers[key]; return p, ok }
	tr := make([]*sfcp.Transport, 3)
	for i, id := range ids {
		if tr[i], err = sfcp.NewTransport(id, cluster, lookup); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { tr[i].Close() })
	}
	var mu sync.Mutex
	accepted := map[string]PacketPeer{}
	if err = tr[0].OnPath(func(_ context.Context, _ *sfcp.Session, scope []byte, mtu int) error { return nil }, func(s *sfcp.Session, p sfcp.PathPair) error {
		local, _ := p.Samples()
		mu.Lock()
		accepted[string(local.Scope)] = PacketPeer{Session: s, Path: p}
		mu.Unlock()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var back12 PacketPeer
	if err = tr[1].OnPath(func(_ context.Context, _ *sfcp.Session, scope []byte, mtu int) error { return nil }, func(s *sfcp.Session, p sfcp.PathPair) error {
		mu.Lock()
		back12 = PacketPeer{Session: s, Path: p}
		mu.Unlock()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	spec := TunnelSpec{Schema: 1, Owner: "owner", Network: "n", MTU: 1280, Routes: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/24"), netip.MustParsePrefix("10.8.0.0/24")}}
	limits := PacketLimits{QueuePackets: 8, QueueBytes: 32 << 10}
	r.ioX, r.io1, r.io2 = newRouteMemoryIO(), newRouteMemoryIO(), newRouteMemoryIO()
	mk := func(local [32]byte, io *routeMemoryIO) *PacketPlane {
		p, err := NewPacketPlane(ctx, local, net, spec, io, limits, PacketPlan{Policy: r.policy})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { p.Stop() })
		return p
	}
	r.x, r.m1, r.m2 = mk(r.keyX, r.ioX), mk(r.key1, r.io1), mk(r.key2, r.io2)
	_ = tr[0].OnPacket(func(s *sfcp.Session, f sfcp.Frame) error { return r.x.Receive(s, f) })
	_ = tr[1].OnPacket(func(s *sfcp.Session, f sfcp.Frame) error { return r.m1.Receive(s, f) })
	_ = tr[2].OnPacket(func(s *sfcp.Session, f sfcp.Frame) error { return r.m2.Receive(s, f) })
	for _, x := range tr[:2] {
		if err = x.Listen("127.0.0.1:0"); err != nil {
			t.Fatal(err)
		}
	}
	target := peers[sfcp.Identity(ids[0].Public)]
	target.Endpoint = tr[0].Addr().String()
	for i, scope := range []string{"vpn:m1", "vpn:m2"} {
		s, err := tr[i+1].Dial(ctx, target)
		if err != nil {
			t.Fatal(err)
		}
		pair, err := s.ObservePath(ctx, []byte(scope), 1280)
		if err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		back := accepted[scope]
		mu.Unlock()
		if back.Session == nil {
			t.Fatal("X did not accept the path of", scope)
		}
		if i == 0 {
			r.xTo1, r.m1ToX = back, PacketPeer{Session: s, Path: pair}
		} else {
			r.xTo2, r.m2ToX = back, PacketPeer{Session: s, Path: pair}
		}
	}
	// M2 reaches M1 directly too
	t1 := peers[sfcp.Identity(ids[1].Public)]
	t1.Endpoint = tr[1].Addr().String()
	s21, err := tr[2].Dial(ctx, t1)
	if err != nil {
		t.Fatal(err)
	}
	pair21, err := s21.ObservePath(ctx, []byte("vpn:m2m1"), 1280)
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	r.m2To1, r.m1To2 = PacketPeer{Session: s21, Path: pair21}, back12
	mu.Unlock()
	if r.m1To2.Session == nil {
		t.Fatal("M1 did not accept the path of M2")
	}
	r.got1, r.got2 = &delivered{}, &delivered{}
	r.plans = func(current1, current2 [32]byte, serve1, serve2 bool, cand map[[32]byte]PacketPeer) {
		r.x.SetPlan(PacketPlan{Policy: r.policy, Virtual: map[[32]byte]VirtualPlan{r.vk: {Candidates: cand, Current: current1}}})
		r.m1.SetPlan(PacketPlan{Policy: r.policy, Peers: map[[32]byte]PacketPeer{r.keyX: r.m1ToX}, Virtual: map[[32]byte]VirtualPlan{r.vk: {Candidates: map[[32]byte]PacketPeer{r.key2: r.m1To2}, Current: current2, Serve: serve1, Deliver: r.got1.take}}})
		r.m2.SetPlan(PacketPlan{Policy: r.policy, Peers: map[[32]byte]PacketPeer{r.keyX: r.m2ToX}, Virtual: map[[32]byte]VirtualPlan{r.vk: {Candidates: map[[32]byte]PacketPeer{r.key1: r.m2To1}, Current: current2, Serve: serve2, Deliver: r.got2.take}}})
	}
	return r
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("timed out waiting for", what)
}

func expectNone(t *testing.T, what string, ok func() bool) {
	t.Helper()
	time.Sleep(300 * time.Millisecond)
	if ok() {
		t.Fatal(what)
	}
}

// G reaches M2 although X believes M1 is current, and M2 even believes M1 is
// the anchor: any committed candidate injects and delivers. The user's packet
// reaches the container, and the container's answer goes back through M2 (the
// candidate the address last came through), not to M1, and never anywhere
// else. A user nobody has heard from yet is answered through the current one.
func TestAnyCommittedCandidateInjectsAndTheAnswerComesBackThroughIt(t *testing.T) {
	r := newVirtualRig(t)
	cand := map[[32]byte]PacketPeer{r.key1: r.xTo1, r.key2: r.xTo2}
	r.plans(r.key1, r.key1, true, true, cand)

	up := ipPacket(r.user.Address, r.container.Address)
	if err := r.m2.InjectUser(r.user.Address, up); err != nil {
		t.Fatal("M2 refused although it is a committed candidate:", err)
	}
	select {
	case got := <-r.ioX.written:
		if !bytes.Equal(got, up) {
			t.Fatal("the container got another packet")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the user's packet never reached the container")
	}

	down := ipPacket(r.container.Address, r.user.Address)
	r.ioX.read <- down
	waitFor(t, "M2 to deliver the answer", func() bool { return r.got2.n() == 1 })
	if r.got1.n() != 0 {
		t.Fatal("the answer went to M1, the node X believes is current")
	}

	// a user nobody has heard from: X's current choice, M1
	r.ioX.read <- ipPacket(r.container.Address, r.user2.Address)
	waitFor(t, "M1 to deliver for a new user", func() bool { return r.got1.n() == 1 })
	if r.got2.n() != 1 {
		t.Fatal("the new user's answer also went to M2")
	}
}

// A node that is not a committed candidate refuses to inject, and a packet
// whose source is not one of the virtual owner's users is not injected.
func TestANodeThatIsNotACandidateDoesNotInjectAndForeignSourcesAreRefused(t *testing.T) {
	r := newVirtualRig(t)
	r.plans(r.key1, r.key1, true, false, map[[32]byte]PacketPeer{r.key1: r.xTo1, r.key2: r.xTo2})
	why := func(err error) string {
		var f *Refused
		if !errors.As(err, &f) {
			return ""
		}
		return f.Reason
	}
	err := r.m2.InjectUser(r.user.Address, ipPacket(r.user.Address, r.container.Address))
	if err == nil || why(err) != RefusedNotServed {
		t.Fatalf("a node that is not a candidate injected: %v", err)
	}
	err = r.m1.InjectUser(r.container.Address, ipPacket(r.container.Address, r.user.Address))
	if err == nil || why(err) != RefusedNotServed {
		t.Fatalf("a source that is no user's address was injected: %v", err)
	}
	err = r.m1.InjectUser(r.user.Address, ipPacket(r.user2.Address, r.container.Address))
	if err == nil || why(err) != RefusedSourceMoved {
		t.Fatalf("a packet with another source than the claimed one was injected: %v", err)
	}
	big := ipPacket(r.user.Address, r.container.Address)
	big = append(big, make([]byte, 2000)...)
	binary.BigEndian.PutUint16(big[2:4], uint16(len(big)))
	if err = r.m1.InjectUser(r.user.Address, big); why(err) != RefusedTooLarge {
		t.Fatalf("an oversized packet: %v", err)
	}
	if err = r.m1.InjectUser(r.user.Address, ipPacket(r.user.Address, netip.MustParseAddr("10.77.7.7"))); why(err) != RefusedDstUnknown {
		t.Fatalf("an unknown destination: %v", err)
	}
	expectNone(t, "something reached the container", func() bool { return len(r.ioX.written) > 0 })
}

// A packet from a session that is not a committed candidate is not taken as a
// user's, and once a candidate leaves the plan what the node remembered of its
// users goes with it.
func TestAPacketFromANonCandidateIsRefusedAndMemoryFollowsThePlan(t *testing.T) {
	r := newVirtualRig(t)
	r.plans(r.key1, r.key1, true, true, map[[32]byte]PacketPeer{r.key1: r.xTo1, r.key2: r.xTo2})
	if err := r.m2.InjectUser(r.user.Address, ipPacket(r.user.Address, r.container.Address)); err != nil {
		t.Fatal(err)
	}
	<-r.ioX.written
	if via, ok := r.x.users.get(r.user.Address); !ok || via != r.key2 {
		t.Fatalf("X remembers %v %v, want M2", via, ok)
	}
	// M2 stops being a candidate of the plan X holds: its memory goes, its
	// next packet is refused, and the answer goes to the current one.
	r.x.SetPlan(PacketPlan{Policy: r.policy, Virtual: map[[32]byte]VirtualPlan{r.vk: {Candidates: map[[32]byte]PacketPeer{r.key1: r.xTo1}, Current: r.key1}}})
	if _, ok := r.x.users.get(r.user.Address); ok {
		t.Fatal("X still remembers a path through a node that is no candidate")
	}
	if err := r.m2.InjectUser(r.user.Address, ipPacket(r.user.Address, r.container.Address)); err != nil {
		t.Fatal("the sender side refused:", err)
	}
	expectNone(t, "X took a packet from a node that is not a candidate", func() bool { return len(r.ioX.written) > 0 })
	r.ioX.read <- ipPacket(r.container.Address, r.user.Address)
	waitFor(t, "the answer to go to the current candidate", func() bool { return r.got1.n() == 1 })
}

// A virtual owner is never a peer, this node or the wire key: such an entry is
// left out of the plan, and a plan with a candidate list naming it is too.
func TestAVirtualOwnerThatIsAPeerOrThisNodeIsLeftOut(t *testing.T) {
	r := newVirtualRig(t)
	r.x.SetPlan(PacketPlan{Policy: r.policy, Peers: map[[32]byte]PacketPeer{r.key1: r.xTo1}, Virtual: map[[32]byte]VirtualPlan{r.key1: {Serve: true}, r.keyX: {Serve: true}, {}: {Serve: true}, r.vk: {Candidates: map[[32]byte]PacketPeer{r.keyX: r.xTo1, {}: r.xTo1, r.key2: r.xTo2}}}})
	plan := r.x.plan.Load()
	if len(plan.Virtual) != 1 || len(plan.Virtual[r.vk].Candidates) != 1 {
		t.Fatalf("plan keeps %d virtual owners, %d candidates", len(plan.Virtual), len(plan.Virtual[r.vk].Candidates))
	}
}

// A user is one virtual container: users reach each other as containers do,
// through the one outbound rule, and a packet that arrives is delivered or
// dropped, never sent on. Same anchor: delivered where it is injected. Two
// anchors: u2 last came in through M1, u injects at M2, and the packet goes M2
// to M1 and is delivered there.
func TestUsersReachEachOtherThroughTheOutboundRule(t *testing.T) {
	r := newVirtualRig(t)
	r.plans(r.key1, r.key2, true, true, map[[32]byte]PacketPeer{r.key1: r.xTo1, r.key2: r.xTo2})

	// same anchor: M2 is current for itself and the packet is delivered there
	if err := r.m2.InjectUser(r.user.Address, ipPacket(r.user.Address, r.user2.Address)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "M2 to deliver to a user", func() bool { return r.got2.n() == 1 })
	if r.got1.n() != 0 {
		t.Fatal("delivered at the other candidate")
	}

	// two anchors: u2 came in through M1
	if err := r.m1.InjectUser(r.user2.Address, ipPacket(r.user2.Address, r.container.Address)); err != nil {
		t.Fatal(err)
	}
	<-r.ioX.written
	if err := r.m2.InjectUser(r.user.Address, ipPacket(r.user.Address, r.user2.Address)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "M2 to deliver to u2 (current)", func() bool { return r.got2.n() == 2 })

	// M1 remembers u2's answers itself; M2 has not heard from u2, so it uses
	// its current candidate (M2 here). Teach M2 that u2 is behind M1.
	r.m2.users.remember(r.user2.Address, r.key1)
	if err := r.m2.InjectUser(r.user.Address, ipPacket(r.user.Address, r.user2.Address)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "M1 to deliver what M2 sent", func() bool { return r.got1.n() == 1 })
	if r.got2.n() != 2 {
		t.Fatal("M2 delivered a packet it remembers is behind M1")
	}
	// M1 delivered it and did not send it on: nothing came out of X
	expectNone(t, "a delivered user packet was sent on", func() bool { return len(r.ioX.written) > 0 })
}

// What Deliver asks to send back (an ICMP reply) is sent after the plane let
// go of its locks, as the user the packet was for.
func TestADeliveryReplyIsSentBackAfterTheLocksAreLetGo(t *testing.T) {
	r := newVirtualRig(t)
	r.plans(r.key1, r.key2, true, true, map[[32]byte]PacketPeer{r.key1: r.xTo1, r.key2: r.xTo2})
	r.got2.setReply(func(b []byte) []byte {
		// the answer to a container's packet: from the user back to it
		return ipPacket(r.user.Address, r.container.Address)
	})
	r.m2.users.remember(r.user.Address, r.key2)
	r.x.users.remember(r.user.Address, r.key2)
	r.ioX.read <- ipPacket(r.container.Address, r.user.Address)
	select {
	case got := <-r.ioX.written:
		if !bytes.Equal(got, ipPacket(r.user.Address, r.container.Address)) {
			t.Fatal("the container got another packet")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the reply never came back through the plane")
	}
	if r.got2.n() != 1 {
		t.Fatalf("delivered %d times", r.got2.n())
	}
}

// A packet from one user to another that arrives at an anchor holding the
// destination's entrance is delivered on the spot, whichever candidate that
// anchor thinks is current (here M1, which it has no path to). Without the
// entrance it is dropped as before, and the container rule is not touched.
func TestAnchorDeliversUserToUserWhenItKnowsTheEntrance(t *testing.T) {
	r := newVirtualRig(t)
	known := false
	setM2 := func(knows func(netip.Addr) bool) {
		r.m2.SetPlan(PacketPlan{Policy: r.policy, Peers: map[[32]byte]PacketPeer{r.keyX: r.m2ToX}, Virtual: map[[32]byte]VirtualPlan{r.vk: {
			Candidates: map[[32]byte]PacketPeer{}, Current: r.key1, Serve: true, Deliver: r.got2.take, Knows: knows,
		}}})
	}
	setM2(nil)
	pkt := ipPacket(r.user.Address, r.user2.Address)
	if err := r.m2.InjectUser(r.user.Address, pkt); err == nil {
		t.Fatal("a packet for a user with no known entrance and no path to the current candidate was taken")
	}
	setM2(func(a netip.Addr) bool { return known && a == r.user2.Address })
	if err := r.m2.InjectUser(r.user.Address, pkt); err == nil {
		t.Fatal("a packet was delivered before the entrance was known")
	}
	known = true
	if err := r.m2.InjectUser(r.user.Address, pkt); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "M2 to deliver to a user it knows the entrance of", func() bool { return r.got2.n() == 1 })
	// another user's address is not known: still dropped
	if err := r.m2.InjectUser(r.user.Address, ipPacket(r.user.Address, r.container.Address)); err == nil && r.got2.n() != 1 {
		t.Fatal("a container's packet was delivered as a user's")
	}
	if r.got1.n() != 0 {
		t.Fatal("delivered at the other candidate")
	}
}
