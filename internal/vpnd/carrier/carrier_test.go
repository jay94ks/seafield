// SPDX-License-Identifier: Apache-2.0

package carrier

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/logsub/logtest"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/vpnd/packets"
	"github.com/jay94ks/seafield/internal/vpnforward"
)

var (
	appA   = [32]byte{1}
	user   = netip.MustParseAddr("10.9.0.2")
	user2  = netip.MustParseAddr("10.9.0.3")
	cont   = netip.MustParseAddr("10.1.0.5")
	inet   = netip.MustParseAddr("93.184.216.34")
	self   = sfcp.Identity{7}
	anchor = sfcp.Identity{8}
)

func v4(src, dst netip.Addr, payload int) []byte {
	p := make([]byte, 20+payload)
	p[0] = 0x45
	binary.BigEndian.PutUint16(p[2:4], uint16(len(p)))
	p[8], p[9] = 64, 17
	copy(p[12:16], src.AsSlice())
	copy(p[16:20], dst.AsSlice())
	return p
}

type seats map[uint16][32]byte

func (s seats) App(port uint16) ([32]byte, bool) { a, ok := s[port]; return a, ok }

type paths struct {
	mu     sync.Mutex
	anchor *sfcp.Identity
	nets   map[netip.Addr]bool
}

func (p *paths) Anchor([32]byte) (sfcp.Identity, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.anchor == nil {
		return sfcp.Identity{}, false
	}
	return *p.anchor, true
}
func (p *paths) Referenced(_ [32]byte, d netip.Addr) bool { return p.nets[d] }
func (p *paths) Owns(_ [32]byte, d netip.Addr) bool       { return d == user || d == user2 }

type fwd struct {
	mu    sync.Mutex
	to    []sfcp.Identity
	reply []byte
	n     int
}

func (f *fwd) Forward(a sfcp.Identity, _ [32]byte, p []byte) ([]byte, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.to = append(f.to, a)
	f.n++
	if f.reply != nil {
		return f.reply, false
	}
	return nil, true
}
func (f *fwd) count() int { f.mu.Lock(); defer f.mu.Unlock(); return f.n }

type egress struct {
	mu  sync.Mutex
	got int
}

func (e *egress) Out([32]byte, []byte) { e.mu.Lock(); e.got++; e.mu.Unlock() }
func (e *egress) count() int           { e.mu.Lock(); defer e.mu.Unlock(); return e.got }

type rig struct {
	c    *Carrier
	p    *paths
	f    *fwd
	e    *egress
	far  net.Conn // sfvd's end
	done chan error
}

func start(t *testing.T, withEgress bool) *rig {
	t.Helper()
	r := &rig{p: &paths{nets: map[netip.Addr]bool{cont: true}}, f: &fwd{}, e: &egress{}, done: make(chan error, 1)}
	r.p.anchor = &anchor
	r.c = &Carrier{Seats: seats{51820: appA}, Paths: r.p, Fwd: r.f}
	if withEgress {
		r.c.Egress = r.e
	}
	near, far := net.Pipe()
	r.far = far
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); far.Close(); near.Close() })
	go func() { r.done <- r.c.Carry(ctx, 51820, near) }()
	return r
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out: " + what)
}

func TestPacketsToANetworkGoToTheAnchorAndOthersToTheEgress(t *testing.T) {
	r := start(t, true)
	packets.WriteFrame(r.far, v4(user, cont, 20))
	packets.WriteFrame(r.far, v4(user, inet, 20))
	waitFor(t, "both packets routed", func() bool { return r.f.count() == 1 && r.e.count() == 1 })
	if r.f.to[0] != anchor {
		t.Fatalf("forwarded to %x", r.f.to[0])
	}
}

// Users of one network talk to each other like containers do: a packet for
// another user's address goes to the anchor, never out to the internet.
func TestAPacketForAnotherUserGoesToTheAnchorNotTheEgress(t *testing.T) {
	r := start(t, true)
	packets.WriteFrame(r.far, v4(user, user2, 20))
	waitFor(t, "the user to user packet", func() bool { return r.f.count() == 1 })
	if r.e.count() != 0 {
		t.Fatal("a packet for another user went to the egress")
	}
}

func TestWithoutAnEgressOutsidePacketsAreDroppedNotSentIntoANetwork(t *testing.T) {
	r := start(t, false)
	packets.WriteFrame(r.far, v4(user, inet, 20))
	packets.WriteFrame(r.far, v4(user, cont, 20)) // this one proves the first was handled
	waitFor(t, "the network packet", func() bool { return r.f.count() == 1 })
	if r.e.count() != 0 {
		t.Fatal("no egress is set")
	}
}

func TestNoLiveAnchorDropsAndBackIsAtOnce(t *testing.T) {
	r := start(t, false)
	r.p.mu.Lock()
	r.p.anchor = nil
	r.p.mu.Unlock()
	packets.WriteFrame(r.far, v4(user, cont, 20))
	packets.WriteFrame(r.far, v4(user, cont, 21))
	time.Sleep(100 * time.Millisecond)
	if r.f.count() != 0 {
		t.Fatal("a packet was forwarded with no anchor")
	}
	r.p.mu.Lock()
	r.p.anchor = &anchor
	r.p.mu.Unlock()
	packets.WriteFrame(r.far, v4(user, cont, 22))
	waitFor(t, "forward after the anchor came back", func() bool { return r.f.count() == 1 })
}

func TestTooBigComesBackAsTheUsersICMPOnTheSameStream(t *testing.T) {
	r := start(t, false)
	r.f.reply = v4(cont, user, 8)
	packets.WriteFrame(r.far, v4(user, cont, 1300))
	buf := make([]byte, 4000)
	r.far.SetReadDeadline(time.Now().Add(3 * time.Second))
	got, err := packets.ReadFrame(r.far, buf)
	if err != nil || len(got) != 28 {
		t.Fatalf("reply %d %v", len(got), err)
	}
}

func TestBadFramesAreDroppedAndTheStreamGoesOn(t *testing.T) {
	r := start(t, false)
	packets.WriteFrame(r.far, []byte{1, 2, 3}) // not an IP packet
	packets.WriteFrame(r.far, v4(user, cont, 20))
	waitFor(t, "the good packet after the bad one", func() bool { return r.f.count() == 1 })
}

func TestUnknownPortIsRefusedAndTheStreamEndEndsCarry(t *testing.T) {
	c := &Carrier{Seats: seats{}, Paths: &paths{}, Fwd: &fwd{}}
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	if err := c.Carry(context.Background(), 1, a); err == nil {
		t.Fatal("no seat on the port must be a refusal")
	}
	r := start(t, false)
	r.far.Close()
	select {
	case err := <-r.done:
		if err != nil {
			t.Fatalf("the end of a stream is not an error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Carry did not return when the stream ended")
	}
}

func TestDeliverGoesToTheStreamTheUserSpokeOn(t *testing.T) {
	c := &Carrier{Seats: seats{1: appA, 2: appA}, Paths: &paths{nets: map[netip.Addr]bool{cont: true}}, Fwd: &fwd{}}
	mk := func(port uint16) (net.Conn, *stream) {
		near, far := net.Pipe()
		t.Cleanup(func() { near.Close(); far.Close() })
		go c.Carry(context.Background(), port, near)
		return far, nil
	}
	far1, _ := mk(1)
	far2, _ := mk(2)
	packets.WriteFrame(far1, v4(user, cont, 8))
	packets.WriteFrame(far2, v4(user2, cont, 8))
	waitFor(t, "both users remembered", func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return len(c.via) == 2
	})
	back := v4(cont, user2, 8)
	go c.Deliver(appA, back)
	far2.SetReadDeadline(time.Now().Add(3 * time.Second))
	if got, err := packets.ReadFrame(far2, make([]byte, 100)); err != nil || len(got) != len(back) {
		t.Fatalf("stream 2: %d %v", len(got), err)
	}
	// An address nobody spoke from, with two streams open: dropped, not guessed.
	c.Deliver(appA, v4(cont, netip.MustParseAddr("10.9.0.50"), 8))
	far1.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
	if _, err := packets.ReadFrame(far1, make([]byte, 100)); err == nil {
		t.Fatal("a packet for an unknown user was sent to a guessed stream")
	}
}

// The whole way with this node as entrance and anchor at once: the user's
// packet reaches the injector without a datagram to oneself, and what the
// container answers comes back down the very stream the user used.
type allow struct{}

func (allow) Entrance([32]byte, sfcp.Identity) string { return "" }
func (allow) Owns(_ [32]byte, a netip.Addr) bool      { return a == user }
func (allow) Candidate([32]byte, sfcp.Identity) bool  { return true }

type injected struct {
	mu  sync.Mutex
	got [][]byte
}

func (i *injected) Inject(_ [32]byte, _ netip.Addr, p []byte) error {
	i.mu.Lock()
	i.got = append(i.got, append([]byte(nil), p...))
	i.mu.Unlock()
	return nil
}

type noLink struct{}

func (noLink) SendIngressVPN(sfcp.Identity, uint8, [32]byte, []byte) error {
	return errors.New("the transport must not be used when the node is both ends")
}

func TestOneNodeAsEntranceAndAnchorEndToEnd(t *testing.T) {
	d := vpnforward.NewDispatcher(allow{})
	link := vpnforward.LocalLink{Self: self, Out: noLink{}, D: d}
	inj := &injected{}
	anchorSide := vpnforward.NewAnchor(self, allow{}, inj, link)
	d.SetAnchor(anchorSide)
	p := &paths{nets: map[netip.Addr]bool{cont: true}}
	p.anchor = &self
	c := &Carrier{Seats: seats{51820: appA}, Paths: p, Fwd: vpnforward.NewEntrance(link)}
	d.SetSink(c)
	near, far := net.Pipe()
	defer far.Close()
	defer near.Close()
	go c.Carry(context.Background(), 51820, near)

	out := v4(user, cont, 30)
	packets.WriteFrame(far, out)
	waitFor(t, "the packet at the injector", func() bool { inj.mu.Lock(); defer inj.mu.Unlock(); return len(inj.got) == 1 })
	back := v4(cont, user, 12)
	returned := make(chan bool, 1)
	go func() { _, sent := anchorSide.Return(appA, back); returned <- sent }() // a pipe write waits for the read
	far.SetReadDeadline(time.Now().Add(3 * time.Second))
	got, err := packets.ReadFrame(far, make([]byte, 100))
	if err != nil || len(got) != len(back) {
		t.Fatalf("the answer did not come back down the stream: %d %v", len(got), err)
	}
	if !<-returned {
		t.Fatal("the anchor could not return the packet")
	}
}

// A stream nobody reads: Deliver returns at once (it only enqueues), another
// stream of the app still gets its packets, and the write that times out ends
// the stream (a half frame may be on it), which drops it from the carrier.
func TestAStuckSfvdDoesNotHoldTheDatagramPathAndEndsItsStream(t *testing.T) {
	old := writeWait
	writeWait = 200 * time.Millisecond
	defer func() { writeWait = old }()
	c := &Carrier{Seats: seats{1: appA, 2: appA}, Paths: &paths{nets: map[netip.Addr]bool{cont: true}}, Fwd: &fwd{}}
	stuckNear, stuckFar := net.Pipe() // nobody reads stuckFar
	liveNear, liveFar := net.Pipe()
	t.Cleanup(func() { stuckNear.Close(); stuckFar.Close(); liveNear.Close(); liveFar.Close() })
	stuckDone := make(chan error, 1)
	go func() { stuckDone <- c.Carry(context.Background(), 1, stuckNear) }()
	go c.Carry(context.Background(), 2, liveNear)
	go packets.WriteFrame(stuckFar, v4(user, cont, 8)) // the stuck stream spoke once
	packets.WriteFrame(liveFar, v4(user2, cont, 8))
	waitFor(t, "both users remembered", func() bool { c.mu.Lock(); defer c.mu.Unlock(); return len(c.via) == 2 })
	start := time.Now()
	for i := 0; i < 5; i++ {
		c.Deliver(appA, v4(cont, user, 8))
	}
	if d := time.Since(start); d > 100*time.Millisecond {
		t.Fatalf("Deliver held the datagram path for %v", d)
	}
	back := v4(cont, user2, 8)
	c.Deliver(appA, back)
	liveFar.SetReadDeadline(time.Now().Add(3 * time.Second))
	if got, err := packets.ReadFrame(liveFar, make([]byte, 100)); err != nil || len(got) != len(back) {
		t.Fatalf("the other stream: %d %v", len(got), err)
	}
	select {
	case <-stuckDone:
	case <-time.After(3 * time.Second):
		t.Fatal("a write that timed out did not end its stream")
	}
	waitFor(t, "the ended stream is forgotten", func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		for _, st := range c.via {
			if st != nil && len(c.streams) != 1 {
				return false
			}
		}
		return len(c.streams) == 1 && len(c.via) == 1
	})
}

// A full queue drops the packet and never blocks.
func TestAFullQueueDropsWithoutBlocking(t *testing.T) {
	st := newStream(nil, 1)
	for i := 0; i < queueDepth; i++ {
		if !st.enqueue([]byte{1}) {
			t.Fatalf("queue refused packet %d before it was full", i)
		}
	}
	if st.enqueue([]byte{1}) {
		t.Fatal("a full queue took another packet")
	}
}

// The source is judged before it is remembered: a made-up address fills
// nothing and goes nowhere.
func TestAMadeUpSourceIsDroppedAndNotRemembered(t *testing.T) {
	r := start(t, true)
	fake := netip.MustParseAddr("10.9.0.99")
	packets.WriteFrame(r.far, v4(fake, cont, 8))
	packets.WriteFrame(r.far, v4(fake, inet, 8))
	packets.WriteFrame(r.far, v4(user, cont, 8)) // a real one after it: proves the loop went on
	waitFor(t, "the real packet reached the anchor", func() bool { return r.f.count() == 1 })
	if r.e.count() != 0 {
		t.Fatal("a made-up source reached the egress")
	}
	r.c.mu.Lock()
	defer r.c.mu.Unlock()
	if len(r.c.via) != 1 {
		t.Fatalf("remembered %d addresses, want only the real user", len(r.c.via))
	}
}

// One slow stream and one live stream with interleaved packets: the queue
// reason is logged once for the slow seat, and the live seat never flips it.
func TestSlowAndLiveStreamsLogTheQueueReasonOnce(t *testing.T) {
	log := logtest.Start(t)
	old := writeWait
	writeWait = time.Minute
	defer func() { writeWait = old }()
	c := &Carrier{Seats: seats{1: appA, 2: appA}, Paths: &paths{nets: map[netip.Addr]bool{cont: true}}, Fwd: &fwd{}}
	stuckNear, stuckFar := net.Pipe() // nobody reads stuckFar
	liveNear, liveFar := net.Pipe()
	t.Cleanup(func() { stuckNear.Close(); stuckFar.Close(); liveNear.Close(); liveFar.Close() })
	go c.Carry(context.Background(), 1, stuckNear)
	go c.Carry(context.Background(), 2, liveNear)
	go packets.WriteFrame(stuckFar, v4(user, cont, 8))
	packets.WriteFrame(liveFar, v4(user2, cont, 8))
	waitFor(t, "both users remembered", func() bool { c.mu.Lock(); defer c.mu.Unlock(); return len(c.via) == 2 })
	go func() { // the live sfvd reads everything
		buf := make([]byte, 100)
		for {
			if _, err := packets.ReadFrame(liveFar, buf); err != nil {
				return
			}
		}
	}()
	for i := 0; i < 3*queueDepth; i++ {
		c.Deliver(appA, v4(cont, user, 8))
		c.Deliver(appA, v4(cont, user2, 8))
	}
	if n := log.Count("vpnd/packets/queue/1:"); n != 1 {
		t.Fatalf("the slow seat logged %d times, want once:\n%s", n, log.Text())
	}
}
