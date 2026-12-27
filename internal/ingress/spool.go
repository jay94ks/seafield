// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jay94ks/seafield/internal/logsub"
)

// A realtime connection is read at its sender's pace, so a slow receiver never
// keeps the node-to-node window that ordinary requests share. What the
// receiver has not taken waits in one file per connection. A receiver that
// keeps up never touches the disk. When a bound is reached the sender is no
// longer read; the route's idle limit ends a connection that stays so.
//
// The files are unlinked as soon as they are opened, so closing one, or the
// process ending, gives the space back. They are never synced.

const (
	spoolBlock = 4 << 10
	// spoolGrace is how long the sender waits for the receiver to take what
	// is in memory before the disk is used.
	spoolGrace = 5 * time.Millisecond
	// spoolFreeFloor is the free disk space the files never take.
	spoolFreeFloor = 512 << 20
	// spoolWriteRate bounds the node's writes to the files, in bytes a second.
	spoolWriteRate = 8 << 20
	spoolRetry     = 100 * time.Millisecond
)

var errSpoolClosed = errors.New("ingress: connection closed")

// spoolStore is what the node's spool files share.
type spoolStore struct {
	dir  string
	used atomic.Int64

	mu     sync.Mutex
	tokens int64
	filled time.Time
}

// openSpoolStore empties dir, dropping what an earlier process left.
func openSpoolStore(dir string) (*spoolStore, error) {
	if err := os.RemoveAll(dir); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return &spoolStore{dir: dir, tokens: spoolWriteRate, filled: time.Now()}, nil
}

// spend takes n bytes of the node's write rate, false when there are none yet.
func (s *spoolStore) spend(n int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	s.tokens = min(spoolWriteRate, s.tokens+int64(now.Sub(s.filled).Seconds()*spoolWriteRate))
	s.filled = now
	if s.tokens < int64(n) {
		return false
	}
	s.tokens -= int64(n)
	return true
}

// spoolConn is one connection's file, shared by its two directions.
type spoolConn struct {
	store     *spoolStore
	nodeCap   int64
	maxBlocks int
	key       string

	mu     sync.Mutex
	change sync.Cond
	file   *os.File
	blocks int // the file's size, in blocks
	free   []int
	waits  int
	refs   int
}

func newSpoolConn(store *spoolStore, key string, connCap, nodeCap int64) *spoolConn {
	c := &spoolConn{store: store, key: key, nodeCap: nodeCap, maxBlocks: int(connCap / spoolBlock)}
	c.change.L = &c.mu
	return c
}

// block gives a free block of the file, or why there is none. Caller holds mu.
func (c *spoolConn) block() (int, string) {
	if n := len(c.free); n > 0 {
		b := c.free[n-1]
		c.free = c.free[:n-1]
		return b, ""
	}
	if c.store == nil {
		return 0, "no spool directory"
	}
	if c.blocks >= c.maxBlocks {
		return 0, "the connection's disk limit"
	}
	if c.file == nil {
		f, err := os.CreateTemp(c.store.dir, "conn-*")
		if err != nil {
			return 0, "the spool file cannot be made: " + err.Error()
		}
		if err = os.Remove(filepath.Clean(f.Name())); err != nil {
			_ = f.Close()
			return 0, "the spool file cannot be unlinked: " + err.Error()
		}
		c.file = f
	}
	if free, err := freeBytes(c.file); err != nil || free < spoolFreeFloor+spoolBlock {
		return 0, "the disk's free space floor"
	}
	if c.store.used.Add(spoolBlock) > c.nodeCap {
		c.store.used.Add(-spoolBlock)
		return 0, "the node's disk limit"
	}
	c.blocks++
	return c.blocks - 1, ""
}

// shrink gives the file's space back once neither direction has anything in
// it. Caller holds mu.
func (c *spoolConn) shrink() {
	if c.file == nil || c.blocks == 0 || len(c.free) != c.blocks || c.file.Truncate(0) != nil {
		return
	}
	c.store.used.Add(-int64(c.blocks) * spoolBlock)
	c.blocks, c.free = 0, c.free[:0]
}

// release closes the file when its last pipe is closed. Caller holds mu.
func (c *spoolConn) release() {
	if c.refs--; c.refs > 0 {
		return
	}
	if c.file != nil {
		_ = c.file.Close()
		c.store.used.Add(-int64(c.blocks) * spoolBlock)
		c.file, c.blocks, c.free = nil, 0, nil
	}
}

type spoolChunk struct{ block, start, end int }

// spoolPipe is one direction: bytes put in come out in order, through memory
// while the receiver keeps up and through the file while it does not.
type spoolPipe struct {
	conn   *spoolConn
	memory []byte // what waits in memory; it is older than the file's
	spare  []byte
	queue  []spoolChunk
	ended  error // set once the sender has ended
	closed bool
}

func (c *spoolConn) pipe() *spoolPipe {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.refs++
	return &spoolPipe{conn: c}
}

// put queues b, waiting while every bound is reached.
func (p *spoolPipe) put(b []byte) error {
	c := p.conn
	c.mu.Lock()
	defer c.mu.Unlock()
	waiting := ""
	defer func() {
		if waiting != "" {
			if c.waits--; c.waits == 0 {
				logsub.WaitExit(logsub.Ingress, "ingress-spool/"+c.key, "ingress %s reads a long-lived connection again", c.key)
			}
		}
	}()
	graced := false
	for len(b) > 0 {
		if p.closed || p.ended != nil {
			return errSpoolClosed
		}
		if len(p.queue) == 0 && len(p.memory) == 0 {
			n := min(len(b), spoolBlock)
			if p.spare == nil {
				p.spare = make([]byte, 0, spoolBlock)
			}
			p.memory, p.spare = append(p.spare[:0], b[:n]...), nil
			b = b[n:]
			c.change.Broadcast()
			continue
		}
		if len(p.queue) == 0 && !graced {
			graced = true
			timer := time.AfterFunc(spoolGrace, c.wake)
			deadline := time.Now().Add(spoolGrace)
			for len(p.memory) > 0 && !p.closed && time.Now().Before(deadline) {
				c.change.Wait()
			}
			timer.Stop()
			continue
		}
		n, reason := p.store(b)
		if n > 0 {
			b = b[n:]
			c.change.Broadcast()
			continue
		}
		if waiting == "" {
			waiting = reason
			c.waits++
			logsub.WaitEnter(logsub.Ingress, "ingress-spool/"+c.key, "ingress %s stops reading a long-lived connection until its receiver takes more: %s is reached", c.key, reason)
		}
		// A bound that another connection holds does not signal this one.
		timer := time.AfterFunc(spoolRetry, c.wake)
		c.change.Wait()
		timer.Stop()
	}
	return nil
}

func (c *spoolConn) wake() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.change.Broadcast()
}

// store writes the start of b to the file, filling the last block first.
// Caller holds mu.
func (p *spoolPipe) store(b []byte) (int, string) {
	c := p.conn
	var chunk spoolChunk
	last := len(p.queue) - 1
	tail := last >= 0 && p.queue[last].end < spoolBlock
	n := min(len(b), spoolBlock)
	if tail {
		n = min(n, spoolBlock-p.queue[last].end)
	}
	if tail {
		chunk = p.queue[last]
	} else {
		block, reason := c.block()
		if reason != "" {
			return 0, reason
		}
		chunk = spoolChunk{block: block}
	}
	if !c.store.spend(n) {
		if !tail {
			c.free = append(c.free, chunk.block)
		}
		return 0, "the node's disk write rate"
	}
	at := int64(chunk.block)*spoolBlock + int64(chunk.end)
	if _, err := c.file.WriteAt(b[:n], at); err != nil {
		if !tail {
			c.free = append(c.free, chunk.block)
		}
		return 0, "the spool file cannot be written: " + err.Error()
	}
	writeBack(c.file, at, n)
	chunk.end += n
	if tail {
		p.queue[last] = chunk
	} else {
		p.queue = append(p.queue, chunk)
	}
	return n, ""
}

// take copies the oldest queued bytes into b, waiting for some.
func (p *spoolPipe) take(b []byte) (int, error) {
	c := p.conn
	c.mu.Lock()
	defer c.mu.Unlock()
	for {
		switch {
		case p.closed:
			return 0, errSpoolClosed
		case len(p.memory) > 0:
			n := copy(b, p.memory)
			if n < len(p.memory) {
				p.memory = p.memory[:copy(p.memory, p.memory[n:])]
			} else {
				p.spare, p.memory = p.memory[:0], nil
				c.change.Broadcast()
			}
			return n, nil
		case len(p.queue) > 0:
			chunk := &p.queue[0]
			at := int64(chunk.block)*spoolBlock + int64(chunk.start)
			n := min(len(b), chunk.end-chunk.start)
			if _, err := c.file.ReadAt(b[:n], at); err != nil {
				return 0, err
			}
			dropCache(c.file, at, n)
			if chunk.start += n; chunk.start == chunk.end {
				c.free = append(c.free, chunk.block)
				p.queue = append(p.queue[:0], p.queue[1:]...)
				c.shrink()
				c.change.Broadcast()
			}
			return n, nil
		case p.ended != nil:
			return 0, p.ended
		}
		c.change.Wait()
	}
}

// end says the sender is done: what is queued still comes out, then err.
func (p *spoolPipe) end(err error) {
	p.conn.mu.Lock()
	defer p.conn.mu.Unlock()
	if p.ended == nil {
		p.ended = err
	}
	p.conn.change.Broadcast()
}

// close drops what is queued.
func (p *spoolPipe) close() {
	c := p.conn
	c.mu.Lock()
	defer c.mu.Unlock()
	if p.closed {
		return
	}
	p.closed = true
	for _, chunk := range p.queue {
		c.free = append(c.free, chunk.block)
	}
	p.queue, p.memory, p.spare = nil, nil, nil
	c.shrink()
	c.change.Broadcast()
	c.release()
}

// fill reads src into p until it ends.
func (p *spoolPipe) fill(src io.Reader) {
	buffer := make([]byte, spoolBlock)
	for {
		n, err := src.Read(buffer)
		if n > 0 && p.put(buffer[:n]) != nil {
			return
		}
		if err != nil {
			p.end(err)
			return
		}
	}
}

// spooledBody reads its backend at the backend's pace.
type spooledBody struct {
	source io.ReadCloser
	pipe   *spoolPipe
}

func spoolBody(c *spoolConn, source io.ReadCloser) *spooledBody {
	b := &spooledBody{source: source, pipe: c.pipe()}
	go b.pipe.fill(source)
	return b
}

func (b *spooledBody) Read(p []byte) (int, error) { return b.pipe.take(p) }

func (b *spooledBody) Close() error {
	b.pipe.close()
	return b.source.Close()
}

// spooledUpgrade does the same for both directions of an upgraded connection.
type spooledUpgrade struct {
	*spooledBody
	backend io.ReadWriteCloser
	up      *spoolPipe
	sent    chan struct{} // closed when nothing more goes to the backend
	failed  atomic.Pointer[error]
}

func spoolUpgrade(c *spoolConn, backend io.ReadWriteCloser) *spooledUpgrade {
	u := &spooledUpgrade{spooledBody: spoolBody(c, backend), backend: backend, up: c.pipe(), sent: make(chan struct{})}
	go u.drain()
	return u
}

func (u *spooledUpgrade) drain() {
	defer close(u.sent)
	buffer := make([]byte, spoolBlock)
	for {
		n, err := u.up.take(buffer)
		if err != nil {
			return
		}
		if _, err = u.backend.Write(buffer[:n]); err != nil {
			u.failed.Store(&err)
			u.up.close()
			return
		}
	}
}

func (u *spooledUpgrade) Write(p []byte) (int, error) {
	err := u.up.put(p)
	if failed := u.failed.Load(); failed != nil {
		return 0, *failed
	}
	if err != nil {
		return 0, err
	}
	return len(p), nil
}

// CloseWrite sends what is queued before the half close.
func (u *spooledUpgrade) CloseWrite() error {
	half, ok := u.backend.(interface{ CloseWrite() error })
	if !ok {
		return errNoHalfClose
	}
	u.up.end(io.EOF)
	<-u.sent
	return half.CloseWrite()
}

func (u *spooledUpgrade) Close() error {
	u.up.close()
	return u.spooledBody.Close()
}
