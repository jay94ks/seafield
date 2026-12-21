// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/live"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// A voter that dialed in while it was joining is promoted without
// reconnecting: its hold entries are accepted on that same connection once the
// view names it a member, and not before.
func TestHoldSyncOnAConnectionOpenedBeforePromotion(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	leader, err := identity.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	voter, err := identity.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	lk, vk := sfcp.Identity(leader.Public), sfcp.Identity(voter.Public)
	var mu sync.RWMutex
	member := false // what the voter's view says of the leader
	listed := true  // whether the view names the leader at all
	peers := map[sfcp.Identity]sfcp.Peer{
		lk: {ID: "node-0", Policy: sfcp.Policy{Key: lk, Report: true, Respond: true}},
		vk: {ID: "node-1", Policy: sfcp.Policy{Key: vk, Member: true, Respond: true}},
	}
	lookup := func(k sfcp.Identity) (sfcp.Peer, bool) {
		mu.RLock()
		defer mu.RUnlock()
		p, ok := peers[k]
		if ok && k == lk {
			p.Member = member
			ok = listed
		}
		return p, ok
	}
	receiver, err := sfcp.NewTransport(voter, [32]byte{1}, lookup)
	if err != nil {
		t.Fatal(err)
	}
	defer receiver.Close()
	r := &Runtime{Mesh: receiver, Identity: voter}
	results := make(chan error, 2)
	if err = receiver.OnReport(func(_ context.Context, s *sfcp.Session, _ uint8, raw []byte) error {
		err := r.acceptHoldSync(r.currentPeer(s), []string{"node-0"}, raw)
		results <- err
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err = receiver.Listen("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	target := peers[vk]
	target.Endpoint = receiver.Addr().String()
	mu.Unlock()
	sender, err := sfcp.NewTransport(leader, [32]byte{1}, lookup)
	if err != nil {
		t.Fatal(err)
	}
	defer sender.Close()
	session, err := sender.Dial(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	send := func(seq uint64) error {
		raw, _ := json.Marshal(live.Hold{Resource: "vps/a", Holder: [32]byte{1}, Term: 1, Seq: seq})
		return session.Report(ctx, sfcp.KindHoldSync, raw)
	}
	if err = send(1); err == nil {
		t.Fatal("a hold from a key the view does not name a member was accepted")
	}
	if got := <-results; got == nil {
		t.Fatal("the receiver accepted it")
	}
	if !r.holdHolderLost([32]byte(lk)) {
		t.Fatal("a node whose only session is a non-member one holds its holds up")
	}
	mu.Lock()
	member = true // promoted; the connection stays
	mu.Unlock()
	if err = send(2); err != nil {
		t.Fatal("a hold on the old connection after the promotion:", err)
	}
	if got := <-results; got != nil {
		t.Fatal(got)
	}
	if r.holdHolderLost([32]byte(lk)) {
		t.Fatal("a promoted member with a live session lost its holds")
	}
}

// A peer admitted as a member is refused at once when the view stops listing
// it, without waiting for its session to be closed: its hold entries and its
// live-sync requests (both judged by currentPeer) are refused.
func TestAPeerTheViewNoLongerListsIsRefusedAtOnce(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	leader, err := identity.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	voter, err := identity.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	lk, vk := sfcp.Identity(leader.Public), sfcp.Identity(voter.Public)
	var state atomic.Int32 // 0 member, 1 evicted (unlisted)
	var endpoint atomic.Value
	endpoint.Store("")
	lookup := func(k sfcp.Identity) (sfcp.Peer, bool) {
		switch k {
		case vk:
			return sfcp.Peer{ID: "node-1", Endpoint: endpoint.Load().(string), Policy: sfcp.Policy{Key: vk, Member: true, Respond: true}}, true
		case lk:
			return sfcp.Peer{ID: "node-0", Policy: sfcp.Policy{Key: lk, Member: true, Report: true, Respond: true}}, state.Load() == 0
		}
		return sfcp.Peer{}, false
	}
	receiver, err := sfcp.NewTransport(voter, [32]byte{1}, lookup)
	if err != nil {
		t.Fatal(err)
	}
	defer receiver.Close()
	r := &Runtime{Mesh: receiver}
	sessions := make(chan *sfcp.Session, 1)
	if err = receiver.OnReport(func(_ context.Context, s *sfcp.Session, _ uint8, raw []byte) error {
		select {
		case sessions <- s:
		default:
		}
		return r.acceptHoldSync(r.currentPeer(s), []string{"node-0"}, raw)
	}); err != nil {
		t.Fatal(err)
	}
	if err = receiver.Listen("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	endpoint.Store(receiver.Addr().String())
	sender, err := sfcp.NewTransport(leader, [32]byte{1}, lookup)
	if err != nil {
		t.Fatal(err)
	}
	defer sender.Close()
	target, _ := lookup(vk)
	session, err := sender.Dial(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	send := func(seq uint64) error {
		raw, _ := json.Marshal(live.Hold{Resource: "vps/b", Holder: [32]byte{1}, Term: 1, Seq: seq})
		return session.Report(ctx, sfcp.KindHoldSync, raw)
	}
	if err = send(1); err != nil {
		t.Fatal("a member's hold:", err)
	}
	s := <-sessions
	if !s.Peer().Member || !r.currentPeer(s).Member {
		t.Fatal("a member was judged no member")
	}
	state.Store(1) // the view stops listing it; its session is still open
	if r.currentPeer(s).Member {
		t.Fatal("an unlisted node was judged a member on its open session")
	}
	raw, _ := json.Marshal(live.Hold{Resource: "vps/b", Holder: [32]byte{1}, Term: 1, Seq: 2})
	if err = r.acceptHoldSync(r.currentPeer(s), []string{"node-0"}, raw); err == nil {
		t.Fatal("a hold from a node the view no longer lists was accepted")
	}
}
