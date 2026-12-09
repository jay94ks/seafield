// SPDX-License-Identifier: Apache-2.0

package sfcp

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/identity"
)

// Both ends announce their feature sets in the handshake; a purpose/kind that
// needs a feature is sent only when both ends have it, and the cluster set is
// the in-memory intersection over each member's last announced set.
func TestFeatureSetsGateSendingAndIntersect(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	transit := buildinfo.MustFeatures(buildinfo.NetworkTransitV1)
	spec := purposes[Observation]
	saved := spec.kindNeeds
	spec.kindNeeds = map[uint8][]buildinfo.Range{KindWorkloadReport: {buildinfo.From(buildinfo.NetworkTransitV1)}}
	purposes[Observation] = spec
	defer func() { spec.kindNeeds = saved; purposes[Observation] = spec }()

	a, err := identity.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b, err := identity.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	peers := map[Identity]Peer{Identity(a.Public): {ID: "sender", Policy: Policy{Key: Identity(a.Public), Member: true, Report: true}}, Identity(b.Public): {ID: "receiver", Policy: Policy{Key: Identity(b.Public), Member: true, Respond: true}}}
	var mu sync.RWMutex
	lookup := func(key Identity) (Peer, bool) { mu.RLock(); defer mu.RUnlock(); p, ok := peers[key]; return p, ok }
	receiver, err := NewTransport(b, [32]byte{1}, lookup)
	if err != nil {
		t.Fatal(err)
	}
	defer receiver.Close()
	receiver.own = transit
	if err = receiver.OnReport(func(context.Context, *Session, uint8, []byte) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err = receiver.Listen("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	target := peers[Identity(b.Public)]
	target.Endpoint = receiver.Addr().String()
	peers[target.Key] = target
	mu.Unlock()

	dial := func(own buildinfo.Features) (*Transport, *Session) {
		sender, err := NewTransport(a, [32]byte{1}, lookup)
		if err != nil {
			t.Fatal(err)
		}
		sender.own = own
		s, err := sender.Dial(ctx, target)
		if err != nil {
			t.Fatal(err)
		}
		return sender, s
	}

	// A baseline sender: nothing needing transit leaves it.
	old, s := dial(buildinfo.Features{})
	if s.PeerFeatures() != transit || s.Supports(Observation, KindWorkloadReport) || !s.Supports(Observation, KindEventBatch) {
		t.Fatal("baseline sender support", s.PeerFeatures())
	}
	if err = s.Report(ctx, KindWorkloadReport, []byte("x")); !errors.Is(err, ErrUnsupported) {
		t.Fatal("unsupported kind sent", err)
	}
	if err = s.Report(ctx, KindEventBatch, []byte("x")); err != nil {
		t.Fatal("baseline kind", err)
	}
	waitFor(t, func() bool {
		f, live := receiver.PeerFeatures(Identity(a.Public))
		return live && f.Empty()
	})
	members := []Identity{Identity(a.Public), Identity(b.Public)}
	if got := receiver.ClusterFeatures(members); !got.Empty() {
		t.Fatal("intersection with a baseline member", got)
	}
	old.Close()
	waitFor(t, func() bool { _, live := receiver.PeerFeatures(Identity(a.Public)); return !live })
	// Away, it still counts with the set it last announced.
	if got := receiver.ClusterFeatures(members); !got.Empty() {
		t.Fatal("away baseline member", got)
	}

	// A transit sender: both ends have it.
	sender, s := dial(transit)
	defer sender.Close()
	if !s.Supports(Observation, KindWorkloadReport) {
		t.Fatal("both ends have transit")
	}
	if err = s.Report(ctx, KindWorkloadReport, []byte("x")); err != nil {
		t.Fatal("supported kind", err)
	}
	waitFor(t, func() bool { return receiver.ClusterFeatures(members) == transit })
	// A member never seen since this process started counts as empty.
	var unseen Identity
	unseen[0] = 9
	if got := receiver.ClusterFeatures(append(members, unseen)); !got.Empty() {
		t.Fatal("never-seen member kept a feature on", got)
	}
	// A disconnected member keeps the set it last announced.
	sender.Close()
	waitFor(t, func() bool { _, live := receiver.PeerFeatures(Identity(a.Public)); return !live })
	if got := receiver.ClusterFeatures(members); got != transit {
		t.Fatal("disconnected member's last set", got)
	}
}

// A frame that needs nothing is admitted without touching feature sets.
func BenchmarkAdmitWithoutNeeds(b *testing.B) {
	key := Identity{7}
	g := &Gate{cluster: [32]byte{1}, challenge: [32]byte{2}, key: key, authenticated: true}
	g.setPeerFeatures(buildinfo.MustFeatures(buildinfo.NetworkTransitV1))
	f := Frame{Purpose: Observation, Kind: KindEventBatch, Request: 1, Fields: []Field{{Tag: 1, Required: true, Value: []byte("x")}}}
	p := Policy{Key: key, Report: true}
	b.ReportAllocs()
	for b.Loop() {
		if err := g.Admit(f, p, false, false); err != nil {
			b.Fatal(err)
		}
	}
}

// A peer that did not announce a needed feature has its frames refused.
func TestGateRefusesFramesNeedingUnannouncedFeatures(t *testing.T) {
	transit := buildinfo.MustFeatures(buildinfo.NetworkTransitV1)
	spec := purposes[Observation]
	saved := spec.kindNeeds
	spec.kindNeeds = map[uint8][]buildinfo.Range{KindWorkloadReport: {buildinfo.From(buildinfo.NetworkTransitV1)}}
	purposes[Observation] = spec
	defer func() { spec.kindNeeds = saved; purposes[Observation] = spec }()
	none := buildinfo.Features{}
	v2f := buildinfo.Feature{Group: buildinfo.GroupNetwork, Set: buildinfo.SetNetworkTransit, Version: 2}
	v2 := buildinfo.MustFeatures(v2f)
	both := buildinfo.MustFeatures(buildinfo.NetworkTransitV1, v2f)
	preview := buildinfo.MustFeatures(buildinfo.Feature{Group: buildinfo.GroupNetwork, Set: buildinfo.SetNetworkTransit, Version: 1, Postfix: "preview"})
	key := Identity{7}
	f := Frame{Purpose: Observation, Kind: KindWorkloadReport, Request: 1, Fields: []Field{{Tag: 1, Required: true, Value: []byte("x")}}}
	for _, c := range []struct {
		peer, own buildinfo.Features
		ok        bool
	}{
		{none, transit, false},
		{transit, none, false},
		{transit, transit, true},
		{v2, both, true},          // the common v2 is inside the range
		{preview, preview, false}, // a postfix never meets a mainline range
	} {
		g := &Gate{cluster: [32]byte{1}, challenge: [32]byte{2}, key: key, authenticated: true, own: c.own}
		g.setPeerFeatures(c.peer)
		if err := g.Admit(f, Policy{Key: key, Report: true}, false, false); (err == nil) != c.ok {
			t.Fatalf("peer=%v own=%v: %v", c.peer, c.own, err)
		}
	}
}

func TestHelloFeaturesAreOptional(t *testing.T) {
	transit := buildinfo.MustFeatures(buildinfo.NetworkTransitV1)
	if got := helloFeatures(Frame{Fields: []Field{featuresField(transit)}}); got != transit {
		t.Fatal(got)
	}
	if got := helloFeatures(Frame{}); !got.Empty() {
		t.Fatal("missing extension is the baseline", got)
	}
	if string(featuresField(transit).Value) != "\x01\x00\x01\x01\x00" {
		t.Fatalf("tag 129 is the 32-bit code and postfix: %x", featuresField(transit).Value)
	}
	if got := helloFeatures(Frame{Fields: []Field{{Tag: tagFeatures, Value: []byte{1}}}}); !got.Empty() {
		t.Fatal("malformed extension is the baseline", got)
	}
	// The hello with the extension still parses under the handshake rule.
	raw, err := Encode(Frame{Purpose: Handshake, Kind: 1, Request: 1, Fields: []Field{{Tag: 1, Required: true, Value: make([]byte, 32)}, {Tag: 2, Required: true, Value: make([]byte, 32)}, {Tag: 3, Required: true, Value: make([]byte, 32)}, featuresField(transit)}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = ReadFrame(bytes.NewReader(raw), 4096); err != nil {
		t.Fatal(err)
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A restarted node accepts connections before it has read its membership,
// so a member's session can start as a non-member's. The cluster set still
// counts that member's announced features, and the member counts as
// connected (and later lost) once a purpose admission names it a member,
// without the member reconnecting (lab 2026-12-02: a restarted leader saw
// no cluster features).
func TestRestartedNodeCountsMembersThatConnectedBeforeMembership(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	transit := buildinfo.MustFeatures(buildinfo.NetworkTransitV1)
	a, err := identity.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b, err := identity.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	member := Peer{ID: "jay3", Policy: Policy{Key: Identity(a.Public), Member: true, Report: true}}
	// Before membership is loaded the restarted node knows the key only
	// as some authenticated peer.
	early := Peer{ID: "early", Policy: Policy{Key: Identity(a.Public)}}
	loaded := false
	peers := map[Identity]Peer{Identity(b.Public): {ID: "leader", Policy: Policy{Key: Identity(b.Public), Member: true, Respond: true}}}
	var mu sync.RWMutex
	lookup := func(key Identity) (Peer, bool) {
		mu.RLock()
		defer mu.RUnlock()
		if key == Identity(a.Public) {
			if loaded {
				return member, true
			}
			return early, true
		}
		p, ok := peers[key]
		return p, ok
	}
	restarted, err := NewTransport(b, [32]byte{1}, lookup)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	restarted.own = transit
	var connected, lost []string
	restarted.OnPeerConnected(func(p Peer) { mu.Lock(); connected = append(connected, p.ID); mu.Unlock() })
	restarted.OnPeerLost(func(p Peer) { mu.Lock(); lost = append(lost, p.ID); mu.Unlock() })
	if err = restarted.OnReport(func(context.Context, *Session, uint8, []byte) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err = restarted.Listen("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	target := peers[Identity(b.Public)]
	target.Endpoint = restarted.Addr().String()
	senderPeers := map[Identity]Peer{target.Key: target, member.Key: member}
	sender, err := NewTransport(a, [32]byte{1}, func(key Identity) (Peer, bool) { p, ok := senderPeers[key]; return p, ok })
	if err != nil {
		t.Fatal(err)
	}
	defer sender.Close()
	sender.own = transit
	s, err := sender.Dial(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { _, live := restarted.PeerFeatures(Identity(a.Public)); return live })

	// Membership loads; the session is the one from before.
	mu.Lock()
	loaded = true
	mu.Unlock()
	members := []Identity{Identity(a.Public), Identity(b.Public)}
	if got := restarted.ClusterFeatures(members); got != transit {
		t.Fatal("member connected before membership counted as empty", got)
	}
	mu.RLock()
	before := len(connected)
	mu.RUnlock()
	if before != 0 {
		t.Fatal("connected before any admission named it a member")
	}
	// Its next admitted frame names it a member: connected once, by its ID.
	for range 2 {
		if err = s.Report(ctx, KindEventBatch, []byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, func() bool { mu.RLock(); defer mu.RUnlock(); return len(connected) == 1 })
	sender.Close()
	waitFor(t, func() bool { mu.RLock(); defer mu.RUnlock(); return len(lost) == 1 })
	mu.RLock()
	defer mu.RUnlock()
	if len(connected) != 1 || connected[0] != "jay3" || lost[0] != "jay3" {
		t.Fatal("member events", connected, lost)
	}
	// Away, it keeps the set its session announced.
	if got := restarted.ClusterFeatures(members); got != transit {
		t.Fatal("away member's last set", got)
	}
}
