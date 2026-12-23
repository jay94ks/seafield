// SPDX-License-Identifier: Apache-2.0

package answer

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"net"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/vpnd"
)

type src struct {
	mu      sync.Mutex
	books   Books
	broken  bool
	seats   []ingress.VPNSeat
	alive   map[string]bool
	changed chan struct{}
	occ     []string
}

func (s *src) Books(context.Context) (Books, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.broken {
		return Books{}, errors.New("read failed")
	}
	return s.books, nil
}
func (s *src) Changed() <-chan struct{} { s.mu.Lock(); defer s.mu.Unlock(); return s.changed }
func (s *src) Seats(ctx context.Context, after uint64) ([]ingress.VPNSeat, uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]ingress.VPNSeat(nil), s.seats...), 1, nil
}
func (s *src) Alive(n string) bool { s.mu.Lock(); defer s.mu.Unlock(); return s.alive[n] }
func (s *src) Occupy(tenant, app, user, cred, address string, up bool, _ time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.occ = append(s.occ, user+"/"+cred+"@"+address)
}
func (s *src) change(f func(*src)) {
	s.mu.Lock()
	f(s)
	close(s.changed)
	s.changed = make(chan struct{})
	s.mu.Unlock()
}

var _ state.State // keep the import honest for BooksOf's signature

func key(seed byte) [32]byte { var k [32]byte; k[0], k[31] = seed, 1; return k }
func b64(k [32]byte) string  { return base64.StdEncoding.EncodeToString(k[:]) }

// fixture: tenant "lab", virtual app "vpn" for user ann, ann holds the keys
// phone (reserved 10.9.0.2) and laptop (no address yet); node-a is live.
func fixture(t *testing.T, now time.Time, phoneExpires ...int64) (*Answerer, *src) {
	t.Helper()
	admin := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, 32))
	var apub [32]byte
	copy(apub[:], admin.Public().(ed25519.PublicKey))
	c, err := access.New(apub)
	if err != nil {
		t.Fatal(err)
	}
	c = c.WithCredentialRevisions()
	c, err = c.Enroll(apub, access.User{ID: "ann", Username: "ann", Enabled: true, SystemAdmin: true, Credentials: []access.Credential{{ID: "key", Method: access.PrivateKey, PublicKey: apub, Enabled: true}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"phone", "laptop"} {
		u, _ := c.User("ann")
		seed := map[string]byte{"phone": 1, "laptop": 2}[id]
		cred := access.Credential{ID: id, Method: access.VPNKey, PublicKey: key(seed), Enabled: true}
		if id == "phone" && len(phoneExpires) > 0 {
			cred.ExpiresAt = phoneExpires[0]
		}
		c, err = c.AddVPNKey("ann", u.Revision, now.Unix(), access.VPNKeyChange{User: "ann", Credential: cred})
		if err != nil {
			t.Fatal(err)
		}
	}
	s := &src{
		books: Books{
			Apps:      control.VirtualApps{Revision: 3, Apps: []control.VirtualApp{{Tenant: "lab", App: "vpn", Users: []string{"ann"}, Anchors: []string{"node-a", "node-b"}}}},
			Addresses: control.VPNAddresses{Revision: 2, Addresses: []control.VPNAddress{{Tenant: "lab", App: "vpn", User: "ann", Credential: "phone", Address: "10.9.0.2"}}},
			Catalog:   c,
		},
		seats:   []ingress.VPNSeat{{ID: "udp/1", Tenant: "lab", App: "vpn", Port: 51820}},
		alive:   map[string]bool{"node-a": true},
		changed: make(chan struct{}),
	}
	return New(s, func() time.Time { return now }), s
}

func TestAllowedAnswersAndTheirReasons(t *testing.T) {
	now := time.Unix(1000, 0)
	a, s := fixture(t, now)
	ctx := context.Background()
	got, err := a.Allowed(ctx, "lab", "vpn", b64(key(1)), "1.2.3.4:5")
	if err != nil || !got.Allowed || got.User != "ann" || got.Address != "10.9.0.2" || got.KeysVersion == 0 {
		t.Fatalf("allowed = %+v, %v", got, err)
	}
	for _, c := range []struct{ app, key, why string }{
		{"vpn", b64(key(2)), vpnd.ReasonNoAddress},    // a key without a reserved address
		{"vpn", b64(key(9)), vpnd.ReasonKeyUnknown},   // nobody's key
		{"vpn", "not-base64!", vpnd.ReasonKeyUnknown}, // not a key at all
		{"none", b64(key(1)), vpnd.ReasonNoApp},
	} {
		if r, _ := a.Allowed(ctx, "lab", c.app, c.key, ""); r.Allowed || r.Reason != c.why {
			t.Fatalf("%v: %+v", c, r)
		}
	}
	// No candidate is alive: nobody enters, and the reason says so.
	s.change(func(s *src) { s.alive = map[string]bool{} })
	if r, _ := a.Allowed(ctx, "lab", "vpn", b64(key(1)), ""); r.Allowed || r.Reason != vpnd.ReasonNoAnchor {
		t.Fatalf("no anchor: %+v", r)
	}
	// The second candidate takes over when it is the first one alive.
	s.change(func(s *src) { s.alive = map[string]bool{"node-b": true} })
	if r, _ := a.Allowed(ctx, "lab", "vpn", b64(key(1)), ""); !r.Allowed {
		t.Fatalf("anchor node-b: %+v", r)
	}
	// A user who is not on the app's list is refused.
	s.change(func(s *src) { s.books.Apps.Apps[0].Users = []string{"bob"} })
	if r, _ := a.Allowed(ctx, "lab", "vpn", b64(key(1)), ""); r.Allowed {
		t.Fatalf("not on the list: %+v", r)
	}
}

func TestSourceRangesOfTheSeatsAreChecked(t *testing.T) {
	a, s := fixture(t, time.Unix(1000, 0))
	s.change(func(s *src) { s.seats[0].Sources = []netip.Prefix{netip.MustParsePrefix("203.0.113.0/24")} })
	if r, _ := a.Allowed(context.Background(), "lab", "vpn", b64(key(1)), "198.51.100.7:4000"); r.Allowed || r.Reason != vpnd.ReasonSourceDenied {
		t.Fatalf("outside the range: %+v", r)
	}
	if r, _ := a.Allowed(context.Background(), "lab", "vpn", b64(key(1)), "203.0.113.7:4000"); !r.Allowed {
		t.Fatalf("inside the range: %+v", r)
	}
}

func TestKeysListTheAllowedSetAndWaitForAChange(t *testing.T) {
	a, s := fixture(t, time.Unix(1000, 0))
	ctx := context.Background()
	k0, err := a.Keys(ctx, "lab", "vpn", 0)
	if err != nil || len(k0.Keys) != 1 || k0.Keys[0] != b64(key(1)) {
		t.Fatalf("keys = %+v, %v", k0, err)
	}
	got := make(chan vpnd.KeysAnswer, 1)
	go func() { k, _ := a.Keys(ctx, "lab", "vpn", k0.Version); got <- k }()
	select {
	case <-got:
		t.Fatal("answered before anything changed")
	case <-time.After(150 * time.Millisecond):
	}
	// The laptop gets its address: the set grows and its version moves.
	s.change(func(s *src) {
		s.books.Addresses.Revision++
		// the book is sorted by (tenant, app, user, credential): laptop sorts before phone
		s.books.Addresses.Addresses = append([]control.VPNAddress{{Tenant: "lab", App: "vpn", User: "ann", Credential: "laptop", Address: "10.9.0.3"}}, s.books.Addresses.Addresses...)
	})
	select {
	case k := <-got:
		if len(k.Keys) != 2 || k.Version == k0.Version {
			t.Fatalf("after the change: %+v", k)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the wait did not wake on the change")
	}
}

func TestAnExpiredKeyLeavesTheSetWithoutARevision(t *testing.T) {
	a, _ := fixture(t, time.Unix(1000, 0), 1002) // the phone key expires at 1002
	k0, _ := a.Keys(context.Background(), "lab", "vpn", 0)
	if len(k0.Keys) != 1 {
		t.Fatalf("before: %+v", k0)
	}
	if r, _ := a.Allowed(context.Background(), "lab", "vpn", b64(key(1)), ""); !r.Allowed || r.Expires.Unix() != 1002 {
		t.Fatalf("a key that expires says when: %+v", r)
	}
	a.Now = func() time.Time { return time.Unix(1003, 0) }
	k1, _ := a.Keys(context.Background(), "lab", "vpn", 0)
	if len(k1.Keys) != 0 || k1.Version == k0.Version {
		t.Fatalf("after the expiry: %+v (was %+v)", k1, k0)
	}
	if r, _ := a.Allowed(context.Background(), "lab", "vpn", b64(key(1)), ""); r.Allowed {
		t.Fatalf("an expired key was allowed: %+v", r)
	}
}

func TestSeatsCarryTheAnchorAndTheirVersionMovesOnlyWithTheAnswer(t *testing.T) {
	a, s := fixture(t, time.Unix(1000, 0))
	ctx := context.Background()
	s0, err := a.Seats(ctx, 0)
	if err != nil || len(s0.Seats) != 1 || s0.Seats[0].Anchor != "node-a" || s0.Seats[0].Port != 51820 {
		t.Fatalf("seats = %+v, %v", s0, err)
	}
	// An unchanged answer keeps its version (a wait on it would not return).
	if again, _ := a.Seats(ctx, 0); again.Version != s0.Version {
		t.Fatalf("version moved without a change: %d -> %d", s0.Version, again.Version)
	}
	got := make(chan vpnd.SeatsAnswer, 1)
	go func() { r, _ := a.Seats(ctx, s0.Version); got <- r }()
	select {
	case <-got:
		t.Fatal("answered before anything changed")
	case <-time.After(150 * time.Millisecond):
	}
	// node-a goes down: the anchor moves to nobody, and the version with it.
	s.change(func(s *src) { s.alive = map[string]bool{} })
	select {
	case r := <-got:
		if r.Seats[0].Anchor != "" || r.Version == s0.Version {
			t.Fatalf("after the anchor went: %+v", r)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the wait did not wake")
	}
	// A restart of sfcd (a new answerer) never reuses the version sfvd holds.
	b := New(s, func() time.Time { return time.Unix(2000, 0) })
	if r, _ := b.Seats(ctx, 0); r.Version <= s0.Version {
		t.Fatalf("a restarted answerer repeats a version: %d vs %d", r.Version, s0.Version)
	}
}

func TestOccupyNamesTheKeysOwnerAndRefusesAStranger(t *testing.T) {
	a, s := fixture(t, time.Unix(1000, 0))
	if err := a.Occupy(context.Background(), "lab", "vpn", b64(key(1)), "10.9.0.2", true, time.Time{}); err != nil || len(s.occ) != 1 || s.occ[0] != "ann/phone@10.9.0.2" {
		t.Fatalf("occupy: %v %v", err, s.occ)
	}
	if err := a.Occupy(context.Background(), "lab", "vpn", b64(key(9)), "10.9.0.2", true, time.Time{}); err == nil {
		t.Fatal("a key nobody holds was accepted")
	}
}

// A read that fails is an error, never an empty answer: an empty key set
// would make sfvd drop every peer for a moment's failure.
func TestAnUnreadableStateIsAnErrorNotAnEmptyAnswer(t *testing.T) {
	a, s := fixture(t, time.Unix(1000, 0))
	s.change(func(s *src) { s.broken = true })
	ctx := context.Background()
	if k, err := a.Keys(ctx, "lab", "vpn", 0); !errors.Is(err, ErrBooks) || k.Version != 0 || len(k.Keys) != 0 {
		t.Fatalf("keys = %+v, %v", k, err)
	}
	if _, err := a.Allowed(ctx, "lab", "vpn", b64(key(1)), ""); !errors.Is(err, ErrBooks) {
		t.Fatalf("allowed err = %v", err)
	}
	if _, err := a.Seats(ctx, 0); !errors.Is(err, ErrBooks) {
		t.Fatalf("seats from books that do not read: %v", err)
	}
	// Even a deadline from the read is a failed read, not the end of the wait.
	dctx, stop := context.WithCancel(ctx)
	stop()
	if _, err := a.Seats(dctx, 0); errors.Is(err, context.Canceled) || !errors.Is(err, ErrBooks) {
		t.Fatalf("a failed read at the end of a wait was taken for the wait: %v", err)
	}
	// The error crosses the contract as an error, so sfvd keeps its peers
	// and its lease runs on (Guard.Beat is only for answers).
	s.change(func(s *src) { s.broken = false })
	if k, err := a.Keys(ctx, "lab", "vpn", 0); err != nil || len(k.Keys) != 1 {
		t.Fatalf("after it reads again: %+v, %v", k, err)
	}
}

// The anchor is derived from the committed candidate order and this node's
// liveness only: the first live candidate, the next when it dies, none when
// all are down, and the first again when it is back. Nothing is stored, so the
// answer after any change is what a fresh answerer gives from the same inputs.
func TestAnchorFollowsLivenessInCandidateOrder(t *testing.T) {
	a, s := fixture(t, time.Unix(1000, 0))
	ctx := context.Background()
	anchor := func() string {
		t.Helper()
		r, err := a.Seats(ctx, 0)
		if err != nil || len(r.Seats) != 1 {
			t.Fatalf("seats = %+v, %v", r, err)
		}
		return r.Seats[0].Anchor
	}
	set := func(alive ...string) {
		s.change(func(s *src) {
			s.alive = map[string]bool{}
			for _, n := range alive {
				s.alive[n] = true
			}
		})
	}
	set("node-a", "node-b")
	if got := anchor(); got != "node-a" {
		t.Fatalf("both alive: %q", got)
	}
	set("node-b")
	if got := anchor(); got != "node-b" {
		t.Fatalf("the first died: %q", got)
	}
	set()
	if got := anchor(); got != "" {
		t.Fatalf("all candidates down: %q", got)
	}
	set("node-a", "node-b")
	if got := anchor(); got != "node-a" {
		t.Fatalf("the first is back: %q", got)
	}
	// A node that is alive but no candidate never becomes the anchor.
	set("node-z")
	if got := anchor(); got != "" {
		t.Fatalf("a node that is no candidate became the anchor: %q", got)
	}
	// A fresh answerer from the same inputs says the same.
	set("node-b")
	b := New(s, func() time.Time { return time.Unix(1000, 0) })
	if r, _ := b.Seats(ctx, 0); r.Seats[0].Anchor != "node-b" {
		t.Fatalf("a fresh answerer disagrees: %q", r.Seats[0].Anchor)
	}
}

type fakeCarrier struct {
	port uint16
	n    int
}

func (f *fakeCarrier) Carry(ctx context.Context, port uint16, c net.Conn) error {
	f.port = port
	f.n++
	return nil
}

func TestPacketsGoToTheCarrierOrAreRefused(t *testing.T) {
	a := &Answerer{}
	if err := a.Packets(context.Background(), 51820, nil); err == nil {
		t.Fatal("without a carrier the packets op must be refused")
	}
	fc := &fakeCarrier{}
	a.Carrier = fc
	if err := a.Packets(context.Background(), 51820, nil); err != nil || fc.port != 51820 || fc.n != 1 {
		t.Fatalf("err=%v carrier=%+v", err, fc)
	}
}
