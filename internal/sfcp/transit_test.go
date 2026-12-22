// SPDX-License-Identifier: Apache-2.0

package sfcp

import (
	"context"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/identity"
)

type transitTestPolicy struct {
	relay  func(from, to Identity) bool
	accept func(origin, via Identity) bool
	limits func() TransitLimits
	// carry judges the frames of a transit session at the ends; nil carries
	// everything.
	carry func(relay, peer Identity, f TransitFrame) TransitReason
}

func (p transitTestPolicy) Carry(relay, peer Identity, f TransitFrame) TransitReason {
	if p.carry == nil {
		return TransitUsable
	}
	return p.carry(relay, peer, f)
}

// Limits: no cap unless the test sets one.
func (p transitTestPolicy) Limits() TransitLimits {
	if p.limits != nil {
		return p.limits()
	}
	return TransitLimits{Rate: 1 << 30}
}

func (p transitTestPolicy) Relay(from, to Identity) bool {
	return p.relay == nil || p.relay(from, to)
}
func (p transitTestPolicy) Accept(origin, via Identity) bool {
	return p.accept == nil || p.accept(origin, via)
}

// threeNodes stands a, relay v and b as members: a and b each hold a direct
// session with v (they dialed it) and none with each other. b records the
// reports that reach it.
type threeNodes struct {
	a, v, b    *Transport
	pa, pv, pb Peer
	got        chan string
	viaOf      chan string
	// setEndpoint changes the endpoint every node's lookup gives for key.
	setEndpoint func(key Identity, endpoint string)
}

func newThreeNodes(t *testing.T) *threeNodes {
	t.Helper()
	ids := make([]*identity.Identity, 3)
	for i := range ids {
		id, err := identity.Create(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		ids[i] = id
	}
	peers := map[Identity]Peer{}
	names := []string{"node-a", "relay", "node-b"}
	for i, id := range ids {
		k := Identity(id.Public)
		peers[k] = Peer{ID: names[i], Policy: Policy{Key: k, Member: true, Respond: true, Report: true, Read: true}}
	}
	var mu sync.RWMutex
	lookup := func(key Identity) (Peer, bool) { mu.RLock(); defer mu.RUnlock(); p, ok := peers[key]; return p, ok }
	n := &threeNodes{got: make(chan string, 8), viaOf: make(chan string, 8)}
	n.setEndpoint = func(key Identity, endpoint string) {
		mu.Lock()
		defer mu.Unlock()
		p := peers[key]
		p.Endpoint = endpoint
		peers[key] = p
	}
	mk := func(i int) *Transport {
		tr, err := NewTransport(ids[i], [32]byte{1}, lookup)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { tr.Close() })
		return tr
	}
	n.a, n.v, n.b = mk(0), mk(1), mk(2)
	if err := n.v.Listen("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	// a and b listen too, but nobody knows where until a test says so.
	for _, tr := range []*Transport{n.a, n.b} {
		if err := tr.Listen("127.0.0.1:0"); err != nil {
			t.Fatal(err)
		}
	}
	mu.Lock()
	pv := peers[Identity(ids[1].Public)]
	pv.Endpoint = n.v.Addr().String()
	peers[pv.Key] = pv
	mu.Unlock()
	n.pa, n.pv, n.pb = peers[Identity(ids[0].Public)], pv, peers[Identity(ids[2].Public)]
	// The reach reports are routed the way the app does; everything else on b
	// is recorded for the tests.
	for _, tr := range []*Transport{n.a, n.v} {
		tr := tr
		if err := tr.OnReport(func(_ context.Context, s *Session, kind uint8, payload []byte) error {
			if kind == KindReachReport {
				return tr.AcceptReach(s, payload)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := n.b.OnReport(func(_ context.Context, s *Session, kind uint8, payload []byte) error {
		if kind == KindReachReport {
			return n.b.AcceptReach(s, payload)
		}
		n.got <- s.Peer().ID + ":" + string(payload)
		n.viaOf <- s.Via()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, tr := range []*Transport{n.a, n.b} {
		if _, err := tr.Dial(ctx, pv); err != nil {
			t.Fatal(err)
		}
	}
	return n
}

// waitUsable waits until a can open a transit session through the relay.
func (n *threeNodes) waitUsable(t *testing.T, from *Transport) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		why := from.TransitStatus(n.pv.Key)
		if why == TransitUsable {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("transit never became usable: %q", why)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func allowAll() TransitPolicy { return transitTestPolicy{} }

// Two members that have no direct path open a session through a third: the
// peer is authenticated end to end (b sees "node-a", not the relay), the
// session says it came through the relay, and the relay counted the packets
// without being able to read them.
func TestTransitSessionReachesAMemberThroughARelay(t *testing.T) {
	n := newThreeNodes(t)
	for _, tr := range []*Transport{n.a, n.v, n.b} {
		tr.SetTransitPolicy(allowAll())
	}
	n.waitUsable(t, n.a)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	s, err := n.a.DialVia(ctx, n.pb, n.pv)
	if err != nil {
		t.Fatal(err)
	}
	if s.Via() != "relay" || s.Peer().ID != "node-b" {
		t.Fatalf("session via %q peer %q", s.Via(), s.Peer().ID)
	}
	if err = s.Report(ctx, KindWorkloadReport, []byte("through")); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-n.got:
		if got != "node-a:through" {
			t.Fatalf("b received %q", got)
		}
		if via := <-n.viaOf; via != "relay" {
			t.Fatalf("b's session names the relay %q", via)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the report did not arrive")
	}
	if relayed, _ := n.v.TransitCounts(); relayed == 0 {
		t.Fatal("the relay did not forward anything")
	}
	// A direct session is preferred over a transit one once there is one: the
	// dial reuses what exists, and the direct session wins the channel.
	if again, err := n.a.DialVia(ctx, n.pb, n.pv); err != nil || again != s {
		t.Fatal("a second dial opened another session", err)
	}
	if got := n.a.TransitReasonOf(n.pb.Key); got != TransitUsable {
		t.Fatalf("a working transit session still has the reason %q", got)
	}
}

// Without a policy a node neither opens nor relays transit sessions, and
// says why.
func TestTransitIsOffUntilTheNodeSetsAPolicy(t *testing.T) {
	n := newThreeNodes(t)
	if why := n.a.TransitStatus(n.pv.Key); why != TransitDisabled {
		t.Fatalf("status %q", why)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var te *TransitError
	if _, err := n.a.DialVia(ctx, n.pb, n.pv); !errors.As(err, &te) || te.Reason != TransitDisabled {
		t.Fatalf("dial: %v", err)
	}
	// The reason is what the link observation shows for the peer.
	if got := n.a.TransitReasonOf(n.pb.Key); got != TransitDisabled {
		t.Fatalf("reason %q", got)
	}
	if link, ok := n.a.LinkObservation("node-a", n.pv); !ok || link.Transit != "" {
		t.Fatalf("the relay's link carries no transit reason: %+v %v", link, ok)
	}
	// A relay without a policy drops what it is sent.
	n.a.SetTransitPolicy(allowAll())
	n.waitUsable(t, n.a)
	short, stop := context.WithTimeout(ctx, 2*time.Second)
	defer stop()
	_, _ = n.a.DialVia(short, n.pb, n.pv)
	if n.v.TransitDropCount(TransitDisabled) == 0 {
		t.Fatal("the relay did not drop for want of a policy")
	}
}

// The relay's policy decides the pair: a pair it refuses never gets through,
// and the refusal is counted under its reason.
func TestTransitRelayRefusesAPairItsPolicyDoesNotAllow(t *testing.T) {
	n := newThreeNodes(t)
	n.a.SetTransitPolicy(allowAll())
	n.b.SetTransitPolicy(allowAll())
	n.v.SetTransitPolicy(transitTestPolicy{relay: func(from, to Identity) bool { return false }})
	n.waitUsable(t, n.a)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if _, err := n.a.DialVia(ctx, n.pb, n.pv); err == nil {
		t.Fatal("a refused pair opened a session")
	}
	if n.v.TransitDropCount(TransitRelayDenied) == 0 {
		t.Fatal("the refusal was not counted")
	}
	if relayed, _ := n.v.TransitCounts(); relayed != 0 {
		t.Fatalf("relayed %d datagrams of a refused pair", relayed)
	}
}

// The end checks the relay too: a node that does not accept the origin
// through that relay drops what arrives, even from a willing relay.
func TestTransitEndRefusesAnOriginItDoesNotAcceptThroughTheRelay(t *testing.T) {
	n := newThreeNodes(t)
	n.a.SetTransitPolicy(allowAll())
	n.v.SetTransitPolicy(allowAll())
	n.b.SetTransitPolicy(transitTestPolicy{accept: func(origin, via Identity) bool { return false }})
	n.waitUsable(t, n.a)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if _, err := n.a.DialVia(ctx, n.pb, n.pv); err == nil {
		t.Fatal("an origin the end does not accept opened a session")
	}
	if n.b.TransitDropCount(TransitRelayDenied) == 0 {
		t.Fatal("the end did not count the refusal")
	}
}

// The relay names the sender from the session a datagram came on, never from
// the datagram: whatever key the sender wrote, the destination sees the
// sender's own.
func TestTransitRelayOverwritesTheOriginWithTheSessionsPeer(t *testing.T) {
	n := newThreeNodes(t)
	var seen atomic.Pointer[Identity]
	n.v.SetTransitPolicy(allowAll())
	n.b.SetTransitPolicy(transitTestPolicy{accept: func(origin, via Identity) bool {
		o := origin
		seen.Store(&o)
		return false
	}})
	sa := n.v.directSession(n.pa.Key)
	if sa == nil {
		t.Fatal("no session")
	}
	// a sends (through its own session) a datagram to the relay for b.
	as := n.a.directSession(n.pv.Key)
	if as == nil {
		t.Fatal("a has no session with the relay")
	}
	forged := encodeTransit(TransitToRelay, n.pb.Key, []byte("x"))
	if err := as.conn.SendDatagram(forged); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for seen.Load() == nil && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if got := seen.Load(); got == nil || *got != n.pa.Key {
		t.Fatalf("the destination saw origin %v", got)
	}
}

// A datagram that came through a transit session is dropped: one step only.
func TestTransitDatagramThroughATransitSessionIsDropped(t *testing.T) {
	tr := &Transport{}
	tr.SetTransitPolicy(allowAll())
	s := &Session{via: "relay"}
	tr.transitDatagram(s, encodeTransit(TransitToRelay, Identity{9}, []byte("x")))
	if tr.TransitDropCount(TransitNestedRelay) != 1 {
		t.Fatal("a nested datagram was not dropped")
	}
}

func TestTransitHeadRoundTripsAndRejectsOtherDatagrams(t *testing.T) {
	key := Identity{1, 2, 3}
	b := encodeTransit(TransitFromRelay, key, []byte("quic"))
	kind, got, payload, err := decodeTransit(b)
	if err != nil || kind != TransitFromRelay || got != key || string(payload) != "quic" {
		t.Fatal(kind, got, payload, err)
	}
	for name, bad := range map[string][]byte{
		"short":       b[:20],
		"wrong magic": append([]byte("XXXX"), b[4:]...),
		"a packet":    append(append([]byte{}, b[:6]...), append([]byte{byte(Packet)}, b[7:]...)...),
		"kind 0":      append(append([]byte{}, b[:7]...), append([]byte{0}, b[8:]...)...),
	} {
		if _, _, _, err := decodeTransit(bad); err == nil {
			t.Errorf("%s: parsed", name)
		}
	}
}

// The inner QUIC needs 1200 bytes plus the head: an outer limit under that is
// a named reason, and one still being probed is another.
func TestTransitBudgetReasons(t *testing.T) {
	for _, c := range []struct {
		b    PacketBudget
		want TransitReason
	}{
		{PacketBudget{FrameBytes: TransitMinOuterFrame}, TransitUsable},
		{PacketBudget{FrameBytes: 1400, Done: true}, TransitUsable},
		{PacketBudget{FrameBytes: TransitMinOuterFrame - 1}, TransitPathProbing},
		{PacketBudget{FrameBytes: TransitMinOuterFrame - 1, Done: true}, TransitPathMTU},
	} {
		if got := transitBudgetReason(c.b); got != c.want {
			t.Errorf("%+v: %q, want %q", c.b, got, c.want)
		}
	}
}

// The virtual connection never fails a write (the QUIC send queue would end
// the connection): a packet it cannot send is dropped and the reason logged
// once, and a read honors its deadline.
func TestTransitConnDropsInsteadOfFailingAndHonorsDeadlines(t *testing.T) {
	self, err := identity.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tr := &Transport{self: self, peers: map[Identity]*peerState{}}
	c := newTransitConn(tr)
	node := Identity{4}
	if n, err := c.WriteTo([]byte("x"), transitAddr{node}); n != 1 || err != nil {
		t.Fatalf("write with no route: %d %v", n, err)
	}
	c.setRoute(node, Identity{5})
	if n, err := c.WriteTo([]byte("x"), transitAddr{node}); n != 1 || err != nil {
		t.Fatalf("write with a route and no session: %d %v", n, err)
	}
	if n, err := c.WriteTo([]byte("x"), &net.UDPAddr{}); n != 1 || err != nil {
		t.Fatalf("write to a foreign address: %d %v", n, err)
	}
	_ = c.SetReadDeadline(time.Now().Add(30 * time.Millisecond))
	_, _, err = c.ReadFrom(make([]byte, 8))
	var ne net.Error
	if !errors.As(err, &ne) || !ne.Timeout() {
		t.Fatalf("read past its deadline: %v", err)
	}
	_ = c.SetReadDeadline(time.Time{})
	if !c.deliver(node, []byte("hello")) {
		t.Fatal("deliver")
	}
	buf := make([]byte, 16)
	if n, from, err := c.ReadFrom(buf); err != nil || string(buf[:n]) != "hello" || from.(transitAddr).Node != node {
		t.Fatalf("read: %d %v %v", n, from, err)
	}
	// The queue is bounded: a flood is dropped, not held.
	accepted := 0
	for range transitQueue * 2 {
		if c.deliver(node, []byte("x")) {
			accepted++
		}
	}
	if accepted != transitQueue {
		t.Fatalf("queue took %d, want %d", accepted, transitQueue)
	}
	_ = c.Close()
	if _, _, err = c.ReadFrom(buf); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("read after close: %v", err)
	}
}

// The rate is the permit's, shared by every sender: two senders together get
// the burst once, then what the rate refills, and a permit with no rate
// carries nothing.
func TestTransitRelayRateIsOnePermitsAndSharedBySenders(t *testing.T) {
	tr := &Transport{}
	allowed := 0
	for i := range 1000 {
		// two senders alternate on the one bucket
		_ = i
		if tr.allowTransit(1200, 250_000) {
			allowed++
		}
	}
	if allowed < 50 || allowed > 60 {
		t.Fatalf("burst allowed %d datagrams of 1200 bytes", allowed)
	}
	if tr.allowTransit(1, 0) {
		t.Fatal("a permit with no rate carried a byte")
	}
	// A lowered cap reaches the bucket already in use: after the burst is gone
	// the next second refills at the new rate only.
	tr.transit.bucket.mu.Lock()
	tr.transit.bucket.tokens = 0
	tr.transit.bucket.at = time.Now().Add(-time.Second)
	tr.transit.bucket.mu.Unlock()
	got := 0
	for range 100 {
		if tr.allowTransit(1000, 5000) {
			got++
		}
	}
	if got < 4 || got > 6 {
		t.Fatalf("a second at 5000 B/s gave %d datagrams of 1000 bytes", got)
	}
}

// The permit's flow limit is the table's limit, also for the flows already
// kept: lowering it drops the longest silent ones and gives their budget back.
func TestTransitFlowLimitFollowsThePermit(t *testing.T) {
	n := newThreeNodes(t)
	ch := &countCharger{limit: 100}
	n.v.SetFlowCharger(ch)
	keys := []Identity{{1}, {2}, {3}, {4}}
	for _, k := range keys {
		if got := n.v.admitFlow(k, n.pb.Key, 10); got != TransitUsable {
			t.Fatalf("flow admitted? %q", got)
		}
		time.Sleep(2 * time.Millisecond)
	}
	if n.v.FlowCount() != 4 {
		t.Fatal(n.v.FlowCount())
	}
	if got := n.v.admitFlow(Identity{9}, n.pb.Key, 4); got != TransitFlowsFull {
		t.Fatalf("a full table: %q", got)
	}
	n.v.trimFlows(2)
	if n.v.FlowCount() != 2 || ch.used.Load() != 2 {
		t.Fatalf("flows %d, charged %d, want 2 and 2", n.v.FlowCount(), ch.used.Load())
	}
	// the newest two stay
	if got := n.v.admitFlow(keys[3], n.pb.Key, 2); got != TransitUsable {
		t.Fatalf("a kept flow was dropped: %q", got)
	}
	if got := n.v.admitFlow(keys[0], n.pb.Key, 2); got != TransitFlowsFull {
		t.Fatalf("an old flow came back past the limit: %q", got)
	}
}

// The reason transit does not work for a peer is on that peer's link record,
// a named text in node status and not only a log line.
func TestLinkObservationCarriesTheTransitReason(t *testing.T) {
	n := newThreeNodes(t)
	n.a.noteTransit(n.pv.Key, TransitPathMTU)
	link, ok := n.a.LinkObservation("node-a", n.pv)
	if !ok || link.Transit != string(TransitPathMTU) {
		t.Fatalf("link %+v %v", link, ok)
	}
	n.a.clearTransit(n.pv.Key)
	if link, _ = n.a.LinkObservation("node-a", n.pv); link.Transit != "" {
		t.Fatalf("a cleared reason stays: %q", link.Transit)
	}
}

// The route to a member is set by the relay the policy accepts for it. A
// datagram that names that member as origin but arrives through another
// peer the policy does not accept as its relay changes nothing: the route
// stays, and the refusal is counted.
func TestTransitRouteIsNotChangedByAnotherRelaysDatagram(t *testing.T) {
	n := newThreeNodes(t)
	n.a.SetTransitPolicy(transitTestPolicy{accept: func(origin, via Identity) bool { return via == n.pv.Key }})
	n.v.SetTransitPolicy(allowAll())
	n.b.SetTransitPolicy(allowAll())
	n.waitUsable(t, n.a)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := n.a.DialVia(ctx, n.pb, n.pv); err != nil {
		t.Fatal(err)
	}
	conn := func() *transitConn {
		n.a.transit.mu.Lock()
		defer n.a.transit.mu.Unlock()
		return n.a.transit.conn
	}
	if via, ok := conn().route(n.pb.Key); !ok || via != n.pv.Key {
		t.Fatal("no route through the relay", ok)
	}
	// b reaches a directly and plays a relay of its own: it names itself as
	// the origin of a datagram it "relays", through a peer a does not accept.
	n.setEndpoint(n.pa.Key, n.a.Addr().String())
	pa := n.pa
	pa.Endpoint = n.a.Addr().String()
	if _, err := n.b.Dial(context.WithValue(ctx, directOnlyKey{}, true), pa); err != nil {
		t.Fatal(err)
	}
	bs := n.b.directSession(pa.Key)
	if bs == nil {
		t.Fatal("no direct session from b to a")
	}
	before := n.a.TransitDropCount(TransitRelayDenied)
	forged := encodeTransit(TransitFromRelay, n.pb.Key, []byte("x"))
	if err := bs.conn.SendDatagram(forged); err != nil {
		t.Fatal(err)
	}
	waitForMsg(t, "the refusal to be counted", func() bool { return n.a.TransitDropCount(TransitRelayDenied) > before })
	if via, ok := conn().route(n.pb.Key); !ok || via != n.pv.Key {
		t.Fatal("another peer's datagram changed the route", via == n.pb.Key)
	}
}

// Withdrawing a permit closes the transit sessions it allowed, one log line
// each; a node left with no policy at all closes them too.
func TestTransitPolicyChangeClosesTheSessionsItNoLongerAllows(t *testing.T) {
	n := newThreeNodes(t)
	for _, tr := range []*Transport{n.a, n.v, n.b} {
		tr.SetTransitPolicy(allowAll())
	}
	n.waitUsable(t, n.a)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	s, err := n.a.DialVia(ctx, n.pb, n.pv)
	if err != nil {
		t.Fatal(err)
	}
	if !s.live() {
		t.Fatal("not live")
	}
	// A policy that still allows the pair keeps the session.
	n.a.SetTransitPolicy(allowAll())
	time.Sleep(200 * time.Millisecond)
	if !s.live() {
		t.Fatal("a session the policy still allows was closed")
	}
	// The relay is no longer accepted for b: the session goes, with its reason.
	n.a.SetTransitPolicy(transitTestPolicy{accept: func(origin, via Identity) bool { return false }})
	waitForMsg(t, "the withdrawn session to close", func() bool { return !s.live() })
	// No policy at all closes them as well.
	n.a.SetTransitPolicy(allowAll())
	s2, err := n.a.DialVia(ctx, n.pb, n.pv)
	if err != nil {
		t.Fatal(err)
	}
	n.a.SetTransitPolicy(nil)
	waitForMsg(t, "the session to close without a policy", func() bool { return !s2.live() })
}

// The ends judge every frame of a transit session: a purpose the permit does
// not carry is refused when it is sent and when it is received, replies and
// streams included, and a Packet frame is judged by its network tag. A direct
// session is not judged at all.
func TestTransitEndsRefuseWhatThePermitDoesNotCarry(t *testing.T) {
	n := newThreeNodes(t)
	var denyObservation atomic.Bool
	tagOK := [16]byte{1}
	tagNo := [16]byte{2}
	carry := func(relay, peer Identity, f TransitFrame) TransitReason {
		if f.Network != nil {
			if *f.Network == tagOK {
				return TransitUsable
			}
			return TransitNetworkDenied
		}
		if f.Purpose == Observation && denyObservation.Load() {
			return TransitClassDenied
		}
		return TransitUsable
	}
	for _, tr := range []*Transport{n.a, n.v, n.b} {
		tr.SetTransitPolicy(transitTestPolicy{carry: carry})
	}
	n.waitUsable(t, n.a)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	s, err := n.a.DialVia(ctx, n.pb, n.pv)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Report(ctx, KindWorkloadReport, []byte("one")); err != nil {
		t.Fatal(err)
	}
	if got := <-n.got; got != "node-a:one" {
		t.Fatalf("b received %q", got)
	}
	// The permit stops carrying control traffic: the next frame is refused.
	denyObservation.Store(true)
	rctx, rcancel := context.WithTimeout(ctx, 3*time.Second)
	defer rcancel()
	if err = s.Report(rctx, KindWorkloadReport, []byte("two")); err == nil {
		t.Fatal("a refused purpose went through")
	}
	select {
	case got := <-n.got:
		t.Fatalf("b received %q after the permit stopped carrying it", got)
	case <-time.After(300 * time.Millisecond):
	}
	if n.a.TransitDropCount(TransitClassDenied) == 0 && n.b.TransitDropCount(TransitClassDenied) == 0 {
		t.Fatal("the refusal was not counted")
	}
	// Packet frames are judged by network.
	frame := func(tag [16]byte) Frame {
		self := n.a.self.Public
		return Frame{Purpose: Packet, Kind: 1, Fields: []Field{{Tag: 1, Value: self[:]}, {Tag: 2, Value: tag[:]}, {Tag: 3, Value: make([]byte, 16)}, {Tag: 4, Value: make([]byte, 40)}}}
	}
	if err = s.Admit(frame(tagOK), Packet, true); err != nil && AdmissionReason(err) == AdmitTransit {
		t.Fatalf("a permitted network was refused by the transit judgement: %v", err)
	}
	if err = s.Admit(frame(tagNo), Packet, true); AdmissionReason(err) != AdmitTransit {
		t.Fatalf("a network the permit does not carry was not refused by the transit judgement: %v", err)
	}
	// The sending end judges too, before any byte leaves: a packet of a network
	// the permit does not carry is refused by SendPacket, a refused call is a
	// definite "not sent", and a permit change applies to the next frame.
	if err = s.SendPacket(ctx, frame(tagNo)); AdmissionReason(err) != AdmitTransit {
		t.Fatalf("SendPacket of a network the permit does not carry: %v", err)
	}
	if err = s.SendPacket(ctx, frame(tagOK)); err != nil && AdmissionReason(err) == AdmitTransit {
		t.Fatalf("SendPacket of a permitted network refused: %v", err)
	}
	var ce *CallError
	_, err = s.Call(ctx, Frame{Purpose: Observation, Kind: KindWorkloadReport, Fields: []Field{{Tag: 1, Value: []byte("x")}}}, CallOptions{})
	if !errors.As(err, &ce) || ce.Sent || AdmissionReason(ce.Err) != AdmitTransit {
		t.Fatalf("a refused call is not a definite not-sent: %v", err)
	}
	denyObservation.Store(false)
	if err = s.Report(ctx, KindWorkloadReport, []byte("three")); err != nil {
		t.Fatalf("a permit that carries again still refuses: %v", err)
	}
	// Handshake and PathControl are what the session needs to live: never judged.
	if why := s.transitFrameDenied(Frame{}, PathControl); why != TransitUsable {
		t.Fatalf("PathControl is judged: %q", why)
	}
}

// Every stream is control traffic: a session through a relay opens one only
// while the permit carries control, PathControl still works on a permit for
// user packets alone, and withdrawing control ends the session whose streams
// were opened under it.
func TestTransitStreamsNeedControlAndEndWhenItIsWithdrawn(t *testing.T) {
	n := newThreeNodes(t)
	var control atomic.Bool
	control.Store(true)
	carry := func(relay, peer Identity, f TransitFrame) TransitReason {
		if f.Network != nil || f.Purpose == PathControl {
			return TransitUsable
		}
		if control.Load() {
			return TransitUsable
		}
		return TransitClassDenied
	}
	for _, tr := range []*Transport{n.a, n.v, n.b} {
		tr.SetTransitPolicy(transitTestPolicy{carry: carry})
	}
	n.waitUsable(t, n.a)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	s, err := n.a.DialVia(ctx, n.pb, n.pv)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := s.Open(ctx)
	if err != nil {
		t.Fatalf("a stream under a control permit: %v", err)
	}
	_ = stream.SetDeadline(time.Time{})
	control.Store(false)
	if _, err = s.Open(ctx); AdmissionReason(err) != AdmitTransit {
		t.Fatalf("a stream on a Networks-only session: %v", err)
	}
	if err = s.Admit(Frame{Purpose: PathControl, Kind: 1}, PathControl, false); err != nil && AdmissionReason(err) == AdmitTransit {
		t.Fatalf("PathControl is judged: %v", err)
	}
	n.a.recheckTransit()
	n.b.recheckTransit()
	deadline := time.Now().Add(5 * time.Second)
	for s.live() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if s.live() {
		t.Fatal("the session whose streams were opened under control outlived its withdrawal")
	}
	if _, err = stream.Write([]byte("x")); err == nil {
		if _, err = stream.Read(make([]byte, 1)); err == nil {
			t.Fatal("the open stream still works after control was withdrawn")
		}
	}
}
