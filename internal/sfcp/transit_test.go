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

// setTunnel grants every node's policy of the others (and the relay's) the
// tunnel permission, which path control needs.
func (n *threeNodes) setTunnel(on bool) { n.tunnel.Store(on) }

// threeNodes stands a, relay v and b as members: a and b each hold a direct
// session with v (they dialed it) and none with each other. b records the
// reports that reach it.
type threeNodes struct {
	a, v, b    *Transport
	pa, pv, pb Peer
	// v2 is a second relay (newThreeNodesTwoRelays), nil otherwise.
	v2    *Transport
	pv2   Peer
	got   chan string
	viaOf chan string
	// setEndpoint changes the endpoint every node's lookup gives for key.
	setEndpoint func(key Identity, endpoint string)
	tunnel      atomic.Bool
}

func newThreeNodes(t *testing.T) *threeNodes { return newMesh(t, false) }

// newThreeNodesTwoRelays adds a second relay, "relay2", that a and b dialed too.
func newThreeNodesTwoRelays(t *testing.T) *threeNodes { return newMesh(t, true) }

func newMesh(t *testing.T, second bool) *threeNodes {
	t.Helper()
	count := 3
	if second {
		count = 4
	}
	ids := make([]*identity.Identity, count)
	for i := range ids {
		id, err := identity.Create(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		ids[i] = id
	}
	peers := map[Identity]Peer{}
	names := []string{"node-a", "relay", "node-b", "relay2"}
	for i, id := range ids {
		k := Identity(id.Public)
		peers[k] = Peer{ID: names[i], Policy: Policy{Key: k, Member: true, Respond: true, Report: true, Read: true}}
	}
	var mu sync.RWMutex
	n := &threeNodes{got: make(chan string, 8), viaOf: make(chan string, 8)}
	lookup := func(key Identity) (Peer, bool) {
		mu.RLock()
		defer mu.RUnlock()
		p, ok := peers[key]
		p.Policy.Tunnel = n.tunnel.Load()
		return p, ok
	}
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
	relays := []*Transport{n.v}
	if second {
		n.v2 = mk(3)
		relays = append(relays, n.v2)
	}
	for _, r := range relays {
		if err := r.Listen("127.0.0.1:0"); err != nil {
			t.Fatal(err)
		}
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
	if second {
		mu.Lock()
		pv2 := peers[Identity(ids[3].Public)]
		pv2.Endpoint = n.v2.Addr().String()
		peers[pv2.Key] = pv2
		n.pv2 = pv2
		mu.Unlock()
	}
	// The reach reports are routed the way the app does; everything else on b
	// is recorded for the tests.
	reporters := []*Transport{n.a, n.v}
	if second {
		reporters = append(reporters, n.v2)
	}
	for _, tr := range reporters {
		tr := tr
		if err := tr.OnReport(func(_ context.Context, s *Session, kind uint8, payload []byte) error {
			switch kind {
			case KindReachReport:
				return tr.AcceptReach(s, payload)
			case KindTransitLoad:
				return tr.AcceptTransitLoad(s, payload)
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
		if kind == KindTransitLoad {
			return n.b.AcceptTransitLoad(s, payload)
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
		if second {
			if _, err := tr.Dial(ctx, n.pv2); err != nil {
				t.Fatal(err)
			}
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
	if n, err := c.WriteTo([]byte("x"), transitAddr{Node: node}); n != 1 || err != nil {
		t.Fatalf("write with no route: %d %v", n, err)
	}
	if n, err := c.WriteTo([]byte("x"), transitAddr{node, Identity{5}}); n != 1 || err != nil {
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
	if !c.deliver(node, Identity{5}, []byte("hello")) {
		t.Fatal("deliver")
	}
	buf := make([]byte, 16)
	if n, from, err := c.ReadFrom(buf); err != nil || string(buf[:n]) != "hello" || from.(transitAddr).Node != node || from.(transitAddr).Via != (Identity{5}) {
		t.Fatalf("read: %d %v %v", n, from, err)
	}
	// The queue is bounded: a flood is dropped, not held.
	accepted := 0
	for range transitQueue * 2 {
		if c.deliver(node, Identity{5}, []byte("x")) {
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
	via, err := n.a.DialVia(ctx, n.pb, n.pv)
	if err != nil {
		t.Fatal(err)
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
	if !via.live() || n.a.viaSession(n.pb.Key, n.pv.Key) != via {
		t.Fatal("another peer's datagram disturbed the session through the relay")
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

// A relay reports its load to the nodes with a flow through it, live only; a
// node believes the report only from a member's direct session, and a
// malformed one is refused.
func TestARelayReportsItsLoadToTheNodesWithFlowsThroughIt(t *testing.T) {
	oldEvery, oldStale := transitLoadEvery, transitLoadStale
	transitLoadEvery, transitLoadStale = 100*time.Millisecond, 2*time.Second
	t.Cleanup(func() { transitLoadEvery, transitLoadStale = oldEvery, oldStale })
	n := newThreeNodes(t)
	rate := uint32(10000)
	for _, tr := range []*Transport{n.a, n.v, n.b} {
		tr.SetTransitPolicy(transitTestPolicy{limits: func() TransitLimits { return TransitLimits{Rate: rate} }})
	}
	n.waitUsable(t, n.a)
	if _, ok := n.a.RelayLoad(n.pv.Key); ok {
		t.Fatal("a load before any flow went through the relay")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	s, err := n.a.DialVia(ctx, n.pb, n.pv)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Report(ctx, KindWorkloadReport, []byte("one")); err != nil {
		t.Fatal(err)
	}
	<-n.got
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, ok := n.a.RelayLoad(n.pv.Key); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the node with a flow through the relay got no load report")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if load, _ := n.a.RelayLoad(n.pv.Key); load < 0 || load > 1 {
		t.Fatalf("load %v out of range", load)
	}
	// Stale reports are not used.
	n.a.transit.loads.Store(n.pv.Key, relayLoad{load: 500, at: time.Now().Add(-time.Minute)})
	if _, ok := n.a.RelayLoad(n.pv.Key); ok {
		t.Fatal("a stale load report is used")
	}
	// A report over a transit session or a malformed one is refused.
	if err = n.b.AcceptTransitLoad(s, []byte(`{"schema":1,"load":10}`)); !errors.Is(err, ErrAdmission) {
		t.Fatalf("a report over a transit session: %v", err)
	}
	direct := n.a.directSession(n.pv.Key)
	if direct == nil {
		t.Fatal("no direct session to the relay")
	}
	for _, bad := range []string{`{"schema":2,"load":10}`, `{"schema":1,"load":1001}`, `{"schema":1,"load":-1}`, `x`} {
		if err = n.a.AcceptTransitLoad(direct, []byte(bad)); !errors.Is(err, ErrFrame) {
			t.Fatalf("%s: %v", bad, err)
		}
	}
}

func (n *threeNodes) waitUsableVia(t *testing.T, from *Transport, via Peer) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for from.TransitStatus(via.Key) != TransitUsable {
		if time.Now().After(deadline) {
			t.Fatalf("transit through %s never became usable", via.ID)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// relay carries control, relay2 user packets only.
func twoRelayPolicies(n *threeNodes) {
	carry := func(relay, peer Identity, f TransitFrame) TransitReason {
		if relay == n.pv2.Key && f.Network == nil && f.Purpose != PathControl {
			return TransitClassDenied
		}
		return TransitUsable
	}
	for _, tr := range []*Transport{n.a, n.v, n.v2, n.b} {
		tr.SetTransitPolicy(transitTestPolicy{carry: carry})
	}
}

// Transit sessions are kept per (peer, relay): two relays to one peer are two
// sessions at once, the peer's channel is only ever a session through a relay
// that carries control, and ending the control one does not hand the channel to
// the user-packet-only one.
func TestTransitSessionsAreKeptPerPeerAndRelay(t *testing.T) {
	n := newThreeNodesTwoRelays(t)
	twoRelayPolicies(n)
	n.waitUsableVia(t, n.a, n.pv)
	n.waitUsableVia(t, n.a, n.pv2)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	s2, err := n.a.DialVia(ctx, n.pb, n.pv2)
	if err != nil {
		t.Fatal(err)
	}
	s1, err := n.a.DialVia(ctx, n.pb, n.pv)
	if err != nil {
		t.Fatal(err)
	}
	if s1 == s2 || s1.Via() != "relay" || s2.Via() != "relay2" {
		t.Fatalf("one session for two relays: %q %q", s1.Via(), s2.Via())
	}
	if again, _ := n.a.DialVia(ctx, n.pb, n.pv2); again != s2 {
		t.Fatal("a second dial through the same relay opened another session")
	}
	if n.a.viaSession(n.pb.Key, n.pv.Key) != s1 || n.a.viaSession(n.pb.Key, n.pv2.Key) != s2 {
		t.Fatal("viaSession names the wrong session")
	}
	channel := func() *Session {
		n.a.mu.Lock()
		defer n.a.mu.Unlock()
		return n.a.channelOf(n.pb.Key)
	}
	// Opened first, the user-packet-only session was never the channel.
	if c := channel(); c != s1 {
		t.Fatalf("the channel is not the session through the relay that carries control: %v", c)
	}
	// Control is refused on the user-packet-only session, packets pass.
	if err = s2.Report(ctx, KindWorkloadReport, []byte("x")); err == nil {
		t.Fatal("control went through a user-packet-only relay")
	}
	_ = s1.conn.CloseWithError(0, "test")
	deadline := time.Now().Add(5 * time.Second)
	for channel() != nil && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if channel() != nil {
		t.Fatal("the user-packet-only session became the channel")
	}
	if !s2.live() {
		t.Fatal("ending one session ended the other")
	}
}

// A transit session no path choice used is closed after transitIdleClose; one
// that is the peer's channel stays; the node keeps at most transitSessionCap.
func TestTransitSessionsAreClosedWhenIdleAndCapped(t *testing.T) {
	oldEvery, oldIdle, oldCap := transitLoadEvery, transitIdleClose, transitSessionCap
	transitLoadEvery, transitIdleClose = 50*time.Millisecond, 300*time.Millisecond
	t.Cleanup(func() { transitLoadEvery, transitIdleClose, transitSessionCap = oldEvery, oldIdle, oldCap })
	n := newThreeNodesTwoRelays(t)
	twoRelayPolicies(n)
	n.waitUsableVia(t, n.a, n.pv)
	n.waitUsableVia(t, n.a, n.pv2)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	s1, err := n.a.DialVia(ctx, n.pb, n.pv)
	if err != nil {
		t.Fatal(err)
	}
	s2, err := n.a.DialVia(ctx, n.pb, n.pv2)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for s2.live() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if s2.live() {
		t.Fatal("an unused transit session was not closed")
	}
	if !s1.live() {
		t.Fatal("the channel was closed as idle")
	}
	// The cap: with one session kept, a session through another relay is
	// refused with a reason in the node's status, not dropped silently.
	transitSessionCap = 1
	if _, err = n.a.DialVia(ctx, n.pb, n.pv2); err == nil {
		t.Fatal("a session above the cap was opened")
	}
	if n.a.TransitReasonOf(n.pb.Key) != TransitSessionsFull {
		t.Fatalf("the status says %q", n.a.TransitReasonOf(n.pb.Key))
	}
}

// Both ends dialing the same (peer, relay) at once keep one session by the
// tie rule of direct sessions, and both ends choose the same.
func TestBothEndsDialingThroughTheSameRelayKeepOneSession(t *testing.T) {
	n := newThreeNodes(t)
	for _, tr := range []*Transport{n.a, n.v, n.b} {
		tr.SetTransitPolicy(allowAll())
	}
	n.waitUsable(t, n.a)
	n.waitUsable(t, n.b)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for _, d := range []struct {
		from *Transport
		to   Peer
	}{{n.a, n.pb}, {n.b, n.pa}} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = d.from.DialVia(ctx, d.to, n.pv)
		}()
	}
	wg.Wait()
	time.Sleep(300 * time.Millisecond)
	sa, sb := n.a.viaSession(n.pb.Key, n.pv.Key), n.b.viaSession(n.pa.Key, n.pv.Key)
	if sa == nil || sb == nil {
		t.Fatal("no session")
	}
	if sa.initiator(n.a.LocalKey()) != sb.initiator(n.b.LocalKey()) {
		t.Fatal("the two ends chose different sessions of the pair")
	}
}

// A permit change closes only the sessions of the relay it concerns.
func TestWithdrawingControlOfOneRelayClosesOnlyItsSessions(t *testing.T) {
	n := newThreeNodesTwoRelays(t)
	var denied atomic.Bool
	carry := func(relay, peer Identity, f TransitFrame) TransitReason {
		if relay == n.pv.Key && f.Network == nil && denied.Load() {
			return TransitClassDenied
		}
		return TransitUsable
	}
	for _, tr := range []*Transport{n.a, n.v, n.v2, n.b} {
		tr.SetTransitPolicy(transitTestPolicy{carry: carry})
	}
	n.waitUsableVia(t, n.a, n.pv)
	n.waitUsableVia(t, n.a, n.pv2)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	s1, err := n.a.DialVia(ctx, n.pb, n.pv)
	if err != nil {
		t.Fatal(err)
	}
	s2, err := n.a.DialVia(ctx, n.pb, n.pv2)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []*Session{s1, s2} {
		if err = s.Report(ctx, KindWorkloadReport, []byte("x")); err != nil {
			t.Fatal(err)
		}
		<-n.got
	}
	denied.Store(true)
	n.a.recheckTransit()
	deadline := time.Now().Add(5 * time.Second)
	for s1.live() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if s1.live() || !s2.live() {
		t.Fatalf("session through the changed relay live=%v, the other live=%v", s1.live(), s2.live())
	}
}

// Any frame of a transit session counts as use, sent or received, so an end
// that only receives does not close a session the other end sends on.
func TestAReceivedFrameCountsAsUseOfATransitSession(t *testing.T) {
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
	s.usedAt.Store(0)
	if err = s.Report(ctx, KindWorkloadReport, []byte("x")); err != nil {
		t.Fatal(err)
	}
	<-n.got
	bs := n.b.viaSession(n.pa.Key, n.pv.Key)
	if bs == nil {
		t.Fatal("no session at b")
	}
	bs.usedAt.Store(0)
	if err = s.Report(ctx, KindWorkloadReport, []byte("y")); err != nil {
		t.Fatal(err)
	}
	<-n.got
	if bs.usedAt.Load() == 0 {
		t.Fatal("a frame b received did not count as use")
	}
}

// Control added to a relay's permit makes its live session eligible as the
// peer's channel at the next recheck.
func TestControlAddedToAPermitMakesTheSessionTheChannel(t *testing.T) {
	n := newThreeNodesTwoRelays(t)
	var control atomic.Bool
	carry := func(relay, peer Identity, f TransitFrame) TransitReason {
		if relay == n.pv2.Key && f.Network == nil && f.Purpose != PathControl && !control.Load() {
			return TransitClassDenied
		}
		return TransitUsable
	}
	for _, tr := range []*Transport{n.a, n.v, n.v2, n.b} {
		tr.SetTransitPolicy(transitTestPolicy{carry: carry})
	}
	n.waitUsableVia(t, n.a, n.pv2)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	s2, err := n.a.DialVia(ctx, n.pb, n.pv2)
	if err != nil {
		t.Fatal(err)
	}
	channel := func() *Session {
		n.a.mu.Lock()
		defer n.a.mu.Unlock()
		return n.a.channelOf(n.pb.Key)
	}
	if channel() != nil {
		t.Fatal("a user-packet-only session is the channel")
	}
	control.Store(true)
	n.a.recheckTransit()
	if channel() != s2 {
		t.Fatal("a session whose relay now carries control did not become the channel")
	}
}

// The session cap is for what path choices open: the control default is exempt.
// Two relays' dials do not wait for each other, and their reasons are kept apart.
func TestTransitCapDialsAndReasonsPerRelay(t *testing.T) {
	n := newThreeNodesTwoRelays(t)
	for _, tr := range []*Transport{n.a, n.v, n.v2, n.b} {
		tr.SetTransitPolicy(allowAll())
	}
	n.waitUsableVia(t, n.a, n.pv)
	n.waitUsableVia(t, n.a, n.pv2)
	old := transitSessionCap
	transitSessionCap = 0
	t.Cleanup(func() { transitSessionCap = old })
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := n.a.DialVia(ctx, n.pb, n.pv); err == nil {
		t.Fatal("a path-choice session above the cap was opened")
	}
	if n.a.TransitReasonVia(n.pb.Key, n.pv.Key) != TransitSessionsFull || n.a.TransitReasonVia(n.pb.Key, n.pv2.Key) != TransitUsable {
		t.Fatal("the reason is not kept per relay")
	}
	n.a.noteTransitVia(n.pb.Key, n.pv2.Key, TransitNoRoute)
	if n.a.TransitReasonVia(n.pb.Key, n.pv.Key) != TransitSessionsFull || n.a.TransitReasonVia(n.pb.Key, n.pv2.Key) != TransitNoRoute {
		t.Fatal("one relay's reason overwrote the other's")
	}
	// A hanging dial through one relay does not hold up the other relay.
	n.a.mu.Lock()
	rec := n.a.ensurePeer(n.pb.Key)
	rec.viaDial = map[Identity]chan struct{}{n.pv.Key: make(chan struct{})}
	n.a.mu.Unlock()
	cctx := context.WithValue(ctx, controlDialKey{}, true)
	if _, err := n.a.DialVia(cctx, n.pb, n.pv2); err != nil {
		t.Fatalf("the control default was refused or held up: %v", err)
	}
	n.a.mu.Lock()
	delete(rec.viaDial, n.pv.Key)
	n.a.mu.Unlock()
}

// PathControl is what a sampled path needs to live: it is not use, so a
// session no user traffic uses still goes idle.
func TestPathControlDoesNotCountAsUseOfATransitSession(t *testing.T) {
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
	s.usedAt.Store(0)
	if err = s.Admit(Frame{Purpose: PathControl, Kind: 1}, PathControl, false); err != nil && AdmissionReason(err) == AdmitTransit {
		t.Fatal(err)
	}
	if s.usedAt.Load() != 0 {
		t.Fatal("PathControl counted as use")
	}
	if err = s.Report(ctx, KindWorkloadReport, []byte("x")); err != nil {
		t.Fatal(err)
	}
	<-n.got
	if s.usedAt.Load() == 0 {
		t.Fatal("a report did not count as use")
	}
}

// A session through a relay may be sampled below the direct floor (1280) down
// to 576, with the limit taken from what the two ends signed; a direct session
// keeps its floor.
func TestAPathThroughARelayMayBeSampledBelow1280(t *testing.T) {
	n := newThreeNodes(t)
	n.setTunnel(true)
	for _, tr := range []*Transport{n.a, n.v, n.b} {
		tr.SetTransitPolicy(allowAll())
	}
	for _, tr := range []*Transport{n.a, n.b} {
		if err := tr.OnPath(func(context.Context, *Session, []byte, int) error { return nil }, nil); err != nil {
			t.Fatal(err)
		}
	}
	n.waitUsable(t, n.a)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	s, err := n.a.DialVia(ctx, n.pb, n.pv)
	if err != nil {
		t.Fatal(err)
	}
	scope := []byte("scope")
	pair, err := s.ObservePath(ctx, scope, 1100)
	if err != nil {
		t.Fatalf("a via path at 1100: %v", err)
	}
	if pair.MTU() != 1100 || pair.Limit() < 1100 || s.PathLimit(pair) < 1100 || s.PathLimit(pair) > pair.Limit() {
		t.Fatalf("mtu %d limit %d live limit %d", pair.MTU(), pair.Limit(), s.PathLimit(pair))
	}
	if !s.PathCurrent(pair) {
		t.Fatal("the via path is not current")
	}
	// A shrink lowers the limit at once and the path is no longer current.
	s.path.mu.Lock()
	was := s.path.mtu
	s.path.mtu = 1000
	s.path.mu.Unlock()
	if got := s.PathLimit(pair); got >= 1000 || s.PathCurrent(pair) {
		t.Fatalf("after a shrink: limit %d current %v", got, s.PathCurrent(pair))
	}
	s.path.mu.Lock()
	s.path.mtu = was
	s.path.mu.Unlock()
	if _, err = s.ObservePath(ctx, scope, 500); err == nil {
		t.Fatal("a via path below 576 was sampled")
	}
	direct := n.a.directSession(n.pv.Key)
	if direct == nil {
		t.Fatal("no direct session")
	}
	if _, err = direct.ObservePath(ctx, scope, 1100); err == nil {
		t.Fatal("a direct path below 1280 was sampled")
	}
}

// The inner budget of a session through a relay is fixed, so the path must
// follow the outer path: closed or shrunk under the minimum, the path is not
// current at once and has no limit; another relay's path is untouched; when the
// outer path recovers the same session is current again.
func TestAViaPathFollowsTheOuterPath(t *testing.T) {
	n := newThreeNodesTwoRelays(t)
	n.setTunnel(true)
	for _, tr := range []*Transport{n.a, n.v, n.v2, n.b} {
		tr.SetTransitPolicy(allowAll())
	}
	for _, tr := range []*Transport{n.a, n.b} {
		if err := tr.OnPath(func(context.Context, *Session, []byte, int) error { return nil }, nil); err != nil {
			t.Fatal(err)
		}
	}
	n.waitUsableVia(t, n.a, n.pv)
	n.waitUsableVia(t, n.a, n.pv2)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s1, err := n.a.DialVia(ctx, n.pb, n.pv)
	if err != nil {
		t.Fatal(err)
	}
	s2, err := n.a.DialVia(ctx, n.pb, n.pv2)
	if err != nil {
		t.Fatal(err)
	}
	scope := []byte("scope")
	p1, err := s1.ObservePath(ctx, scope, 1100)
	if err != nil {
		t.Fatal(err)
	}
	p2, err := s2.ObservePath(ctx, scope, 1100)
	if err != nil {
		t.Fatal(err)
	}
	// 1. The outer path shrinks under the minimum.
	outer := n.a.directSession(n.pv.Key)
	outer.path.mu.Lock()
	was := outer.path.mtu
	outer.path.mtu = 1200
	outer.path.mu.Unlock()
	if s1.PathCurrent(p1) || s1.PathLimit(p1) != 0 || !s2.PathCurrent(p2) || s2.PathLimit(p2) == 0 {
		t.Fatalf("shrunk outer: relay1 current=%v limit=%d, relay2 current=%v limit=%d", s1.PathCurrent(p1), s1.PathLimit(p1), s2.PathCurrent(p2), s2.PathLimit(p2))
	}
	outer.path.mu.Lock()
	outer.path.mtu = was
	outer.path.mu.Unlock()
	if !s1.PathCurrent(p1) || s1.PathLimit(p1) == 0 {
		t.Fatal("the same session is not current again after the outer path recovered")
	}
	// 2. The outer session closes: not current at once; after this node dials
	// the relay again the same inner session is current again.
	_ = outer.conn.CloseWithError(0, "test")
	deadline := time.Now().Add(5 * time.Second)
	for s1.PathCurrent(p1) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if s1.PathCurrent(p1) || s1.PathLimit(p1) != 0 || !s2.PathCurrent(p2) {
		t.Fatal("closed outer session: path still current, or the other relay's path was touched")
	}
	if _, err = n.a.Dial(ctx, n.pv); err != nil {
		t.Fatal(err)
	}
	n.waitUsableVia(t, n.a, n.pv)
	if !s1.live() || !s1.PathCurrent(p1) {
		t.Fatal("the inner session did not come back with the outer path")
	}
}

// A dial that asks for the direct path is neither cut short nor answered by a
// session the peer opens through a relay meanwhile.
func TestDirectOnlyDialIgnoresASessionThroughARelay(t *testing.T) {
	n := newThreeNodes(t)
	for _, tr := range []*Transport{n.a, n.v, n.b} {
		tr.SetTransitPolicy(allowAll())
	}
	n.waitUsable(t, n.a)
	// Where b dials a, nothing answers.
	silent, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = silent.Close() })
	n.setEndpoint(n.pa.Key, silent.LocalAddr().String())
	pa := n.pa
	pa.Endpoint = silent.LocalAddr().String()
	type result struct {
		s   *Session
		err error
	}
	dialed := make(chan result, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	go func() {
		s, err := n.b.Dial(context.WithValue(ctx, directOnlyKey{}, true), pa)
		dialed <- result{s, err}
	}()
	// The packet shows the dial is on its way.
	if _, _, err = silent.ReadFrom(make([]byte, 2048)); err != nil {
		t.Fatal(err)
	}
	through, done := context.WithTimeout(context.Background(), 10*time.Second)
	defer done()
	if _, err = n.a.DialVia(through, n.pb, n.pv); err != nil {
		t.Fatal(err)
	}
	if got := <-dialed; got.err == nil {
		t.Fatalf("a direct dial gave a session through %q", got.s.via)
	}
}
