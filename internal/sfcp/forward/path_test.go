// SPDX-License-Identifier: Apache-2.0

package forward

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// slow delays everything written through it, to make streams of one path
// deliver out of step.
type slow struct {
	io.ReadWriteCloser
	delay time.Duration
}

func (s slow) Write(b []byte) (int, error) {
	time.Sleep(s.delay)
	return s.ReadWriteCloser.Write(b)
}

// echo serves a connection by returning what it reads.
func echo(c *Conn) {
	defer c.Close()
	if _, err := io.Copy(c, c); err == nil {
		_ = c.CloseWrite()
	}
}

func pair(t *testing.T, accept Handler, budget *Budget, ordinaryDelay time.Duration) (*Path, *Path) {
	t.Helper()
	a := NewPath(Config{Budget: budget})
	b := NewPath(Config{Odd: true, Accept: accept, Budget: budget, Logf: t.Logf})
	for _, class := range []Class{Control, Ordinary, Realtime} {
		x, y := net.Pipe()
		var ax, by io.ReadWriteCloser = x, y
		if class == Ordinary && ordinaryDelay > 0 {
			ax, by = slow{x, ordinaryDelay}, slow{y, ordinaryDelay}
		}
		if err := a.Attach(class, ax); err != nil {
			t.Fatal(err)
		}
		if err := b.Attach(class, by); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { a.Close(); b.Close() })
	return a, b
}

func serveEcho(context.Context, []byte) ([]byte, func(*Conn)) { return []byte("ok"), echo }

func open(t *testing.T, p *Path, request string) *Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := p.Open(ctx, []byte(request))
	if err != nil {
		t.Fatal(err)
	}
	_ = c.SetDeadline(time.Now().Add(20 * time.Second))
	return c
}

// roundTrip sends data through an echo connection, half-closes, and compares.
func roundTrip(c *Conn, data []byte, step func(i int)) error {
	sent := make(chan error, 1)
	go func() {
		r := rand.New(rand.NewSource(int64(len(data))))
		for i, rest := 0, data; len(rest) > 0; i++ {
			n := min(1+r.Intn(70<<10), len(rest))
			if _, err := c.Write(rest[:n]); err != nil {
				sent <- err
				return
			}
			rest = rest[n:]
			if step != nil {
				step(i)
			}
		}
		sent <- c.CloseWrite()
	}()
	got, err := io.ReadAll(c)
	if err != nil {
		return err
	}
	if err = <-sent; err != nil {
		return err
	}
	if !bytes.Equal(got, data) {
		return errors.New("bytes differ")
	}
	return nil
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	rand.New(rand.NewSource(int64(n))).Read(b)
	return b
}

// idle waits for every reservation to be returned.
func idle(t *testing.T, budget *Budget) {
	t.Helper()
	for until := time.Now().Add(5 * time.Second); budget.Used() != 0; time.Sleep(time.Millisecond) {
		if time.Now().After(until) {
			t.Fatalf("%d bytes still reserved", budget.Used())
		}
	}
}

func TestManyConnectionsShareTheStreams(t *testing.T) {
	budget := NewBudget(8 << 20)
	a, _ := pair(t, serveEcho, budget, 0)
	var wg sync.WaitGroup
	for i := range 40 {
		c := open(t, a, "x")
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer c.Close()
			if err := roundTrip(c, randomBytes(1+i*40_000), nil); err != nil {
				t.Errorf("connection %d: %v", i, err)
			}
		}()
	}
	wg.Wait()
	idle(t, budget)
}

func TestMovingBetweenPoolsKeepsTheOrder(t *testing.T) {
	// The ordinary stream is slow, so data sent after a move arrives first.
	a, _ := pair(t, serveEcho, nil, 3*time.Millisecond)
	c := open(t, a, "x")
	defer c.Close()
	err := roundTrip(c, randomBytes(3<<20), func(i int) {
		if i%5 == 0 {
			c.SetRealtime()
		} else if i%5 == 3 {
			c.SetOrdinary()
		}
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestAStalledConnectionDoesNotHoldTheOthers(t *testing.T) {
	budget := NewBudget(1 << 20)
	stalled := make(chan *Conn, 64)
	a, _ := pair(t, func(_ context.Context, request []byte) ([]byte, func(*Conn)) {
		if string(request) == "stall" {
			return nil, func(c *Conn) { stalled <- c }
		}
		return nil, echo
	}, budget, 0)
	// More unread connections than the budget holds at full windows.
	var held []*Conn
	for range 32 {
		c := open(t, a, "stall")
		_ = c.SetWriteDeadline(time.Now().Add(100 * time.Millisecond))
		if _, err := c.Write(make([]byte, 4<<20)); !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("write to an unread connection: %v", err)
		}
		held = append(held, c)
	}
	// What can be held is the budget plus the floor of each connection.
	if limit := int64(1<<20 + 2*40*minWindow); budget.Used() > limit {
		t.Fatalf("%d bytes reserved, at most %d expected", budget.Used(), limit)
	}
	c := open(t, a, "echo")
	if err := roundTrip(c, randomBytes(2<<20), nil); err != nil {
		t.Fatal(err)
	}
	c.Close()
	// Reading a stalled one later gets every byte, in order.
	first := <-stalled
	n := int(held[0].sent)
	held[0].CloseWrite()
	if got, err := io.ReadAll(first); err != nil || len(got) != n {
		t.Fatalf("read %d of %d: %v", len(got), n, err)
	}
	first.Close()
	held[0].Close()
	for _, c := range held[1:] {
		c.Close()
		(<-stalled).Close()
	}
	idle(t, budget)
}

func TestCloseAndRefusal(t *testing.T) {
	budget := NewBudget(8 << 20)
	served := make(chan *Conn, 1)
	a, _ := pair(t, func(_ context.Context, request []byte) ([]byte, func(*Conn)) {
		if string(request) == "no" {
			return []byte("denied"), nil
		}
		return []byte("ok"), func(c *Conn) { served <- c }
	}, budget, 0)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if c, reply, err := a.Open(ctx, []byte("no")); c != nil || string(reply) != "denied" || !errors.Is(err, ErrRefused) {
		t.Fatal(c, string(reply), err)
	}
	c := open(t, a, "yes")
	other := <-served
	if _, err := other.Write([]byte("last words")); err != nil {
		t.Fatal(err)
	}
	other.Close()
	got, err := io.ReadAll(c)
	if err != nil || string(got) != "last words" {
		t.Fatal(string(got), err)
	}
	// The closed peer reads no more.
	for err == nil {
		_, err = c.Write([]byte("more"))
	}
	if !errors.Is(err, ErrStopped) {
		t.Fatal(err)
	}
	c.Close()
	idle(t, budget)
}

func TestLosingAStreamEndsEveryConnection(t *testing.T) {
	budget := NewBudget(8 << 20)
	a, b := pair(t, serveEcho, budget, 0)
	c := open(t, a, "x")
	b.Close()
	if _, err := c.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal(err)
	}
	<-a.Done()
	idle(t, budget)
}

// rawPeer is the other end of a path written record by record.
type rawPeer struct {
	t             *testing.T
	path          *Path
	control, data net.Conn
	accepted      chan *Conn
	resets        chan uint64
}

// newRawPeer reads what the path says on the control stream unless deaf.
func newRawPeer(t *testing.T, budget *Budget, deaf bool) *rawPeer {
	r := &rawPeer{t: t, accepted: make(chan *Conn, 8), resets: make(chan uint64, 8)}
	r.path = NewPath(Config{Odd: true, Budget: budget, Logf: t.Logf, MaxConns: 8, Accept: func(context.Context, []byte) ([]byte, func(*Conn)) {
		return nil, func(c *Conn) { r.accepted <- c }
	}})
	t.Cleanup(func() { r.path.Close() })
	var c2, d2 net.Conn
	r.control, c2 = net.Pipe()
	r.data, d2 = net.Pipe()
	if err := errors.Join(r.path.Attach(Control, c2), r.path.Attach(Ordinary, d2)); err != nil {
		t.Fatal(err)
	}
	if !deaf {
		go func() {
			header := make([]byte, headerBytes)
			for {
				rec, err := readRecord(r.control, header)
				if err != nil {
					return
				}
				if rec.kind == recordReset {
					r.resets <- rec.id
				}
			}
		}()
	}
	return r
}

func (r *rawPeer) write(w net.Conn, b []byte) {
	r.t.Helper()
	_ = w.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if _, err := w.Write(b); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rawPeer) open(id uint64) *Conn {
	r.write(r.control, encode(recordOpen, id, binary.BigEndian.AppendUint32(nil, 1<<20), nil))
	return <-r.accepted
}

func (r *rawPeer) send(id, at uint64, data string) {
	r.write(r.data, encode(recordData, id, position(at), []byte(data)))
}

// reset waits until the path resets the connections.
func (r *rawPeer) reset(ids ...uint64) {
	r.t.Helper()
	got := map[uint64]bool{}
	for range ids {
		select {
		case id := <-r.resets:
			got[id] = true
		case <-time.After(5 * time.Second):
			r.t.Fatal("resets", got)
		}
	}
	for _, id := range ids {
		if !got[id] {
			r.t.Fatal("not reset", id, got)
		}
	}
}

// A peer that breaks the rules of one connection loses that connection only.
func TestAFaultyPeerLosesOnlyThatConnection(t *testing.T) {
	budget := NewBudget(8 << 20)
	r := newRawPeer(t, budget, false)
	conns := map[uint64]*Conn{}
	for _, id := range []uint64{2, 4, 6, 8, 10, 12, 14} {
		conns[id] = r.open(id)
	}
	r.send(2, 0, "hello")
	// An unknown number is ignored.
	r.send(100, 0, "hello")
	r.write(r.control, encode(recordEnd, 100, position(9), nil))
	// Past the allowance.
	r.send(4, 10<<20, "far")
	// Ends before data that arrived, in order or ahead, and past the
	// allowance.
	r.send(6, 0, "hello")
	r.send(14, 100, "ahead")
	r.send(2, 5, " again") // orders the read loop before the ends
	r.write(r.control, encode(recordEnd, 6, position(2), nil))
	r.write(r.control, encode(recordEnd, 14, position(50), nil))
	r.write(r.control, encode(recordEnd, 8, position(10<<20), nil))
	// A resume sends again what may have arrived: overlaps are dropped.
	r.send(10, 100, "abcdef")
	r.send(10, 101, "bcdefg")
	r.send(10, 98, "89abcd")
	r.send(10, 0, strings.Repeat("x", 98))
	r.send(10, 96, "xx89")
	// More gaps than held.
	for i := range maxAhead + 1 {
		r.send(12, uint64(10+2*i), "x")
	}
	bad := []uint64{4, 6, 8, 12, 14}
	r.reset(bad...)
	for _, id := range bad {
		if _, err := conns[id].Read(make([]byte, 16)); !errors.Is(err, ErrReset) {
			t.Fatal(id, err)
		}
	}
	r.write(r.control, encode(recordEnd, 10, position(107), nil))
	if b, err := io.ReadAll(conns[10]); err != nil || string(b) != strings.Repeat("x", 98)+"89abcdefg" {
		t.Fatal(len(b), string(b), err)
	}
	conns[10].Close()
	r.write(r.control, encode(recordEnd, 2, position(11), nil))
	if b, err := io.ReadAll(conns[2]); err != nil || string(b) != "hello again" {
		t.Fatal(string(b), err)
	}
	conns[2].Close()
	idle(t, budget)
}

func TestPiecesAheadAreJoined(t *testing.T) {
	r := newRawPeer(t, nil, false)
	c := r.open(2)
	for i := 3; i > 0; i-- {
		r.send(2, uint64(i), string(rune('a'+i)))
	}
	for i := 4; i < 3*maxAhead; i++ {
		r.send(2, uint64(i), "z")
	}
	r.send(2, 0, "a")
	got := make([]byte, 3*maxAhead)
	if _, err := io.ReadFull(c, got); err != nil || string(got[:5]) != "abcdz" {
		t.Fatal(string(got[:5]), err)
	}
}

// A peer that stops reading the control stream cannot grow its queue.
func TestAPeerThatDoesNotReadEndsThePath(t *testing.T) {
	r := newRawPeer(t, nil, true)
	open := func(id uint64) []byte {
		return encode(recordOpen, id, binary.BigEndian.AppendUint32(nil, 1<<20), nil)
	}
	var batch []byte
	for i := range 3 * maxQueued {
		batch = append(batch, open(uint64(2+2*i))...)
	}
	_ = r.control.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_, _ = r.control.Write(batch)
	select {
	case <-r.path.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("the path kept queueing")
	}
}

func TestBothEndsOpenAtOnce(t *testing.T) {
	a := NewPath(Config{Accept: serveEcho})
	b := NewPath(Config{Odd: true, Accept: serveEcho})
	t.Cleanup(func() { a.Close(); b.Close() })
	for _, class := range []Class{Control, Ordinary} {
		x, y := net.Pipe()
		if err := errors.Join(a.Attach(class, x), b.Attach(class, y)); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	for _, p := range []*Path{a, b} {
		for range 4 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				for i := range 20 {
					c, _, err := p.Open(ctx, nil)
					if err == nil {
						err = roundTrip(c, randomBytes(1000+i), nil)
						c.Close()
					}
					if err != nil {
						t.Error(err)
						return
					}
				}
			}()
		}
	}
	wg.Wait()
}

// The answering end of a data stream takes opens from before the peer reads
// the answer, and nothing it sends goes ahead of that answer.
func TestAnOpenRightAfterTheAnswerIsServed(t *testing.T) {
	a := NewPath(Config{})
	b := NewPath(Config{Odd: true, Accept: serveEcho, Logf: t.Logf})
	t.Cleanup(func() { a.Close(); b.Close() })
	x, y := net.Pipe()
	if err := a.Attach(Control, x); err != nil {
		t.Fatal(err)
	}
	if err := b.Attach(Control, y); err != nil {
		t.Fatal(err)
	}
	near, far := net.Pipe()
	answered := make(chan error, 1)
	go func() {
		// A write that returns long after the peer has the bytes.
		answered <- b.AttachWith(Ordinary, lingering{far, 100 * time.Millisecond}, []byte("answer"))
	}()
	got := make([]byte, len("answer"))
	if _, err := io.ReadFull(near, got); err != nil || string(got) != "answer" {
		t.Fatal("the answer is not first:", string(got), err)
	}
	if err := a.Attach(Ordinary, near); err != nil {
		t.Fatal(err)
	}
	c := open(t, a, "right away")
	if err := roundTrip(c, []byte("hello"), nil); err != nil {
		t.Fatal(err)
	}
	if err := <-answered; err != nil {
		t.Fatal(err)
	}
}

type lingering struct {
	io.ReadWriteCloser
	after time.Duration
}

func (l lingering) Write(b []byte) (int, error) {
	n, err := l.ReadWriteCloser.Write(b)
	time.Sleep(l.after)
	return n, err
}

// A limit that refuses many opens is logged once, and once when it ends.
func TestRefusalsAreLoggedOncePerReason(t *testing.T) {
	var mu sync.Mutex
	var lines []string
	a := NewPath(Config{})
	b := NewPath(Config{Odd: true, Accept: serveEcho, MaxConns: 1, Logf: func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		lines = append(lines, fmt.Sprintf(format, args...))
	}})
	t.Cleanup(func() { a.Close(); b.Close() })
	for _, class := range []Class{Control, Ordinary} {
		x, y := net.Pipe()
		if err := a.Attach(class, x); err != nil {
			t.Fatal(err)
		}
		if err := b.Attach(class, y); err != nil {
			t.Fatal(err)
		}
	}
	first := open(t, a, "held")
	for range 3 {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, _, err := a.Open(ctx, nil)
		cancel()
		if err == nil {
			t.Fatal("opened past the limit")
		}
	}
	_ = first.Close()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		c, _, err := a.Open(ctx, nil)
		cancel()
		if err == nil {
			_ = c.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the limit never cleared:", err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	var refused, accepted int
	for _, l := range lines {
		if strings.Contains(l, "opens refused") {
			refused++
		}
		if strings.Contains(l, "accepted again") {
			accepted++
		}
	}
	if refused != 1 || accepted != 1 {
		t.Fatalf("%d refusal and %d accepted lines: %q", refused, accepted, lines)
	}
}

// A connection that has sent little is not kept behind all the ones that are
// sending much on its stream.
func TestShortSendsDoNotWaitForEveryBulkSender(t *testing.T) {
	var records atomic.Int64
	a := NewPath(Config{})
	b := NewPath(Config{Odd: true, Accept: serveEcho, Logf: t.Logf})
	t.Cleanup(func() { a.Close(); b.Close() })
	x, y := net.Pipe()
	if err := a.Attach(Control, x); err != nil {
		t.Fatal(err)
	}
	if err := b.Attach(Control, y); err != nil {
		t.Fatal(err)
	}
	near, far := net.Pipe()
	if err := a.Attach(Ordinary, counted{lingering{near, 5 * time.Millisecond}, &records}); err != nil {
		t.Fatal(err)
	}
	if err := b.Attach(Ordinary, far); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	defer close(stop)
	for range 8 {
		c := open(t, a, "bulk")
		go func() { _, _ = io.Copy(io.Discard, c) }()
		go func() {
			chunk := make([]byte, 32<<10)
			for {
				select {
				case <-stop:
					return
				default:
				}
				if _, err := c.Write(chunk); err != nil {
					return
				}
			}
		}()
	}
	short := open(t, a, "short")
	for deadline := time.Now().Add(10 * time.Second); records.Load() < 200; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the bulk senders did not get going")
		}
	}
	for range 10 {
		before := records.Load()
		if _, err := short.Write([]byte("x")); err != nil {
			t.Fatal(err)
		}
		// Its own record, the one being written and one bulk sender's.
		if n := records.Load() - before; n > 4 {
			t.Fatalf("%d records went out before a short send", n)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

type counted struct {
	io.ReadWriteCloser
	writes *atomic.Int64
}

func (c counted) Write(b []byte) (int, error) {
	n, err := c.ReadWriteCloser.Write(b)
	c.writes.Add(1)
	return n, err
}
