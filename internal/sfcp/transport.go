// SPDX-License-Identifier: Apache-2.0

package sfcp

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/nodeid"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/sfcp/forward"
	quic "github.com/quic-go/quic-go"
	"io"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type Peer struct {
	ID, Endpoint string
	Policy
}
type Lookup func(Identity) (Peer, bool)
type PurposeLookup func(Identity, Purpose) (Peer, bool)
type Handler func(context.Context, *Session, *quic.Stream, Frame) error
type Transport struct {
	publicNode    string
	publicSlots   chan struct{}
	self          *identity.Identity
	cluster       [32]byte
	lookup        Lookup
	purposeLookup PurposeLookup
	ctx           context.Context
	cancel        context.CancelFunc
	mu            sync.Mutex
	listener      *quic.Listener
	underlay      *quic.Transport
	socket        *net.UDPConn
	closeErr      error
	// peers holds sessions, dials, liveness and link records per peer.
	peers map[Identity]*peerState
	// own is the feature set this node announces: buildinfo.Own, except in
	// tests.
	own buildinfo.Features
	// features caches the cluster feature intersection (features.go).
	features featureCache
	// version is the build version this node announces (handshake tag 128):
	// buildinfo.Version(), except in tests. versionLogged keeps the
	// once-per-peer log lines (version.go); guarded by mu.
	version       string
	versionLogged map[Identity]string
	// compatLogged keeps the peer's last logged app/compat version, once per
	// peer and version (checkPeerCompat); guarded by mu.
	compatLogged map[Identity]uint16
	// engine is the local engine socket (engine.go).
	engine engineState
	// inboundOnly keeps this node from dialing other nodes over QUIC; it
	// only uses sessions they open (node.yaml dial: false).
	inboundOnly bool
	// starting holds server failures while the node is starting (startup.go).
	starting           startupRefusals
	connections        map[*quic.Conn]struct{}
	handlers           map[Purpose]Handler
	managementHandlers map[Purpose]ManagementHandler
	localListeners     []unixListener
	localConnections   map[*localConnection]struct{}
	localSessions      map[Identity]*Session
	localClosed        bool
	localCloseOnce     sync.Once
	localCloseErr      error
	packetHandler      func(*Session, Frame) error
	closed             bool
	wg                 sync.WaitGroup
	workers            chan struct{}
	limits             map[Purpose]chan struct{}
	streams            streamLimits
	closeDone          chan struct{}
	next               atomic.Uint64
	packetsDelivered   atomic.Uint64
	peerLost           []*peerLostFn // every OnPeerLost, in order
	peerShutdown       []func(Peer)  // every OnPeerShutdown, in order
	peerFound          []func(Peer)  // every OnPeerConnected, in order
	memberStarted      []func(Peer)  // every OnMemberSession, in order
	// forwarding is the node's side of IngressConnect.
	forwarding ingressForwarding
	// contacts holds, per member ID, when any packet from it last arrived.
	contacts          sync.Map // string -> *peerContact
	packetsDropped    atomic.Uint64
	packetDropReasons [6]atomic.Uint64
	// transit is the transit side (transit.go), started on first use.
	transit    transitState
	ingressVPN ingressVPNState
	// reach is the live table of who reaches whom (reach.go).
	reach reachState
}
type Session struct {
	transport       *Transport
	conn            *quic.Conn
	peer            Peer
	named           atomic.Pointer[Peer] // peer as the view later named it (Peer)
	gate            *Gate
	path            *connectionPath
	peerChallenge   [32]byte
	authenticatedAt uint64
	local           *localConnection
	// outbound is true when this node opened the connection.
	outbound bool
	// via names the member whose transit session carries this session's
	// QUIC packets; empty for a direct connection, the only kind before
	// 0.1.1 (devel/design/sfcp-transit.md). Nothing else about a session
	// depends on it: the peer is still authenticated end to end.
	via string
	// transitRefused is set while the last frame of this transit session was
	// refused, so the log key is cleared once when frames pass again.
	transitRefused atomic.Bool
	// transitControl is set once a control frame passed this transit session.
	transitControl atomic.Bool
	// usedAt is when a path choice last used this transit session (unix ns).
	usedAt atomic.Int64
	// viaKey is the relay's key of a transit session (zero for a direct one).
	viaKey Identity
	// memberSeen is set once this session was counted as a member's
	// (memberSession), so later admissions skip the lock.
	memberSeen atomic.Bool
}

func NewTransport(self *identity.Identity, cluster [32]byte, lookup Lookup) (*Transport, error) {
	if self == nil || cluster == [32]byte{} || lookup == nil {
		return nil, ErrAdmission
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Transport{publicSlots: make(chan struct{}, 4), self: self, cluster: cluster, lookup: lookup, ctx: ctx, cancel: cancel, connections: map[*quic.Conn]struct{}{}, handlers: map[Purpose]Handler{}, managementHandlers: map[Purpose]ManagementHandler{}, localConnections: map[*localConnection]struct{}{}, localSessions: map[Identity]*Session{}, own: buildinfo.Own, version: buildinfo.Version(), workers: make(chan struct{}, 64), closeDone: make(chan struct{}), limits: newPurposeLimits()}, nil
}

// NewTransportWithPurposeLookup keeps current identity/control admission
// independent of packet policy derivation. Purpose zero is an explicit full
// Peer query; it is never an admitted wire purpose.
func NewTransportWithPurposeLookup(self *identity.Identity, cluster [32]byte, lookup PurposeLookup) (*Transport, error) {
	if lookup == nil {
		return nil, ErrAdmission
	}
	t, err := NewTransport(self, cluster, func(key Identity) (Peer, bool) { return lookup(key, 0) })
	if err == nil {
		t.purposeLookup = lookup
	}
	return t, err
}

func (t *Transport) lookupFor(key Identity, purpose Purpose) (Peer, bool) {
	if t.purposeLookup != nil {
		return t.purposeLookup(key, purpose)
	}
	return t.lookup(key)
}
func (t *Transport) NextRequest() uint64 {
	n := t.next.Add(1)
	if n == 0 {
		panic("SFCP request ordinal exhausted")
	}
	return n
}
func (t *Transport) LocalKey() Identity             { return Identity(t.self.Public) }
func (t *Transport) Peer(key Identity) (Peer, bool) { return t.lookup(key) }
func (t *Transport) On(p Purpose, h Handler) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || h == nil || p == Handshake || isDatagram(p) || t.handlers[p] != nil {
		return ErrAdmission
	}
	t.handlers[p] = h
	return nil
}
func (t *Transport) Listen(address string) error {
	local, err := resolveUDP(t.ctx, address)
	if err != nil {
		return err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.underlay != nil {
		return errors.New("transport already started/closed")
	}
	socket, err := net.ListenUDP("udp", local)
	if err != nil {
		return err
	}
	underlay := t.newUnderlay(socket)
	ln, err := underlay.Listen(t.serverTLS(), quicConfig())
	if err != nil {
		_ = underlay.Close()
		_ = socket.Close()
		return err
	}
	t.socket = socket
	t.underlay = underlay
	t.listener = ln
	t.wg.Add(1)
	go func() {
		defer t.wg.Done()
		t.acceptLoop(ln, nil)
	}()
	return nil
}

// acceptLoop serves the connections ln accepts. viaOf names the relay of a
// connection that came through one ("" or nil for a direct connection).
func (t *Transport) acceptLoop(ln *quic.Listener, viaOf func(*quic.Conn) string) {
	for {
		conn, err := ln.Accept(t.ctx)
		if err != nil {
			t.serverFailure("quic", "accept", Identity{}, Frame{}, err)
			return
		}
		t.mu.Lock()
		if t.closed {
			t.mu.Unlock()
			_ = conn.CloseWithError(0, "stopped")
			return
		}
		if len(t.connections) >= 128 {
			t.mu.Unlock()
			t.serverFailure("quic", "connection-capacity", Identity{}, Frame{}, ErrBudget)
			_ = conn.CloseWithError(2, "connection capacity")
			continue
		}

		t.connections[conn] = struct{}{}
		t.wg.Add(1)
		t.mu.Unlock()
		go func() {
			defer t.wg.Done()
			if conn.ConnectionState().TLS.NegotiatedProtocol == discoveryALPN {
				t.serveQUICDiscovery(conn)
				return
			}
			session, err := t.authenticate(t.ctx, conn, false)
			if err != nil {
				t.serverFailure("quic", "authenticate", Identity{}, Frame{}, err)
				_ = conn.CloseWithError(1, "authentication rejected")
				t.forget(conn)
				return
			}
			if viaOf != nil {
				session.via = viaOf(conn)
				session.viaKey = t.viaKeyOf(conn)
				if session.via == "" {
					// A connection that arrived through the inner
					// transport without a known relay is not served.
					_ = conn.CloseWithError(1, "no relay")
					t.forget(conn)
					return
				}
			}
			t.adoptSession(session)
			t.serve(session)
		}()
	}
}

// Liveness is one mechanism (Jay 2026-11-28 10:42–10:45 KST): any packet
// received from a peer, of any kind, counts as contact (LastReceived), and
// only when nothing at all has arrived for keepAlivePeriod does the
// connection send a QUIC PING. Traffic that is already flowing therefore
// carries no extra heartbeat. A connection with nothing received for
// idleTimeout is closed and OnPeerLost fires. Raft sends no periodic
// heartbeat of its own; it reads LastReceived (cluster.newEngine).
const (
	keepAlivePeriod = 10 * time.Second
	idleTimeout     = 30 * time.Second
	shutdownMessage = "shutdown"
	// streamWindow is what a stream may have sent and not yet been read while
	// its reader is not keeping up; one that is read as fast as it arrives
	// grows to maxStreamWindow. The connection window holds streamWindow for
	// every stream at once, from the start (a window that is already full
	// does not grow), so streams nobody reads never stop the others.
	streamWindow    = 256 << 10
	maxStreamWindow = 2 << 20
	// minConnectionWindow keeps a session's throughput when the streams
	// alone would give less.
	minConnectionWindow = 32 << 20
)

// topicStreams is the room kept for topic subscriptions, which take no
// stream permits.
const topicStreams = 128

// incomingStreams is how many streams a peer may have open on one channel:
// what every purpose lets one peer hold, the topic room and the handshake.
// A peer at the limit of its streams waits to open the next one, so the room
// must cover all of them together.
func incomingStreams() int64 {
	n := int64(topicStreams + 1)
	for _, s := range purposes {
		if s.shape == ShapeDatagram || s.unlimited {
			continue
		}
		share := s.perPeer
		if share == 0 {
			share = s.limit
		}
		n += int64(share)
	}
	return n
}

// quicConfig is a channel, dialed or accepted.
func quicConfig() *quic.Config {
	streams := incomingStreams()
	window := max(uint64(streams)*streamWindow, minConnectionWindow)
	return &quic.Config{HandshakeIdleTimeout: 5 * time.Second, MaxIdleTimeout: idleTimeout, KeepAlivePeriod: keepAlivePeriod, MaxIncomingStreams: streams, MaxIncomingUniStreams: -1, InitialStreamReceiveWindow: streamWindow, MaxStreamReceiveWindow: maxStreamWindow, InitialConnectionReceiveWindow: window, MaxConnectionReceiveWindow: window, EnableDatagrams: true, Tracer: pathTrace}
}

// SetMemoryBound bounds what the unread data of all backend connections may
// take to an eighth of the daemons' memory bound. Call it before serving.
func (t *Transport) SetMemoryBound(bytes uint64) {
	t.forwarding.budget.Store(forward.NewBudget(int64(max(bytes/8, minForwardMemory))))
}

func (t *Transport) Addr() net.Addr {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.listener == nil {
		return nil
	}
	return t.listener.Addr()
}
func (t *Transport) forget(c *quic.Conn) { t.mu.Lock(); defer t.mu.Unlock(); delete(t.connections, c) }
func (t *Transport) Dial(ctx context.Context, peer Peer) (s *Session, err error) {
	if debugOn() {
		started := time.Now()
		defer func() { debugDial(peer, time.Since(started), err) }()
	}
	return t.dial(ctx, peer)
}

func (t *Transport) dial(ctx context.Context, peer Peer) (*Session, error) {
	// When a relay is known for the peer, the direct attempt gets half of
	// what the caller allows, so a path that is cut cannot use up the time
	// the relay needs.
	direct := ctx
	if dl, ok := ctx.Deadline(); ok && t.transitPolicy() != nil && len(t.relayCandidates(peer.Key)) > 0 {
		var cancel context.CancelFunc
		direct, cancel = context.WithTimeout(ctx, time.Until(dl)/2)
		defer cancel()
	}
	s, err := t.dialPath(direct, peer, nil)
	if err == nil {
		t.directRestored(peer, s)
		return s, nil
	}
	return t.dialFallback(ctx, peer, err)
}

// dialPath dials peer directly, or through the relay via when it is not nil
// (transit.go).
func (t *Transport) dialPath(ctx context.Context, peer Peer, via *Peer) (*Session, error) {
	current, ok := t.lookupFor(peer.Key, Handshake)
	if !ok || current.ID != peer.ID || via == nil && current.Endpoint != "" && current.Endpoint != peer.Endpoint {
		return nil, ErrAdmission
	}
	if via == nil {
		if local, err := managementEndpoint(peer.Endpoint); err != nil {
			return nil, err
		} else if local != "" {
			return t.dialUnix(ctx, peer, local)
		}
	}
	for {
		t.mu.Lock()
		if t.closed {
			t.mu.Unlock()
			return nil, net.ErrClosed
		}
		// A live transit session is the channel but not an answer to a dial
		// that asks for the direct path (the retry while on transit).
		if via != nil {
			t.mu.Unlock()
			if s := t.viaSession(peer.Key, via.Key); s != nil {
				s.usedAt.Store(time.Now().UnixNano())
				return s, nil
			}
			t.mu.Lock()
		} else if s := t.channelOf(peer.Key); s.live() && (s.via == "" || ctx.Value(directOnlyKey{}) == nil) {
			t.mu.Unlock()
			return s, nil
		}
		if t.inboundOnly && via == nil {
			t.mu.Unlock()
			return nil, fmt.Errorf("%w: %s has not connected to this inbound-only node", ErrNotConnected, peer.ID)
		}
		// One dial in progress per direct path and per relay: a dial through
		// a relay never waits behind a hanging direct dial or another relay's.
		pending := t.ensurePeer(peer.Key).dial
		if via != nil {
			pending = t.ensurePeer(peer.Key).viaDial[via.Key]
		}
		if wait := pending; wait != nil {
			t.mu.Unlock()
			select {
			case <-wait:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		wait := make(chan struct{})
		directOnly := via == nil && ctx.Value(directOnlyKey{}) != nil
		path := newConnectionPath()
		if via != nil {
			path = newFixedPath()
		}
		ctx, cancel := context.WithCancel(context.WithValue(ctx, pathContextKey{}, path))
		// handshake bounds only reaching the peer. An inbound session from
		// the peer aborts it: a node behind NAT connects out and this node
		// never needs its endpoint. Authentication of a connection that
		// already exists is never aborted, so two nodes dialing each other
		// at once cannot both drop their connections.
		handshake, abort := context.WithCancel(ctx)
		record := t.ensurePeer(peer.Key)
		if via != nil {
			if record.viaDial == nil {
				record.viaDial = map[Identity]chan struct{}{}
			}
			record.viaDial[via.Key] = wait
		} else {
			record.dial, record.abort, record.directOnly = wait, abort, directOnly
		}
		t.wg.Add(1)
		t.mu.Unlock()
		var dialErr error
		func() {
			defer t.wg.Done()
			defer func() {
				t.mu.Lock()
				if via != nil {
					delete(record.viaDial, via.Key)
				} else {
					record.dial, record.abort = nil, nil
				}
				t.forgetPeer(peer.Key)
				close(wait)
				t.mu.Unlock()
			}()
			defer cancel()
			defer abort()
			stop := context.AfterFunc(t.ctx, cancel)
			defer stop()
			var c *quic.Conn
			var s *Session
			var err error
			var otherKey atomic.Bool
			defer func() { dialErr = err }()
			verify := t.self.TLS(false, func(key [32]byte) bool {
				if Identity(key) != peer.Key {
					otherKey.Store(true)
					return false
				}
				_, approved := t.lookupFor(Identity(key), Handshake)
				return approved
			})
			if via != nil {
				if err = t.startTransit(); err != nil {
					return
				}
				t.transit.mu.Lock()
				inner := t.transit.transport
				t.transit.mu.Unlock()
				c, err = inner.Dial(handshake, transitAddr{peer.Key, via.Key}, verify, t.transitQUICConfig())
			} else {
				address, resolveErr := resolveUDP(handshake, peer.Endpoint)
				err = resolveErr
				if err != nil {
					return
				}
				t.mu.Lock()
				if t.closed {
					err = net.ErrClosed
				} else if t.underlay == nil {
					t.socket, err = net.ListenUDP("udp", nil)
					if err == nil {
						t.underlay = t.newUnderlay(t.socket)
					}
				}
				underlay := t.underlay
				t.mu.Unlock()
				if err != nil {
					return
				}
				if err = path.bindRoute(address); err != nil {
					return
				}
				c, err = underlay.Dial(handshake, address, verify, quicConfig())
			}
			if err != nil && otherKey.Load() {
				err = fmt.Errorf("%w: %v", ErrPeerKeyChanged, err)
			}
			if err == nil {
				t.mu.Lock()
				if t.closed {
					err = net.ErrClosed
				} else {
					t.connections[c] = struct{}{}
				}
				t.mu.Unlock()
			}
			if err == nil {
				s, err = t.authenticate(ctx, c, true)
			}
			if err == nil && s.peer.Key != peer.Key {
				err = ErrAdmission
			}
			if err != nil {
				if c != nil {
					_ = c.CloseWithError(1, "dial/authentication failed")
					t.forget(c)
				}
				return
			}
			s.outbound = true
			if via != nil {
				s.via = via.ID
				s.viaKey = via.Key
			}
			t.mu.Lock()
			if !t.closed {
				t.wg.Add(1)
				t.mu.Unlock()
				t.adoptSession(s)
				go func() { defer t.wg.Done(); t.serve(s) }()
				return
			}
			t.mu.Unlock()
		}()
		var s *Session
		if via != nil {
			s = t.viaSession(peer.Key, via.Key)
		} else {
			t.mu.Lock()
			s = t.channelOf(peer.Key)
			t.mu.Unlock()
		}
		// The adopted channel can be the peer's inbound session rather than
		// the one just dialed; the dial may also have been aborted for it.
		if s.live() && (s.via == "" || !directOnly) {
			return s, nil
		}
		if dialErr == nil {
			dialErr = net.ErrClosed
		}
		return nil, &PeerUnreachableError{Peer: peer.ID, Err: dialErr}
	}
}
func (t *Transport) authenticate(parent context.Context, c *quic.Conn, client bool) (*Session, error) {
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	key, err := identity.PeerKey(c.ConnectionState().TLS)
	if err != nil {
		return nil, err
	}
	peer, ok := t.lookupFor(Identity(key), Handshake)
	if !ok || peer.Key != Identity(key) {
		return nil, ErrAdmission
	}
	var stream *quic.Stream
	if client {
		stream, err = c.OpenStreamSync(ctx)
	} else {
		stream, err = c.AcceptStream(ctx)
	}
	if err != nil {
		return nil, err
	}
	defer stream.CancelRead(0)
	defer stream.Close()
	_ = stream.SetDeadline(time.Now().Add(5 * time.Second))
	gate, peerChallenge, err := t.authenticateStream(stream, Identity(key), peer, client)
	if err != nil {
		return nil, err
	}
	path, _ := c.Context().Value(pathContextKey{}).(*connectionPath)
	if path == nil {
		return nil, errors.New("SFCP missing native connection path")
	}
	session := &Session{transport: t, conn: c, peer: peer, gate: gate, path: path, peerChallenge: peerChallenge, authenticatedAt: uint64(time.Now().UnixMilli())}
	if peer.ID != "" {
		contact := t.contactOf(peer.ID)
		contact.touch()
		path.contact.Store(contact)
	}
	t.observeMemberSession(session, peer)
	return session, nil
}
func (t *Transport) serve(s *Session) {
	defer t.forget(s.conn)
	defer t.releaseSession(s)
	defer s.transitGateEnded()
	t.sessionStarted(s)
	t.wg.Add(1)
	go func() { defer t.wg.Done(); t.receivePackets(s) }()
	for {
		stream, err := s.conn.AcceptStream(t.ctx)
		if err != nil {
			t.serverFailure("quic", "accept-stream", s.peer.Key, Frame{}, err)
			t.sessionEnded(s, err)
			return
		}
		select {
		case t.workers <- struct{}{}:
		default:
			t.serverFailure("quic", "parse-capacity", s.peer.Key, Frame{}, ErrBudget)
			stream.CancelRead(2)
			stream.CancelWrite(2)
			continue
		}
		t.wg.Add(1)
		go func() {
			defer t.wg.Done()
			parsing := true
			defer func() {
				if parsing {
					<-t.workers
				}
			}()
			defer stream.CancelRead(0)
			defer stream.Close()
			ctx, cancel := context.WithTimeout(t.ctx, streamRequestTimeout)
			defer cancel()
			if err := stream.SetDeadline(time.Now().Add(streamRequestTimeout)); err != nil {
				t.serverFailure("quic", "deadline", s.peer.Key, Frame{}, err)
			}
			first, err := ReadFrame(stream, MaxBody)
			if err != nil {
				t.serverFailure("quic", "receive", s.peer.Key, Frame{}, err)
				stream.CancelWrite(3)
				return
			}
			<-t.workers
			parsing = false
			if t.limits[first.Purpose] == nil && !purposes[first.Purpose].unlimited {
				t.serverFailure("quic", "dispatch", s.peer.Key, first, ErrAdmission)
				stream.CancelWrite(2)
				return
			}
			release, ok := t.acquire(s.peer.Key, first.Purpose)
			if !ok {
				release, ok = t.acquireWithin(ctx, s.peer.Key, first.Purpose)
			}
			if !ok {
				t.serverFailure("quic", "capacity", s.peer.Key, first, ErrBudget)
				stream.CancelWrite(2)
				return
			}
			defer release()

			if err = s.Admit(first, first.Purpose, false); err != nil {
				t.serverFailure("quic", "admit", s.peer.Key, first, err)
				stream.CancelWrite(4)
				return
			}
			t.mu.Lock()
			handler := t.handlers[first.Purpose]
			t.mu.Unlock()
			handlerContext := ctx
			if longLivedPurpose(first.Purpose) {
				// Parsing remains bounded by 30s. The dedicated transfer handler
				// validates/binds the ORIGINAL plan deadline and idle I/O budget.
				handlerContext = t.ctx
			}
			if handler == nil {
				t.serverFailure("quic", "dispatch", s.peer.Key, first, ErrAdmission)
				stream.CancelWrite(5)
				return
			}
			started := time.Now()
			err = handler(handlerContext, s, stream, first)
			debugServed("quic", s.peer.Key, first, time.Since(started), err)
			if err != nil {
				t.serverFailure("quic", "handler", s.peer.Key, first, err)
				stream.CancelWrite(5)
			}
		}()
	}
}

// streamRequestTimeout bounds reading and answering one request stream. A
// handler whose stream goes on after its answer clears the deadline itself.
var streamRequestTimeout = 30 * time.Second

// adoptSession makes an authenticated QUIC session, inbound or outbound, a
// channel Dial reuses for its peer. SFCP is a mesh: whichever node connects
// first carries traffic both ways, so a public node never dials a node behind
// NAT. When two live sessions to the same peer exist (both nodes dialed at
// once, or one reconnected before the old connection timed out), both nodes
// pick the same one by preferSession; the other is kept, not closed, because
// the peer may still have streams on it, and takes over if the chosen one
// ends. An inbound session also aborts this node's dial to the peer that is
// still waiting for its handshake.
func (t *Transport) adoptSession(s *Session) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || !s.live() {
		return
	}
	p := t.ensurePeer(s.peer.Key)
	if p.sessions == nil {
		p.sessions = map[*Session]struct{}{}
	}
	p.sessions[s] = struct{}{}
	s.usedAt.Store(time.Now().UnixNano())
	if !s.carriesControl() {
		// A session through a relay that carries user packets alone is never
		// the channel: control would be refused on it.
		return
	}
	if current := p.channel; !current.live() || preferSession(s, current, t.LocalKey()) {
		p.channel = s
	}
	t.askOlder(p, s)
	// A dial that wants the direct path goes on beside a session through a
	// relay.
	if p.abort != nil && !s.outbound && (s.via == "" || !p.directOnly) {
		p.abort()
	}
}

// staleAnswerLimit is how long an older session has to answer before it is
// taken as lost.
const staleAnswerLimit = 2 * time.Second

// askOlder asks the member's older sessions for any answer once s is
// authenticated: a peer whose process restarted connects again while its old
// connection still looks alive, and keeps winning preferSession until it times
// out. A session that does not answer is closed, so the next one takes over.
// One question runs per peer at a time. Caller holds t.mu.
func (t *Transport) askOlder(p *peerState, s *Session) {
	if p.asking || !s.peer.Member && !s.peer.Replicate {
		return
	}
	var older []*Session
	for other := range p.sessions {
		if other != s && other.live() && other.conn != s.conn && other.authenticatedAt <= s.authenticatedAt {
			older = append(older, other)
		}
	}
	if len(older) == 0 {
		return
	}
	p.asking = true
	t.wg.Add(1)
	go func() {
		defer t.wg.Done()
		for _, old := range older {
			if old.live() && !old.answers(staleAnswerLimit) && t.ctx.Err() == nil {
				logsub.Infof(logsub.SFCP, "SFCP peer %s connected again and its older connection does not answer: closing it", nodeid.Label(old.peer.ID))
				_ = old.conn.CloseWithError(1, "no answer on an older connection")
			}
		}
		t.mu.Lock()
		p.asking = false
		t.mu.Unlock()
	}()
}

// answers reports whether the peer still answers on the session: it closes one
// empty stream and waits up to limit for the peer to answer it. A session with
// no stream left to open is not judged and counts as answering; if it is dead,
// its idle timeout ends it.
func (s *Session) answers(limit time.Duration) bool {
	stream, err := s.conn.OpenStream()
	var full *quic.StreamLimitReachedError
	if errors.As(err, &full) {
		return true
	}
	if err != nil {
		return false
	}
	defer stream.CancelRead(0)
	_ = stream.SetDeadline(time.Now().Add(limit))
	_ = stream.Close()
	_, err = stream.Read(make([]byte, 1))
	var reset *quic.StreamError
	return err == nil || errors.Is(err, io.EOF) || errors.As(err, &reset) && reset.Remote
}

// releaseSession forgets an ended session and hands its peer's channel to the
// preferred remaining live session, if any.
func (t *Transport) releaseSession(s *Session) {
	t.mu.Lock()
	defer t.mu.Unlock()
	key := s.peer.Key
	p := t.peerOf(key)
	if p == nil {
		return
	}
	defer t.forgetPeer(key)
	delete(p.sessions, s)
	if p.channel != s {
		return
	}
	p.channel = nil
	for other := range p.sessions {
		if other.live() && other.carriesControl() && (p.channel == nil || preferSession(other, p.channel, t.LocalKey())) {
			p.channel = other
		}
	}
}

// preferSession reports whether a should carry a peer's traffic instead of b,
// both live sessions to the same peer. Both nodes decide alike: a session
// opened by the node with the smaller key wins; between two opened by the
// same node, the newer wins, since that node only dials again after giving
// up on the older one.
func preferSession(a, b *Session, local Identity) bool {
	// A direct session always wins over a transit one: transit only fills
	// the gap while no direct path exists.
	if (a.via == "") != (b.via == "") {
		return a.via == ""
	}
	ai, bi := a.initiator(local), b.initiator(local)
	if ai != bi {
		return bytes.Compare(ai[:], bi[:]) < 0
	}
	return a.authenticatedAt > b.authenticatedAt
}

func (s *Session) initiator(local Identity) Identity {
	if s.outbound {
		return local
	}
	return s.peer.Key
}

func (s *Session) live() bool {
	return s != nil && s.conn != nil && s.conn.Context().Err() == nil
}

// OnPeerLost adds f to run when the last connection to a peer ends
// for a reason other than a deliberate close (see peerWentAway): idle
// timeout, stateless reset, a transport error on either side or the peer's
// shutdown. A connection this node closed itself (shutdown, path retirement,
// failed dial) does not count. f runs on
// its own goroutine.
func (t *Transport) OnPeerLost(f func(Peer)) (release func()) {
	entry := &peerLostFn{f: f}
	t.mu.Lock()
	t.peerLost = append(t.peerLost, entry)
	t.mu.Unlock()
	return func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		t.peerLost = slices.DeleteFunc(slices.Clone(t.peerLost), func(e *peerLostFn) bool { return e == entry })
	}
}

// peerLostFn is one registered OnPeerLost callback; the pointer is what its
// release removes.
type peerLostFn struct{ f func(Peer) }

// OnPeerShutdown adds f to run when the last connection to a peer ends because
// the peer said it is shutting down (a restart or a stop on purpose), as
// opposed to a connection that was cut or timed out. It runs on its own
// goroutine, for every peer that was a cluster member or replica, and also
// when OnPeerLost does.
func (t *Transport) OnPeerShutdown(f func(Peer)) {
	t.mu.Lock()
	t.peerShutdown = append(t.peerShutdown, f)
	t.mu.Unlock()
}

// sessionStarted counts a live session. The first one to a peer starts its
// unbroken-link time (ConnectedSince) and, for a cluster member, reports
// OnPeerConnected.
func (t *Transport) sessionStarted(s *Session) {
	t.mu.Lock()
	p := t.ensurePeer(s.peer.Key)
	p.live++
	if p.live == 1 {
		p.since = time.Now()
	}
	connected, member := false, s.peer.Member || s.peer.Replicate
	if member {
		connected = t.countMember(p, s, s.peer)
	}
	var started []func(Peer)
	if member && !t.closed && len(t.memberStarted) != 0 {
		started = t.memberStarted // append-only: safe to read after unlock
		t.wg.Add(1)
	}
	t.mu.Unlock()
	debugSession("started", s, nil)
	if connected {
		t.peerConnected(s.peer)
	}
	if started != nil {
		go func() {
			defer t.wg.Done()
			for _, f := range started {
				f(s.peer)
			}
		}()
	}
}

// OnMemberSession adds f to run whenever a connection with a cluster member
// starts, also while an earlier one is still counted: a member whose process
// restarted connects again before its old connection has timed out. f runs
// on its own goroutine and must be cheap, since one member can connect often.
func (t *Transport) OnMemberSession(f func(Peer)) {
	t.mu.Lock()
	t.memberStarted = append(t.memberStarted, f)
	t.mu.Unlock()
}

// memberSession counts s as a cluster member's session once a purpose
// admission says peer is one, although its handshake did not: a restarted
// node accepts connections before it has read its membership
// (devel/design/upgrades.md 3-4). Its announced features and
// OnPeerConnected then follow as for a member's handshake.
func (t *Transport) memberSession(s *Session, peer Peer) {
	t.mu.Lock()
	p := t.peerOf(s.peer.Key)
	connected := false
	if p != nil && p.live > 0 && s.live() && !t.closed {
		connected = t.countMember(p, s, peer)
	}
	t.mu.Unlock()
	if connected {
		t.peerConnected(peer)
	}
}

// countMember records a member session's features and reports whether this
// is the peer's first member session since it had none. Caller holds t.mu.
func (t *Transport) countMember(p *peerState, s *Session, peer Peer) bool {
	if !s.memberSeen.Swap(true) {
		if p.memberLive++; p.memberLive == 1 {
			p.memberSince = time.Now()
		}
	}
	t.features.saw(s.peer.Key, s.PeerFeatures())
	if p.member {
		return false
	}
	p.member, p.memberPeer = true, peer
	return !t.closed && len(t.peerFound) != 0
}

// peerConnected runs every OnPeerConnected f for peer on one goroutine.
func (t *Transport) peerConnected(peer Peer) {
	t.mu.Lock()
	found := t.peerFound // append-only: safe to read after unlock
	t.wg.Add(1)
	t.mu.Unlock()
	go func() {
		defer t.wg.Done()
		for _, f := range found {
			f(peer)
		}
	}()
}

// OnPeerConnected adds f to run when a cluster member that had no
// connection to this node gets one (inbound or outbound), for example after
// it restarted. Every registered f runs, in order, on one goroutine per
// connection; an earlier registration is never replaced (Raft contact, the
// observation and alarm caches and wake hub all listen).
func (t *Transport) OnPeerConnected(f func(Peer)) {
	t.mu.Lock()
	t.peerFound = append(t.peerFound, f)
	t.mu.Unlock()
}

// peerContact is the last time any packet from one peer arrived.
type peerContact struct{ at atomic.Int64 }

func (c *peerContact) touch() { c.at.Store(time.Now().UnixNano()) }

func (t *Transport) contactOf(id string) *peerContact {
	if c, ok := t.contacts.Load(id); ok {
		return c.(*peerContact)
	}
	c, _ := t.contacts.LoadOrStore(id, &peerContact{})
	return c.(*peerContact)
}

// LastReceived is when any packet (data, ACK or PING alike) last arrived
// from the member id over an authenticated connection; zero if never. It is
// the one liveness signal: Raft uses it instead of its own heartbeats.
func (t *Transport) LastReceived(id string) time.Time {
	c, ok := t.contacts.Load(id)
	if !ok {
		return time.Time{}
	}
	n := c.(*peerContact).at.Load()
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(0, n)
}

// ConnectedSince reports since when this node has had at least one
// authenticated connection to key without a gap, and whether it has one now.
// Callers use it to trust that a peer that would report a change has stayed
// reachable since some earlier time.
func (t *Transport) ConnectedSince(key Identity) (time.Time, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	p := t.peerOf(key)
	if p == nil || p.live <= 0 {
		return time.Time{}, false
	}
	return p.since, true
}

// MemberConnectedSince is ConnectedSince for cluster members' sessions only:
// a node that holds a join or client session but is no member (an evicted
// node, a CLI) does not count as connected.
func (t *Transport) MemberConnectedSince(key Identity) (time.Time, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	p := t.peerOf(key)
	if p == nil || p.live <= 0 || p.memberLive <= 0 {
		return time.Time{}, false
	}
	return p.memberSince, true
}

func (t *Transport) sessionEnded(s *Session, cause error) {
	t.mu.Lock()
	// member: the last member session of the peer ended (a join or client
	// session of the same key may still be open); only members matter to Raft.
	member, peer := false, s.peer
	if s.memberSeen.Load() && remoteShutdown(cause) {
		t.noteShutdown(s.peer.Key, uint64(time.Now().UnixMilli()))
	}
	if p := t.peerOf(s.peer.Key); p != nil {
		p.live--
		if s.memberSeen.Load() {
			if p.memberLive--; p.memberLive <= 0 {
				if p.member {
					member, peer = true, p.memberPeer
				}
				p.memberLive, p.memberSince, p.member, p.memberPeer = 0, time.Time{}, false, Peer{}
			}
		}
		if p.live <= 0 {
			p.live, p.since, p.member, p.memberPeer = 0, time.Time{}, false, Peer{}
			t.forgetPeer(s.peer.Key)
		}
	} else {
		member = s.peer.Member || s.peer.Replicate
	}
	f := t.peerLost
	said := t.peerShutdown
	closed := t.closed
	t.mu.Unlock()
	debugSession("ended", s, cause)
	if len(said) != 0 && !closed && member && remoteShutdown(cause) {
		t.wg.Add(1)
		go func() {
			defer t.wg.Done()
			for _, f := range said {
				f(peer)
			}
		}()
	}
	// Only cluster members matter to Raft; CLI and other client sessions end
	// all the time.
	if len(f) != 0 && !closed && member && peerWentAway(cause) {
		logsub.Warnf(logsub.SFCP, "SFCP peer lost: peer=%s cause=%v", nodeid.Label(peer.ID), cause)
		t.wg.Add(1)
		go func() {
			defer t.wg.Done()
			for _, lost := range f {
				lost.f(peer)
			}
		}()
	}
}

// remoteShutdown: the peer closed the connection with its shutdown signal.
func remoteShutdown(err error) bool {
	var app *quic.ApplicationError
	return errors.As(err, &app) && app.Remote && app.ErrorMessage == shutdownMessage
}

// peerWentAway reports whether a connection ended for a reason other than a
// deliberate close: by this node (application close) or by the peer for
// anything but its shutdown (path retirement, rejected dial). Idle timeout,
// stateless reset and transport errors on either side, such as a local
// send failure when this node's own link is cut, all count.
func peerWentAway(err error) bool {
	var app *quic.ApplicationError
	if errors.As(err, &app) {
		return app.Remote && app.ErrorMessage == shutdownMessage
	}
	return err != nil && !errors.Is(err, context.Canceled)
}

// Peer is who this session reaches. A session admitted before the cluster
// view named its key (a restarting server's listener answers before its
// state is open) carries the key's hex as its ID; that ID is looked up
// again here, so the server is known by its node id once the view names it
// and paths, waits and ingress checks keyed by node id find it (lab
// 2026-12-03: vps1 held jay4's TUN path under jay4's key after a rolling
// replacement and app.cmdlet.run stayed 503).
func (s *Session) Peer() Peer {
	if named := s.named.Load(); named != nil {
		return *named
	}
	p := s.peer
	if s.transport != nil && p.ID == hex.EncodeToString(p.Key[:]) {
		if current, ok := s.transport.lookup(p.Key); ok && current.Key == p.Key && current.ID != "" && current.ID != p.ID {
			p.ID = current.ID
			if p.Endpoint == "" {
				p.Endpoint = current.Endpoint
			}
			s.named.Store(&p)
		}
	}
	return p
}

// Via is the member a transit session goes through, or "" when the
// connection to the peer is direct.
func (s *Session) Via() string { return s.via }

// PeerVersion is the build version the peer announced in this session's
// handshake (tag 128), or "" when its build does not announce one.
func (s *Session) PeerVersion() string {
	if s.gate == nil {
		return ""
	}
	return s.gate.version
}

// PeerFeatures is the feature set the peer announced in this session's
// handshake (live: it changes only by reconnecting with another build).
func (s *Session) PeerFeatures() buildinfo.Features {
	if s.gate == nil {
		return buildinfo.Features{}
	}
	return s.gate.features
}

// Supports reports whether both ends may use this purpose/kind: each has
// the features it needs. Send helpers check it before writing a frame.
func (s *Session) Supports(p Purpose, kind uint8) bool {
	needs := needsOf(p, kind)
	if len(needs) == 0 {
		return true
	}
	return s.gate != nil && s.gate.common.Meets(needs...)
}
func (s *Session) Challenge() [32]byte     { return s.gate.challenge }
func (s *Session) PeerChallenge() [32]byte { return s.peerChallenge }
func (s *Session) RemoteAddr() net.Addr {
	if s.local != nil {
		return s.local.conn.RemoteAddr()
	}
	return s.conn.RemoteAddr()
}

// RetirePath discards native MTU observations by retiring their connection.
// Replication callers retain their own original RPC/result semantics.
func (s *Session) RetirePath() error {
	if s.local != nil {
		return s.local.finish()
	}
	return s.conn.CloseWithError(0, "underlay route changed")
}
func (s *Session) Admit(f Frame, purpose Purpose, datagram bool) error {
	if s.local != nil && (!localPurpose(purpose) || datagram || f.Kind == KindRelay) {
		return refuseAdmission(AdmitLocalOnly)
	}
	if err := s.transitGate(f, purpose); err != nil {
		return err
	}
	var started time.Time
	var lookupTime time.Duration
	admitted := false
	if purpose == Raft {
		started = time.Now()
		defer func() {
			if elapsed := time.Since(started); elapsed >= 100*time.Millisecond {
				logsub.Infof(logsub.SFCP, "raft stream admission slow: peer=%s request=%d elapsed=%s lookup=%s admitted=%t", nodeid.Label(s.peer.ID), f.Request, elapsed, lookupTime, admitted)
			}
		}()
	}
	peer, ok := s.transport.lookupFor(s.peer.Key, purpose)
	if !started.IsZero() {
		lookupTime = time.Since(started)
	}
	if !ok {
		return refuseAdmission(AdmitUnknownPeer)
	}
	err := s.gate.AdmitOn(purpose, f, peer.Policy, false, datagram)
	admitted = err == nil
	if admitted && !datagram && peer.Member && peer.Report {
		// A connection authenticated while joining can become a full member
		// later. Track it only after current purpose admission allows it.
		s.transport.observeMemberSession(s, peer)
	}
	if admitted && s.local == nil && (peer.Member || peer.Replicate) && !s.memberSeen.Load() {
		// The same holds for a connection a restarted node accepted before
		// it loaded its membership: it counts as a member from now on.
		s.transport.memberSession(s, peer)
	}
	return err
}
func (s *Session) Open(ctx context.Context) (*quic.Stream, error) {
	// Every stream is control traffic (user packets are datagrams), so a
	// session through a relay opens one only where the permit carries control.
	// PathControl, which a session needs to live, goes through openUnjudged.
	if err := s.transitGate(Frame{}, Management); err != nil {
		return nil, err
	}
	return s.openUnjudged(ctx)
}

// openUnjudged opens a stream without the transit judgement: the caller has
// judged its first frame itself or it is PathControl.
func (s *Session) openUnjudged(ctx context.Context) (*quic.Stream, error) {
	if s.conn == nil {
		return nil, ErrAdmission
	}
	stream, err := s.conn.OpenStreamSync(ctx)
	if err != nil {
		return nil, err
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(10 * time.Second)
	}
	_ = stream.SetDeadline(deadline)
	return stream, nil
}
func (t *Transport) Close() error {
	t.SetStarting(false) // summarize what a node that never finished starting refused
	t.mu.Lock()
	if t.closed {
		done := t.closeDone
		t.mu.Unlock()
		<-done
		return t.closeErr
	}
	t.closed = true
	t.cancel()
	ln := t.listener
	underlay, socket := t.underlay, t.socket
	connections := make([]*quic.Conn, 0, len(t.connections))
	for c := range t.connections {
		connections = append(connections, c)
	}
	t.mu.Unlock()
	t.forwarding.close()
	if ln != nil {
		_ = ln.Close()
	}
	t.closeErr = errors.Join(t.closeErr, t.closeTransit())
	t.closeErr = errors.Join(t.closeErr, t.CloseUnix())
	t.closeErr = errors.Join(t.closeErr, t.closeEngine())
	for _, c := range connections {
		_ = c.CloseWithError(0, shutdownMessage)
	}
	if underlay != nil {
		t.closeErr = errors.Join(t.closeErr, underlay.Close())
	}
	if socket != nil {
		if err := socket.Close(); t.closeErr == nil {
			t.closeErr = err
		}
	}
	t.wg.Wait()
	close(t.closeDone)
	return t.closeErr
}

func resolveUDP(ctx context.Context, address string) (*net.UDPAddr, error) {
	address = strings.TrimPrefix(address, "sfcp://")
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	p, err := strconv.ParseUint(port, 10, 16)
	if err != nil {
		return nil, err
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		return net.UDPAddrFromAddrPort(netip.AddrPortFrom(ip, uint16(p))), nil
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	if len(ips) == 0 {
		return nil, errors.New("endpoint has no IP address")
	}
	return net.UDPAddrFromAddrPort(netip.AddrPortFrom(ips[0], uint16(p))), nil
}

// ErrNotConnected: an inbound-only node has no session from the peer.
var ErrNotConnected = errors.New("SFCP peer not connected")

// SetInboundOnly stops this node from dialing other nodes over QUIC. It is
// for a node most others cannot be reached from, such as a public ingress
// gateway in front of servers behind NAT: they connect to it, and it uses
// those sessions both ways. Management Unix sockets are unaffected.
func (t *Transport) SetInboundOnly(on bool) {
	t.mu.Lock()
	t.inboundOnly = on
	t.mu.Unlock()
}

// InboundOnly reports whether SetInboundOnly is on.
func (t *Transport) InboundOnly() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.inboundOnly
}

// Connected reports whether this node has a live authenticated QUIC session
// to key, opened by either side.
func (t *Transport) Connected(key Identity) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.channelOf(key).live()
}

// DialWait dials peer again after each failure until it gets a session or ctx
// ends. A dial fails before anything is sent, so trying again never repeats a
// request. It suits a peer that may connect to this node first, such as an
// existing member reaching a joining node that cannot reach it: the peer's
// inbound session ends the wait at once (see adoptSession).
func (t *Transport) DialWait(ctx context.Context, peer Peer) (*Session, error) {
	for {
		s, err := t.Dial(ctx, peer)
		if err == nil || ctx.Err() != nil {
			return s, err
		}
		select {
		case <-ctx.Done():
			return nil, err
		case <-t.ctx.Done():
			return nil, err
		case <-time.After(time.Second):
		}
	}
}

// PeerUnreachableError: no session to Peer (a server name) could be opened.
// Work that needs that server waits for it; it is not this server's fault.
type PeerUnreachableError struct {
	Peer string
	Err  error
}

func (e *PeerUnreachableError) Error() string {
	return fmt.Sprintf("SFCP authentication/dial failed for %s: %v", e.Peer, e.Err)
}
func (e *PeerUnreachableError) Unwrap() error { return e.Err }
