// SPDX-License-Identifier: Apache-2.0

package app

import (
	"encoding/binary"
	"errors"
	"net/netip"
	"sync"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/vpnforward"
)

func key(b byte) [32]byte { return [32]byte{b} }

func apps(candidates ...string) []vpnforward.AnchorApp {
	return []vpnforward.AnchorApp{{App: key(1), Owner: key(9), Network: "net", Candidates: candidates}}
}

func peerOf(k [32]byte) anchorPeer { return anchorPeer{Key: k, Peer: network.PacketPeer{WireKey: k}} }

// The first committed candidate this node can reach is current; every other
// reachable candidate is accepted. A node that is a candidate serves.
func TestVirtualPlanPicksTheFirstReachableCandidate(t *testing.T) {
	local := key(100)
	peers := map[string]anchorPeer{"a": peerOf(key(11)), "c": peerOf(key(13))}
	got := virtualPlans(apps("a", "b", "c"), "x", local, peers, nil, nil)[key(9)]
	if got.Current != key(11) || got.Serve || len(got.Candidates) != 2 {
		t.Fatalf("plan: current %x serve %t candidates %d", got.Current[:2], got.Serve, len(got.Candidates))
	}
	// the first candidate's path closes: the next reachable one is current by
	// the next plan alone
	delete(peers, "a")
	if got = virtualPlans(apps("a", "b", "c"), "x", local, peers, nil, nil)[key(9)]; got.Current != key(13) {
		t.Fatalf("after the first left: current %x", got.Current[:2])
	}
	// nothing reachable: no current, the plane drops with its own reason
	if got = virtualPlans(apps("a", "b", "c"), "x", local, nil, nil, nil)[key(9)]; got.Current != ([32]byte{}) || got.Serve {
		t.Fatal("a plan with no reachable candidate picked one")
	}
}

// This node is a candidate: it serves, it is current while it is the first
// reachable one, and the plane's local key stands for it.
func TestVirtualPlanForACandidateNode(t *testing.T) {
	local := key(100)
	deliver := func(app [32]byte) func([]byte) []byte { return func([]byte) []byte { return app[:1] } }
	peers := map[string]anchorPeer{"b": peerOf(key(12))}
	got := virtualPlans(apps("a", "b"), "a", local, peers, deliver, nil)[key(9)]
	if !got.Serve || got.Current != local || got.Deliver == nil || len(got.Candidates) != 1 {
		t.Fatalf("plan: serve %t current %x deliver %t", got.Serve, got.Current[:2], got.Deliver != nil)
	}
	if r := got.Deliver(nil); len(r) != 1 || r[0] != 1 {
		t.Fatal("the delivery is not the app's")
	}
	// first in the order is another node that is reachable: it is current,
	// this node still serves
	got = virtualPlans(apps("b", "a"), "a", local, peers, deliver, nil)[key(9)]
	if !got.Serve || got.Current != key(12) {
		t.Fatalf("an earlier reachable candidate is not current: %x", got.Current[:2])
	}
	// a node that is not a candidate never gets a delivery
	if g := virtualPlans(apps("b"), "x", local, peers, deliver, nil)[key(9)]; g.Serve || g.Deliver != nil {
		t.Fatal("a node that is not a candidate serves")
	}
}

// A candidate is known by the key its session now has: a rotated key is the
// key the plane takes packets from, and the old one no longer is.
func TestVirtualPlanFollowsRotatedKeys(t *testing.T) {
	local := key(100)
	old := peerOf(key(11))
	got := virtualPlans(apps("a"), "x", local, map[string]anchorPeer{"a": old}, nil, nil)[key(9)]
	if _, ok := got.Candidates[key(11)]; !ok || got.Current != key(11) {
		t.Fatal("the candidate is not under its key")
	}
	rotated := peerOf(key(21))
	got = virtualPlans(apps("a"), "x", local, map[string]anchorPeer{"a": rotated}, nil, nil)[key(9)]
	if _, ok := got.Candidates[key(11)]; ok {
		t.Fatal("the old key is still accepted")
	}
	if _, ok := got.Candidates[key(21)]; !ok || got.Current != key(21) {
		t.Fatal("the new key is not accepted and current")
	}
	// the plane must be retargeted when only the key changed
	a := virtualSource(virtualPlans(apps("a"), "x", local, map[string]anchorPeer{"a": old}, nil, nil))
	b := virtualSource(virtualPlans(apps("a"), "x", local, map[string]anchorPeer{"a": rotated}, nil, nil))
	if string(a) == string(b) {
		t.Fatal("a rotated candidate key does not change the plan's source")
	}
	// an entry without a key is not taken
	if g := virtualPlans(apps("a"), "x", local, map[string]anchorPeer{"a": {}}, nil, nil)[key(9)]; len(g.Candidates) != 0 {
		t.Fatal("a candidate without a key was taken")
	}
}

// With no plane running the injection is refused, never dropped silently.
func TestVPNHubRefusesWithoutAPlane(t *testing.T) {
	h := newVPNHub()
	if err := h.Inject(key(1), netip.MustParseAddr("10.9.0.5"), []byte{0x45}); err == nil {
		t.Fatal("injected without a plane")
	}
	if r := h.Deliver(key(1))([]byte{0x45}); r != nil {
		t.Fatal("delivered without an anchor")
	}
}

type tooSmall struct{}

func (tooSmall) SendIngressVPN(sfcp.Identity, uint8, [32]byte, []byte) error {
	return &sfcp.IngressVPNTooBigError{Limit: 600}
}

type allAddrs struct{}

func (allAddrs) Entrance([32]byte, sfcp.Identity) string { return "" }
func (allAddrs) Owns([32]byte, netip.Addr) bool          { return true }

type nullInject struct{}

func (nullInject) Inject([32]byte, netip.Addr, []byte) error { return nil }

func udp4(src, dst string, payload int) []byte {
	p := make([]byte, 20+payload)
	p[0] = 0x45
	binary.BigEndian.PutUint16(p[2:4], uint16(len(p)))
	p[8], p[9] = 64, 17
	copy(p[12:16], netip.MustParseAddr(src).AsSlice())
	copy(p[16:20], netip.MustParseAddr(dst).AsSlice())
	return p
}

// Two users whose links are both too small: the first big packet gets one
// ICMP reply, and the reply, which is itself too big for the other link,
// gets none. The reply path ends in vpnforward, behind Deliver.
func TestTooBigRepliesEndAfterOne(t *testing.T) {
	self := sfcp.Identity{1}
	app := key(1)
	a := vpnforward.NewAnchor(self, allAddrs{}, nullInject{}, tooSmall{})
	// both users' addresses have been seen on this node
	a.HandleLocal(self, app, udp4("10.9.0.5", "10.9.0.6", 8))
	a.HandleLocal(self, app, udp4("10.9.0.6", "10.9.0.5", 8))
	h := newVPNHub()
	h.SetAnchor(a)
	deliver := h.Deliver(app)
	first := deliver(udp4("10.9.0.6", "10.9.0.5", 900))
	if len(first) == 0 || first[9] != 1 {
		t.Fatalf("the first big packet got no ICMP reply: %x", first)
	}
	if second := deliver(first); second != nil {
		t.Fatalf("a reply was answered with another reply: %x", second)
	}
}

func snapOf(candidates ...string) *vpnSnapshot {
	keys := map[string]sfcp.Identity{"a": {11}, "b": {12}, "c": {13}}
	return &vpnSnapshot{keyOf: keys, candidates: map[[32]byte][]string{key(1): candidates}}
}

// The entrance moves to the next candidate when the first one's session is
// gone, goes back when it returns, and each step is a read: nothing is
// written anywhere (the function has no way to).
func TestEntranceAnchorMovesWithTheSessionsAndBack(t *testing.T) {
	up := map[sfcp.Identity]bool{{11}: true, {12}: true}
	connected := func(k sfcp.Identity) bool { return up[k] }
	s := snapOf("a", "b", "c")
	local := sfcp.Identity{100}
	if k, ok := anchorOf(s, key(1), "x", local, connected); !ok || k != (sfcp.Identity{11}) {
		t.Fatalf("first: %v %t", k, ok)
	}
	up[sfcp.Identity{11}] = false
	if k, ok := anchorOf(s, key(1), "x", local, connected); !ok || k != (sfcp.Identity{12}) {
		t.Fatalf("after the first closed: %v %t", k, ok)
	}
	up[sfcp.Identity{11}] = true
	if k, _ := anchorOf(s, key(1), "x", local, connected); k != (sfcp.Identity{11}) {
		t.Fatalf("after it returned: %v", k)
	}
	// this node first in the list: itself, no session needed
	if k, ok := anchorOf(s, key(1), "a", local, func(sfcp.Identity) bool { return false }); !ok || k != local {
		t.Fatalf("self: %v %t", k, ok)
	}
	// a removed app, a nil snapshot, or nobody reachable: none
	for name, c := range map[string]struct {
		s   *vpnSnapshot
		app [32]byte
	}{"no snapshot": {nil, key(1)}, "unknown app": {s, key(2)}, "no candidates": {snapOf(), key(1)}} {
		if _, ok := anchorOf(c.s, c.app, "x", local, connected); ok {
			t.Fatalf("%s: an anchor was picked", name)
		}
	}
	up[sfcp.Identity{11}], up[sfcp.Identity{12}] = false, false
	if _, ok := anchorOf(s, key(1), "x", local, connected); ok {
		t.Fatal("an unreachable candidate was picked")
	}
}

// Two nodes that see different sessions pick different current candidates for
// a while; the plans still accept both, so a packet that reaches either one is
// taken, and neither plan forwards it on (the plane never sends a packet on
// after it arrived: plane_virtual_test.go).
func TestTwoNodesMayPickDifferentCandidatesAndBothAreAccepted(t *testing.T) {
	local := key(100)
	both := map[string]anchorPeer{"a": peerOf(key(11)), "b": peerOf(key(12))}
	onlyB := map[string]anchorPeer{"b": peerOf(key(12))}
	n1 := virtualPlans(apps("a", "b"), "x", local, both, nil, nil)[key(9)]
	n2 := virtualPlans(apps("a", "b"), "y", local, onlyB, nil, nil)[key(9)]
	if n1.Current != key(11) || n2.Current != key(12) {
		t.Fatalf("currents: %x %x", n1.Current[:2], n2.Current[:2])
	}
	if _, ok := n1.Candidates[key(12)]; !ok {
		t.Fatal("node 1 does not accept the candidate node 2 picked")
	}
}

// The books change under a packet being delivered: the app or its candidate
// list is removed, and the packet is dropped, never a panic (run with -race).
func TestDeliverWhileTheAppIsRemoved(t *testing.T) {
	n := &vpnNode{}
	app := key(1)
	self := sfcp.Identity{1}
	a := vpnforward.NewAnchor(self, vpnRules{n}, nullInject{}, tooSmall{})
	h := newVPNHub()
	h.SetAnchor(a)
	deliver := h.Deliver(app)
	pkt := udp4("10.9.0.6", "10.9.0.5", 900)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 2000; i++ {
			if i%2 == 0 {
				n.snap.Store(snapOf("a"))
			} else {
				n.snap.Store(nil)
			}
			h.SetAnchor(a)
		}
	}()
	for i := 0; i < 2000; i++ {
		deliver(pkt)
		anchorOf(n.snap.Load(), app, "x", self, func(sfcp.Identity) bool { return true })
	}
	<-done
}

// An entrance with no plane and no tunnel of the network works from the
// committed snapshot alone: the pools are the app's own whether or not an
// endpoint holds the address, an unused internal address never goes out, and
// the anchor is another node.
func TestEntranceWithoutAPlaneJudgesFromTheSnapshot(t *testing.T) {
	s := snapOf("a")
	s.pools = map[[32]byte][]netip.Prefix{key(1): {netip.MustParsePrefix("10.71.1.0/24")}}
	n := &vpnNode{}
	n.snap.Store(s)
	p := vpnPaths{n}
	if !p.Referenced(key(1), netip.MustParseAddr("10.71.1.200")) {
		t.Fatal("an unused address inside the pool is not the network's")
	}
	if !p.Referenced(key(1), netip.MustParseAddr("::ffff:10.71.1.7")) {
		t.Fatal("a mapped address is not unmapped")
	}
	if p.Referenced(key(1), netip.MustParseAddr("8.8.8.8")) || p.Referenced(key(2), netip.MustParseAddr("10.71.1.200")) {
		t.Fatal("an outside address, or another app's pool, counted")
	}
	if k, ok := anchorOf(s, key(1), "g", sfcp.Identity{100}, func(sfcp.Identity) bool { return true }); !ok || k != (sfcp.Identity{11}) {
		t.Fatalf("anchor: %v %t", k, ok)
	}
}

// A node with no virtual app pays for the apps book only: once it has seen
// that there are none, a change elsewhere reads no other book.
func TestSnapshotWithNoVirtualAppWatchesOnlyTheAppsBook(t *testing.T) {
	s, err := state.New("admin")
	if err != nil {
		t.Fatal(err)
	}
	r := &Runtime{controlPolicy: control.Policy{Cluster: key(5), TrustRoot: key(6)}}
	n := &vpnNode{r: r}
	n.Update(s)
	if !n.idle || n.snap.Load() != nil {
		t.Fatalf("idle %t snapshot %v", n.idle, n.snap.Load())
	}
	var mu sync.Mutex
	var read []string
	stop := state.TraceObjectReadsForTest(func(k string, _ bool) { mu.Lock(); read = append(read, k); mu.Unlock() })
	defer stop()
	n.Update(s)
	mu.Lock()
	defer mu.Unlock()
	for _, k := range read {
		if k != control.VirtualAppsKey {
			t.Fatalf("an idle update read %q", k)
		}
	}
}

func TestPlaneRefusalsAreGivenFixedReasons(t *testing.T) {
	if injectRefusal(nil) != nil {
		t.Fatal("no error stays none")
	}
	var r *vpnforward.InjectRefused
	if err := injectRefusal(network.ErrPolicy); !errors.As(err, &r) || r.Why != vpnforward.ReasonPolicy {
		t.Fatalf("policy refusal = %v", err)
	}
	// the plane's own reason is carried, still an ErrPolicy for who tests that
	if err := injectRefusal(&network.Refused{Reason: network.RefusedNoCurrent}); !errors.As(err, &r) || r.Why != vpnforward.ReasonPlanePrefix+network.RefusedNoCurrent {
		t.Fatalf("plane reason = %v", err)
	}
	if !errors.Is(&network.Refused{Reason: network.RefusedTooLarge}, network.ErrPolicy) {
		t.Fatal("a plane refusal is no ErrPolicy")
	}
	h := newVPNHub()
	if err := h.Inject([32]byte{1}, netip.MustParseAddr("10.9.0.2"), nil); !errors.As(err, &r) || r.Why != vpnforward.ReasonNoPlane {
		t.Fatalf("no plane = %v", err)
	}
}
