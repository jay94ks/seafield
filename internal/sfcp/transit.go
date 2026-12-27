// SPDX-License-Identifier: Apache-2.0

package sfcp

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"github.com/jay94ks/seafield/internal/cluster/nodeid"
	"net"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"

	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/observability"
)

// Transit sessions (devel/design/sfcp-transit.md, relay-0.2.md): two members
// that cannot reach each other open an ordinary SFCP session through a third
// member. The QUIC packets of that session travel as Transit DATAGRAMs on the
// two direct sessions the relay has; the relay never sees inside them (the
// ends authenticate each other with the usual Handshake, so every check that
// reads a session's peer is unchanged) and it relays one step only.
//
// A Transit datagram is "MDG1" | schema u16 = 1 | purpose u8 = 25 | kind u8 |
// node key 32 | QUIC packet. Kind 1 goes to the relay and names the node it
// should reach; the relay sends kind 2 to that node with the sender's key,
// taken from the session the datagram arrived on, never from the datagram.

// Transit datagram kinds.
const (
	// TransitToRelay: sent to the relay; the key is the node to reach.
	TransitToRelay uint8 = 1
	// TransitFromRelay: sent by the relay; the key is the node it came from.
	TransitFromRelay uint8 = 2
)

const (
	transitHeadSize = 8 + 32
	// TransitMinOuterFrame is the smallest outer DATAGRAM frame that can
	// carry a transit session: the inner QUIC's first packet is 1200 bytes
	// at least (RFC 9000 14.1) and the Transit head comes before it.
	TransitMinOuterFrame = transitHeadSize + 1200
	// transitQueue is how many inbound packets wait for the inner QUIC.
	transitQueue = 256
	// transitBurst is what the relay's bucket holds when it has been idle: one
	// largest datagram. The rate itself comes from the relay's permit; there
	// is no default.
	transitBurst = 66 << 10
)

// TransitReason says why a transit session cannot be used now. The text is
// fixed: it is shown in node status and written to the log.
type TransitReason string

const (
	// TransitUsable: nothing stands in the way.
	TransitUsable TransitReason = ""
	// TransitDisabled: this node has no transit policy (it neither opens nor
	// relays transit sessions).
	TransitDisabled TransitReason = "transit is not enabled on this node"
	// TransitNoRelay: the relay has no live direct session with this node.
	TransitNoRelay TransitReason = "no live direct session with the relay"
	// TransitRelayIsTransit: the relay itself is only reached through a
	// relay, and a transit session takes one step only.
	TransitRelayIsTransit TransitReason = "the relay is reached through another relay"
	// TransitRelayUnsupported: the relay did not announce transit.
	TransitRelayUnsupported TransitReason = "the relay does not announce transit"
	// TransitPathProbing: the outer path MTU is still being discovered, so
	// the outer DATAGRAM limit is not yet known to fit the inner QUIC.
	TransitPathProbing TransitReason = "the outer path MTU is still being found"
	// TransitPathMTU: the outer DATAGRAM limit is under 1244 bytes: the inner
	// QUIC's first packet (1200 bytes) cannot be carried.
	TransitPathMTU TransitReason = "the outer DATAGRAM limit is under 1244 bytes: the inner QUIC cannot start"
	// TransitSessionsFull: this node keeps as many transit sessions as it may.
	TransitSessionsFull TransitReason = "the node keeps its maximum of transit sessions"
	// TransitNoRoute: no relay is known for the node.
	TransitNoRoute TransitReason = "no relay is known for the node"
	// TransitRelayDenied: the relay's policy refuses the pair.
	TransitRelayDenied TransitReason = "the relay's policy does not allow this pair"
	// TransitRateLimited: the sender asked the relay for more than its rate.
	TransitRateLimited TransitReason = "the sender exceeds the relay's rate"
	// TransitClassDenied: the relay's permit does not carry control traffic
	// (T1) between these members.
	TransitClassDenied TransitReason = "the relay's permit does not carry this purpose between the members"
	// TransitNetworkDenied: the relay's permit does not carry this network's
	// user packets (T2).
	TransitNetworkDenied TransitReason = "the relay's permit does not carry this network"
	// TransitNetworkUnknown: a packet frame of a transit session names a
	// network that is not a committed network.
	TransitNetworkUnknown TransitReason = "the packet names no committed network"
	// TransitNestedRelay: a transit datagram came through a transit session.
	TransitNestedRelay TransitReason = "a transit datagram came through a transit session"
)

// TransitPolicy decides what this node relays and accepts. The default has
// none: transit is off until the node sets one (SetTransitPolicy).
type TransitPolicy interface {
	// Relay reports whether this node, as relay, may forward datagrams from
	// member from to member to.
	Relay(from, to Identity) bool
	// Accept reports whether this node may take datagrams of origin through
	// the relay via.
	Accept(origin, via Identity) bool
	// Carry is the end's judgement of one frame of its transit session with
	// peer through relay, asked for every frame it sends or receives on that
	// session. The relay sees only ciphertext and so cannot judge it; the ends
	// can. A permit that is gone or no longer names the pair, the purpose or
	// the network answers false at the next frame.
	Carry(relay, peer Identity, f TransitFrame) TransitReason
	// Limits are what this node's permit allows it to carry as a relay, read
	// again on every datagram so a change reaches the sessions already open.
	Limits() TransitLimits
}

// TransitFrame names what one frame of a transit session carries.
type TransitFrame struct {
	Purpose Purpose
	// Network is the network tag of a Packet frame (user traffic, T2). Other
	// purposes are control traffic (T1) and have none.
	Network *[16]byte
}

// TransitLimits is the part of a relay's permit the transport enforces.
type TransitLimits struct {
	// Rate is the bytes per second all the sessions of the permit together may
	// have forwarded. 0 carries nothing.
	Rate uint32
	// Flows lowers the flow table below MaxTransitFlows; 0 is no lowering.
	Flows int
}

func (l TransitLimits) flowLimit() int {
	if l.Flows > 0 && l.Flows < MaxTransitFlows {
		return l.Flows
	}
	return MaxTransitFlows
}

// TransitError is the refusal to open a transit session, with the reason.
type TransitError struct{ Reason TransitReason }

func (e *TransitError) Error() string { return "sfcp transit unavailable: " + string(e.Reason) }

var errTransitHead = errors.New("sfcp: not a transit datagram")

func encodeTransit(kind uint8, key Identity, quicPacket []byte) []byte {
	b := make([]byte, 0, transitHeadSize+len(quicPacket))
	b = append(b, "MDG1"...)
	b = binary.LittleEndian.AppendUint16(b, 1)
	b = append(b, byte(Transit), kind)
	b = append(b, key[:]...)
	return append(b, quicPacket...)
}

// decodeTransit parses a Transit datagram; the payload aliases b.
func decodeTransit(b []byte) (kind uint8, key Identity, payload []byte, err error) {
	if len(b) < transitHeadSize || !bytes.Equal(b[:4], []byte("MDG1")) || binary.LittleEndian.Uint16(b[4:6]) != 1 || Purpose(b[6]) != Transit || b[7] != TransitToRelay && b[7] != TransitFromRelay {
		return 0, Identity{}, nil, errTransitHead
	}
	copy(key[:], b[8:40])
	return b[7], key, b[40:], nil
}

// transitAddr is the address of a node as the inner QUIC sees it: the node
// and the relay its packets go through, so the same node reached through two
// relays is two addresses, and an answer leaves through the relay the packet
// arrived through.
type transitAddr struct{ Node, Via Identity }

func (a transitAddr) Network() string { return "sfcp-transit" }
func (a transitAddr) String() string {
	return "transit:" + hex.EncodeToString(a.Node[:]) + "@" + hex.EncodeToString(a.Via[:])
}

type transitPacket struct {
	from transitAddr
	data []byte
}

// transitConn is the net.PacketConn under the inner QUIC transport: what it
// writes leaves as Transit datagrams through a relay, what comes in is
// delivered by the relays' sessions. It never reports a write error: a packet
// that cannot be sent is dropped, like any lost QUIC packet, because the QUIC
// send queue ends the connection on an error that is not a size error.
type transitConn struct {
	t    *Transport
	self Identity
	in   chan transitPacket
	done chan struct{}
	once sync.Once

	mu   sync.Mutex
	rdl  time.Time
	wake chan struct{}
}

func newTransitConn(t *Transport) *transitConn {
	return &transitConn{t: t, self: t.LocalKey(), in: make(chan transitPacket, transitQueue), done: make(chan struct{}), wake: make(chan struct{}, 1)}
}

func (c *transitConn) note(node, via Identity, why TransitReason) {
	c.t.noteTransitVia(node, via, why)
}
func (c *transitConn) clearNote(node, via Identity) { c.t.clearTransitVia(node, via) }

func (c *transitConn) deliver(from, via Identity, payload []byte) bool {
	select {
	case <-c.done:
		return false
	default:
	}
	p := transitPacket{from: transitAddr{from, via}, data: bytes.Clone(payload)}
	select {
	case c.in <- p:
		return true
	default:
		return false
	}
}

func (c *transitConn) ReadFrom(p []byte) (int, net.Addr, error) {
	for {
		select {
		case <-c.done:
			return 0, nil, net.ErrClosed
		default:
		}
		c.mu.Lock()
		dl := c.rdl
		c.mu.Unlock()
		var timeout <-chan time.Time
		if !dl.IsZero() {
			d := time.Until(dl)
			if d <= 0 {
				return 0, nil, &net.OpError{Op: "read", Net: "sfcp-transit", Err: errDeadline{}}
			}
			timer := time.NewTimer(d)
			defer timer.Stop()
			timeout = timer.C
		}
		select {
		case pk := <-c.in:
			n := copy(p, pk.data)
			return n, pk.from, nil
		case <-c.done:
			return 0, nil, net.ErrClosed
		case <-timeout:
			return 0, nil, &net.OpError{Op: "read", Net: "sfcp-transit", Err: errDeadline{}}
		case <-c.wake:
		}
	}
}

type errDeadline struct{}

func (errDeadline) Error() string   { return "i/o timeout" }
func (errDeadline) Timeout() bool   { return true }
func (errDeadline) Temporary() bool { return true }

func (c *transitConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	a, ok := addr.(transitAddr)
	if !ok {
		return len(p), nil
	}
	via := a.Via
	if via == (Identity{}) {
		c.note(a.Node, a.Via, TransitNoRoute)
		return len(p), nil
	}
	if why := c.t.transitSend(via, a.Node, p); why != TransitUsable {
		c.note(a.Node, a.Via, why)
		return len(p), nil
	}
	c.clearNote(a.Node, a.Via)
	return len(p), nil
}

func (c *transitConn) Close() error {
	c.once.Do(func() { close(c.done) })
	return nil
}
func (c *transitConn) LocalAddr() net.Addr { return transitAddr{Node: c.self} }
func (c *transitConn) SetDeadline(t time.Time) error {
	return c.SetReadDeadline(t)
}
func (c *transitConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	c.rdl = t
	c.mu.Unlock()
	select {
	case c.wake <- struct{}{}:
	default:
	}
	return nil
}
func (c *transitConn) SetWriteDeadline(time.Time) error { return nil }

// SetReadBuffer and SetWriteBuffer keep the QUIC transport from warning about
// socket buffers: there is no socket.
func (c *transitConn) SetReadBuffer(int) error  { return nil }
func (c *transitConn) SetWriteBuffer(int) error { return nil }

// transitState is the transport's transit side, started on first use.
type transitState struct {
	policy    atomic.Pointer[TransitPolicy]
	mu        sync.Mutex
	conn      *transitConn
	transport *quic.Transport
	listener  *quic.Listener
	// bucket is the relay's cap under its permit.
	bucket transitBucket
	// relayed and dropped count the datagrams this node relayed and refused.
	relayed, dropped atomic.Uint64
	// relayedBytes counts the bytes this relay forwarded; loads is what other
	// relays reported (transit_load.go).
	relayedBytes atomic.Uint64
	loads        sync.Map // Identity -> relayLoad
	loadRunning  atomic.Bool
	dropReasons  sync.Map // TransitReason -> *atomic.Uint64
	// reasons is why transit to a node does not work now (Identity ->
	// TransitReason), bounded by the members.
	reasons sync.Map
	// flows is the relay's table of the pairs it forwards for.
	flows flowTable
}

// SetTransitPolicy turns transit on: this node may open transit sessions and
// accept them, and relay for the pairs the policy allows. A nil policy turns
// it off again for new datagrams.
func (t *Transport) SetTransitPolicy(p TransitPolicy) {
	if p == nil {
		t.transit.policy.Store(nil)
		t.recheckTransit()
		return
	}
	t.transit.policy.Store(&p)
	t.trimFlows(p.Limits().flowLimit())
	t.recheckTransit()
	t.startReach()
	t.startTransitLoad()
	t.wakeReach()
}

// TransitSummary is the node's transit state in one fixed line for its
// status: off with the reason while no policy source has set one.
func (t *Transport) TransitSummary() string {
	if t.transitPolicy() == nil {
		return observability.TransitOff
	}
	return observability.TransitOn
}

func (t *Transport) transitPolicy() TransitPolicy {
	if p := t.transit.policy.Load(); p != nil {
		return *p
	}
	return nil
}

// transitKey names a reason: the node it concerns and the relay (zero when it
// concerns no particular relay), so two relays to one node keep their own.
type transitKey struct{ node, via Identity }

// noteTransit records why transit to node does not work, and logs it once per
// change of reason (never per packet). The reason shows in the node's link
// observation (Link.Transit).
func (t *Transport) noteTransit(node Identity, why TransitReason) {
	t.noteTransitVia(node, Identity{}, why)
}

// noteTransitVia is noteTransit for the path through the relay via.
func (t *Transport) noteTransitVia(node, via Identity, why TransitReason) {
	t.transit.reasons.Store(transitKey{node, via}, why)
	logsub.Changed(logsub.SFCP, "transit/"+hex.EncodeToString(node[:6])+"/"+hex.EncodeToString(via[:6]), "sfcp transit: no transit session to %x through %x: %s", node[:4], via[:4], why)
}

// clearTransit forgets the reason of node: transit works again.
func (t *Transport) clearTransit(node Identity) { t.clearTransitVia(node, Identity{}) }

// clearTransitVia forgets the reason of the path through via.
func (t *Transport) clearTransitVia(node, via Identity) {
	if _, had := t.transit.reasons.LoadAndDelete(transitKey{node, via}); had {
		logsub.ClearChanged(logsub.SFCP, "transit/"+hex.EncodeToString(node[:6])+"/"+hex.EncodeToString(via[:6]))
	}
}

// TransitReasonOf is the last reason transit to node did not work, "" when it
// works or was never tried. With several relays it is the reason of the one
// with the smallest key (no particular relay first), so the answer is stable.
func (t *Transport) TransitReasonOf(node Identity) TransitReason {
	best, why := Identity{}, TransitUsable
	found := false
	t.transit.reasons.Range(func(k, v any) bool {
		key := k.(transitKey)
		if key.node == node && (!found || bytes.Compare(key.via[:], best[:]) < 0) {
			best, why, found = key.via, v.(TransitReason), true
		}
		return true
	})
	return why
}

// TransitReasonVia is the reason the path to node through via does not work.
func (t *Transport) TransitReasonVia(node, via Identity) TransitReason {
	if v, ok := t.transit.reasons.Load(transitKey{node, via}); ok {
		return v.(TransitReason)
	}
	return TransitUsable
}

// TransitCounts is how many datagrams this node relayed and refused.
func (t *Transport) TransitCounts() (relayed, dropped uint64) {
	return t.transit.relayed.Load(), t.transit.dropped.Load()
}

func (t *Transport) transitDrop(why TransitReason) {
	t.transit.dropped.Add(1)
	v, _ := t.transit.dropReasons.LoadOrStore(why, new(atomic.Uint64))
	v.(*atomic.Uint64).Add(1)
}

// TransitDropCount is how many datagrams were dropped for why.
func (t *Transport) TransitDropCount(why TransitReason) uint64 {
	if v, ok := t.transit.dropReasons.Load(why); ok {
		return v.(*atomic.Uint64).Load()
	}
	return 0
}

// directSession is the live direct (not transit) session with key.
func (t *Transport) directSession(key Identity) *Session {
	t.mu.Lock()
	defer t.mu.Unlock()
	p := t.peers[key]
	if p == nil {
		return nil
	}
	if p.channel.live() && p.channel.via == "" {
		return p.channel
	}
	for s := range p.sessions {
		if s.live() && s.via == "" {
			return s
		}
	}
	return nil
}

// TransitStatus says whether this node can open a transit session to a peer
// through the relay via now, and if not why. It reads only local state.
func (t *Transport) TransitStatus(via Identity) TransitReason {
	if t.transitPolicy() == nil {
		return TransitDisabled
	}
	s := t.directSession(via)
	if s == nil {
		t.mu.Lock()
		p := t.peers[via]
		through := p != nil && p.channel.live()
		t.mu.Unlock()
		if through {
			return TransitRelayIsTransit
		}
		return TransitNoRelay
	}
	if !s.Supports(Transit, TransitToRelay) {
		return TransitRelayUnsupported
	}
	b, err := s.PacketBudget()
	if err != nil {
		return TransitNoRelay
	}
	return transitBudgetReason(b)
}

// transitBudgetReason is whether an outer path with budget b can carry the
// inner QUIC's first packet.
func transitBudgetReason(b PacketBudget) TransitReason {
	if b.FrameBytes >= TransitMinOuterFrame {
		return TransitUsable
	}
	if !b.Done {
		return TransitPathProbing
	}
	return TransitPathMTU
}

// transitSend sends one inner QUIC packet to node through the relay via. It
// returns the reason when the packet was dropped.
func (t *Transport) transitSend(via, node Identity, quicPacket []byte) TransitReason {
	if why := t.TransitStatus(via); why != TransitUsable {
		t.transitDrop(why)
		return why
	}
	s := t.directSession(via)
	if s == nil {
		t.transitDrop(TransitNoRelay)
		return TransitNoRelay
	}
	b, err := s.PacketBudget()
	if err != nil {
		t.transitDrop(TransitNoRelay)
		return TransitNoRelay
	}
	if transitHeadSize+len(quicPacket) > b.FrameBytes {
		t.transitDrop(TransitPathMTU)
		return TransitPathMTU
	}
	if err = s.conn.SendDatagram(encodeTransit(TransitToRelay, node, quicPacket)); err != nil {
		t.transitDrop(TransitNoRelay)
		return TransitNoRelay
	}
	return TransitUsable
}

// transitDatagram handles a Transit datagram that arrived on s.
func (t *Transport) transitDatagram(s *Session, b []byte) {
	policy := t.transitPolicy()
	if policy == nil {
		t.transitDrop(TransitDisabled)
		return
	}
	if s.via != "" {
		// A transit session never carries another: one step only.
		t.transitDrop(TransitNestedRelay)
		return
	}
	kind, key, payload, err := decodeTransit(b)
	if err != nil || s.Admit(Frame{Purpose: Transit, Kind: kind}, Transit, true) != nil {
		t.transitDrop(TransitDisabled)
		return
	}
	switch kind {
	case TransitToRelay:
		t.relay(s, key, b, policy)
	case TransitFromRelay:
		if key == t.LocalKey() || !policy.Accept(key, s.peer.Key) {
			t.transitDrop(TransitRelayDenied)
			return
		}
		conn := t.transitConnLocked()
		if conn == nil {
			return
		}
		conn.deliver(key, s.peer.Key, payload)
	}
}

// relay forwards the datagram b, which s sent to node to, as a kind 2
// datagram that names s's peer.
func (t *Transport) relay(s *Session, to Identity, b []byte, policy TransitPolicy) {
	from := s.peer.Key
	if to == from || to == t.LocalKey() || !policy.Relay(from, to) {
		t.transitDrop(TransitRelayDenied)
		return
	}
	limits := policy.Limits()
	if !t.allowTransit(len(b), limits.Rate) {
		t.transitDrop(TransitRateLimited)
		return
	}
	dst := t.directSession(to)
	if dst == nil || !dst.Supports(Transit, TransitFromRelay) {
		t.transitDrop(TransitNoRelay)
		return
	}
	budget, err := dst.PacketBudget()
	if err != nil || len(b) > budget.FrameBytes {
		t.transitDrop(TransitPathMTU)
		return
	}
	if why := t.admitFlow(from, to, limits.flowLimit()); why != TransitUsable {
		t.transitDrop(why)
		return
	}
	// The origin is the authenticated peer of the session the datagram came
	// on, whatever the sender wrote.
	out := bytes.Clone(b)
	out[7] = TransitFromRelay
	copy(out[8:40], from[:])
	if dst.conn.SendDatagram(out) != nil {
		t.transitDrop(TransitNoRelay)
		return
	}
	t.transit.relayed.Add(1)
	t.transit.relayedBytes.Add(uint64(len(b)))
}

// transitBucket limits the bytes per second a relay forwards under its
// permit, all senders together: one permit has one cap, however many members
// use it.
type transitBucket struct {
	mu     sync.Mutex
	tokens float64
	at     time.Time
}

// allowTransit takes n bytes from the permit's bucket. The rate is the
// permit's now, so a lowered cap applies from the next datagram.
func (t *Transport) allowTransit(n int, rate uint32) bool {
	b := &t.transit.bucket
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	if b.at.IsZero() {
		b.tokens = transitBurst
	} else {
		b.tokens = min(transitBurst, b.tokens+now.Sub(b.at).Seconds()*float64(rate))
	}
	b.at = now
	if rate == 0 || b.tokens < float64(n) {
		return false
	}
	b.tokens -= float64(n)
	return true
}

// transitConnLocked is the inner transport's connection, started on first
// use; nil when this transport is closed or the start failed.
func (t *Transport) transitConnLocked() *transitConn {
	if err := t.startTransit(); err != nil {
		return nil
	}
	t.transit.mu.Lock()
	defer t.transit.mu.Unlock()
	return t.transit.conn
}

func (t *Transport) transitQUICConfig() *quic.Config {
	c := quicConfig()
	// The inner packets ride in DATAGRAMs of the outer connection, so the
	// inner path MTU is fixed at the smallest QUIC allows: probing would only
	// send packets the outer limit drops.
	c.InitialPacketSize = 1200
	c.DisablePathMTUDiscovery = true
	return c
}

// startTransit starts the inner QUIC transport and its listener once.
func (t *Transport) startTransit() error {
	t.transit.mu.Lock()
	defer t.transit.mu.Unlock()
	if t.transit.transport != nil {
		return nil
	}
	t.mu.Lock()
	closed := t.closed
	t.mu.Unlock()
	if closed {
		return net.ErrClosed
	}
	conn := newTransitConn(t)
	tr := &quic.Transport{Conn: conn, ConnContext: transitAccept}
	ln, err := tr.Listen(t.serverTLS(), t.transitQUICConfig())
	if err != nil {
		_ = tr.Close()
		return err
	}
	t.transit.conn, t.transit.transport, t.transit.listener = conn, tr, ln
	t.wg.Add(1)
	go func() {
		defer t.wg.Done()
		t.acceptLoop(ln, func(c *quic.Conn) string {
			a, ok := c.RemoteAddr().(transitAddr)
			if !ok {
				return ""
			}
			via := a.Via
			if p, ok := t.lookup(via); ok {
				return p.ID
			}
			return hex.EncodeToString(via[:])
		})
	}()
	return nil
}

// viaKeyOf is the relay key an inner connection arrived through (zero when
// it is not one).
func (t *Transport) viaKeyOf(c *quic.Conn) Identity {
	a, ok := c.RemoteAddr().(transitAddr)
	if !ok {
		return Identity{}
	}
	return a.Via
}

// transitClosed is the reason a transit session was closed after the
// permits changed.
const transitClosed = "transit permit withdrawn"

// recheckTransit closes the transit sessions the policy does not allow any
// more (a withdrawn permit, or no policy at all), with one log line each,
// and wakes the reach loop. A node's own sessions are judged by Accept: the
// origin is the peer and the relay is the session's relay.
func (t *Transport) recheckTransit() {
	policy := t.transitPolicy()
	var drop []*Session
	t.mu.Lock()
	for _, p := range t.peers {
		for s := range p.sessions {
			if s.via != "" && s.local == nil && s.live() && (policy == nil || !policy.Accept(s.peer.Key, s.viaKey)) {
				drop = append(drop, s)
			}
		}
	}
	t.mu.Unlock()
	// A stream opened while the permit carried control keeps writing after
	// control is withdrawn: close the session so it reopens under the new
	// permit. A session that never carried control stays.
	var withdrawn []*Session
	if policy != nil {
		t.mu.Lock()
		for _, p := range t.peers {
			for s := range p.sessions {
				if s.via != "" && s.local == nil && s.live() && s.transitControl.Load() && policy.Carry(s.viaKey, s.peer.Key, TransitFrame{Purpose: Management}) != TransitUsable && !slices.Contains(drop, s) {
					withdrawn = append(withdrawn, s)
				}
			}
		}
		t.mu.Unlock()
	}
	drop = append(drop, withdrawn...)
	t.repickChannels()
	for _, s := range drop {
		logsub.Warnf(logsub.SFCP, "sfcp transit session of %x through %x closed: %s", s.peer.Key[:4], s.viaKey[:4], transitClosed)
		_ = s.conn.CloseWithError(0, transitClosed)
		t.noteTransitVia(s.peer.Key, s.viaKey, TransitRelayDenied)
	}
}

// transitAccept gives an inner connection its path record: no kernel route,
// the outer session's path is what carries it.
func transitAccept(ctx context.Context, info *quic.ClientInfo) (context.Context, error) {
	return context.WithValue(ctx, pathContextKey{}, newFixedPath()), nil
}

// closeTransit closes the inner transport (transport Close).
func (t *Transport) closeTransit() error {
	t.transit.mu.Lock()
	ln, tr, conn := t.transit.listener, t.transit.transport, t.transit.conn
	t.transit.mu.Unlock()
	var err error
	if ln != nil {
		_ = ln.Close()
	}
	if tr != nil {
		err = tr.Close()
	}
	if conn != nil {
		_ = conn.Close()
	}
	return err
}

// DialVia opens an SFCP session to peer through the relay via. It returns the
// existing live session to the peer if there is one. The session is the same
// kind of Session as a direct one: its peer is authenticated end to end, and
// Via names the relay.
func (t *Transport) DialVia(ctx context.Context, peer, via Peer) (*Session, error) {
	if why := t.TransitStatus(via.Key); why != TransitUsable {
		t.noteTransitVia(peer.Key, via.Key, why)
		return nil, &TransitError{Reason: why}
	}
	current, ok := t.lookupFor(peer.Key, Handshake)
	if !ok || current.ID != peer.ID || peer.Key == via.Key {
		return nil, ErrAdmission
	}
	if policy := t.transitPolicy(); policy == nil || !policy.Accept(peer.Key, via.Key) {
		t.noteTransitVia(peer.Key, via.Key, TransitRelayDenied)
		return nil, &TransitError{Reason: TransitRelayDenied}
	}
	// The cap is for sessions path choices open; the control default is exempt.
	if t.viaSession(peer.Key, via.Key) == nil && ctx.Value(controlDialKey{}) == nil && t.transitSessionCount() >= transitSessionCap {
		t.noteTransitVia(peer.Key, via.Key, TransitSessionsFull)
		return nil, &TransitError{Reason: TransitSessionsFull}
	}
	s, err := t.dialPath(ctx, peer, &via)
	if err == nil {
		t.clearTransitVia(peer.Key, via.Key)
	}
	return s, err
}

// Transit sessions are kept per (peer, relay): a flow may move between relays,
// and networks with other settings use other relays to the same peer. A
// session is opened only for a relay a path choice picks, and closed once no
// choice has used it for transitIdleClose (longer than the path damping).
var (
	transitSessionCap = 64
	transitIdleClose  = 60 * time.Second
)

// viaSession is the live session to peer through the relay via, nil if none;
// of two live ones (both ends dialed at once) the preferred, so both ends use
// the same.
func (t *Transport) viaSession(peer, via Identity) *Session {
	t.mu.Lock()
	defer t.mu.Unlock()
	p := t.peers[peer]
	if p == nil {
		return nil
	}
	var best *Session
	for s := range p.sessions {
		if s.via == "" || s.viaKey != via || !s.live() {
			continue
		}
		if best == nil || preferSession(s, best, t.LocalKey()) {
			best = s
		}
	}
	return best
}

// controlDialKey marks a dial for the peer's control channel (the fallback of
// a failed direct dial): the session cap does not refuse it.
type controlDialKey struct{}

// transitSessionCount is how many live transit sessions this node keeps.
func (t *Transport) transitSessionCount() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := 0
	for _, p := range t.peers {
		for s := range p.sessions {
			if s.via != "" && s.local == nil && s.live() {
				n++
			}
		}
	}
	return n
}

// closeIdleTransit closes the transit sessions no path choice used for
// transitIdleClose and that are not their peer's control channel. The close
// is deliberate, so it is no lost peer.
func (t *Transport) closeIdleTransit() {
	now := time.Now().UnixNano()
	var drop []*Session
	t.mu.Lock()
	for _, p := range t.peers {
		for s := range p.sessions {
			if s.via != "" && s.local == nil && s != p.channel && s.live() && now-s.usedAt.Load() > int64(transitIdleClose) {
				drop = append(drop, s)
			}
		}
	}
	t.mu.Unlock()
	for _, s := range drop {
		logsub.Infof(logsub.SFCP, "sfcp transit session of %x through %x closed: no path used it", s.peer.Key[:4], s.viaKey[:4])
		_ = s.conn.CloseWithError(0, "transit session idle")
	}
}

// carriesControl says whether the permit of this session's relay carries
// control traffic: only such a session may be a peer's channel (Raft and
// control never move to a relay that carries user packets alone).
func (s *Session) carriesControl() bool {
	if s.via == "" || s.local != nil {
		return true
	}
	p := s.transport.transitPolicy()
	return p != nil && p.Carry(s.viaKey, s.peer.Key, TransitFrame{Purpose: Management}) == TransitUsable
}

// transitFrameDenied is the end's judgement of one frame of a transit session
// (s.via != ""): a session through a relay carries a purpose only as far as
// the relay's permit says, so a permit for user packets alone does not carry
// control traffic and the reverse. Handshake and PathControl are what the
// session needs to open and stay alive: they carry no cluster data.
func (s *Session) transitFrameDenied(f Frame, purpose Purpose) TransitReason {
	switch purpose {
	case Handshake, PathControl:
		return TransitUsable
	}
	t := s.transport
	p := t.transitPolicy()
	if p == nil {
		return TransitDisabled
	}
	tf := TransitFrame{Purpose: purpose}
	if purpose == Packet {
		if len(f.Fields) < 2 || len(f.Fields[1].Value) != 16 {
			return TransitNetworkUnknown
		}
		tag := [16]byte(f.Fields[1].Value)
		tf.Network = &tag
	}
	return p.Carry(s.viaKey, s.peer.Key, tf)
}

func (s *Session) transitLogKey() string { return "transit/frame/" + nodeid.Label(s.peer.ID) }

// transitGate judges one frame of a transit session, sent or received, and
// refuses it with AdmitTransit. It says why once per change and forgets that
// once frames pass again. A session with no relay is never judged.
func (s *Session) transitGate(f Frame, purpose Purpose) error {
	if s.via == "" {
		return nil
	}
	if why := s.transitFrameDenied(f, purpose); why != TransitUsable {
		s.transport.transitDrop(why)
		s.transitRefused.Store(true)
		logsub.Changed(logsub.SFCP, s.transitLogKey(), "transit session with %s refuses a frame: %s", nodeid.Label(s.peer.ID), string(why))
		return refuseAdmission(AdmitTransit)
	}
	// A frame in either direction counts as use: an end that only receives
	// must not close the session the other end sends on.
	// PathControl and Handshake are what a session needs to live: a path that
	// is sampled regularly must still go idle when no user traffic uses it.
	if purpose != Handshake && purpose != PathControl {
		s.usedAt.Store(time.Now().UnixNano())
	}
	if purpose != Packet && purpose != Handshake && purpose != PathControl {
		s.transitControl.Store(true)
	}
	if s.transitRefused.CompareAndSwap(true, false) {
		logsub.ClearChanged(logsub.SFCP, s.transitLogKey())
	}
	return nil
}

// transitGateEnded forgets the refusal log of a session that ended.
func (s *Session) transitGateEnded() {
	if s.via != "" && s.transitRefused.Swap(false) {
		logsub.ClearChanged(logsub.SFCP, s.transitLogKey())
	}
}

// transitSendGate judges a frame before any byte of it leaves. A refusal is a
// definite "not sent".
func (s *Session) transitSendGate(purpose Purpose, f Frame) error { return s.transitGate(f, purpose) }

// repickChannels gives each peer the preferred live session whose relay
// carries control as its channel: a permit that gained control makes a session
// that was only for user packets eligible, and one that lost it stops being the
// channel (it is closed or left as a user-packet session).
func (t *Transport) repickChannels() {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, p := range t.peers {
		var best *Session
		for s := range p.sessions {
			if s.live() && s.carriesControl() && (best == nil || preferSession(s, best, t.LocalKey())) {
				best = s
			}
		}
		if best != nil || p.channel != nil && !p.channel.carriesControl() {
			p.channel = best
		}
	}
}
