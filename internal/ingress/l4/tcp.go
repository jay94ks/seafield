// SPDX-License-Identifier: Apache-2.0

// Package l4 is the gateway's tcp service engine (next-version/ingress-l4.md):
// it listens on a seat's port, checks the client against the seat's sources
// and limits, dials one of the seat's live backends and copies the bytes both
// ways. It knows no tree, Raft or grant: the node gives it the seats to serve
// (Manager.Apply) and a Dialer, and applies a revoked port permit by leaving
// the seat out of the next Apply.
//
// There is no queue (Jay): a connection over a limit, from a client that is
// not allowed, or with no backend to reach is closed at once. Counters and
// the connection table are memory only and bounded by the limits; nothing
// here writes to Raft.
package l4

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jay94ks/seafield/internal/logsub"
)

// Defaults of a TCP service's limits (ingress-l4.md 3) and timings.
const (
	DefaultConnections = 1024
	DefaultPerClient   = 64
	DefaultDialTimeout = 5 * time.Second
	DefaultIdle        = time.Hour
	// MaxSources is the most client ranges one service lists.
	MaxSources = 64
	// BufferBytes is the copy buffer of one direction of one connection.
	BufferBytes = 32 << 10
	// maxAttempts is the most backends one connection tries.
	maxAttempts = 3
)

// Backend is one live backend of a service: the node's own opaque name for
// it. The Dialer knows how to reach it (a grant stream or an address).
type Backend struct {
	// Ref is the caller's own handle (the dialer reads it back); the engine
	// never looks at it.
	Ref     any
	ID      string
	Address string
}

// Dialer opens one connection to a backend.
type Dialer interface {
	Dial(ctx context.Context, b Backend) (net.Conn, error)
}

// TCP is one tcp service of the node: the seat tcp://NODE:PORT as this node
// serves it.
type TCP struct {
	// Key names the service in logs and stats (bounded, no client data).
	Key string
	// Bind is where the listener binds. Its port is the seat's.
	Bind netip.AddrPort
	// Sources are the client ranges allowed; none means open.
	Sources []netip.Prefix
	// Connections and PerClient cap the open connections of the service and
	// of one client address; 0 takes the default.
	Connections, PerClient int
	// DialTimeout bounds one dial; Idle closes a connection that moved no
	// byte for that long. 0 takes the default.
	DialTimeout, Idle time.Duration
	// Backends are the live backends now, in preference order. It is called
	// once per connection, so it should be cheap.
	Backends func() []Backend
	// Handoff makes a service with no listener of its own: the node hands it
	// connections it already accepted (TLS passthrough, after the server name
	// picked the service) through Manager.Handoff. Bind is not used.
	Handoff bool
}

func (t TCP) validate() error {
	switch {
	case t.Key == "" || len(t.Key) > 128:
		return errors.New("the service has no key")
	case !t.Handoff && (!t.Bind.IsValid() || t.Bind.Port() == 0):
		return errors.New("the bind address needs a port")
	case t.Backends == nil:
		return errors.New("the service has no backend source")
	case len(t.Sources) > MaxSources:
		return errors.New("too many sources")
	case t.Connections < 0 || t.PerClient < 0 || t.DialTimeout < 0 || t.Idle < 0:
		return errors.New("a limit is negative")
	}
	for _, s := range t.Sources {
		if !s.IsValid() {
			return errors.New("a source is not a range")
		}
	}
	return nil
}

func (t TCP) conns() int     { return orDefault(t.Connections, DefaultConnections) }
func (t TCP) perClient() int { return orDefault(t.PerClient, DefaultPerClient) }
func orDefault(v, d int) int {
	if v == 0 {
		return d
	}
	return v
}
func (t TCP) dialTimeout() time.Duration {
	if t.DialTimeout == 0 {
		return DefaultDialTimeout
	}
	return t.DialTimeout
}
func (t TCP) idle() time.Duration {
	if t.Idle == 0 {
		return DefaultIdle
	}
	return t.Idle
}

// Stats are a service's counters since it started listening.
type Stats struct {
	Active                                int
	Accepted, RefusedSource, RefusedLimit uint64
	NoBackend, DialFailed                 uint64
	BytesFromClient, BytesToClient        uint64
}

// What an open connection or flow holds, charged to the node budget with its
// one connection: a tcp connection's two copy buffers, a udp flow's backend
// socket and bookkeeping.
const (
	TCPConnBytes = 64 << 10
	UDPFlowBytes = 8 << 10
)

// Charger is the node budget the services share with the node's other roles
// (internal/rolebudget): every open connection or flow takes one connection
// and the given bytes, refused when the role's share is used up, given back
// when it ends.
type Charger interface {
	Use(bytes int64) error
	Release(bytes int64)
}

// Manager runs the node's tcp services.
type Manager struct {
	dialer  Dialer
	charger atomic.Pointer[Charger]
	mu      sync.Mutex
	svcs    map[string]*service
	hands   map[string]*service
	udps    map[string]*udpService
	closed  bool
}

// SetCharger sets (nil clears) the node budget. A connection or flow already
// open keeps the charger it was admitted under.
func (m *Manager) SetCharger(c Charger) {
	if c == nil {
		m.charger.Store(nil)
		return
	}
	m.charger.Store(&c)
}

func (m *Manager) charge(bytes int64) (release func(), err error) {
	p := m.charger.Load()
	if p == nil {
		return func() {}, nil
	}
	c := *p
	if err := c.Use(bytes); err != nil {
		return nil, err
	}
	return func() { c.Release(bytes) }, nil
}

// NewManager makes a Manager that reaches backends through d.
func NewManager(d Dialer) *Manager {
	return &Manager{dialer: d, svcs: map[string]*service{}, hands: map[string]*service{}, udps: map[string]*udpService{}}
}

// Apply makes the running services exactly specs: a new one listens, one
// whose bind did not change takes the new sources, limits and backends for
// its next connections (open ones go on), a changed bind is listened again,
// and one that is gone stops and closes its connections. A spec that cannot
// be served (invalid, duplicate key or bind, bind refused) is skipped and
// reported in the returned error; the rest is applied.
func (m *Manager) Apply(specs []TCP) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errors.New("the l4 manager is closed")
	}
	var errs []error
	want := make(map[string]TCP, len(specs))
	binds := map[netip.AddrPort]string{}
	for _, t := range specs {
		if err := t.validate(); err != nil {
			errs = append(errs, fmt.Errorf("l4 %q: %w", t.Key, err))
			continue
		}
		if _, dup := want[t.Key]; dup {
			errs = append(errs, fmt.Errorf("l4 %q: listed twice", t.Key))
			continue
		}
		if other, dup := binds[t.Bind]; dup {
			errs = append(errs, fmt.Errorf("l4 %q: %s is already served as %q", t.Key, t.Bind, other))
			continue
		}
		want[t.Key], binds[t.Bind] = t, t.Key
	}
	for key, s := range m.svcs {
		if t, ok := want[key]; !ok || t.Bind != s.bind {
			s.stop()
			delete(m.svcs, key)
		}
	}
	for _, key := range slices.Sorted(mapKeys(want)) {
		t := want[key]
		if s, ok := m.svcs[key]; ok {
			s.spec.Store(&t)
			clearLogs(key)
			continue
		}
		s, err := m.start(t)
		if err != nil {
			errs = append(errs, fmt.Errorf("l4 %q: %w", key, err))
			continue
		}
		m.svcs[key] = s
	}
	return errors.Join(errs...)
}

func mapKeys[V any](m map[string]V) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

// Stats is the counters of service key.
func (m *Manager) Stats(key string) (Stats, bool) {
	m.mu.Lock()
	s, ok := m.svcs[key]
	m.mu.Unlock()
	if !ok {
		return Stats{}, false
	}
	return s.stats(), true
}

// Close stops every service and waits for their connections to end.
func (m *Manager) Close() {
	m.mu.Lock()
	m.closed = true
	svcs, udps, hands := m.svcs, m.udps, m.hands
	m.svcs, m.udps, m.hands = map[string]*service{}, map[string]*udpService{}, map[string]*service{}
	m.mu.Unlock()
	for _, s := range svcs {
		s.stop()
	}
	for _, s := range hands {
		s.stop()
	}
	for _, s := range udps {
		s.stopService()
	}
}

// Log reasons: each has its own key, so reasons that alternate (a source
// refusal, then a limit refusal, then a source refusal again) do not make a
// line each time. The set is fixed, so the keys stay bounded.
var logReasons = [...]string{"accept", "source", "limit", "nobackend", "dial", "pps", "read", "budget"}

func logKey(key, reason string) string { return "l4/" + key + "/" + reason }

func clearLogs(key string) {
	for _, r := range logReasons {
		logsub.ClearChanged(logsub.Ingress, logKey(key, r))
	}
}

type service struct {
	m    *Manager
	key  string
	bind netip.AddrPort
	spec atomic.Pointer[TCP]
	ln   net.Listener
	ctx  context.Context
	stop context.CancelFunc
	wg   sync.WaitGroup
	rr   atomic.Uint64

	accepted, refusedSource, refusedLimit, noBackend, dialFailed atomic.Uint64
	fromClient, toClient                                         atomic.Uint64

	mu        sync.Mutex
	active    int
	perClient map[netip.Addr]int
	conns     map[net.Conn]struct{}
}

func (m *Manager) start(t TCP) (*service, error) {
	ln, err := net.Listen("tcp", t.Bind.String())
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &service{m: m, key: t.Key, bind: t.Bind, ln: ln, ctx: ctx, perClient: map[netip.Addr]int{}, conns: map[net.Conn]struct{}{}}
	s.spec.Store(&t)
	s.stop = func() {
		cancel()
		_ = ln.Close()
		s.mu.Lock()
		for c := range s.conns {
			_ = c.Close()
		}
		s.mu.Unlock()
		s.wg.Wait()
		clearLogs(s.key)
	}
	s.wg.Add(1)
	go s.accept()
	return s, nil
}

func (s *service) stats() Stats {
	s.mu.Lock()
	active := s.active
	s.mu.Unlock()
	return Stats{Active: active, Accepted: s.accepted.Load(), RefusedSource: s.refusedSource.Load(), RefusedLimit: s.refusedLimit.Load(), NoBackend: s.noBackend.Load(), DialFailed: s.dialFailed.Load(), BytesFromClient: s.fromClient.Load(), BytesToClient: s.toClient.Load()}
}

func (s *service) accept() {
	defer s.wg.Done()
	backoff := time.Duration(0)
	for {
		c, err := s.ln.Accept()
		if err != nil {
			if s.ctx.Err() != nil {
				return
			}
			// A temporary failure (out of descriptors): wait and go on, and
			// say so once per reason.
			logsub.Changed(logsub.Ingress, logKey(s.key, "accept"), "%s: accept failed: %v", s.key, err)
			backoff = min(max(backoff*2, 50*time.Millisecond), time.Second)
			select {
			case <-time.After(backoff):
				continue
			case <-s.ctx.Done():
				return
			}
		}
		backoff = 0
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.serve(c)
		}()
	}
}

// refuse closes c and says why, once per reason: the text holds no client
// address (it would change on every connection).
func (s *service) refuse(c net.Conn, counter *atomic.Uint64, kind, reason string) {
	counter.Add(1)
	_ = c.Close()
	logsub.Changed(logsub.Ingress, logKey(s.key, kind), "%s: connection refused: %s", s.key, reason)
}

func clientAddr(c net.Conn) (netip.Addr, bool) {
	ap, err := netip.ParseAddrPort(c.RemoteAddr().String())
	if err != nil {
		return netip.Addr{}, false
	}
	return ap.Addr().Unmap(), true
}

func (s *service) serve(c net.Conn) {
	spec := s.spec.Load()
	ip, ok := clientAddr(c)
	if !ok {
		s.refuse(c, &s.refusedSource, "source", "the client address is not an IP address")
		return
	}
	if len(spec.Sources) > 0 && !slices.ContainsFunc(spec.Sources, func(p netip.Prefix) bool { return p.Contains(ip) }) {
		s.refuse(c, &s.refusedSource, "source", "the client is not in the sources")
		return
	}
	s.mu.Lock()
	switch {
	case s.ctx.Err() != nil:
		s.mu.Unlock()
		_ = c.Close()
		return
	case s.active >= spec.conns():
		s.mu.Unlock()
		s.refuse(c, &s.refusedLimit, "limit", "the service is at its connection limit")
		return
	case s.perClient[ip] >= spec.perClient():
		s.mu.Unlock()
		s.refuse(c, &s.refusedLimit, "limit", "the client is at its connection limit")
		return
	}
	release, err := s.m.charge(TCPConnBytes)
	if err != nil {
		s.mu.Unlock()
		s.refuse(c, &s.refusedLimit, "budget", "the node's ingress budget share is used up")
		return
	}
	s.active++
	s.perClient[ip]++
	s.conns[c] = struct{}{}
	s.mu.Unlock()
	s.accepted.Add(1)
	var b net.Conn
	defer func() {
		release()
		s.mu.Lock()
		s.active--
		if s.perClient[ip]--; s.perClient[ip] <= 0 {
			delete(s.perClient, ip)
		}
		delete(s.conns, c)
		if b != nil {
			delete(s.conns, b)
		}
		s.mu.Unlock()
		_ = c.Close()
		if b != nil {
			_ = b.Close()
		}
	}()
	backends := spec.Backends()
	if len(backends) == 0 {
		s.noBackend.Add(1)
		logsub.Changed(logsub.Ingress, logKey(s.key, "nobackend"), "%s: connection closed: no live backend", s.key)
		return
	}
	var lastErr error
	start := int(s.rr.Add(1) % uint64(len(backends)))
	for i := 0; i < min(len(backends), maxAttempts) && b == nil; i++ {
		ctx, cancel := context.WithTimeout(s.ctx, spec.dialTimeout())
		conn, err := s.m.dialer.Dial(ctx, backends[(start+i)%len(backends)])
		cancel()
		if err != nil {
			lastErr = err
			continue
		}
		b = conn
	}
	if b == nil {
		s.dialFailed.Add(1)
		logsub.Changed(logsub.Ingress, logKey(s.key, "dial"), "%s: connection closed: no backend could be dialed: %v", s.key, lastErr)
		return
	}
	s.mu.Lock()
	if s.ctx.Err() != nil {
		s.mu.Unlock()
		return
	}
	s.conns[b] = struct{}{}
	s.mu.Unlock()
	s.pipe(c, b, spec.idle())
}

var bufs = sync.Pool{New: func() any { b := make([]byte, BufferBytes); return &b }}

// pipe copies both ways until both directions end, or one fails or idles.
// A direction that ends cleanly half-closes the other side where it can, so
// a reply still in flight is not cut.
func (s *service) pipe(client, backend net.Conn, idle time.Duration) {
	var once sync.Once
	closeBoth := func() { once.Do(func() { _ = client.Close(); _ = backend.Close() }) }
	var wg sync.WaitGroup
	// Both directions share the last time a byte moved, so a connection
	// that flows one way only (a long download) is not idle.
	var last atomic.Int64
	last.Store(time.Now().UnixNano())
	cp := func(dst, src net.Conn, n *atomic.Uint64) {
		defer wg.Done()
		bp := bufs.Get().(*[]byte)
		defer bufs.Put(bp)
		for {
			_ = src.SetReadDeadline(time.Now().Add(idle))
			r, err := src.Read(*bp)
			if r == 0 && err != nil {
				var ne net.Error
				if errors.As(err, &ne) && ne.Timeout() && time.Since(time.Unix(0, last.Load())) < idle {
					continue // the other direction moved bytes meanwhile
				}
			}
			if r > 0 {
				last.Store(time.Now().UnixNano())
				_ = dst.SetWriteDeadline(time.Now().Add(idle))
				w, werr := dst.Write((*bp)[:r])
				n.Add(uint64(w))
				if werr != nil {
					closeBoth()
					return
				}
			}
			if err != nil {
				if errors.Is(err, io.EOF) {
					if cw, ok := dst.(interface{ CloseWrite() error }); ok {
						_ = cw.CloseWrite()
						return
					}
				}
				closeBoth()
				return
			}
		}
	}
	wg.Add(2)
	go cp(backend, client, &s.fromClient)
	go cp(client, backend, &s.toClient)
	wg.Wait()
	closeBoth()
}
