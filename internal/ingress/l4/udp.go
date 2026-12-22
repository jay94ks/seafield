// SPDX-License-Identifier: Apache-2.0

package l4

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jay94ks/seafield/internal/logsub"
)

// The udp service engine (ingress-l4.md §2, §3). A client is a flow: its
// source address and port, kept until it has been silent for the idle time
// (default 30 seconds). A flow has one backend connection that keeps the
// datagram boundaries (a datagram socket, or an SFCP DATAGRAM channel with
// the flow id on it), chosen when the flow starts and kept for its life. No
// queue: a datagram over a limit, from outside the sources or with no
// backend is dropped, and the sender's own layer repeats it if it matters.

const (
	DefaultFlows = 4096
	DefaultPPS   = 2000
	// DefaultFlowIdle is how long a flow may be silent.
	DefaultFlowIdle = 30 * time.Second
	// MaxDatagram is the largest datagram carried.
	MaxDatagram = 64 << 10
)

// PacketDialer opens the backend side of a flow: a connection whose every
// Write and Read is one datagram.
type PacketDialer interface {
	DialPacket(ctx context.Context, b Backend) (net.Conn, error)
}

// UDP is one udp service of the node.
type UDP struct {
	Key     string
	Bind    netip.AddrPort
	Sources []netip.Prefix
	// Flows caps the open flows of the service, PPS the datagrams per
	// second of one flow (a client's source address and port); 0 takes the
	// default.
	Flows, PPS int
	// DialTimeout bounds one backend dial, Idle is the silence that ends a
	// flow. 0 takes the default.
	DialTimeout, Idle time.Duration
	Backends          func() []Backend
}

func (u UDP) validate() error {
	switch {
	case u.Key == "" || len(u.Key) > 128:
		return errors.New("the service has no key")
	case !u.Bind.IsValid() || u.Bind.Port() == 0:
		return errors.New("the bind address needs a port")
	case u.Backends == nil:
		return errors.New("the service has no backend source")
	case len(u.Sources) > MaxSources:
		return errors.New("too many sources")
	case u.Flows < 0 || u.PPS < 0 || u.DialTimeout < 0 || u.Idle < 0:
		return errors.New("a limit is negative")
	}
	for _, s := range u.Sources {
		if !s.IsValid() {
			return errors.New("a source is not a range")
		}
	}
	return nil
}

func (u UDP) flows() int { return orDefault(u.Flows, DefaultFlows) }
func (u UDP) pps() int   { return orDefault(u.PPS, DefaultPPS) }
func (u UDP) dialTimeout() time.Duration {
	if u.DialTimeout == 0 {
		return DefaultDialTimeout
	}
	return u.DialTimeout
}
func (u UDP) idle() time.Duration {
	if u.Idle == 0 {
		return DefaultFlowIdle
	}
	return u.Idle
}

// UDPStats are a udp service's counters since it started listening.
type UDPStats struct {
	Flows                                              int
	Datagrams, RefusedSource, RefusedFlows, DroppedPPS uint64
	NoBackend, DialFailed, DroppedStarting             uint64
	BytesFromClient, BytesToClient                     uint64
}

type udpService struct {
	key  string
	bind netip.AddrPort
	spec atomic.Pointer[UDP]
	m    *Manager
	pc   *net.UDPConn
	ctx  context.Context
	stop context.CancelFunc
	wg   sync.WaitGroup
	rr   atomic.Uint64

	datagrams, refusedSource, refusedFlows, droppedPPS atomic.Uint64
	noBackend, dialFailed, droppedStarting             atomic.Uint64
	fromClient, toClient                               atomic.Uint64

	mu    sync.Mutex
	flows map[netip.AddrPort]*flow
}

type flow struct {
	client netip.AddrPort
	// conn is set once the backend is dialed; until then datagrams drop.
	conn atomic.Pointer[net.Conn]
	last atomic.Int64 // unix nanoseconds of the last datagram either way
	// release gives the flow's unit of the node budget back (once, with the
	// flow leaving s.flows).
	release func()
	// The token bucket of the flow (flow goroutine of the read loop only).
	tokens float64
	refill time.Time
}

// ApplyUDP makes the running udp services exactly specs, as Apply does for
// tcp: a service whose bind did not change takes the new sources, limits and
// backends for new flows and keeps its flows; a changed bind or a removed
// service stops and closes its flows.
func (m *Manager) ApplyUDP(specs []UDP) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errors.New("the l4 manager is closed")
	}
	var errs []error
	want := make(map[string]UDP, len(specs))
	binds := map[netip.AddrPort]string{}
	for _, u := range specs {
		if err := u.validate(); err != nil {
			errs = append(errs, fmt.Errorf("l4 %q: %w", u.Key, err))
			continue
		}
		if _, dup := want[u.Key]; dup {
			errs = append(errs, fmt.Errorf("l4 %q: listed twice", u.Key))
			continue
		}
		if other, dup := binds[u.Bind]; dup {
			errs = append(errs, fmt.Errorf("l4 %q: %s is already served as %q", u.Key, u.Bind, other))
			continue
		}
		want[u.Key], binds[u.Bind] = u, u.Key
	}
	for key, s := range m.udps {
		if u, ok := want[key]; !ok || u.Bind != s.bind {
			s.stopService()
			delete(m.udps, key)
		}
	}
	for _, key := range slices.Sorted(mapKeys(want)) {
		u := want[key]
		if s, ok := m.udps[key]; ok {
			s.spec.Store(&u)
			clearLogs(key)
			continue
		}
		s, err := m.startUDP(u)
		if err != nil {
			errs = append(errs, fmt.Errorf("l4 %q: %w", key, err))
			continue
		}
		m.udps[key] = s
	}
	return errors.Join(errs...)
}

// UDPStats is the counters of udp service key.
func (m *Manager) UDPStats(key string) (UDPStats, bool) {
	m.mu.Lock()
	s, ok := m.udps[key]
	m.mu.Unlock()
	if !ok {
		return UDPStats{}, false
	}
	s.mu.Lock()
	n := len(s.flows)
	s.mu.Unlock()
	return UDPStats{Flows: n, Datagrams: s.datagrams.Load(), RefusedSource: s.refusedSource.Load(), RefusedFlows: s.refusedFlows.Load(), DroppedPPS: s.droppedPPS.Load(),
		NoBackend: s.noBackend.Load(), DialFailed: s.dialFailed.Load(), DroppedStarting: s.droppedStarting.Load(),
		BytesFromClient: s.fromClient.Load(), BytesToClient: s.toClient.Load()}, true
}

func (m *Manager) startUDP(u UDP) (*udpService, error) {
	pc, err := net.ListenUDP("udp", net.UDPAddrFromAddrPort(u.Bind))
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &udpService{key: u.Key, bind: u.Bind, m: m, pc: pc, ctx: ctx, stop: cancel, flows: map[netip.AddrPort]*flow{}}
	s.spec.Store(&u)
	s.wg.Add(2)
	go s.read()
	go s.sweep()
	return s, nil
}

func (s *udpService) stopService() {
	s.stop()
	_ = s.pc.Close()
	s.mu.Lock()
	for _, f := range s.flows {
		s.closeFlowLocked(f)
	}
	s.mu.Unlock()
	s.wg.Wait()
	clearLogs(s.key)
}

// closeFlowLocked ends f: its backend connection closes, which ends its
// reply goroutine. s.mu is held.
func (s *udpService) closeFlowLocked(f *flow) {
	delete(s.flows, f.client)
	if f.release != nil {
		f.release()
		f.release = nil
	}
	if c := f.conn.Load(); c != nil {
		_ = (*c).Close()
	}
}

var datagrams = sync.Pool{New: func() any { b := make([]byte, MaxDatagram); return &b }}

// read takes every datagram of the socket. It never blocks on a backend:
// a flow dials in its own goroutine and its datagrams drop until it is up.
func (s *udpService) read() {
	defer s.wg.Done()
	bp := datagrams.Get().(*[]byte)
	defer datagrams.Put(bp)
	buf := *bp
	for {
		n, from, err := s.pc.ReadFromUDPAddrPort(buf)
		if err != nil {
			if s.ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			logsub.Changed(logsub.Ingress, logKey(s.key, "read"), "%s: read failed: %v", s.key, err)
			select {
			case <-s.ctx.Done():
				return
			case <-time.After(50 * time.Millisecond):
			}
			continue
		}
		s.datagram(from.Addr().Unmap(), from, buf[:n])
	}
}

func (s *udpService) datagram(ip netip.Addr, from netip.AddrPort, p []byte) {
	spec := s.spec.Load()
	s.datagrams.Add(1)
	if len(spec.Sources) > 0 && !slices.ContainsFunc(spec.Sources, func(x netip.Prefix) bool { return x.Contains(ip) }) {
		s.refusedSource.Add(1)
		logsub.Changed(logsub.Ingress, logKey(s.key, "source"), "%s: datagram dropped: the client is not in the sources", s.key)
		return
	}
	now := time.Now()
	s.mu.Lock()
	f, ok := s.flows[from]
	if !ok {
		if len(s.flows) >= spec.flows() {
			s.mu.Unlock()
			s.refusedFlows.Add(1)
			logsub.Changed(logsub.Ingress, logKey(s.key, "limit"), "%s: datagram dropped: the service is at its flow limit", s.key)
			return
		}
		release, err := s.m.charge(UDPFlowBytes)
		if err != nil {
			s.mu.Unlock()
			s.refusedFlows.Add(1)
			logsub.Changed(logsub.Ingress, logKey(s.key, "budget"), "%s: datagram dropped: the node's ingress budget share is used up", s.key)
			return
		}
		f = &flow{client: from, tokens: float64(spec.pps()), refill: now, release: release}
		f.last.Store(now.UnixNano())
		s.flows[from] = f
		s.wg.Add(1)
		go s.start(f, spec)
	}
	s.mu.Unlock()
	// Token bucket: pps per second, a second's worth of burst.
	rate := float64(spec.pps())
	f.tokens = min(rate, f.tokens+now.Sub(f.refill).Seconds()*rate)
	f.refill = now
	if f.tokens < 1 {
		s.droppedPPS.Add(1)
		logsub.Changed(logsub.Ingress, logKey(s.key, "pps"), "%s: datagram dropped: a client is over its rate limit", s.key)
		return
	}
	f.tokens--
	c := f.conn.Load()
	if c == nil {
		s.droppedStarting.Add(1)
		return
	}
	f.last.Store(now.UnixNano())
	if w, err := (*c).Write(p); err == nil {
		s.fromClient.Add(uint64(w))
	}
}

// start dials the flow's backend (up to maxAttempts, in rotation), then
// carries the replies back until the connection ends.
func (s *udpService) start(f *flow, spec *UDP) {
	defer s.wg.Done()
	pd, ok := s.m.dialer.(PacketDialer)
	var conn net.Conn
	var lastErr error
	backends := spec.Backends()
	switch {
	case !ok:
		lastErr = errors.New("this node has no datagram dialer")
	case len(backends) == 0:
		s.noBackend.Add(1)
		logsub.Changed(logsub.Ingress, logKey(s.key, "nobackend"), "%s: flow closed: no live backend", s.key)
		s.dropFlow(f)
		return
	default:
		start := int(s.rr.Add(1)-1) % len(backends)
		for i := 0; i < min(len(backends), maxAttempts) && conn == nil; i++ {
			ctx, cancel := context.WithTimeout(s.ctx, spec.dialTimeout())
			conn, lastErr = pd.DialPacket(ctx, backends[(start+i)%len(backends)])
			cancel()
		}
	}
	if conn == nil {
		s.dialFailed.Add(1)
		logsub.Changed(logsub.Ingress, logKey(s.key, "dial"), "%s: flow closed: no backend could be dialed: %v", s.key, lastErr)
		s.dropFlow(f)
		return
	}
	s.mu.Lock()
	if cur, live := s.flows[f.client]; !live || cur != f || s.ctx.Err() != nil {
		s.mu.Unlock()
		_ = conn.Close()
		return
	}
	f.conn.Store(&conn)
	s.mu.Unlock()
	bp := datagrams.Get().(*[]byte)
	defer datagrams.Put(bp)
	for {
		n, err := conn.Read(*bp)
		if err != nil {
			s.dropFlow(f)
			return
		}
		f.last.Store(time.Now().UnixNano())
		if w, err := s.pc.WriteToUDPAddrPort((*bp)[:n], f.client); err == nil {
			s.toClient.Add(uint64(w))
		}
	}
}

func (s *udpService) dropFlow(f *flow) {
	s.mu.Lock()
	if s.flows[f.client] == f {
		s.closeFlowLocked(f)
	}
	s.mu.Unlock()
}

// sweep ends the flows that were silent for the idle time.
func (s *udpService) sweep() {
	defer s.wg.Done()
	for {
		idle := s.spec.Load().idle()
		select {
		case <-s.ctx.Done():
			return
		case <-time.After(min(max(idle/3, 10*time.Millisecond), 5*time.Second)):
		}
		cut := time.Now().Add(-idle).UnixNano()
		s.mu.Lock()
		for _, f := range s.flows {
			if f.last.Load() < cut {
				s.closeFlowLocked(f)
			}
		}
		s.mu.Unlock()
	}
}
