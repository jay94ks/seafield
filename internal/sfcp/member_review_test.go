// SPDX-License-Identifier: Apache-2.0

package sfcp

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/identity"
)

// memberPair is a receiver and a sender joined by one connection the sender
// opened while the receiver's view did not name it a member.
type memberPair struct {
	receiver, sender *Transport
	session          *Session
	view             *atomic.Int32 // 0 joining, 1 member, 2 evicted
	connected, lost  atomic.Int32
}

func newMemberPair(t *testing.T) *memberPair {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	a, err := identity.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b, err := identity.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ak, bk := Identity(a.Public), Identity(b.Public)
	m := &memberPair{view: new(atomic.Int32)}
	var mu sync.RWMutex
	endpoint := ""
	lookup := func(k Identity) (Peer, bool) {
		mu.RLock()
		defer mu.RUnlock()
		switch k {
		case bk:
			return Peer{ID: "receiver", Endpoint: endpoint, Policy: Policy{Key: bk, Member: true, Respond: true}}, true
		case ak:
			return Peer{ID: "sender", Policy: Policy{Key: ak, Member: m.view.Load() == 1, Report: true, Respond: true}}, true
		}
		return Peer{}, false
	}
	m.receiver, err = NewTransport(b, [32]byte{1}, lookup)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.receiver.Close() })
	m.receiver.OnPeerConnected(func(Peer) { m.connected.Add(1) })
	m.receiver.OnPeerLost(func(Peer) { m.lost.Add(1) })
	if err = m.receiver.Listen("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	endpoint = m.receiver.Addr().String()
	mu.Unlock()
	m.sender, err = NewTransport(a, [32]byte{1}, lookup)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.sender.Close() })
	target, _ := lookup(bk)
	if m.session, err = m.sender.Dial(ctx, target); err != nil {
		t.Fatal(err)
	}
	return m
}

func (m *memberPair) eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal(what)
}

// receiverSession is the receiver's end of the connection.
func (m *memberPair) receiverSession(t *testing.T) *Session {
	t.Helper()
	var got *Session
	m.eventually(t, "the receiver has no session", func() bool {
		m.receiver.mu.Lock()
		defer m.receiver.mu.Unlock()
		for _, p := range m.receiver.peers {
			for s := range p.sessions {
				got = s
			}
		}
		return got != nil
	})
	return got
}

// A connection opened while the node was joining counts as a member's
// connection once the membership names it, without waiting for a member
// request on it, and the peer is lost only when that connection ends.
func TestAPromotedConnectionCountsAsMemberOnReview(t *testing.T) {
	m := newMemberPair(t)
	s := m.receiverSession(t)
	if m.connected.Load() != 0 || s.memberSeen.Load() {
		t.Fatal("a joining node's connection counted as a member's")
	}
	m.receiver.ReviewMembers(func(Identity) bool { return false })
	if m.connected.Load() != 0 {
		t.Fatal("a review before the promotion counted the connection")
	}
	key := Identity(m.sender.self.Public)
	if _, ok := m.receiver.ConnectedSince(key); !ok {
		t.Fatal("a joining node's connection is not a connection")
	}
	if _, ok := m.receiver.MemberConnectedSince(key); ok {
		t.Fatal("a node with only a non-member session counts as connected to hold its holds")
	}
	m.view.Store(1) // promoted; the connection stays
	m.receiver.ReviewMembers(func(Identity) bool { return false })
	m.eventually(t, "the promoted connection was not counted", func() bool { return m.connected.Load() == 1 })
	if _, ok := m.receiver.MemberConnectedSince(key); !ok {
		t.Fatal("a promoted node is not member-connected")
	}
	if m.lost.Load() != 0 {
		t.Fatal("peer lost while its connection is open")
	}
	m.receiver.ReviewMembers(func(Identity) bool { return false })
	time.Sleep(50 * time.Millisecond)
	if m.connected.Load() != 1 {
		t.Fatalf("a second review counted again: %d", m.connected.Load())
	}
	_ = m.sender.Close() // the peer shuts down
	m.eventually(t, "peer lost did not fire when the counted connection ended", func() bool { return m.lost.Load() == 1 })
}

// An evicted node's connection is closed, and a close this node makes is no
// peer lost.
func TestAnEvictedMembersConnectionIsClosed(t *testing.T) {
	m := newMemberPair(t)
	s := m.receiverSession(t)
	m.view.Store(1)
	m.receiver.ReviewMembers(func(Identity) bool { return false })
	m.eventually(t, "not counted", func() bool { return m.connected.Load() == 1 })
	m.view.Store(2) // removed
	m.receiver.ReviewMembers(func(Identity) bool { return false })
	if !s.live() {
		t.Fatal("closed although the caller said the membership still names it")
	}
	m.receiver.ReviewMembers(func(Identity) bool { return true })
	m.eventually(t, "the evicted member's connection stays open", func() bool { return !s.live() })
	time.Sleep(100 * time.Millisecond)
	if m.lost.Load() != 0 {
		t.Fatal("this node's own close counted as peer lost")
	}
	m.eventually(t, "still member-connected", func() bool { _, ok := m.receiver.MemberConnectedSince(Identity(m.sender.self.Public)); return !ok })
}

// An evicted node whose member session is closed but whose join or client
// session is still open is no longer member-connected: its holds are released
// as for any lost holder.
func TestAnEvictedNodeWithANonMemberSessionIsNotMemberConnected(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	m := newMemberPair(t)
	key := Identity(m.sender.self.Public)
	m.view.Store(1)
	m.receiver.ReviewMembers(func(Identity) bool { return false })
	m.eventually(t, "not counted", func() bool { return m.connected.Load() == 1 })
	since, ok := m.receiver.MemberConnectedSince(key)
	if !ok {
		t.Fatal("not member-connected")
	}
	// The same key opens a second connection, now that the view does not
	// name it: a client or join session, no member session.
	m.view.Store(2)
	other, err := NewTransport(m.sender.self, [32]byte{1}, m.sender.lookup)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Close() })
	target, _ := m.sender.lookup(Identity(m.receiver.self.Public))
	if _, err = other.Dial(ctx, target); err != nil {
		t.Fatal(err)
	}
	m.receiver.ReviewMembers(func(Identity) bool { return true })
	m.eventually(t, "still member-connected with only a non-member session open", func() bool {
		_, ok := m.receiver.MemberConnectedSince(key)
		return !ok
	})
	if _, ok := m.receiver.ConnectedSince(key); !ok {
		t.Fatal("the non-member session is gone too")
	}
	if since.IsZero() {
		t.Fatal("no start time for the member session")
	}
}
