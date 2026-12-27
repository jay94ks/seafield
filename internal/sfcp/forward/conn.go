// SPDX-License-Identifier: Apache-2.0

package forward

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"sync"
	"time"
)

// maxAhead bounds the separate runs of data waiting for their turn. Runs that
// touch are joined, so only changes of stream leave gaps.
const maxAhead = 128

// segment is data that arrived ahead of its turn.
type segment struct {
	at   uint64
	data []byte
}

// Conn is one application connection on a path. Read and Write may run at the
// same time; each direction ends on its own.
type Conn struct {
	path *Path
	id   uint64

	// writing keeps the data of concurrent writers in order.
	writing sync.Mutex

	// mu is taken before path.mu, never while path.mu is held.
	mu      sync.Mutex
	changed chan struct{} // closed and replaced on every change
	cancel  context.CancelFunc
	ctx     context.Context
	err     error // the connection is gone

	// Opening.
	answered chan struct{}
	accepted bool
	reply    []byte

	// Receiving: next is the position expected, taken the position the reader
	// has reached, granted how far the peer may send.
	chunks               [][]byte
	ahead                []segment
	next, taken, granted uint64
	window               int64 // reserved in the budget
	grownAt              time.Time
	finalAt              uint64
	finished             bool // the peer named its end

	// What a resume repeats: the open of the end that opened, or the request
	// and the answer of the end that accepted.
	openRecord, answerRecord, request []byte
	ackSent                           uint64

	// Sending: sent is the next position, allowed how far the peer permits.
	// kept holds the records past acked, and keptRoom is reserved for them.
	sent, allowed       uint64
	acked               uint64
	kept                []sentRecord
	keptBytes, keptRoom int64
	writeClosed         bool
	peerStopped         bool
	closed              bool
	readBy, writeBy     time.Time
	class               Class
	out                 *stream // guarded by path.mu
}

func (c *Conn) signalLocked() {
	close(c.changed)
	c.changed = make(chan struct{})
}

// context ends when the connection is gone, for the handler's dial.
func (c *Conn) context() context.Context {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ctx == nil {
		c.ctx, c.cancel = context.WithCancel(c.path.ctx)
		if c.err != nil {
			c.cancel()
		}
	}
	return c.ctx
}

func (c *Conn) reserved() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.window
}

func (c *Conn) failed() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// abort makes every pending and later call fail and frees the buffers.
func (c *Conn) abort(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return
	}
	c.err = err
	for i := range c.kept {
		c.kept[i].leave()
	}
	c.chunks, c.ahead, c.kept = nil, nil, nil
	c.keptBytes = 0
	c.releaseLocked()
	if c.cancel != nil {
		c.cancel()
	}
	if c.answered != nil {
		select {
		case <-c.answered:
		default:
			close(c.answered)
		}
	}
	c.signalLocked()
}

func (c *Conn) releaseLocked() {
	c.path.cfg.Budget.give(c.window + c.keptRoom)
	c.window, c.keptRoom = 0, 0
}

// roomLocked reserves room to keep a record of up to n bytes of data, and
// returns how much of it may be sent now. The first bytes are always allowed.
func (c *Conn) roomLocked(n int) int {
	need := c.keptBytes + int64(n) + headerBytes + 8
	if need > c.keptRoom {
		c.keptRoom += c.path.cfg.Budget.take(need-c.keptRoom, max(0, min(need, minWindow)-c.keptRoom))
	}
	return int(max(0, c.keptRoom-c.keptBytes-headerBytes-8))
}

// forgetLocked drops the records the peer has.
func (c *Conn) forgetLocked(upTo uint64) {
	n := 0
	for n < len(c.kept) && c.kept[n].end <= upTo {
		c.keptBytes -= int64(len(c.kept[n].b))
		c.kept[n].leave()
		n++
	}
	if n == 0 {
		return
	}
	c.kept = slices.Delete(c.kept, 0, n)
	if give := c.keptRoom - c.keptBytes; c.keptBytes == 0 || give > 4*maxChunk {
		c.path.cfg.Budget.give(give)
		c.keptRoom = c.keptBytes
	}
	c.signalLocked()
}

// ackedLocked takes the peer's word for how far it has received; the end of
// this direction counts as one position.
func (c *Conn) ackedLocked(at uint64) string {
	last := c.sent
	if c.writeClosed {
		last++
	}
	switch {
	case at > last:
		return "acknowledged what was not sent"
	case at <= c.acked:
		return ""
	}
	c.acked = at
	c.forgetLocked(at)
	return ""
}

func (c *Conn) ack(at uint64) string {
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		return ""
	}
	why := c.ackedLocked(at)
	c.mu.Unlock()
	c.settle()
	return why
}

// settle forgets a closed connection once the peer needs nothing more of it.
func (c *Conn) settle() {
	c.mu.Lock()
	done := c.closed && c.err == nil && (c.peerStopped || c.acked > c.sent)
	c.mu.Unlock()
	if done {
		c.discard(ErrClosed)
	}
}

// complete reports that all of the peer's direction has arrived.
func (c *Conn) complete() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err == nil && c.finished && c.next == c.finalAt
}

// state is what this end tells the peer in a resume; false once the connection
// is gone.
func (c *Conn) state() (peerState, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return peerState{}, false
	}
	s := peerState{id: c.id, received: c.next, allowed: c.granted}
	if c.finished && c.next == c.finalAt {
		s.received++
	}
	if c.closed {
		s.flags |= resumeStopped
	}
	answered := c.answerRecord != nil
	if c.answered != nil {
		select {
		case <-c.answered:
			answered = true
		default:
		}
	}
	if answered {
		s.flags |= resumeAnswered
	}
	if c.class == Realtime {
		s.flags |= resumeRealtime
	}
	return s, true
}

// resume takes the peer's state of the connection after the path resumed. A
// non-empty result names what cannot be right.
func (c *Conn) resume(e peerState) string {
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		return ""
	}
	// The list is as of when it was read: an ACK of what arrived since may
	// have come ahead of it.
	if why := c.ackedLocked(e.received); why != "" {
		c.mu.Unlock()
		return why
	}
	if e.allowed > c.allowed {
		c.allowed = e.allowed
	}
	if e.flags&resumeStopped != 0 {
		c.peerStopped = true
		c.forgetLocked(c.sent)
	}
	var answer []byte
	if e.flags&resumeAnswered == 0 {
		answer = c.answerRecord
	}
	class := c.class
	c.signalLocked()
	c.mu.Unlock()
	if e.flags&resumeRealtime != 0 {
		class = Realtime
	}
	c.move(class)
	if answer != nil {
		c.path.send(answer)
	}
	c.settle()
	return ""
}

// unacked is the state resend needs when the peer has not told its own.
func (c *Conn) unacked() peerState {
	c.mu.Lock()
	defer c.mu.Unlock()
	return peerState{id: c.id, received: c.acked}
}

// resend sends again what the peer has not received.
func (c *Conn) resend(e peerState) {
	c.mu.Lock()
	records := slices.Clone(c.kept)
	ended, sent := c.writeClosed && e.received <= c.sent, c.sent
	c.mu.Unlock()
	for _, r := range records {
		if r.end <= e.received {
			continue
		}
		s := c.pick()
		if s == nil {
			return // lost again; the next resume sends it
		}
		c.sending(r.at, s)
		if err := c.write(s, r.at, r.b); err != nil {
			c.path.lost(s.attachment, fmt.Errorf("forward: data stream: %w", err))
			return
		}
	}
	if ended {
		c.path.send(encode(recordEnd, c.id, position(sent), nil))
	}
}

// reopen asks again for a connection whose open did not arrive.
func (c *Conn) reopen() {
	c.mu.Lock()
	open := c.openRecord
	c.mu.Unlock()
	c.path.send(open)
}

// stream is the one the connection sends data on; nil while none is attached.
func (c *Conn) stream() *stream {
	p := c.path
	c.mu.Lock()
	class := c.class
	c.mu.Unlock()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.conns[c.id] != c {
		return nil
	}
	if c.out == nil {
		if c.out = p.pickLocked(class); c.out == nil {
			c.out = p.pickLocked(Ordinary)
		}
		if c.out != nil {
			c.out.users++
		}
	}
	return c.out
}

// pick is the stream the next record goes on.
func (c *Conn) pick() *stream {
	home := c.stream()
	if home == nil {
		return nil
	}
	p := c.path
	p.mu.Lock()
	links, alone := p.linksLocked(home.class), len(p.live) == 1
	p.mu.Unlock()
	if links != nil {
		return quickest(links)
	}
	if alone && p.cfg.Full != nil && p.cfg.Link != nil {
		if _, window := p.cfg.Link(home.attachment); home.load.Load() >= window {
			p.cfg.Full()
		}
	}
	return home
}

// sending notes that the kept record at this position goes on s.
func (c *Conn) sending(at uint64, s *stream) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if i := slices.IndexFunc(c.kept, func(r sentRecord) bool { return r.at == at }); i >= 0 {
		c.kept[i].on(s)
	}
}

// again sends a second time, on the quickest attachment, what has waited long
// on a slower one, oldest first and no more than that attachment's window at
// once. The slower one stays charged with it until it is acknowledged, so it
// takes no more meanwhile.
func (c *Conn) again() {
	p := c.path
	c.mu.Lock()
	if c.err != nil || len(c.kept) == 0 {
		c.mu.Unlock()
		return
	}
	class := c.class
	p.mu.Lock()
	links := p.linksLocked(class)
	p.mu.Unlock()
	if links == nil {
		c.mu.Unlock()
		return
	}
	// Its count does not gate this: what it delivered behind a held up piece
	// is unacknowledged because of that piece.
	best, room := links[0], max(links[0].window, maxChunk)
	wait := max(heldUpAfter, 3*best.rtt)
	var held []sentRecord
	for i := range c.kept {
		r := &c.kept[i]
		if room <= 0 {
			break
		}
		if r.again || r.load == nil || r.via == best.s.attachment || time.Since(r.sent) < wait {
			continue
		}
		r.again = true
		room -= int64(len(r.b))
		held = append(held, *r)
	}
	c.mu.Unlock()
	for _, r := range held {
		if err := c.write(best.s, r.at, r.b); err != nil {
			p.lost(best.s.attachment, fmt.Errorf("forward: data stream: %w", err))
			return
		}
	}
}

// write puts one data record on s, behind other connections' records.
func (c *Conn) write(s *stream, at uint64, record []byte) error {
	if at >= shortConn {
		s.bulk.Lock()
		defer s.bulk.Unlock()
	}
	s.write.Lock()
	defer s.write.Unlock()
	_, err := s.rw.Write(record)
	return err
}

// discard aborts and forgets the connection without telling the peer.
func (c *Conn) discard(err error) {
	c.path.remove(c)
	c.abort(err)
}

// reset aborts the connection at both ends.
func (c *Conn) reset(why string) {
	if len(why) > maxReason {
		why = why[:maxReason]
	}
	c.path.send(encode(recordReset, c.id, []byte(why), nil))
	c.discard(fmt.Errorf("%w: %s", ErrReset, why))
}

func (c *Conn) answer(accepted bool, window int64, reply []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.answered == nil || c.err != nil {
		return
	}
	select {
	case <-c.answered:
		return
	default:
	}
	c.accepted, c.reply = accepted, reply
	c.allowed = max(c.allowed, uint64(window))
	close(c.answered)
}

func (c *Conn) allow(at uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if at > c.allowed {
		c.allowed = at
		c.signalLocked()
	}
}

// receive places data by its position. It never blocks: the peer may only
// send into room granted to it. What arrived before is dropped. A non-empty
// result names the fault.
func (c *Conn) receive(at uint64, data []byte) string {
	c.mu.Lock()
	end := at + uint64(len(data))
	why := ""
	switch {
	case c.err != nil || c.closed || end <= c.next:
		c.mu.Unlock()
		return ""
	case end > c.granted || end < at:
		why = "sent past its allowance"
	case c.finished && end > c.finalAt:
		why = "sent past its end"
	case at < c.next:
		data, at = data[c.next-at:], c.next
	}
	if why == "" && (at > c.next || len(c.ahead) > 0) {
		why = c.holdLocked(at, data)
		for why == "" && len(c.ahead) > 0 && c.ahead[0].at <= c.next {
			if s := c.ahead[0]; s.at+uint64(len(s.data)) > c.next {
				c.appendLocked(s.data[c.next-s.at:])
				c.signalLocked()
			}
			c.ahead = slices.Delete(c.ahead, 0, 1)
		}
	} else if why == "" {
		c.appendLocked(data)
		c.signalLocked()
	}
	ack, now := c.receivedLocked()
	c.mu.Unlock()
	if ack != 0 {
		c.path.ack(c.id, ack, now)
	}
	return why
}

// receivedLocked returns what to acknowledge, and whether at once.
func (c *Conn) receivedLocked() (uint64, bool) {
	at := c.next
	if c.finished && c.next == c.finalAt {
		at++
	}
	if at <= c.ackSent {
		return 0, false
	}
	now := at-c.ackSent >= ackEvery || at > c.next
	if now {
		c.ackSent = at
	}
	return at, now
}

// holdLocked keeps the parts of data ahead of its turn that are not held yet,
// joining runs that touch, so held data costs no more than the allowance.
func (c *Conn) holdLocked(at uint64, data []byte) string {
	i, _ := slices.BinarySearchFunc(c.ahead, at, func(s segment, at uint64) int {
		return cmp.Compare(s.at+uint64(len(s.data)), at+1)
	})
	for len(data) > 0 {
		n := len(data)
		if i < len(c.ahead) {
			s := c.ahead[i]
			if s.at <= at {
				skip := int(min(uint64(n), s.at+uint64(len(s.data))-at))
				data, at = data[skip:], at+uint64(skip)
				i++
				continue
			}
			n = int(min(uint64(n), s.at-at))
		}
		if i > 0 && c.ahead[i-1].at+uint64(len(c.ahead[i-1].data)) == at {
			c.ahead[i-1].data = append(c.ahead[i-1].data, data[:n]...)
		} else {
			if len(c.ahead) >= maxAhead {
				return "left too many gaps"
			}
			c.ahead = slices.Insert(c.ahead, i, segment{at, slices.Clone(data[:n])})
			i++
		}
		data, at = data[n:], at+uint64(n)
		if i < len(c.ahead) && c.ahead[i-1].at+uint64(len(c.ahead[i-1].data)) == c.ahead[i].at {
			c.ahead[i-1].data = append(c.ahead[i-1].data, c.ahead[i].data...)
			c.ahead = slices.Delete(c.ahead, i, i+1)
		}
	}
	return ""
}

// appendLocked queues data in order, joining small pieces so many short
// records cost no more memory than their bytes.
func (c *Conn) appendLocked(data []byte) {
	c.next += uint64(len(data))
	if n := len(c.chunks); n > 0 && len(c.chunks[n-1])+len(data) <= maxChunk {
		c.chunks[n-1] = append(c.chunks[n-1], data...)
		return
	}
	c.chunks = append(c.chunks, slices.Clone(data))
}

func (c *Conn) end(at uint64) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	held := c.next
	if n := len(c.ahead); n > 0 {
		held = c.ahead[n-1].at + uint64(len(c.ahead[n-1].data))
	}
	if at < held || (c.finished && at != c.finalAt) || at > c.granted {
		return "named an impossible end"
	}
	c.finished, c.finalAt = true, at
	c.signalLocked()
	if ack, now := c.receivedLocked(); ack != 0 {
		c.path.ack(c.id, ack, now)
	}
	return ""
}

func (c *Conn) stopped() {
	c.mu.Lock()
	c.peerStopped = true
	if c.err == nil {
		c.forgetLocked(c.sent)
	}
	c.signalLocked()
	c.mu.Unlock()
	c.settle()
}

// wait releases c.mu until something changes or the deadline passes, and
// takes it again.
func (c *Conn) wait(deadline time.Time) error {
	changed := c.changed
	c.mu.Unlock()
	defer c.mu.Lock()
	if deadline.IsZero() {
		<-changed
		return nil
	}
	left := time.Until(deadline)
	if left <= 0 {
		return os.ErrDeadlineExceeded
	}
	timer := time.NewTimer(left)
	defer timer.Stop()
	select {
	case <-changed:
		return nil
	case <-timer.C:
		return os.ErrDeadlineExceeded
	}
}

func (c *Conn) Read(b []byte) (int, error) {
	c.mu.Lock()
	for {
		switch {
		case c.err != nil:
			err := c.err
			c.mu.Unlock()
			return 0, err
		case c.closed:
			c.mu.Unlock()
			return 0, ErrClosed
		case !c.readBy.IsZero() && !time.Now().Before(c.readBy):
			c.mu.Unlock()
			return 0, os.ErrDeadlineExceeded
		case len(b) == 0:
			c.mu.Unlock()
			return 0, nil
		}
		if len(c.chunks) > 0 {
			break
		}
		if c.finished && c.taken == c.finalAt {
			c.mu.Unlock()
			return 0, io.EOF
		}
		if err := c.wait(c.readBy); err != nil {
			c.mu.Unlock()
			return 0, err
		}
	}
	n := 0
	for n < len(b) && len(c.chunks) > 0 {
		m := copy(b[n:], c.chunks[0])
		n += m
		if m == len(c.chunks[0]) {
			c.chunks = slices.Delete(c.chunks, 0, 1)
		} else {
			c.chunks[0] = c.chunks[0][m:]
		}
	}
	c.taken += uint64(n)
	at := c.grantLocked()
	c.mu.Unlock()
	if at != 0 {
		c.path.credit(c.id, at)
	}
	return n, nil
}

// grantLocked extends the peer's allowance once a quarter of the window has
// been read; it returns the new position, or zero. A connection read faster
// than its window per few round trips gets a larger window.
func (c *Conn) grantLocked() uint64 {
	if c.closed || c.finished || int64(c.taken)+c.window-int64(c.granted) < c.window/4 {
		return 0
	}
	cfg := &c.path.cfg
	want := cfg.Window
	// A realtime connection gets no more than it starts with, and what the
	// opening end sends on it waits there, not here.
	if c.class == Realtime && !c.path.opens(c.id) {
		want = minWindow
	}
	if c.class == Ordinary {
		now := time.Now()
		var rtt time.Duration
		if cfg.RTT != nil {
			rtt = cfg.RTT()
		}
		want = max(c.window, cfg.Window)
		if rtt > 0 && now.Sub(c.grownAt) < 4*rtt {
			want = min(2*c.window, cfg.MaxWindow)
		}
		c.grownAt = now
	}
	switch {
	case want > c.window:
		c.window += cfg.Budget.take(want-c.window, 0)
	case want < c.window:
		// The window shrinks only past what was already promised.
		if int64(c.granted-c.taken) > want {
			return 0
		}
		cfg.Budget.give(c.window - want)
		c.window = want
	}
	at := c.taken + uint64(c.window)
	if at <= c.granted {
		return 0
	}
	c.granted = at
	return at
}

func (c *Conn) writeErrorLocked() error {
	switch {
	case c.err != nil:
		return c.err
	case c.closed || c.writeClosed:
		return ErrClosed
	case c.peerStopped:
		return ErrStopped
	case !c.writeBy.IsZero() && !time.Now().Before(c.writeBy):
		return os.ErrDeadlineExceeded
	}
	return nil
}

// Write sends b as the peer allows. A write deadline bounds the wait for
// allowance; a chunk already handed to the shared stream is sent.
func (c *Conn) Write(b []byte) (int, error) {
	c.writing.Lock()
	defer c.writing.Unlock()
	written := 0
	for written < len(b) {
		c.mu.Lock()
		room := 0
		for {
			if err := c.writeErrorLocked(); err != nil {
				c.mu.Unlock()
				return written, err
			}
			if c.allowed > c.sent {
				if room = c.roomLocked(min(len(b)-written, maxChunk)); room > 0 {
					break
				}
			}
			if err := c.wait(c.writeBy); err != nil {
				c.mu.Unlock()
				return written, err
			}
		}
		c.mu.Unlock()

		s := c.pick()
		chunk := uint64(maxChunk)
		c.path.mu.Lock()
		if s != nil && s.users > 1 {
			chunk = sharedChunk
		}
		gone := c.path.conns[c.id] != c
		c.path.mu.Unlock()
		if gone {
			return written, ErrClosed
		}
		c.mu.Lock()
		if err := c.writeErrorLocked(); err != nil {
			c.mu.Unlock()
			return written, err
		}
		// Only this writer moves sent, and allowed only grows.
		n := int(min(uint64(len(b)-written), c.allowed-c.sent, chunk, uint64(room)))
		at := c.sent
		record := encode(recordData, c.id, position(at), b[written:written+n])
		c.sent += uint64(n)
		c.kept = append(c.kept, sentRecord{at: at, end: c.sent, b: record})
		if s != nil {
			c.kept[len(c.kept)-1].on(s)
		}
		c.keptBytes += int64(len(record))
		c.mu.Unlock()
		// Without a stream the record waits for the path to resume.
		if s != nil {
			if err := c.write(s, at, record); err != nil {
				c.path.lost(s.attachment, fmt.Errorf("forward: data stream: %w", err))
				if c.path.failure() != nil {
					return written, err
				}
			}
		}
		written += n
	}
	return written, nil
}

// CloseWrite ends this direction; the peer reads what was written, then EOF.
func (c *Conn) CloseWrite() error {
	c.writing.Lock()
	defer c.writing.Unlock()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil || c.writeClosed {
		return c.err
	}
	c.writeClosed = true
	c.path.send(encode(recordEnd, c.id, position(c.sent), nil))
	return nil
}

// Close ends both directions. What was written still arrives.
func (c *Conn) Close() error {
	c.mu.Lock()
	if c.err != nil || c.closed {
		c.mu.Unlock()
		return nil
	}
	// closed also releases a Write waiting for allowance, which holds
	// c.writing.
	c.closed = true
	ended, stop := c.writeClosed, !c.finished || c.taken != c.finalAt
	c.writeClosed = true
	c.signalLocked()
	c.mu.Unlock()
	c.writing.Lock() // a chunk on its way keeps its place before the end
	at := c.sent
	c.writing.Unlock()
	if !ended {
		c.path.send(encode(recordEnd, c.id, position(at), nil))
	}
	if stop {
		c.path.send(encode(recordStop, c.id, nil, nil))
	}
	// What was sent stays until the peer has it.
	c.mu.Lock()
	if c.err == nil {
		c.chunks, c.ahead = nil, nil
		c.path.cfg.Budget.give(c.window)
		c.window = 0
		if c.cancel != nil {
			c.cancel()
		}
		c.signalLocked()
	}
	c.mu.Unlock()
	c.settle()
	return nil
}

// SetRealtime moves the connection to the realtime pool at both ends and
// holds its window at the starting size. Without a realtime stream it stays
// where it is.
func (c *Conn) SetRealtime() {
	c.path.send(encode(recordMove, c.id, []byte{byte(Realtime)}, nil))
	c.move(Realtime)
}

// SetOrdinary moves the connection back, for the next request on it.
func (c *Conn) SetOrdinary() {
	c.mu.Lock()
	ordinary := c.class == Ordinary
	c.mu.Unlock()
	if ordinary {
		return
	}
	c.path.send(encode(recordMove, c.id, []byte{byte(Ordinary)}, nil))
	c.move(Ordinary)
}

// move changes the pool this end sends on. Data already sent keeps its
// position, so it does not matter which stream arrives first.
func (c *Conn) move(class Class) {
	if class != Ordinary && class != Realtime {
		return
	}
	c.mu.Lock()
	c.class = class
	c.mu.Unlock()
	p := c.path
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.conns[c.id] != c || (c.out != nil && c.out.class == class) {
		return
	}
	if next := p.pickLocked(class); next != nil {
		if c.out != nil {
			c.out.users--
		}
		next.users++
		c.out = next
	}
}

// SetDeadline sets both deadlines; the zero time clears them.
func (c *Conn) SetDeadline(t time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.readBy, c.writeBy = t, t
	c.signalLocked()
	return nil
}

func (c *Conn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.readBy = t
	c.signalLocked()
	return nil
}

func (c *Conn) SetWriteDeadline(t time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.writeBy = t
	c.signalLocked()
	return nil
}

// Abort ends the connection at both ends; unread data is lost.
func (c *Conn) Abort(reason string) {
	c.mu.Lock()
	over := c.err != nil || c.closed
	c.mu.Unlock()
	if !over {
		c.reset(reason)
	}
}
