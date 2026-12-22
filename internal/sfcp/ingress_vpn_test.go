// SPDX-License-Identifier: Apache-2.0

package sfcp

import (
	"bytes"
	"errors"
	"testing"
	"time"
)

type ivpnGot struct {
	from   Identity
	kind   uint8
	app    [32]byte
	packet []byte
}

func ivpnWaitBudget(t *testing.T, from *Transport, to Identity) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		if s := from.directSession(to); s != nil {
			if _, err := s.PacketBudget(); err == nil {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("the path budget never became known")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func ivpnServe(t *testing.T, tr *Transport) chan ivpnGot {
	t.Helper()
	ch := make(chan ivpnGot, 16)
	if _, err := tr.OnIngressVPN(func(from Identity, kind uint8, app [32]byte, packet []byte) {
		ch <- ivpnGot{from, kind, app, bytes.Clone(packet)}
	}); err != nil {
		t.Fatal(err)
	}
	return ch
}

func ivpnWant(t *testing.T, ch chan ivpnGot) ivpnGot {
	t.Helper()
	select {
	case g := <-ch:
		return g
	case <-time.After(10 * time.Second):
		t.Fatal("no ingress-vpn datagram arrived")
	}
	return ivpnGot{}
}

// The entrance sends a user's packet up and the anchor answers down: the
// receiver learns the sender from its session, whatever the datagram says.
func TestIngressVPNCarriesPacketsBothWays(t *testing.T) {
	n := newThreeNodes(t)
	atM, atG := ivpnServe(t, n.v), ivpnServe(t, n.a)
	ivpnWaitBudget(t, n.a, n.pv.Key)
	ivpnWaitBudget(t, n.v, n.pa.Key)
	app := [32]byte{7}

	if err := n.a.SendIngressVPN(n.pv.Key, IngressVPNUp, app, []byte("up-packet")); err != nil {
		t.Fatal(err)
	}
	g := ivpnWant(t, atM)
	if g.from != n.pa.Key || g.kind != IngressVPNUp || g.app != app || string(g.packet) != "up-packet" {
		t.Fatalf("the anchor got %+v", g)
	}
	if err := n.v.SendIngressVPN(n.pa.Key, IngressVPNDown, app, []byte("down-packet")); err != nil {
		t.Fatal(err)
	}
	g = ivpnWant(t, atG)
	if g.from != n.pv.Key || g.kind != IngressVPNDown || string(g.packet) != "down-packet" {
		t.Fatalf("the entrance got %+v", g)
	}
}

// A packet larger than the path's datagram is not sent and not split: the
// caller gets the limit to answer the user with ICMP "too big"; a packet at
// the limit goes through.
func TestIngressVPNOversizedPacketReturnsTheLimit(t *testing.T) {
	n := newThreeNodes(t)
	atM := ivpnServe(t, n.v)
	ivpnWaitBudget(t, n.a, n.pv.Key)
	s := n.a.directSession(n.pv.Key)
	b, err := s.PacketBudget()
	if err != nil {
		t.Fatal(err)
	}
	limit := b.FrameBytes - ingressVPNHeadSize
	err = n.a.SendIngressVPN(n.pv.Key, IngressVPNUp, [32]byte{1}, make([]byte, limit+1))
	var big *IngressVPNTooBigError
	if !errors.As(err, &big) || big.Limit != limit {
		t.Fatalf("want too big with limit %d, got %v", limit, err)
	}
	select {
	case g := <-atM:
		t.Fatalf("an oversized packet arrived: %d bytes", len(g.packet))
	case <-time.After(300 * time.Millisecond):
	}
	if err := n.a.SendIngressVPN(n.pv.Key, IngressVPNUp, [32]byte{1}, make([]byte, limit)); err != nil {
		t.Fatalf("a packet at the limit: %v", err)
	}
	if g := ivpnWant(t, atM); len(g.packet) != limit {
		t.Fatalf("got %d bytes, want %d", len(g.packet), limit)
	}
}

func TestIngressVPNNoSessionNoHandlerAndBadFrames(t *testing.T) {
	n := newThreeNodes(t)
	ivpnWaitBudget(t, n.a, n.pv.Key)
	// a and b hold no direct session with each other.
	if err := n.a.SendIngressVPN(n.pb.Key, IngressVPNUp, [32]byte{}, []byte("x")); !errors.Is(err, ErrIngressVPNNoSession) {
		t.Fatalf("no direct session: %v", err)
	}
	if err := n.a.SendIngressVPN(n.pv.Key, 9, [32]byte{}, []byte("x")); !errors.Is(err, ErrFrame) {
		t.Fatalf("bad kind: %v", err)
	}
	if err := n.a.SendIngressVPN(n.pv.Key, IngressVPNUp, [32]byte{}, nil); !errors.Is(err, ErrFrame) {
		t.Fatalf("empty packet: %v", err)
	}
	// v serves no handler: the datagram is counted and dropped.
	if err := n.a.SendIngressVPN(n.pv.Key, IngressVPNUp, [32]byte{}, []byte("x")); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for n.v.IngressVPNDropCounts().Off == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the unserved datagram was not counted")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestIngressVPNHeadRoundTripsAndRejectsOthers(t *testing.T) {
	app := [32]byte{3, 4}
	b := encodeIngressVPN(IngressVPNDown, app, []byte("pkt"))
	kind, gotApp, packet, err := decodeIngressVPN(b)
	if err != nil || kind != IngressVPNDown || gotApp != app || string(packet) != "pkt" {
		t.Fatalf("%v %d %v %q", err, kind, gotApp, packet)
	}
	for name, mut := range map[string]func([]byte){
		"magic":   func(b []byte) { b[0] = 'X' },
		"schema":  func(b []byte) { b[4] = 2 },
		"purpose": func(b []byte) { b[6] = byte(Transit) },
		"kind":    func(b []byte) { b[7] = 0 },
	} {
		c := bytes.Clone(b)
		mut(c)
		if _, _, _, err := decodeIngressVPN(c); err == nil {
			t.Fatalf("%s: accepted", name)
		}
	}
	if _, _, _, err := decodeIngressVPN(b[:ingressVPNHeadSize-1]); err == nil {
		t.Fatal("a short head was accepted")
	}
}

// A handler can be given back, and then another can take the slot: a runtime
// started again on the same transport. A second one while the first is held is
// refused, and a stale release never takes a later holder's slot away.
func TestIngressVPNHandlerCanBeReleasedAndTakenAgain(t *testing.T) {
	n := newThreeNodes(t)
	ivpnWaitBudget(t, n.a, n.pv.Key)
	first := make(chan ivpnGot, 4)
	release, err := n.v.OnIngressVPN(func(from Identity, kind uint8, app [32]byte, packet []byte) {
		first <- ivpnGot{from, kind, app, bytes.Clone(packet)}
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := n.v.OnIngressVPN(func(Identity, uint8, [32]byte, []byte) {}); err == nil {
		t.Fatal("a second handler was taken while the first is held")
	}
	release()
	second := ivpnServe(t, n.v)
	release() // stale: must not take the second holder's slot
	if err := n.a.SendIngressVPN(n.pv.Key, IngressVPNUp, [32]byte{1}, []byte("again")); err != nil {
		t.Fatal(err)
	}
	if g := ivpnWant(t, second); string(g.packet) != "again" {
		t.Fatalf("the new holder got %+v", g)
	}
	select {
	case <-first:
		t.Fatal("the released handler still got a datagram")
	default:
	}
	if !n.a.CanSendIngressVPN(n.pv.Key, IngressVPNUp) {
		t.Fatal("a direct session was not counted")
	}
	if n.a.CanSendIngressVPN(Identity{99}, IngressVPNUp) {
		t.Fatal("a peer with no session was counted")
	}
}

// OnPeerLost gives its callback back too, so a restarted runtime leaves no
// callback of the old one behind.
func TestOnPeerLostCanBeReleased(t *testing.T) {
	n := newThreeNodes(t)
	release := n.a.OnPeerLost(func(Peer) {})
	n.a.mu.Lock()
	have := len(n.a.peerLost)
	n.a.mu.Unlock()
	release()
	n.a.mu.Lock()
	after := len(n.a.peerLost)
	n.a.mu.Unlock()
	if after != have-1 {
		t.Fatalf("callbacks %d → %d", have, after)
	}
}
