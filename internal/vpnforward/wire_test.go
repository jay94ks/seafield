// SPDX-License-Identifier: Apache-2.0

package vpnforward

import (
	"context"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// pair stands the entrance G and the anchor M as two members of one cluster
// on real SFCP sessions; G holds the session it dialed to M.
type pair struct {
	g, m   *sfcp.Transport
	gk, mk sfcp.Identity
	gPeer  sfcp.Peer
	mPeer  sfcp.Peer
}

func newPair(t *testing.T) *pair {
	t.Helper()
	ids := [2]*identity.Identity{}
	for i := range ids {
		id, err := identity.Create(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		ids[i] = id
	}
	gk, mk := sfcp.Identity(ids[0].Public), sfcp.Identity(ids[1].Public)
	var mu sync.RWMutex
	peers := map[sfcp.Identity]sfcp.Peer{
		gk: {ID: "node-a", Policy: sfcp.Policy{Key: gk, Member: true, Respond: true, Report: true, Read: true}},
		mk: {ID: "node-m", Policy: sfcp.Policy{Key: mk, Member: true, Respond: true, Report: true, Read: true}},
	}
	lookup := func(k sfcp.Identity) (sfcp.Peer, bool) {
		mu.RLock()
		defer mu.RUnlock()
		p, ok := peers[k]
		return p, ok
	}
	mk2 := func(i int) *sfcp.Transport {
		tr, err := sfcp.NewTransport(ids[i], [32]byte{1}, lookup)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { tr.Close() })
		if err := tr.Listen("127.0.0.1:0"); err != nil {
			t.Fatal(err)
		}
		return tr
	}
	p := &pair{g: mk2(0), m: mk2(1), gk: gk, mk: mk}
	mu.Lock()
	pm := peers[mk]
	pm.Endpoint = p.m.Addr().String()
	peers[mk] = pm
	mu.Unlock()
	p.gPeer, p.mPeer = peers[gk], pm
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := p.g.Dial(ctx, p.mPeer); err != nil {
		t.Fatal(err)
	}
	return p
}

// waitSent retries a send while the path budget is still being found.
func waitFits(t *testing.T, e *Entrance, anchor sfcp.Identity, pk []byte) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		if reply, sent := e.Forward(anchor, AppID("team", "vpn"), pk); sent || reply != nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the packet was never sent")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// End to end on real sessions: the entrance's packet reaches the anchor's
// plane only while the committed rules admit the entrance; the reply goes back
// to it; an oversized packet is answered with ICMP too big by the sender's
// side, never sent.
func TestEntranceAndAnchorOverRealSessions(t *testing.T) {
	p := newPair(t)
	id := AppID("team", "vpn")
	c := committed(t, true, "node-a")
	c.NodeOf = func(k sfcp.Identity) (string, bool) {
		if k == p.gk {
			return "node-a", true
		}
		return "", false
	}
	swap := newSwap(NewStateRules(c))
	got := make(chan netip.Addr, 8)
	a := NewAnchor(p.mk, swap, injFunc(func(_ [32]byte, src netip.Addr, _ []byte) error { got <- src; return nil }), p.m)
	if _, err := p.m.OnIngressVPN(a.Handle); err != nil {
		t.Fatal(err)
	}
	var down []byte
	downCh := make(chan struct{}, 1)
	if _, err := p.g.OnIngressVPN(func(from sfcp.Identity, kind uint8, app [32]byte, pk []byte) {
		if from == p.mk && kind == sfcp.IngressVPNDown && app == id {
			down = append([]byte(nil), pk...)
			downCh <- struct{}{}
		}
	}); err != nil {
		t.Fatal(err)
	}
	e := NewEntrance(p.g)
	user := netip.MustParseAddr("10.9.0.5")
	pk := v4(user, cont, 64, 17)
	waitFits(t, e, p.mk, pk)
	select {
	case src := <-got:
		if src != user {
			t.Fatalf("injected for %v", src)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the anchor never injected the packet")
	}
	// the answer goes back to the entrance the address came through
	back := v4(cont, user, 32, 17)
	if reply, ok := a.Return(id, back); !ok || reply != nil {
		t.Fatalf("return sent %v reply %v", ok, reply)
	}
	select {
	case <-downCh:
		if string(down) != string(back) {
			t.Fatal("the entrance got another packet")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the packet never came back")
	}
	// an oversized packet is not sent: the entrance answers the user itself
	reply, sent := e.Forward(p.mk, id, v4(user, cont, 3000, 17))
	if sent || reply == nil || reply[20] != 3 || reply[21] != 4 {
		t.Fatalf("oversized: sent %v reply %v", sent, reply)
	}
	// the grant is revoked: the very next packet is dropped at the anchor
	swap.set(NewStateRules(committed(t, false, "node-a")))
	e.Forward(p.mk, id, pk)
	select {
	case src := <-got:
		t.Fatalf("a packet got through after the revoke (%v)", src)
	case <-time.After(500 * time.Millisecond):
	}
}

type injFunc func([32]byte, netip.Addr, []byte) error

func (f injFunc) Inject(a [32]byte, s netip.Addr, p []byte) error { return f(a, s, p) }
