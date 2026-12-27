// SPDX-License-Identifier: Apache-2.0

package sfc

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// slowSocket stands in front of sfcd's socket and holds every piece of an
// answer back by delay, as a busy sfcd does. It counts the connections.
type slowSocket struct {
	path string
	mu   sync.Mutex
	open int
	peak int
}

func newSlowSocket(t *testing.T, to string, delay time.Duration) *slowSocket {
	t.Helper()
	dir, err := os.MkdirTemp("", "slow")
	if err != nil {
		t.Fatal(err)
	}
	s := &slowSocket{path: filepath.Join(dir, "s.sock")}
	ln, err := net.Listen("unix", s.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close(); _ = os.RemoveAll(dir) })
	go func() {
		for {
			in, err := ln.Accept()
			if err != nil {
				return
			}
			out, err := net.Dial("unix", to)
			if err != nil {
				_ = in.Close()
				continue
			}
			s.count(1)
			var once sync.Once
			end := func() { once.Do(func() { _ = in.Close(); _ = out.Close(); s.count(-1) }) }
			go func() { _, _ = io.Copy(out, in); end() }()
			go func() {
				defer end()
				b := make([]byte, 64<<10)
				for {
					n, err := out.Read(b)
					if n > 0 {
						time.Sleep(delay)
						if _, werr := in.Write(b[:n]); werr != nil {
							return
						}
					}
					if err != nil {
						return
					}
				}
			}()
		}
	}()
	return s
}

func (s *slowSocket) count(d int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.open += d
	s.peak = max(s.peak, s.open)
}

func (s *slowSocket) state() (open, peak int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.open, s.peak
}

func TestRealReadsRunOnSeveralConnections(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	n := newRealNode(t, ctx)
	const delay = 250 * time.Millisecond
	slow := newSlowSocket(t, n.Config.Socket, delay)
	cfg := n.Config
	cfg.Socket = slow.path
	client, err := NewReal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := client.Dial(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	realKeyLogin(t, ctx, conn, "admin", n.Admin.Private)

	const reads = 8
	run := func(ctx context.Context) (time.Duration, []error) {
		started := time.Now()
		errs := make([]error, reads)
		var wg sync.WaitGroup
		for i := range reads {
			wg.Add(1)
			go func() { defer wg.Done(); _, errs[i] = conn.Tenants(ctx) }()
		}
		wg.Wait()
		return time.Since(started), errs
	}
	ok := func(errs []error) {
		t.Helper()
		for _, err := range errs {
			if err != nil {
				t.Fatal(err)
			}
		}
	}

	// Without a read request every call takes its turn on one connection.
	took, errs := run(ctx)
	ok(errs)
	if _, peak := slow.state(); peak != 1 || took < reads*delay {
		t.Fatalf("plain calls: %d connections, %v", peak, took)
	}

	reading := NewReading(nil, nil)
	read := WithReading(ctx, reading)
	_, errs = run(read) // opens the further connections
	ok(errs)
	took, errs = run(read)
	ok(errs)
	if _, peak := slow.state(); peak != readLanes || took >= reads*delay {
		t.Fatalf("reads: %d connections, %v", peak, took)
	}
	if reading.Calls() != 2*reads {
		t.Fatalf("calls counted: %d", reading.Calls())
	}

	// A read nobody waits for starts no call.
	gone := NewReading(func() bool { return true }, nil)
	if _, err := conn.Tenants(WithReading(ctx, gone)); err == nil || gone.Calls() != 0 {
		t.Fatalf("unwanted read: %v, %d calls", err, gone.Calls())
	}

	// One login never holds more than 3 of the shared extra reads.
	rc := conn.(*realConn)
	most, stopped := 0, make(chan struct{})
	go func() {
		defer close(stopped)
		for range 200 {
			most = max(most, len(rc.extraReads))
			time.Sleep(5 * time.Millisecond)
		}
	}()
	_, errs = run(read)
	ok(errs)
	<-stopped
	if most != readLanes-1 {
		t.Fatalf("one login held %d extra reads", most)
	}

	// With every connection busy, a read that nobody wants any more stops
	// waiting, and one that waits too long says so.
	rc.lanes.own <- struct{}{}
	for range extraReads {
		rc.extraReads <- struct{}{}
	}
	left := make(chan struct{})
	time.AfterFunc(100*time.Millisecond, func() { close(left) })
	started := time.Now()
	_, err = conn.Tenants(WithReading(ctx, NewReading(nil, left)))
	if err == nil || time.Since(started) > 3*time.Second || len(rc.lanes.extra) != 0 {
		t.Fatalf("cancelled wait: %v after %v", err, time.Since(started))
	}
	late := NewReading(nil, nil)
	late.waitUntil = time.Now().Add(100 * time.Millisecond)
	_, err = conn.Tenants(WithReading(ctx, late))
	var refused *Error
	if !errors.As(err, &refused) || refused.Code != CodeReadWait || !late.WaitedOut() || late.Calls() != 0 || len(rc.lanes.extra) != 0 {
		t.Fatalf("long wait: %v", err)
	}
	<-rc.lanes.own
	for range extraReads {
		<-rc.extraReads
	}

	// Close during calls ends every connection and wipes the key once.
	done := make(chan struct{})
	go func() { defer close(done); run(read) }()
	time.Sleep(delay / 2)
	if err := conn.Close(); err != nil {
		t.Log("close:", err)
	}
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("calls did not return after Close")
	}
	for _, b := range conn.(*realConn).c.Self.Private {
		if b != 0 {
			t.Fatal("session key not wiped")
		}
	}
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		open, _ := slow.state()
		if open == 0 {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("%d connections still open", open)
		}
	}
	if _, err := conn.Tenants(read); err == nil {
		t.Fatal("a closed Conn answered")
	}
}
