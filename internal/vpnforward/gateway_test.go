// SPDX-License-Identifier: Apache-2.0

package vpnforward

import (
	"net/netip"
	"testing"

	"github.com/jay94ks/seafield/internal/logsub/logtest"
	"github.com/jay94ks/seafield/internal/sfcp"
)

type downRules struct {
	cand  map[sfcp.Identity]bool
	owned map[netip.Addr]bool
}

func (r downRules) Candidate(_ [32]byte, n sfcp.Identity) bool { return r.cand[n] }
func (r downRules) Owns(_ [32]byte, a netip.Addr) bool         { return r.owned[a] }

type sink struct{ got [][]byte }

func (s *sink) Deliver(_ [32]byte, p []byte) { s.got = append(s.got, p) }

var gM = sfcp.Identity{8}

func dispatcher() (*Dispatcher, *sink) {
	d := NewDispatcher(downRules{cand: map[sfcp.Identity]bool{gM: true}, owned: map[netip.Addr]bool{user: true}})
	s := &sink{}
	d.SetSink(s)
	return d, s
}

func TestUpGoesToTheAnchorSlotAndIsDroppedWithoutOne(t *testing.T) {
	d, _ := dispatcher()
	p := v4(user, cont, 8, 17)
	d.Handle(gA, sfcp.IngressVPNUp, [32]byte{}, p) // no anchor: dropped, no panic
	a, _, i, _ := setup()
	d.SetAnchor(a)
	d.Handle(gA, sfcp.IngressVPNUp, [32]byte{}, p)
	if len(i.got) != 1 || i.got[0] != user {
		t.Fatalf("the anchor did not get the packet: %v", i.got)
	}
	d.SetAnchor(nil)
	d.Handle(gA, sfcp.IngressVPNUp, [32]byte{}, p)
	if len(i.got) != 1 {
		t.Fatal("a cleared slot must drop")
	}
}

func TestDownIsJudgedByTheSenderAndTheAddress(t *testing.T) {
	d, s := dispatcher()
	back := v4(cont, user, 8, 17)
	d.Handle(gM, sfcp.IngressVPNDown, [32]byte{}, back)
	if len(s.got) != 1 {
		t.Fatalf("a Down from a candidate for a reserved address must arrive: %d", len(s.got))
	}
	d.Handle(gA, sfcp.IngressVPNDown, [32]byte{}, back) // not a candidate
	d.Handle(gM, sfcp.IngressVPNDown, [32]byte{}, v4(cont, netip.MustParseAddr("10.9.0.99"), 8, 17))
	d.Handle(gM, sfcp.IngressVPNDown, [32]byte{}, []byte{1, 2, 3})
	if len(s.got) != 1 {
		t.Fatalf("a refused Down reached the entrance: %d", len(s.got))
	}
	d.SetSink(nil)
	d.Handle(gM, sfcp.IngressVPNDown, [32]byte{}, back) // no entrance side: dropped
}

func TestLocalLinkKeepsTheNodesOwnDatagramsOnTheNode(t *testing.T) {
	d, s := dispatcher()
	self := sfcp.Identity{7}
	a, _, i, _ := setup() // the anchor's self is {7}
	d.SetAnchor(a)
	out := &link{}
	l := LocalLink{Self: self, Out: out, D: d}
	// Up to itself: the anchor takes it without a permit (HandleLocal), judged by source.
	if err := l.SendIngressVPN(self, sfcp.IngressVPNUp, [32]byte{}, v4(user, cont, 8, 17)); err != nil || len(i.got) != 1 {
		t.Fatalf("local up: %v %v", err, i.got)
	}
	l.SendIngressVPN(self, sfcp.IngressVPNUp, [32]byte{}, v4(netip.MustParseAddr("10.9.0.77"), cont, 8, 17))
	if len(i.got) != 1 {
		t.Fatal("the local path must still judge the source")
	}
	// Down to itself: judged for the address, delivered to the entrance side.
	// The sender is the node itself, so it must be a candidate too.
	d2 := NewDispatcher(downRules{cand: map[sfcp.Identity]bool{self: true}, owned: map[netip.Addr]bool{user: true}})
	s2 := &sink{}
	d2.SetSink(s2)
	l2 := LocalLink{Self: self, Out: out, D: d2}
	l2.SendIngressVPN(self, sfcp.IngressVPNDown, [32]byte{}, v4(cont, user, 8, 17))
	l2.SendIngressVPN(self, sfcp.IngressVPNDown, [32]byte{}, v4(cont, netip.MustParseAddr("10.9.0.99"), 8, 17))
	if len(s2.got) != 1 {
		t.Fatalf("local down delivered %d, want 1", len(s2.got))
	}
	// Another node goes out over the transport.
	l.SendIngressVPN(gM, sfcp.IngressVPNUp, [32]byte{}, v4(user, cont, 8, 17))
	if len(out.sent) != 1 || out.sent[0].to != gM || len(s.got) != 0 {
		t.Fatalf("a datagram for another node must use the transport: %+v", out.sent)
	}
}

// Two apps with no anchor, interleaved: each app's reason is logged once, not
// once per packet (the key is per app, so they never flip each other's).
func TestNoAnchorIsLoggedOncePerApp(t *testing.T) {
	log := logtest.Start(t)
	d := NewDispatcher(nil)
	a, b := [32]byte{1}, [32]byte{2}
	d.keys.Forget(a, "vpn-forward/no-anchor") // the log memory is process-wide: start clean
	d.keys.Forget(b, "vpn-forward/no-anchor")
	for i := 0; i < 20; i++ {
		d.Handle(sfcp.Identity{9}, sfcp.IngressVPNUp, a, []byte{0})
		d.Handle(sfcp.Identity{9}, sfcp.IngressVPNUp, b, []byte{0})
	}
	if n := log.Count(ReasonNoAnchorSlot); n != 2 {
		t.Fatalf("logged %d times, want once per app", n)
	}
}
