// SPDX-License-Identifier: Apache-2.0

package forward

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"
	"time"
)

var (
	// ErrClosed means this end closed the connection or the path.
	ErrClosed = errors.New("forward: closed")
	// ErrStopped means the peer reads no more.
	ErrStopped = errors.New("forward: peer stopped reading")
	// ErrReset means the connection was aborted.
	ErrReset = errors.New("forward: connection reset")
	// ErrRefused means the peer's handler refused the connection; the reply
	// names why.
	ErrRefused = errors.New("forward: refused")
	// ErrNoStream means no stream of a needed class is attached.
	ErrNoStream = errors.New("forward: no stream attached")
	// ErrBusy means the path already carries as many connections as it may.
	ErrBusy = errors.New("forward: too many connections")

	errStale = errors.New("forward: stream of a replaced attachment")
)

// Handler judges one request of the peer. It returns the reply and what
// serves the connection; a nil serve refuses it. serve owns the connection.
type Handler func(ctx context.Context, request []byte) (reply []byte, serve func(*Conn))

// Config is one path's settings. Zero values take the defaults.
type Config struct {
	// Odd picks which half of the connection numbers this end opens with; the
	// two ends must differ.
	Odd bool
	// Accept serves the peer's requests; nil refuses all of them.
	Accept Handler
	// Budget bounds unread data over every path sharing it.
	Budget *Budget
	// Window is what a new connection may send before being read, and
	// MaxWindow what a quickly read one grows to.
	Window, MaxWindow int64
	// MaxConns bounds the connections the peer may have open here.
	MaxConns int
	// RTT is the path's round trip time, for window growth; nil or zero
	// grows nothing.
	RTT func() time.Duration
	// Logf records why a connection or the path was aborted.
	Logf func(format string, args ...any)
	// Lost, when set, makes the path resumable: it is called when the
	// streams of an attachment are lost, instead of ending the path.
	Lost func(attachment uint64)
	// Answers marks the end that answers a resume instead of starting it.
	Answers bool
	// Check judges an accepted connection again when the path resumes; a
	// non-empty reason ends that connection.
	Check func(request []byte) string
}

func (c Config) withDefaults() Config {
	if c.Budget == nil {
		c.Budget = NewBudget(64 << 20)
	}
	if c.Window <= 0 {
		c.Window = 256 << 10
	}
	if c.MaxWindow < c.Window {
		c.MaxWindow = max(2<<20, c.Window)
	}
	if c.MaxConns <= 0 {
		c.MaxConns = 1024
	}
	if c.Logf == nil {
		c.Logf = func(string, ...any) {}
	}
	return c
}

// maxQueued bounds the control records waiting to be written. Each connection
// has only a few at a time, so a longer queue means the peer does not read.
const maxQueued = 8 * 1024

// Path is this end of the connections shared with one peer.
type Path struct {
	cfg    Config
	ctx    context.Context
	cancel context.CancelFunc
	// loops are the goroutines of the attached streams.
	loops sync.WaitGroup

	// mu is taken after a Conn's mu: no Conn's mu is taken while it is held.
	mu         sync.Mutex
	conns      map[uint64]*Conn
	inbound    int
	nextID     uint64
	streams    []*stream
	attachment uint64
	// broken marks an attachment whose streams were lost.
	broken bool
	err    error
	// high is the highest connection number opened or seen.
	high uint64
	// resume collects the peer's resume list until it is complete.
	resume []peerState
	// queue holds control records in the order they were made, and credits
	// the newest position of each connection that has one to send.
	queue   [][]byte
	credits map[uint64]uint64
	// acks holds how far each connection has received, and ackArmed marks
	// the timer that sends what did not ask to be sent at once.
	acks     map[uint64]uint64
	ackArmed bool
	wake     chan struct{}
	// refusing is why opens are refused now; empty while they are accepted.
	refusing string
}

// stream is one attached byte stream.
type stream struct {
	class Class
	rw    io.ReadWriteCloser
	// write keeps records whole; users counts the connections sending here
	// and is guarded by Path.mu.
	write sync.Mutex
	// bulk queues the connections that have sent much, one at a time, for
	// write: one that has sent little waits behind at most one of them.
	bulk  sync.Mutex
	users int
	// gone is closed once the stream is taken off the path.
	attachment uint64
	gone       chan struct{}
}

// NewPath returns a path with no stream; Attach gives it streams.
func NewPath(cfg Config) *Path {
	p := &Path{cfg: cfg.withDefaults(), conns: map[uint64]*Conn{}, credits: map[uint64]uint64{}, acks: map[uint64]uint64{}, wake: make(chan struct{}, 1)}
	p.ctx, p.cancel = context.WithCancel(context.Background())
	p.nextID = 2
	if p.cfg.Odd {
		p.nextID = 1
	}
	return p
}

// Attach adds a stream of the given class and reads it until it ends. A path
// takes one control stream. Losing any attached stream ends the path, or, when
// Config.Lost is set, detaches every stream.
func (p *Path) Attach(class Class, rw io.ReadWriteCloser) error {
	return p.AttachWith(class, rw, nil)
}

// AttachWith is Attach for the end that answers on the stream: first is
// written ahead of anything the path sends on it, and the stream takes opens
// from before the peer can read first. A failed write ends the path.
func (p *Path) AttachWith(class Class, rw io.ReadWriteCloser, first []byte) error {
	p.mu.Lock()
	attachment := p.attachment
	p.mu.Unlock()
	_, err := p.attach(attachment, class, rw, first)
	return err
}

func (p *Path) attach(attachment uint64, class Class, rw io.ReadWriteCloser, first []byte) (<-chan struct{}, error) {
	if class < Control || class > Realtime {
		return nil, errRecord
	}
	s := &stream{class: class, rw: rw, attachment: attachment, gone: make(chan struct{})}
	p.mu.Lock()
	if p.err != nil {
		p.mu.Unlock()
		return nil, p.err
	}
	if attachment != p.attachment || p.broken {
		p.mu.Unlock()
		return nil, errStale
	}
	if class == Control && p.pickLocked(Control) != nil {
		p.mu.Unlock()
		return nil, errors.New("forward: second control stream")
	}
	// Nobody else has s yet, so this does not wait.
	s.write.Lock()
	defer s.write.Unlock()
	p.streams = append(p.streams, s)
	p.loops.Add(1)
	go p.read(s)
	if class == Control {
		p.loops.Add(1)
		go p.writeControl(s)
		p.signal()
	}
	p.mu.Unlock()
	for len(first) > 0 {
		n, err := rw.Write(first)
		if err == nil && n <= 0 {
			err = io.ErrShortWrite
		}
		if err != nil {
			err = fmt.Errorf("forward: answer: %w", err)
			p.lost(attachment, err)
			return nil, err
		}
		first = first[n:]
	}
	return s.gone, nil
}

// Close ends the path and every connection on it, and returns once no stream
// is read or written.
func (p *Path) Close() error {
	p.fail(ErrClosed)
	p.loops.Wait()
	return nil
}

// Context ends with the path.
func (p *Path) Context() context.Context { return p.ctx }

// Done is closed once the path has ended.
func (p *Path) Done() <-chan struct{} { return p.ctx.Done() }

func (p *Path) fail(err error) {
	p.mu.Lock()
	if p.err != nil {
		p.mu.Unlock()
		return
	}
	p.err = err
	for _, s := range p.streams {
		close(s.gone)
	}
	streams, conns := p.streams, p.conns
	p.streams, p.conns, p.inbound = nil, map[uint64]*Conn{}, 0
	p.queue, p.credits, p.acks, p.resume = nil, map[uint64]uint64{}, map[uint64]uint64{}, nil
	p.mu.Unlock()
	p.cancel()
	for _, c := range conns {
		c.abort(err)
	}
	for _, s := range streams {
		_ = s.rw.Close()
	}
}

// pickLocked is the stream of the class with the fewest connections.
func (p *Path) pickLocked(class Class) *stream {
	var best *stream
	for _, s := range p.streams {
		if s.class == class && (best == nil || s.users < best.users) {
			best = s
		}
	}
	return best
}

// opens reports whether the number is one this end opens with.
func (p *Path) opens(id uint64) bool { return (id&1 == 1) == p.cfg.Odd }

// Open asks the peer for a connection. With ErrRefused the reply says why.
func (p *Path) Open(ctx context.Context, request []byte) (*Conn, []byte, error) {
	if len(request) > MaxBody {
		return nil, nil, errRecord
	}
	p.mu.Lock()
	if p.err != nil {
		p.mu.Unlock()
		return nil, nil, p.err
	}
	if p.pickLocked(Control) == nil || p.pickLocked(Ordinary) == nil {
		p.mu.Unlock()
		return nil, nil, ErrNoStream
	}
	c := p.newConnLocked(p.nextID)
	p.high = p.nextID
	p.nextID += 2
	c.answered = make(chan struct{})
	c.openRecord = encode(recordOpen, c.id, binary.BigEndian.AppendUint32(nil, uint32(c.window)), request)
	p.queueLocked(c.openRecord)
	p.mu.Unlock()
	select {
	case <-c.answered:
	case <-ctx.Done():
		c.reset("open abandoned")
		return nil, nil, ctx.Err()
	case <-p.ctx.Done():
		return nil, nil, p.failure()
	}
	c.mu.Lock()
	reply, accepted, err := c.reply, c.accepted, c.err
	c.mu.Unlock()
	if err != nil {
		p.remove(c)
		return nil, nil, err
	}
	if !accepted {
		c.discard(ErrRefused)
		return nil, reply, ErrRefused
	}
	return c, reply, nil
}

func (p *Path) failure() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.err
}

func (p *Path) newConnLocked(id uint64) *Conn {
	c := &Conn{path: p, id: id, changed: make(chan struct{}), class: Ordinary}
	c.window = p.cfg.Budget.take(p.cfg.Window, minWindow)
	c.granted = uint64(c.window)
	c.out = p.pickLocked(Ordinary)
	if c.out != nil {
		c.out.users++
	}
	p.conns[id] = c
	return c
}

func (p *Path) lookup(id uint64) *Conn {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.conns[id]
}

func (p *Path) remove(c *Conn) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.conns[c.id] != c {
		return
	}
	delete(p.conns, c.id)
	delete(p.credits, c.id)
	if !p.opens(c.id) {
		p.inbound--
	}
	if c.out != nil {
		c.out.users--
		c.out = nil
	}
}

// send queues one control record.
func (p *Path) send(b []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.queueLocked(b)
}

func (p *Path) queueLocked(b []byte) {
	// What is said while no stream is attached is told again by the resume.
	if p.err != nil || len(p.queue) > maxQueued || p.cfg.Lost != nil && len(p.streams) == 0 {
		return
	}
	if len(p.queue) == maxQueued {
		p.cfg.Logf("forward: path ended: %d control records unread by the peer", maxQueued)
		go p.fail(errors.New("forward: control stream not read"))
	}
	p.queue = append(p.queue, b)
	p.signal()
}

// credit queues the newest position of a connection; older ones unsent are
// replaced.
func (p *Path) credit(id, at uint64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		return
	}
	p.credits[id] = at
	p.signal()
}

// ack queues how far a connection has received. Without now it goes with
// whatever is sent next, or after ackDelay.
func (p *Path) ack(id, at uint64, now bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		return
	}
	p.acks[id] = max(p.acks[id], at)
	if now {
		p.signal()
		return
	}
	if !p.ackArmed {
		p.ackArmed = true
		time.AfterFunc(ackDelay, func() {
			p.mu.Lock()
			defer p.mu.Unlock()
			p.ackArmed = false
			p.signal()
		})
	}
}

func (p *Path) signal() {
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

// writeControl is the only writer of the control stream, so no read loop or
// reader of a connection ever waits for it.
func (p *Path) writeControl(s *stream) {
	defer p.loops.Done()
	for {
		select {
		case <-p.wake:
		case <-s.gone:
			return
		case <-p.ctx.Done():
			return
		}
		p.mu.Lock()
		select {
		case <-s.gone:
			// The wake was for the stream that took this one's place.
			p.signal()
			p.mu.Unlock()
			return
		default:
		}
		var batch []byte
		for _, b := range p.queue {
			batch = append(batch, b...)
		}
		ids := make([]uint64, 0, len(p.credits))
		for id := range p.credits {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		for _, id := range ids {
			batch = append(batch, encode(recordCredit, id, position(p.credits[id]), nil)...)
		}
		ids = ids[:0]
		for id := range p.acks {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		for _, id := range ids {
			batch = append(batch, encode(recordAck, id, position(p.acks[id]), nil)...)
		}
		p.queue, p.credits, p.acks = nil, map[uint64]uint64{}, map[uint64]uint64{}
		p.mu.Unlock()
		if len(batch) == 0 {
			continue
		}
		s.write.Lock()
		_, err := s.rw.Write(batch)
		s.write.Unlock()
		if err != nil {
			p.lost(s.attachment, fmt.Errorf("forward: control stream: %w", err))
			return
		}
	}
}

func (p *Path) read(s *stream) {
	defer p.loops.Done()
	r := bufio.NewReaderSize(s.rw, 32<<10)
	header := make([]byte, headerBytes)
	for {
		rec, err := readRecord(r, header)
		if err == nil && (s.class == Control) == (rec.kind == recordData) {
			err = errRecord
		}
		if err == nil && rec.kind == recordResume {
			// A list sent on a replaced stream no longer holds.
			if at, _ := p.Attached(); at == s.attachment {
				err = p.resumed(rec)
			}
		} else if err == nil {
			err = p.handle(rec)
		}
		if errors.Is(err, errRecord) {
			if p.failure() == nil {
				p.cfg.Logf("forward: path ended: %v", err)
			}
			p.fail(err)
			return
		}
		if err != nil {
			p.lost(s.attachment, err)
			return
		}
	}
}

// handle applies one record. An error breaks the path; a fault of one
// connection resets that connection only.
func (p *Path) handle(rec record) error {
	if rec.kind == recordOpen {
		return p.opened(rec)
	}
	c := p.lookup(rec.id)
	if c == nil {
		return nil // closed here; the peer has not heard yet
	}
	switch rec.kind {
	case recordAnswer:
		c.answer(rec.payload[0] == 1, int64(binary.BigEndian.Uint32(rec.payload[1:])), rec.payload[5:])
	case recordCredit:
		c.allow(binary.BigEndian.Uint64(rec.payload))
	case recordAck:
		if why := c.ack(binary.BigEndian.Uint64(rec.payload)); why != "" {
			p.cfg.Logf("forward: connection %d reset: %s", c.id, why)
			c.reset(why)
		}
	case recordData:
		if why := c.receive(binary.BigEndian.Uint64(rec.payload), rec.payload[8:]); why != "" {
			p.cfg.Logf("forward: connection %d reset: %s", c.id, why)
			c.reset(why)
		}
	case recordEnd:
		if why := c.end(binary.BigEndian.Uint64(rec.payload)); why != "" {
			p.cfg.Logf("forward: connection %d reset: %s", c.id, why)
			c.reset(why)
		}
	case recordStop:
		c.stopped()
	case recordReset:
		c.discard(fmt.Errorf("%w by peer: %s", ErrReset, rec.payload))
	case recordMove:
		c.move(Class(rec.payload[0]))
	}
	return nil
}

func (p *Path) opened(rec record) error {
	mine := p.opens(rec.id)
	p.mu.Lock()
	if p.err != nil {
		p.mu.Unlock()
		return nil
	}
	if mine {
		p.mu.Unlock()
		return errRecord
	}
	if p.conns[rec.id] != nil || rec.id <= p.high && p.cfg.Lost != nil {
		// A resume may repeat an open that was on its way.
		p.mu.Unlock()
		if p.cfg.Lost != nil {
			return nil
		}
		return errRecord
	}
	p.high = max(p.high, rec.id)
	if p.cfg.Accept == nil || p.inbound >= p.cfg.MaxConns || p.pickLocked(Ordinary) == nil {
		why := "not served"
		if p.cfg.Accept != nil {
			why = ErrBusy.Error()
			if p.pickLocked(Ordinary) == nil {
				why = ErrNoStream.Error()
			}
		}
		p.queueLocked(encode(recordReset, rec.id, []byte(why), nil))
		changed := p.refusing != why
		p.refusing = why
		p.mu.Unlock()
		if changed {
			p.cfg.Logf("forward: opens refused: %s", why)
		}
		return nil
	}
	ended := p.refusing
	p.refusing = ""
	p.inbound++
	c := p.newConnLocked(rec.id)
	c.request = rec.payload[4:]
	p.mu.Unlock()
	if ended != "" {
		p.cfg.Logf("forward: opens accepted again, were refused: %s", ended)
	}
	c.allow(uint64(binary.BigEndian.Uint32(rec.payload)))
	// The handler may dial; the read loop never waits for it.
	go func() {
		reply, serve := p.cfg.Accept(c.context(), rec.payload[4:])
		if len(reply) > MaxBody {
			reply, serve = nil, nil
		}
		head := []byte{0, 0, 0, 0, 0}
		if serve != nil {
			head[0] = 1
		}
		binary.BigEndian.PutUint32(head[1:], uint32(c.reserved()))
		if c.failed() != nil {
			if serve != nil {
				serve(c)
			}
			return
		}
		answer := encode(recordAnswer, c.id, head, reply)
		c.mu.Lock()
		c.answerRecord = answer
		c.mu.Unlock()
		p.send(answer)
		if serve == nil {
			c.discard(ErrRefused)
			return
		}
		serve(c)
	}()
	return nil
}

// Crowded reports that the class has fewer than limit streams attached and
// each of them already sends for at least users connections.
func (p *Path) Crowded(class Class, users, limit int) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, s := range p.streams {
		if s.class != class {
			continue
		}
		if s.users < users {
			return false
		}
		n++
	}
	return n > 0 && n < limit
}
