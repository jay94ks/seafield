// SPDX-License-Identifier: Apache-2.0

package forward

import (
	"cmp"
	"encoding/binary"
	"fmt"
	"io"
	"maps"
	"slices"
	"sync/atomic"
	"time"
)

// A path outlives its streams when Config.Lost is set: losing one detaches
// them all, and streams of a later attachment carry the connections on. Each
// end keeps what it sent until the peer acknowledged it, then the two ends
// tell each other, in resume records, where every connection stands.

const (
	// ackEvery is how much arrives before it is acknowledged at once; less
	// is acknowledged after ackDelay without more.
	ackEvery = minWindow / 2
	ackDelay = 100 * time.Millisecond
	// resumeEntry is id(8) received(8) allowed(8) flags(1).
	resumeEntry     = 25
	resumePerRecord = 256
)

const (
	resumeStopped  uint8 = 1 << iota // the sender reads no more
	resumeAnswered                   // the sender has, or has sent, the answer
	resumeRealtime
)

// sentRecord is a data record kept until its bytes are acknowledged.
type sentRecord struct {
	at, end uint64
	b       []byte
	// sent is when and on which attachment it went; load is that
	// attachment's count, and again marks that a second copy went.
	sent  time.Time
	via   uint64
	load  *atomic.Int64
	again bool
}

// on notes that the record goes on s now.
func (r *sentRecord) on(s *stream) {
	r.leave()
	r.sent, r.via, r.load, r.again = time.Now(), s.attachment, s.load, false
	r.load.Add(int64(len(r.b)))
}

func (r *sentRecord) leave() {
	if r.load != nil {
		r.load.Add(-int64(len(r.b)))
		r.load = nil
	}
}

// peerState is one entry of a resume list.
type peerState struct {
	id, received, allowed uint64
	flags                 uint8
}

// AttachAt is AttachWith for the given attachment. One later than the newest
// replaces every other; one that Join added takes further streams; a stream of
// any other is refused. The channel is closed once the path no longer uses rw.
func (p *Path) AttachAt(attachment uint64, class Class, rw io.ReadWriteCloser, first []byte) (<-chan struct{}, error) {
	p.mu.Lock()
	if p.err != nil {
		p.mu.Unlock()
		return nil, p.err
	}
	var old []*stream
	if attachment > p.attachment {
		old = p.detachLocked(func(*stream) bool { return true })
		p.attachment, p.live = attachment, map[uint64]bool{attachment: true}
		p.queue, p.credits, p.acks = nil, map[uint64]uint64{}, map[uint64]uint64{}
		p.resume = nil
	}
	p.mu.Unlock()
	closeStreams(old)
	p.left(old)
	return p.attach(attachment, class, rw, first)
}

// Join adds an attachment beside those in use, for a resumable path. held
// names the ones the peer still has: the others are dropped, so none that only
// this end still has can take data.
func (p *Path) Join(attachment uint64, held []uint64) error {
	p.mu.Lock()
	if p.err != nil {
		p.mu.Unlock()
		return p.err
	}
	if p.live[attachment] && p.cfg.Lost != nil {
		p.mu.Unlock()
		return nil // another stream of it joined it
	}
	if attachment <= p.attachment || p.cfg.Lost == nil {
		p.mu.Unlock()
		return errStale
	}
	var drop []uint64
	for a := range p.live {
		if !slices.Contains(held, a) {
			drop = append(drop, a)
		}
	}
	p.attachment = attachment
	p.live[attachment] = true
	p.mu.Unlock()
	slices.Sort(drop)
	for _, a := range drop {
		p.drop(a)
	}
	return nil
}

// Drop gives up one attachment of a resumable path.
func (p *Path) Drop(attachment uint64) { p.drop(attachment) }

// Held lists the attachments that have streams, oldest first.
func (p *Path) Held() []uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []uint64
	for _, s := range p.streams {
		if !slices.Contains(out, s.attachment) {
			out = append(out, s.attachment)
		}
	}
	slices.Sort(out)
	return out
}

// Oldest is the lowest attachment number that has a stream, or had one last.
// It takes no lock.
func (p *Path) Oldest() uint64 { return p.oldest.Load() }

func (p *Path) noteOldestLocked() {
	if len(p.streams) == 0 {
		return
	}
	low := p.streams[0].attachment
	for _, s := range p.streams[1:] {
		low = min(low, s.attachment)
	}
	p.oldest.Store(low)
}

// left reports the attachments of old that have no stream any more.
func (p *Path) left(old []*stream) {
	if p.cfg.Left == nil {
		return
	}
	held := p.Held()
	var told []uint64
	for _, s := range old {
		if !slices.Contains(held, s.attachment) && !slices.Contains(told, s.attachment) {
			told = append(told, s.attachment)
			p.cfg.Left(s.attachment)
		}
	}
}

// Attaches counts the streams attached so far: it did not change while
// nothing new was attached.
func (p *Path) Attaches() uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.attaches
}

// Busy reports whether a connection sends on a stream of the attachment, or
// data sent on one is not yet acknowledged.
func (p *Path) Busy(attachment uint64) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, s := range p.streams {
		if s.attachment == attachment && (s.users > 0 || s.load != nil && s.load.Load() > 0) {
			return true
		}
	}
	return false
}

// detachLocked takes the matching streams off the path.
func (p *Path) detachLocked(match func(*stream) bool) []*stream {
	var old, kept []*stream
	for _, s := range p.streams {
		if match(s) {
			old = append(old, s)
		} else {
			kept = append(kept, s)
		}
	}
	p.streams = kept
	p.noteOldestLocked()
	for _, c := range p.conns {
		if c.out != nil && match(c.out) {
			c.out.users--
			c.out = nil
		}
	}
	for _, s := range old {
		close(s.gone)
	}
	return old
}

func closeStreams(streams []*stream) {
	for _, s := range streams {
		_ = s.rw.Close()
	}
}

// drop takes one attachment off the path, and reports whether it was there.
// What it had not delivered goes out again: at once on what is left when the
// control records did not travel on it, else after a resume.
func (p *Path) drop(attachment uint64) bool {
	p.mu.Lock()
	if p.err != nil || !p.live[attachment] {
		p.mu.Unlock()
		return false
	}
	primary := p.primaryLocked()
	moved := primary != nil && primary.attachment == attachment
	delete(p.live, attachment)
	old := p.detachLocked(func(s *stream) bool { return s.attachment == attachment })
	rest := p.primaryLocked() != nil
	var again []*Conn
	if rest && !moved {
		for _, c := range p.conns {
			again = append(again, c)
		}
		slices.SortFunc(again, func(a, b *Conn) int { return cmp.Compare(a.id, b.id) })
		p.loops.Add(1)
	}
	if rest && moved {
		p.signal()
	}
	p.mu.Unlock()
	closeStreams(old)
	p.left(old)
	switch {
	case len(again) > 0 || rest && !moved:
		// Sending waits for the streams, so it is not the caller's work.
		go func() {
			defer p.loops.Done()
			for _, c := range again {
				c.resend(c.unacked())
			}
		}()
	case rest && !p.cfg.Answers:
		p.Resume()
	}
	return true
}

// dropBefore drops the attachments older than the given one.
func (p *Path) dropBefore(attachment uint64) {
	p.mu.Lock()
	var older []uint64
	for a := range p.live {
		if a < attachment {
			older = append(older, a)
		}
	}
	p.mu.Unlock()
	slices.Sort(older)
	for _, a := range older {
		p.drop(a)
	}
}

// lost handles a stream of the given attachment failing: it ends the path, or
// drops that attachment when the path can be resumed.
func (p *Path) lost(attachment uint64, err error) {
	if p.cfg.Lost == nil {
		if p.failure() == nil {
			p.cfg.Logf("forward: path ended: %v", err)
		}
		p.fail(fmt.Errorf("forward: stream lost: %w", err))
		return
	}
	if !p.drop(attachment) {
		return
	}
	p.cfg.Logf("forward: streams of attachment %d lost: %v", attachment, err)
	p.cfg.Lost(attachment)
}

// Fail ends the path and every connection on it for the given reason.
func (p *Path) Fail(reason error) { p.fail(reason) }

// Attached reports the current attachment and whether it has streams.
func (p *Path) Attached() (uint64, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.attachment, len(p.streams) > 0
}

// Conns is the number of connections the path holds.
func (p *Path) Conns() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.conns)
}

// Resume tells the peer where every connection stands. The end that opens
// connections calls it once it has attached new streams; the other answers.
func (p *Path) Resume() {
	p.mu.Lock()
	// high is read with the connections: a newer one counts as not arrived.
	primary, high := p.primaryLocked(), p.high
	conns := slices.Collect(maps.Values(p.conns))
	p.mu.Unlock()
	list := make([]peerState, 0, len(conns))
	for _, c := range conns {
		if e, live := c.state(); live {
			list = append(list, e)
		}
	}
	slices.SortFunc(list, func(a, b peerState) int { return cmp.Compare(a.id, b.id) })
	p.mu.Lock()
	defer p.mu.Unlock()
	// The list was read for the stream it goes on: after a move, the resume
	// of that move tells where things stand.
	if p.primaryLocked() != primary || primary == nil {
		return
	}
	for first := true; first || len(list) > 0; first = false {
		n := min(len(list), resumePerRecord)
		b := make([]byte, 1, 1+n*resumeEntry)
		if n == len(list) {
			b[0] = 1
		}
		for _, e := range list[:n] {
			b = binary.BigEndian.AppendUint64(b, e.id)
			b = binary.BigEndian.AppendUint64(b, e.received)
			b = binary.BigEndian.AppendUint64(b, e.allowed)
			b = append(b, e.flags)
		}
		list = list[n:]
		// The record's number is the highest connection this end knows of:
		// one above it that is not listed has not arrived here yet.
		p.queueLocked(encode(recordResume, high, b, nil))
	}
}

// resumed collects the peer's list and applies it once it is complete.
func (p *Path) resumed(rec record) error {
	body := rec.payload[1:]
	if len(body)%resumeEntry != 0 {
		return errRecord
	}
	p.mu.Lock()
	for ; len(body) > 0; body = body[resumeEntry:] {
		if len(p.resume) >= 2*p.cfg.MaxConns {
			p.mu.Unlock()
			return errRecord
		}
		p.resume = append(p.resume, peerState{id: binary.BigEndian.Uint64(body), received: binary.BigEndian.Uint64(body[8:]), allowed: binary.BigEndian.Uint64(body[16:]), flags: body[24]})
	}
	if rec.payload[0] != 1 {
		p.mu.Unlock()
		return nil
	}
	list := make(map[uint64]peerState, len(p.resume))
	for _, e := range p.resume {
		list[e.id] = e
	}
	p.resume = nil
	conns := make([]*Conn, 0, len(p.conns))
	for _, c := range p.conns {
		conns = append(conns, c)
	}
	slices.SortFunc(conns, func(a, b *Conn) int { return cmp.Compare(a.id, b.id) })
	p.mu.Unlock()

	var again []*Conn
	for _, c := range conns {
		e, listed := list[c.id]
		switch {
		case listed:
			if why := c.resume(e); why != "" {
				p.cfg.Logf("forward: connection %d reset: %s", c.id, why)
				c.reset(why)
				continue
			}
			again = append(again, c)
		case c.id <= rec.id && c.complete():
			// The peer is done with it; what arrived is still to be read.
			c.stopped()
		case c.id <= rec.id:
			c.discard(fmt.Errorf("%w by peer: gone when the path resumed", ErrReset))
		case p.opens(c.id):
			c.reopen()
		}
	}
	if p.cfg.Answers {
		p.Resume()
	}
	// Sending waits for the streams, so it is not the read loop's work.
	p.loops.Add(1)
	go func() {
		defer p.loops.Done()
		keep := make([]*Conn, 0, len(again))
		var waiting []*Conn
		for _, c := range again {
			if p.cfg.Check != nil && c.request != nil {
				switch why := p.cfg.Check(c.request); why {
				case "":
				case Undecided:
					waiting = append(waiting, c)
				default:
					p.cfg.Logf("forward: connection %d reset on resume: %s", c.id, why)
					c.reset(why)
					continue
				}
			}
			keep = append(keep, c)
		}
		if len(waiting) > 0 {
			p.cfg.Logf("forward: %d connections kept, to be judged again", len(waiting))
			p.loops.Add(1)
			go p.judgeLater(waiting)
		}
		for _, c := range keep {
			c.resend(list[c.id])
		}
	}()
	return nil
}

// Undecided is what Check answers when it cannot tell yet. The connection
// goes on and is judged again, and ends if there is still no answer after
// Config.UndecidedFor.
const Undecided = "undecided"

const undecidedEvery = 100 * time.Millisecond

func (p *Path) judgeLater(waiting []*Conn) {
	defer p.loops.Done()
	wait := p.cfg.UndecidedFor
	if wait == 0 {
		wait = 30 * time.Second
	}
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	tick := time.NewTicker(undecidedEvery)
	defer tick.Stop()
	for len(waiting) > 0 {
		expired := false
		select {
		case <-p.ctx.Done():
			return
		case <-deadline.C:
			expired = true
		case <-tick.C:
		}
		left := waiting[:0]
		for _, c := range waiting {
			p.mu.Lock()
			open := p.conns[c.id] == c
			p.mu.Unlock()
			if !open {
				continue
			}
			why := p.cfg.Check(c.request)
			if why == "" {
				continue
			}
			if why == Undecided {
				if !expired {
					left = append(left, c)
					continue
				}
				why = "no answer to whether it may go on"
			}
			p.cfg.Logf("forward: connection %d reset after resume: %s", c.id, why)
			c.reset(why)
		}
		waiting = left
	}
}
