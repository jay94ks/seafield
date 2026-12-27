// SPDX-License-Identifier: Apache-2.0

package webd

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func serve(t *testing.T, uid uint32, p *Presence) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "daemon.sock")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, l, uid, p) }()
	t.Cleanup(func() { cancel(); <-done })
	return path
}

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal(what)
		}
	}
}

// Ten asks while sfwd is there leave the state as it was, so a report made
// from it does not change; after the last one the lease runs out.
func TestPresence(t *testing.T) {
	p := &Presence{Wait: 10 * time.Millisecond, Lease: 200 * time.Millisecond}
	if s := p.State(); s.Up || !s.Seen.IsZero() {
		t.Fatal("there before any ask", s)
	}
	path := serve(t, uint32(os.Getuid()), p)
	var seq uint64
	var first State
	for i := range 10 {
		next, err := ask(t.Context(), path, Request{Version: Version, Op: OpHold, After: seq, SFWD: "0.1.2.84"})
		if err != nil {
			t.Fatal(err)
		}
		seq = next
		s := p.State()
		if i == 0 {
			first = s
		}
		if !s.Up || s != first || s.Version != "0.1.2.84" {
			t.Fatal("the state moved between asks", first, s)
		}
	}
	until(t, "the lease never ran out", func() bool { return !p.State().Up })
	if s := p.State(); s.Seen.IsZero() {
		t.Fatal("absent without the time last seen")
	}
}

func TestKeepAndRefusals(t *testing.T) {
	p := &Presence{Wait: time.Hour, Lease: time.Millisecond}
	path := serve(t, uint32(os.Getuid()), p)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { Keep(ctx, path, "v", time.Millisecond, t.Logf); close(done) }()
	until(t, "an open ask does not count", func() bool { time.Sleep(5 * time.Millisecond); return p.State().Up })
	cancel()
	<-done
	// sfwd went away: the ask it left open ends at once.
	until(t, "a closed connection kept the lease", func() bool { return !p.State().Up })
	for _, rq := range []Request{{Version: Version + 1, Op: OpHold}, {Version: Version, Op: "take"}} {
		if _, err := ask(t.Context(), path, rq); err == nil {
			t.Fatal("answered", rq)
		}
	}
}

type failOnce struct {
	*net.UnixListener
	failed atomic.Bool
}

func (l *failOnce) AcceptUnix() (*net.UnixConn, error) {
	if l.failed.CompareAndSwap(false, true) {
		return nil, syscall.EMFILE
	}
	return l.UnixListener.AcceptUnix()
}

// One accept that fails does not end the socket, and connections past the
// bound are closed at once.
func TestServeGoesOnAndIsBounded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "daemon.sock")
	inner, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	p := &Presence{Wait: 10 * time.Millisecond}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, &failOnce{UnixListener: inner}, uint32(os.Getuid()), p)
	}()
	defer func() { cancel(); <-done }()
	if _, err := ask(t.Context(), path, Request{Version: Version, Op: OpHold}); err != nil {
		t.Fatal(err)
	}
	// Silent connections hold their place until their read times out.
	var held []net.Conn
	defer func() {
		for _, c := range held {
			c.Close()
		}
	}()
	for range maxConns {
		c, err := net.Dial("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, c)
	}
	extra, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer extra.Close()
	extra.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := extra.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatal("a connection past the bound was kept:", err)
	}
}
