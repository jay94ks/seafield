// SPDX-License-Identifier: Apache-2.0

package forward

import (
	"bytes"
	"context"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// link is the streams of one attachment over pipes that can be cut.
type link struct {
	mu    sync.Mutex
	pipes []net.Conn
}

func (l *link) cut() {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, p := range l.pipes {
		_ = p.Close()
	}
}

// resumable is a pair of paths whose streams can be replaced. delay makes the
// ordinary stream slow, so that a cut leaves data on the way.
func resumable(t *testing.T, accept Handler, budget *Budget, delay time.Duration) (*Path, *Path, func(uint64) *link) {
	t.Helper()
	a := NewPath(Config{Budget: budget, Logf: t.Logf, Lost: func(uint64) {}})
	b := NewPath(Config{Odd: true, Answers: true, Accept: accept, Budget: budget, Logf: t.Logf, Lost: func(uint64) {}})
	t.Cleanup(func() { a.Close(); b.Close() })
	attach := func(attachment uint64) *link {
		t.Helper()
		l := &link{}
		for _, class := range []Class{Control, Ordinary, Realtime} {
			x, y := net.Pipe()
			l.pipes = append(l.pipes, x, y)
			var ax, by io.ReadWriteCloser = x, y
			if class == Ordinary && delay > 0 {
				ax, by = slow{x, delay}, slow{y, delay}
			}
			if _, err := b.AttachAt(attachment, class, by, nil); err != nil {
				t.Fatal(err)
			}
			if _, err := a.AttachAt(attachment, class, ax, nil); err != nil {
				t.Fatal(err)
			}
		}
		a.Resume()
		return l
	}
	return a, b, attach
}

// Connections cut again and again in the middle of their data arrive whole,
// and nothing stays reserved once they ended.
func TestConnectionsSurviveLosingTheStreams(t *testing.T) {
	for _, limit := range []int64{8 << 20, 64 << 10} {
		budget := NewBudget(limit)
		a, _, attach := resumable(t, serveEcho, budget, time.Millisecond)
		l := attach(1)
		var wg sync.WaitGroup
		for i := range 8 {
			c := open(t, a, "x")
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer c.Close()
				if err := roundTrip(c, randomBytes(600<<10+i), nil); err != nil {
					t.Error(i, err)
				}
			}()
		}
		done := make(chan struct{})
		go func() { wg.Wait(); close(done) }()
		attachment := uint64(1)
		for finished := false; !finished; {
			select {
			case <-done:
				finished = true
			case <-time.After(30 * time.Millisecond):
				l.cut()
				attachment++
				l = attach(attachment)
				if attachment%3 == 0 {
					// Lost again before the lists crossed.
					l.cut()
					attachment++
					l = attach(attachment)
				}
			}
		}
		t.Logf("%d attachments", attachment)
		idle(t, budget)
		a.Close()
	}
}

// An open made just before the streams are lost is served once, a connection
// refused or closed meanwhile is gone at both ends, and a check at the resume
// ends only what it refuses.
func TestOpensAndEndsAcrossAResume(t *testing.T) {
	budget := NewBudget(8 << 20)
	var served atomic.Int64
	gate := make(chan struct{})
	a, b, attach := resumable(t, func(_ context.Context, request []byte) ([]byte, func(*Conn)) {
		served.Add(1)
		if string(request) == "slow" {
			<-gate
		}
		return []byte("ok"), echo
	}, budget, 0)
	b.cfg.Check = func(request []byte) string {
		if string(request) == "revoked" {
			return "no longer allowed"
		}
		return ""
	}
	l := attach(1)
	kept, revoked, closed := open(t, a, "x"), open(t, a, "revoked"), open(t, a, "x")

	answered := make(chan *Conn, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		c, _, err := a.Open(ctx, []byte("slow"))
		if err != nil {
			t.Error(err)
		}
		answered <- c
	}()
	for served.Load() < 4 {
		time.Sleep(time.Millisecond)
	}
	l.cut()
	// Said while no stream is attached.
	closed.Close()
	close(gate)
	if _, err := kept.Write([]byte("while detached")); err != nil {
		t.Fatal(err)
	}
	if err := kept.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	attach(2)

	slowConn := <-answered
	if slowConn == nil {
		t.FailNow()
	}
	if got, err := io.ReadAll(kept); err != nil || string(got) != "while detached" {
		t.Fatal(string(got), err)
	}
	if _, err := revoked.Read(make([]byte, 1)); err == nil {
		t.Fatal("a refused connection went on")
	}
	if err := roundTrip(slowConn, []byte("after"), nil); err != nil {
		t.Fatal(err)
	}
	if served.Load() != 4 {
		t.Fatal("served", served.Load())
	}
	kept.Close()
	slowConn.Close()
	revoked.Close()
	idle(t, budget)
	for until := time.Now().Add(5 * time.Second); a.Conns()+b.Conns() != 0; time.Sleep(time.Millisecond) {
		if time.Now().After(until) {
			t.Fatal("connections left", a.Conns(), b.Conns())
		}
	}
}

// Giving up ends every connection and frees what it held.
func TestFailingADetachedPath(t *testing.T) {
	budget := NewBudget(8 << 20)
	a, b, attach := resumable(t, serveEcho, budget, 0)
	l := attach(1)
	c := open(t, a, "x")
	l.cut()
	if _, err := c.Write(make([]byte, 100<<10)); err != nil {
		t.Fatal(err)
	}
	a.Fail(ErrNoStream)
	b.Fail(ErrNoStream)
	if _, err := c.Read(make([]byte, 1)); err == nil {
		t.Fatal("still open")
	}
	idle(t, budget)
}

// Connections half-closing and ending while the path resumes again and again
// never stop it.
func TestEndsDuringResumesDoNotStopThePath(t *testing.T) {
	budget := NewBudget(8 << 20)
	a, b, attach := resumable(t, serveEcho, budget, 0)
	attach(1)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		var wg sync.WaitGroup
		for range 16 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for range 50 {
					ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
					c, _, err := a.Open(ctx, []byte("x"))
					cancel()
					if err != nil {
						continue // opened while no stream was attached
					}
					_ = c.SetDeadline(time.Now().Add(20 * time.Second))
					_, _ = c.Write([]byte("data"))
					_ = c.CloseWrite()
					_, _ = io.ReadAll(c)
					_ = c.Close()
				}
			}()
		}
		wg.Wait()
		close(stop)
	}()
	limit := time.After(60 * time.Second)
	var l *link
	for attachment := uint64(2); ; attachment++ {
		select {
		case <-stop:
			<-done
			if l != nil {
				l.cut()
			}
			attach(attachment)
			for until := time.Now().Add(10 * time.Second); a.Conns()+b.Conns() != 0; time.Sleep(time.Millisecond) {
				if time.Now().After(until) {
					t.Fatal("connections left", a.Conns(), b.Conns())
				}
			}
			idle(t, budget)
			return
		case <-limit:
			t.Fatal("the path stopped")
		case <-time.After(2 * time.Millisecond):
		}
		if l != nil {
			l.cut()
		}
		l = attach(attachment)
	}
}

// An answer the peer completed and forgot is still read to its end after a
// resume.
func TestCompletedAnswerSurvivesAResume(t *testing.T) {
	budget := NewBudget(8 << 20)
	want := randomBytes(100 << 10)
	a, b, attach := resumable(t, func(context.Context, []byte) ([]byte, func(*Conn)) {
		return nil, func(c *Conn) {
			_, _ = c.Write(want)
			_ = c.Close()
		}
	}, budget, 0)
	l := attach(1)
	c := open(t, a, "x")
	for until := time.Now().Add(5 * time.Second); b.Conns() != 0; time.Sleep(time.Millisecond) {
		if time.Now().After(until) {
			t.Fatal("the accepting end kept the connection")
		}
	}
	l.cut()
	attach(2)
	time.Sleep(50 * time.Millisecond)
	got, err := io.ReadAll(c)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatal(len(got), err)
	}
	_ = c.Close()
	idle(t, budget)
}
