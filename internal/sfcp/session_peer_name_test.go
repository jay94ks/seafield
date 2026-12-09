// SPDX-License-Identifier: Apache-2.0

package sfcp

import (
	"encoding/hex"
	"sync"
	"testing"

	"github.com/jay94ks/seafield/internal/identity"
)

// A session admitted while the view did not yet name its key (a restarting
// server's listener answers before its state opens) carries the key's hex as
// its ID. Once the view names the key, Peer reports the node id, so paths and
// ingress checks keyed by node id find the server (lab 2026-12-03).
func TestSessionPeerTakesNodeIDOnceNamed(t *testing.T) {
	self, err := identity.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	other, err := identity.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	key := Identity(other.Public)
	unnamed := Peer{ID: hex.EncodeToString(key[:]), Policy: Policy{Key: key}}
	var mu sync.Mutex
	current, lookups := unnamed, 0
	tr, err := NewTransport(self, [32]byte{1}, func(k Identity) (Peer, bool) {
		mu.Lock()
		defer mu.Unlock()
		lookups++
		return current, k == key
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tr.Close() })
	s := &Session{transport: tr, peer: unnamed}
	if got := s.Peer().ID; got != unnamed.ID {
		t.Fatalf("before the view names it: %q", got)
	}
	mu.Lock()
	current = Peer{ID: "8e6b69b6b33a1cf8", Endpoint: "10.0.0.4:7443", Policy: Policy{Key: key, Member: true}}
	mu.Unlock()
	if got := s.Peer(); got.ID != "8e6b69b6b33a1cf8" || got.Endpoint != "10.0.0.4:7443" || got.Key != key || got.Member {
		t.Fatalf("after the view names it: %+v (policy stays as admitted)", got)
	}
	mu.Lock()
	before := lookups
	mu.Unlock()
	_ = s.Peer()
	mu.Lock()
	defer mu.Unlock()
	if lookups != before {
		t.Fatal("a named session looked its peer up again")
	}

	// A session admitted under its node id is never looked up again.
	named := &Session{transport: tr, peer: Peer{ID: "jay1", Policy: Policy{Key: key}}}
	before = lookups
	mu.Unlock()
	if got := named.Peer().ID; got != "jay1" {
		t.Fatalf("named session: %q", got)
	}
	mu.Lock()
	if lookups != before {
		t.Fatal("a session admitted under its node id was looked up")
	}
}
