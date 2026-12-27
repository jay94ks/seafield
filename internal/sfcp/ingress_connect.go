// SPDX-License-Identifier: Apache-2.0

package sfcp

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/nodeid"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/sfcp/forward"
	"github.com/quic-go/quic-go"
)

// IngressConnect lets a gateway node's ingress reach one backend of an app
// slot it is placed for without being a member of the app network
// (devel/design placement-ingress 2b). Backend connections share a few
// long-lived streams to the node that runs the task (package forward). Each
// stream starts with one frame of each kind: kind 1 asks (tag 1 the stream's
// class, tag 2 the number of the path it belongs to, tag 3 the attachment of
// the path's streams, tag 4 the asking process), kind 2 answers (tag 1 the
// most ordinary and realtime data streams the peer takes, two bytes each, tag
// 2 the path number, tag 3 the answering process, tag 4 one byte, 1 when the
// peer holds the path). After that the stream carries forward records. When
// the streams of a path are lost, the node that opened it dials the peer
// again, directly or through a relay, and opens the streams of the next
// attachment. What a backend request may
// name, and whether this peer may ask for it, is the handler's judgment.
const IngressConnect Purpose = 28

const (
	// ingressConnectBudget bounds the opening frames and one backend reply.
	ingressConnectBudget = 4 << 10
	// defaultOrdinaryStreams and MaxOrdinaryStreams bound the data streams
	// of one path.
	defaultOrdinaryStreams = 8
	MaxOrdinaryStreams     = 16
	// defaultRealtimeStreams and MaxRealtimeStreams bound the streams of the
	// connections that stay open.
	defaultRealtimeStreams = 2
	MaxRealtimeStreams     = 8
	// connectionsPerStream is how many connections a data stream takes
	// before another is opened.
	connectionsPerStream = 4
	// ingressServed bounds the backend connections a node serves for all
	// gateways together.
	ingressServed = 2048
	// forwardMemory is what unread data of all backend connections may
	// take on a node with no memory bound, and minForwardMemory the least
	// a bound gives.
	forwardMemory    = 256 << 20
	minForwardMemory = 16 << 20
	// pathSetup bounds opening the streams of a path, and pathRetry is the
	// least time between two paths of one session, so a peer that keeps
	// breaking them is not answered with as many new ones as requests come.
	pathSetup = 10 * time.Second
	pathRetry = time.Second
	// resumeBackoff is the wait between two attempts to resume.
	resumeBackoff = 500 * time.Millisecond
	// pathsPerPeer bounds the paths one peer may have open here.
	pathsPerPeer = 8
)

// pathResume is how long the opening node tries to reach the peer again, and
// pathKept how long the other holds a path without streams.
var (
	pathResume = 30 * time.Second
	pathKept   = 45 * time.Second
)

// ingressForwarding is the transport's side of IngressConnect.
type ingressForwarding struct {
	budget   atomic.Pointer[forward.Budget]
	ordinary atomic.Int64
	realtime atomic.Int64
	served   atomic.Int64
	recheck  atomic.Pointer[func(*Session, []byte) string]

	// process tells this process from an earlier one of the same node.
	processOnce sync.Once
	processID   [16]byte

	mu     sync.Mutex
	closed bool
	// dialed are the paths this node opened, inbound those its peers did.
	dialed  map[Identity]*outboundPath
	inbound map[inboundKey]*inboundPath
}

func (f *ingressForwarding) process() []byte {
	f.processOnce.Do(func() { _, _ = rand.Read(f.processID[:]) })
	return f.processID[:]
}

// close ends every path.
func (f *ingressForwarding) close() {
	f.mu.Lock()
	f.closed = true
	dialed, inbound := f.dialed, f.inbound
	f.dialed, f.inbound = nil, nil
	f.mu.Unlock()
	for _, o := range dialed {
		<-o.opened
		if o.path != nil {
			_ = o.path.Close()
		}
	}
	for _, in := range inbound {
		_ = in.path.Close()
	}
}

// OnIngressRecheck sets what judges an open backend connection again when its
// path resumes; a non-empty result names why it ends.
func (t *Transport) OnIngressRecheck(check func(s *Session, request []byte) string) {
	t.forwarding.recheck.Store(&check)
}

// streams is the most data streams of the class a path takes here.
func (f *ingressForwarding) streams(class forward.Class) int {
	n, most, unset := &f.ordinary, int64(MaxOrdinaryStreams), defaultOrdinaryStreams
	if class == forward.Realtime {
		n, most, unset = &f.realtime, MaxRealtimeStreams, defaultRealtimeStreams
	}
	if set := n.Load(); set > 0 {
		return int(min(set, most))
	}
	return unset
}

func (f *ingressForwarding) memory() *forward.Budget {
	if b := f.budget.Load(); b != nil {
		return b
	}
	f.budget.CompareAndSwap(nil, forward.NewBudget(forwardMemory))
	return f.budget.Load()
}

// SetIngressStreams sets the most ordinary and realtime data streams of a
// path; 0 keeps the default.
func (t *Transport) SetIngressStreams(ordinary, realtime int) {
	t.forwarding.ordinary.Store(int64(ordinary))
	t.forwarding.realtime.Store(int64(realtime))
}

// pathConfig is a path to the peer of current, the session its streams are on.
func (t *Transport) pathConfig(current func() *Session) forward.Config {
	return forward.Config{
		Budget: t.forwarding.memory(),
		RTT: func() time.Duration {
			s := current()
			if s.conn == nil {
				return 0
			}
			return s.conn.ConnectionStats().SmoothedRTT
		},
		Logf: func(format string, args ...any) {
			logsub.Infof(logsub.SFCP, "peer "+nodeid.Label(current().peer.ID)+" "+format, args...)
		},
	}
}

// pathStream is a stream a path owns: closing it ends both halves at once.
type pathStream struct{ *quic.Stream }

func (p pathStream) Close() error {
	p.CancelRead(0)
	p.CancelWrite(0)
	return nil
}

// IngressConnectHandler judges one request. It returns the backend
// connection to splice (nil when the request is refused) and the reply JSON
// the gateway reads in both cases; a refusal's reply names the reason. An
// error refuses without a reply.
type IngressConnectHandler func(ctx context.Context, s *Session, request []byte) (backend io.ReadWriteCloser, reply []byte, err error)

// inboundKey names a path a peer opened.
type inboundKey struct {
	peer    Identity
	process [16]byte
	number  uint64
}

// inboundPath is a path a peer opened here. session is the one its newest
// streams are on.
type inboundPath struct {
	path    *forward.Path
	session atomic.Pointer[Session]
	made    time.Time
	// lost marks a path whose streams were lost at least once.
	lost atomic.Bool

	mu         sync.Mutex
	attachment uint64
}

// use takes s as the path's session, unless a later attachment already gave
// one.
func (in *inboundPath) use(attachment uint64, s *Session) {
	in.mu.Lock()
	defer in.mu.Unlock()
	if attachment >= in.attachment {
		in.attachment = attachment
		in.session.Store(s)
	}
}

// OnIngressConnect serves IngressConnect to cluster members.
func (t *Transport) OnIngressConnect(handler IngressConnectHandler) error {
	if handler == nil {
		return ErrAdmission
	}
	return t.On(IngressConnect, func(ctx context.Context, s *Session, stream *quic.Stream, f Frame) error {
		if f.Kind != KindRequest || len(f.Fields) != 4 || len(f.Fields[0].Value) != 1 || len(f.Fields[1].Value) != 8 || len(f.Fields[2].Value) != 8 || len(f.Fields[3].Value) != 16 {
			return ErrFrame
		}
		// Admit again, with the peer's policy as of now.
		if err := s.Admit(f, IngressConnect, false); err != nil {
			return err
		}
		class := forward.Class(f.Fields[0].Value[0])
		if class < forward.Control || class > forward.Realtime {
			return ErrFrame
		}
		key := inboundKey{peer: s.peer.Key, process: [16]byte(f.Fields[3].Value), number: binary.BigEndian.Uint64(f.Fields[1].Value)}
		attachment := binary.BigEndian.Uint64(f.Fields[2].Value)
		in := t.inboundPath(key, attachment == 1, s, f, handler)
		held := []byte{0}
		if in != nil {
			held[0] = 1
		}
		most := binary.BigEndian.AppendUint16(nil, uint16(t.forwarding.streams(forward.Ordinary)))
		most = binary.BigEndian.AppendUint16(most, uint16(t.forwarding.streams(forward.Realtime)))
		answer, err := codec.Encode(Frame{Purpose: IngressConnect, Kind: KindResponse, Request: f.Request, Fields: []Field{{Tag: 1, Required: true, Value: most}, {Tag: 2, Required: true, Value: f.Fields[1].Value}, {Tag: 3, Required: true, Value: t.forwarding.process()}, {Tag: 4, Required: true, Value: held}}})
		if err != nil {
			return err
		}
		if in == nil {
			return writeAll(stream, answer)
		}
		in.use(attachment, s)
		_ = stream.SetDeadline(time.Now().Add(pathSetup))
		gone, err := in.path.AttachAt(attachment, class, pathStream{stream}, answer)
		if err != nil {
			return err
		}
		_ = stream.SetDeadline(time.Time{})
		select {
		case <-gone:
		case <-ctx.Done():
			// The path finds the stream lost and waits for the next one.
			_ = pathStream{stream}.Close()
		}
		return nil
	})
}

// inboundPath returns the path of key, making it when create is set; nil when
// this node does not hold it and may not make it.
func (t *Transport) inboundPath(key inboundKey, create bool, s *Session, f Frame, handler IngressConnectHandler) *inboundPath {
	fw := &t.forwarding
	var ended []*forward.Path
	var why error
	defer func() {
		// After the unlock below: ending a path closes its connections.
		for _, p := range ended {
			p.Fail(why)
		}
	}()
	fw.mu.Lock()
	defer fw.mu.Unlock()
	if in := fw.inbound[key]; in != nil {
		return in
	}
	if !create || fw.closed {
		return nil
	}
	held := 0
	var oldest inboundKey
	var idle *inboundPath
	for k, in := range fw.inbound {
		switch {
		case k.peer != key.peer:
		case k.process != key.process:
			// The peer restarted: nothing of its earlier paths comes back.
			delete(fw.inbound, k)
			ended, why = append(ended, in.path), errors.New("sfcp: the gateway node restarted")
		default:
			held++
			if _, attached := in.path.Attached(); !attached && in.lost.Load() && (idle == nil || in.made.Before(idle.made)) {
				oldest, idle = k, in
			}
		}
	}
	if held >= pathsPerPeer && idle != nil {
		delete(fw.inbound, oldest)
		ended, why = append(ended, idle.path), errors.New("sfcp: the gateway node opened newer paths")
		held--
	}
	if held >= pathsPerPeer {
		logsub.Infof(logsub.SFCP, "ingress path from %s refused: it holds %d already", nodeid.Label(s.peer.ID), held)
		return nil
	}
	in := &inboundPath{made: time.Now()}
	in.session.Store(s)
	cfg := t.pathConfig(in.session.Load)
	cfg.Odd, cfg.Answers = true, true
	cfg.Accept = t.serveBackend(in.session.Load, f, handler)
	cfg.Check = func(request []byte) string {
		now := in.session.Load()
		if now.Admit(f, IngressConnect, false) != nil {
			return "the peer may not connect"
		}
		if check := fw.recheck.Load(); check != nil {
			return (*check)(now, request)
		}
		return ""
	}
	// The gateway node resumes the path; without it, the connections end.
	cfg.Lost = func(attachment uint64) {
		in.lost.Store(true)
		time.AfterFunc(pathKept, func() {
			if now, attached := in.path.Attached(); now == attachment && !attached {
				in.path.Fail(errors.New("sfcp: the gateway node did not come back"))
			}
		})
	}
	in.path = forward.NewPath(cfg)
	if fw.inbound == nil {
		fw.inbound = map[inboundKey]*inboundPath{}
	}
	fw.inbound[key] = in
	context.AfterFunc(in.path.Context(), func() {
		fw.mu.Lock()
		defer fw.mu.Unlock()
		if fw.inbound[key] == in {
			delete(fw.inbound, key)
		}
	})
	return in
}

// serveBackend is what answers the peer's OPEN records. Every request is
// admitted again, so a peer that lost its standing reaches no backend.
func (t *Transport) serveBackend(current func() *Session, f Frame, handler IngressConnectHandler) forward.Handler {
	return func(ctx context.Context, request []byte) ([]byte, func(*forward.Conn)) {
		s := current()
		if s.Admit(f, IngressConnect, false) != nil {
			return nil, nil
		}
		waiting := "ingress connect from " + nodeid.Label(s.peer.ID)
		if t.forwarding.served.Add(1) > ingressServed {
			t.forwarding.served.Add(-1)
			logsub.WaitEnter(logsub.SFCP, waiting, "refused: %d backend connections open", ingressServed)
			return nil, nil
		}
		logsub.WaitExit(logsub.SFCP, waiting, "accepted")
		done := func() { t.forwarding.served.Add(-1) }
		backend, reply, err := handler(ctx, s, request)
		if err != nil || len(reply) > ingressConnectBudget-64 {
			if backend != nil {
				_ = backend.Close()
			}
			done()
			return nil, nil
		}
		if backend == nil {
			done()
			return reply, nil
		}
		return reply, func(c *forward.Conn) {
			defer done()
			Splice(c, backend)
		}
	}
}

// outboundPath is the path this node opened to one peer.
type outboundPath struct {
	peer   Identity
	number uint64
	// address is where the peer answered when the path was opened directly,
	// for a lookup that names none.
	address string
	made    time.Time
	opened  chan struct{} // closed once path or err is set
	path    *forward.Path
	err     error

	mu sync.Mutex
	// ready is closed while the streams of attachment are usable, or once
	// the path ended.
	ready      chan struct{}
	attachment uint64
	resuming   bool
	// session, request and the peer's facts are those of the newest
	// streams; request is admitted again for every connection.
	session *Session
	request Frame
	process []byte
	// peerCap and growing are by class.
	peerCap [forward.Realtime + 1]int
	growing [forward.Realtime + 1]atomic.Bool
}

func (o *outboundPath) current() *Session {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.session
}

func (o *outboundPath) failure() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.err
}

func (o *outboundPath) usable() bool {
	select {
	case <-o.opened:
	default:
		return true // still being opened
	}
	if o.failure() != nil {
		return false
	}
	select {
	case <-o.path.Done():
		return false
	default:
		return true
	}
}

var (
	errPathLost = errors.New("sfcp: ingress path to the peer was just lost")
	errPathGone = errors.New("sfcp: the peer no longer holds the ingress path")
	// errPathIdle ends a path that was not resumed because it carried nothing.
	errPathIdle = fmt.Errorf("%w: it carried nothing", errPathLost)
)

// ingressPath returns the path to the session's peer, opening it over s if
// there is none, and waits while it resumes. A path given up while the caller
// waited, having carried nothing, is replaced once.
func (s *Session) ingressPath(ctx context.Context) (*outboundPath, error) {
	o, err := s.awaitPath(ctx)
	if errors.Is(err, errPathIdle) {
		o, err = s.awaitPath(ctx)
	}
	return o, err
}

func (s *Session) awaitPath(ctx context.Context) (*outboundPath, error) {
	t := s.transport
	fw := &t.forwarding
	fw.mu.Lock()
	o := fw.dialed[s.peer.Key]
	if o != nil && !o.usable() && time.Since(o.made) < pathRetry && !errors.Is(o.failure(), errPathIdle) {
		fw.mu.Unlock()
		return nil, errPathLost
	}
	if o == nil || !o.usable() {
		if fw.closed {
			fw.mu.Unlock()
			return nil, net.ErrClosed
		}
		o = &outboundPath{peer: s.peer.Key, number: t.NextRequest(), made: time.Now(), opened: make(chan struct{}), ready: make(chan struct{}), attachment: 1, session: s}
		if s.via == "" {
			o.address = s.conn.RemoteAddr().String()
		}
		if fw.dialed == nil {
			fw.dialed = map[Identity]*outboundPath{}
		}
		fw.dialed[s.peer.Key] = o
		// The streams outlive the request that happens to need them first.
		go t.openPath(o, s)
	}
	fw.mu.Unlock()
	select {
	case <-o.opened:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if err := o.failure(); err != nil {
		return nil, err
	}
	o.mu.Lock()
	ready := o.ready
	o.mu.Unlock()
	select {
	case <-ready:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	o.mu.Lock()
	err := o.err
	o.mu.Unlock()
	return o, err
}

func (t *Transport) openPath(o *outboundPath, s *Session) {
	defer close(o.opened)
	setup, cancel := context.WithTimeout(t.ctx, pathSetup)
	defer cancel()
	cfg := t.pathConfig(o.current)
	cfg.Lost = func(uint64) { t.resumePath(o) }
	o.path = forward.NewPath(cfg)
	if o.err = t.attachPath(setup, o, s, 1); o.err != nil {
		_ = o.path.Close()
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.resuming {
		close(o.ready)
	}
}

// attachPath opens the streams of one attachment over s.
func (t *Transport) attachPath(ctx context.Context, o *outboundPath, s *Session, attachment uint64) error {
	// The control stream comes first: it says who holds the path.
	if err := s.openPathStream(ctx, o, forward.Control, attachment); err != nil {
		return err
	}
	realtime := make(chan error, 1)
	go func() { realtime <- s.openPathStream(ctx, o, forward.Realtime, attachment) }()
	if err := errors.Join(s.openPathStream(ctx, o, forward.Ordinary, attachment), <-realtime); err != nil {
		return err
	}
	if now, attached := o.path.Attached(); now != attachment || !attached {
		return errPathLost
	}
	return nil
}

// resumePath is called when the path's streams are lost: it dials the peer
// again, directly or through a relay, until pathResume has passed.
func (t *Transport) resumePath(o *outboundPath) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.resuming {
		return
	}
	o.resuming = true
	select {
	case <-o.ready:
		o.ready = make(chan struct{})
	default:
	}
	go t.resume(o)
}

func (t *Transport) resume(o *outboundPath) {
	<-o.opened
	ctx, cancel := context.WithTimeout(t.ctx, pathResume)
	defer cancel()
	stop := context.AfterFunc(o.path.Context(), cancel)
	defer stop()
	end := func(err error) {
		o.mu.Lock()
		defer o.mu.Unlock()
		if err != nil {
			o.err = err
		}
		o.resuming = false
		close(o.ready)
	}
	var last error
	for {
		// A path without connections is not worth keeping.
		if o.path.Conns() == 0 {
			last = errPathIdle
			break
		}
		o.mu.Lock()
		o.attachment++
		attachment := o.attachment
		o.mu.Unlock()
		peer, known := t.Peer(o.peer)
		if peer.Endpoint == "" {
			peer.Endpoint = o.address
		}
		var s *Session
		if last = ErrAdmission; known {
			attempt, done := context.WithTimeout(ctx, pathSetup)
			if s, last = t.Dial(attempt, peer); last == nil {
				last = t.attachPath(attempt, o, s, attachment)
			}
			done()
		}
		if last == nil {
			o.path.Resume()
			// Lost again since: go round once more.
			o.mu.Lock()
			if now, attached := o.path.Attached(); now == attachment && attached {
				o.resuming = false
				close(o.ready)
				o.mu.Unlock()
				route := "directly"
				if s.via != "" {
					route = "through a relay"
				}
				logsub.Infof(logsub.SFCP, "ingress path to %s resumed %s", nodeid.Label(peer.ID), route)
				return
			}
			o.mu.Unlock()
			continue
		}
		if errors.Is(last, errPathGone) || ctx.Err() != nil {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(resumeBackoff):
		}
		if ctx.Err() != nil {
			break
		}
	}
	if o.path.Conns() > 0 {
		logsub.Infof(logsub.SFCP, "ingress path to a peer not resumed, %d connections end: %v", o.path.Conns(), last)
	}
	o.path.Fail(fmt.Errorf("sfcp: ingress path not resumed: %w", last))
	if errors.Is(last, errPathIdle) {
		end(errPathIdle)
	} else {
		end(errPathLost)
	}
}

func (s *Session) openPathStream(ctx context.Context, o *outboundPath, class forward.Class, attachment uint64) error {
	number := binary.BigEndian.AppendUint64(nil, o.number)
	request := Frame{Purpose: IngressConnect, Kind: KindRequest, Request: s.transport.NextRequest(), Fields: []Field{{Tag: 1, Required: true, Value: []byte{byte(class)}}, {Tag: 2, Required: true, Value: number}, {Tag: 3, Required: true, Value: binary.BigEndian.AppendUint64(nil, attachment)}, {Tag: 4, Required: true, Value: s.transport.forwarding.process()}}}
	if err := s.Admit(request, IngressConnect, false); err != nil {
		return err
	}
	stream, err := s.Open(ctx)
	if err != nil {
		return err
	}
	fail := func(err error) error {
		_ = pathStream{stream}.Close()
		return err
	}
	stop := context.AfterFunc(ctx, func() { _ = pathStream{stream}.Close() })
	defer stop()
	b, err := codec.Encode(request)
	if err != nil {
		return fail(err)
	}
	if err = writeAll(stream, b); err != nil {
		return fail(err)
	}
	f, err := ReadFrame(stream, ingressConnectBudget)
	if err != nil {
		return fail(err)
	}
	if f.Purpose != IngressConnect || f.Kind != KindResponse || f.Request != request.Request || s.Admit(f, IngressConnect, false) != nil || !echoes(f, CallOptions{Echo: number}) || len(f.Fields) != 4 || len(f.Fields[0].Value) != 4 || len(f.Fields[2].Value) != 16 || len(f.Fields[3].Value) != 1 {
		return fail(ErrAdmission)
	}
	o.mu.Lock()
	// Another process of the peer has nothing of this path.
	gone := f.Fields[3].Value[0] != 1 || o.process != nil && !bytes.Equal(o.process, f.Fields[2].Value)
	if !gone && class == forward.Control {
		o.process = bytes.Clone(f.Fields[2].Value)
		o.session, o.request = s, request
		o.peerCap[forward.Ordinary] = int(binary.BigEndian.Uint16(f.Fields[0].Value))
		o.peerCap[forward.Realtime] = int(binary.BigEndian.Uint16(f.Fields[0].Value[2:]))
	}
	o.mu.Unlock()
	if gone {
		return fail(errPathGone)
	}
	_ = stream.SetDeadline(time.Time{})
	if _, err = o.path.AttachAt(attachment, class, pathStream{stream}, nil); err != nil {
		return fail(err)
	}
	return nil
}

// grow opens one more data stream of the class when the ones there are carry
// enough.
func (o *outboundPath) grow(t *Transport, class forward.Class) {
	o.mu.Lock()
	s, attachment, peerCap := o.session, o.attachment, o.peerCap[class]
	o.mu.Unlock()
	limit := min(peerCap, t.forwarding.streams(class))
	if !o.path.Crowded(class, connectionsPerStream, limit) || !o.growing[class].CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer o.growing[class].Store(false)
		ctx, cancel := context.WithTimeout(t.ctx, pathSetup)
		defer cancel()
		if err := s.openPathStream(ctx, o, class, attachment); err != nil {
			logsub.Infof(logsub.SFCP, "ingress data stream to %s not opened: %v", nodeid.Label(s.peer.ID), err)
		}
	}()
}

// forwardConn is the gateway's end of a backend connection.
type forwardConn struct {
	*forward.Conn
	transport *Transport
	path      *outboundPath
}

func (c forwardConn) CancelRead(quic.StreamErrorCode)  { _ = c.Close() }
func (c forwardConn) CancelWrite(quic.StreamErrorCode) { c.Abort("cancelled") }

// SetRealtime moves the connection to the realtime streams.
func (c forwardConn) SetRealtime() {
	c.Conn.SetRealtime()
	c.path.grow(c.transport, forward.Realtime)
}

// OpenIngressConnect asks the peer for one backend connection. It returns
// the connection and the reply JSON; the connection is nil when the reply is
// a refusal the caller reads from the JSON. A caller that gets a connection
// closes it.
func (s *Session) OpenIngressConnect(ctx context.Context, body []byte) (Stream, []byte, error) {
	if !s.Supports(IngressConnect, KindRequest) {
		return nil, nil, ErrUnsupported
	}
	var o *outboundPath
	var c *forward.Conn
	var reply []byte
	var err error
	for {
		if o, err = s.ingressPath(ctx); err != nil {
			return nil, nil, err
		}
		o.mu.Lock()
		now, request := o.session, o.request
		o.mu.Unlock()
		if err = now.Admit(request, IngressConnect, false); err != nil && now.live() {
			return nil, nil, err
		}
		// Lost between the two: wait for the resume.
		if c, reply, err = o.path.Open(ctx, body); !errors.Is(err, forward.ErrNoStream) || ctx.Err() != nil {
			break
		}
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
	switch {
	case errors.Is(err, forward.ErrRefused) && len(reply) > 0:
		return nil, reply, nil
	case errors.Is(err, forward.ErrRefused):
		return nil, nil, ErrAdmission
	case err != nil:
		return nil, nil, err
	}
	o.grow(s.transport, forward.Ordinary)
	return forwardConn{Conn: c, transport: s.transport, path: o}, reply, nil
}

// copySource remembers that reading it failed.
type copySource struct {
	io.Reader
	failed bool
}

func (c *copySource) Read(b []byte) (int, error) {
	n, err := c.Reader.Read(b)
	if err != nil && err != io.EOF {
		c.failed = true
	}
	return n, err
}

// Splice copies both ways between a and b until each direction has ended,
// then closes both. A direction that ends cleanly closes the other side's
// write half when it can, so a half-closed request still gets its response.
// An end with Abort is reset, not ended, when reading the other side fails, so
// its peer can tell a broken answer from a complete one.
func Splice(a, b io.ReadWriteCloser) {
	var wg sync.WaitGroup
	var closing atomic.Bool
	copyHalf := func(dst, src io.ReadWriteCloser) {
		defer wg.Done()
		reader := &copySource{Reader: src}
		_, err := io.Copy(dst, reader)
		if err != nil {
			broken := reader.failed && !closing.Swap(true)
			if r, ok := dst.(interface{ Abort(string) }); ok && broken {
				r.Abort("the backend connection broke")
			}
			if c, ok := src.(interface{ CancelRead(quic.StreamErrorCode) }); ok {
				c.CancelRead(1)
			}
			_ = dst.Close()
			_ = src.Close()
			return
		}
		if c, ok := dst.(interface{ CloseWrite() error }); ok {
			_ = c.CloseWrite()
			return
		}
		_ = dst.Close()
	}
	wg.Add(2)
	go copyHalf(a, b)
	go copyHalf(b, a)
	wg.Wait()
	_ = a.Close()
	_ = b.Close()
}
