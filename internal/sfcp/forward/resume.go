// SPDX-License-Identifier: Apache-2.0

package forward

import (
	"cmp"
	"encoding/binary"
	"fmt"
	"io"
	"maps"
	"slices"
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
}

// peerState is one entry of a resume list.
type peerState struct {
	id, received, allowed uint64
	flags                 uint8
}

// AttachAt is AttachWith for the given attachment. A later attachment than the
// current one replaces its streams; a stream of an earlier one, or of one whose
// streams were lost, is refused. The channel is closed once the path no longer
// uses rw.
func (p *Path) AttachAt(attachment uint64, class Class, rw io.ReadWriteCloser, first []byte) (<-chan struct{}, error) {
	p.mu.Lock()
	if p.err != nil {
		p.mu.Unlock()
		return nil, p.err
	}
	if attachment < p.attachment {
		p.mu.Unlock()
		return nil, errStale
	}
	var old []*stream
	if attachment > p.attachment {
		old = p.detachLocked()
		p.attachment, p.broken = attachment, false
		p.queue, p.credits, p.acks = nil, map[uint64]uint64{}, map[uint64]uint64{}
		p.resume = nil
	}
	p.mu.Unlock()
	closeStreams(old)
	return p.attach(attachment, class, rw, first)
}

// detachLocked takes every stream off the path.
func (p *Path) detachLocked() []*stream {
	old := p.streams
	p.streams = nil
	for _, c := range p.conns {
		c.out = nil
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

// lost handles a stream of the given attachment failing: it ends the path, or
// detaches it when the path can be resumed.
func (p *Path) lost(attachment uint64, err error) {
	if p.cfg.Lost == nil {
		if p.failure() == nil {
			p.cfg.Logf("forward: path ended: %v", err)
		}
		p.fail(fmt.Errorf("forward: stream lost: %w", err))
		return
	}
	p.mu.Lock()
	if p.err != nil || attachment != p.attachment || p.broken {
		p.mu.Unlock()
		return
	}
	p.broken = true
	old := p.detachLocked()
	p.mu.Unlock()
	p.cfg.Logf("forward: streams lost, waiting to resume: %v", err)
	closeStreams(old)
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
	attachment, high := p.attachment, p.high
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
	if p.attachment != attachment || p.broken {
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
		for _, c := range again {
			if p.cfg.Check != nil && c.request != nil {
				if why := p.cfg.Check(c.request); why != "" {
					p.cfg.Logf("forward: connection %d reset on resume: %s", c.id, why)
					c.reset(why)
					continue
				}
			}
			c.resend(list[c.id])
		}
	}()
	return nil
}
