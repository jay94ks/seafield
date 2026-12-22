// SPDX-License-Identifier: Apache-2.0

package l4

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// echoServer answers every connection by echoing it; it counts what it saw.
func echoServer(t *testing.T) (addr string, accepted *atomic.Int64) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	accepted = new(atomic.Int64)
	var wg sync.WaitGroup
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			accepted.Add(1)
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer c.Close()
				_, _ = io.Copy(c, c)
			}()
		}
	}()
	t.Cleanup(func() { _ = ln.Close(); wg.Wait() })
	return ln.Addr().String(), accepted
}

// fakeDialer reaches the "address" of a Backend directly; an address in
// down fails.
type fakeDialer struct {
	mu    sync.Mutex
	down  map[string]bool
	tried []string
}

func (d *fakeDialer) Dial(ctx context.Context, b Backend) (net.Conn, error) {
	d.mu.Lock()
	d.tried = append(d.tried, b.ID)
	bad := d.down[b.ID]
	d.mu.Unlock()
	if bad {
		return nil, errors.New("backend " + b.ID + " is down")
	}
	var nd net.Dialer
	return nd.DialContext(ctx, "tcp", b.Address)
}

func freeBind(t *testing.T) netip.AddrPort {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ap := netip.MustParseAddrPort(ln.Addr().String())
	_ = ln.Close()
	return ap
}

func spec(t *testing.T, key string, backends ...Backend) TCP {
	return TCP{Key: key, Bind: freeBind(t), Backends: func() []Backend { return backends }, DialTimeout: time.Second, Idle: 5 * time.Second}
}

func roundTrip(t *testing.T, bind netip.AddrPort, msg string) error {
	t.Helper()
	c, err := net.DialTimeout("tcp", bind.String(), time.Second)
	if err != nil {
		return err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := c.Write([]byte(msg)); err != nil {
		return err
	}
	got := make([]byte, len(msg))
	if _, err := io.ReadFull(c, got); err != nil {
		return err
	}
	if string(got) != msg {
		return errors.New("echo differs: " + string(got))
	}
	return nil
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out waiting for", what)
}

func TestTCPCopiesBothWays(t *testing.T) {
	addr, _ := echoServer(t)
	m := NewManager(&fakeDialer{})
	defer m.Close()
	s := spec(t, "db", Backend{ID: "b1", Address: addr})
	if err := m.Apply([]TCP{s}); err != nil {
		t.Fatal(err)
	}
	if err := roundTrip(t, s.Bind, "hello seat"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the connection to end", func() bool { st, _ := m.Stats("db"); return st.Active == 0 && st.BytesToClient == 10 })
	st, _ := m.Stats("db")
	if st.Accepted != 1 || st.BytesFromClient != 10 || st.BytesToClient != 10 {
		t.Fatal(st)
	}
}

// A client that finishes sending still reads the rest of the reply.
func TestTCPHalfCloseKeepsTheReply(t *testing.T) {
	addr, _ := echoServer(t)
	m := NewManager(&fakeDialer{})
	defer m.Close()
	s := spec(t, "db", Backend{ID: "b1", Address: addr})
	if err := m.Apply([]TCP{s}); err != nil {
		t.Fatal(err)
	}
	c, err := net.Dial("tcp", s.Bind.String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	_, _ = c.Write([]byte("last words"))
	_ = c.(*net.TCPConn).CloseWrite()
	got, err := io.ReadAll(c)
	if err != nil || string(got) != "last words" {
		t.Fatal(string(got), err)
	}
}

func TestTCPSourcesAndLimits(t *testing.T) {
	addr, _ := echoServer(t)
	m := NewManager(&fakeDialer{})
	defer m.Close()
	s := spec(t, "db", Backend{ID: "b1", Address: addr})
	s.Sources = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	if err := m.Apply([]TCP{s}); err != nil {
		t.Fatal(err)
	}
	if roundTrip(t, s.Bind, "x") == nil {
		t.Fatal("a client outside the sources was served")
	}
	if st, _ := m.Stats("db"); st.RefusedSource != 1 {
		t.Fatal(st)
	}
	// Sources change live: the loopback client is now allowed.
	s.Sources = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}
	if err := m.Apply([]TCP{s}); err != nil {
		t.Fatal(err)
	}
	if err := roundTrip(t, s.Bind, "x"); err != nil {
		t.Fatal(err)
	}
	// Per-client and service limits: hold connections open (the round trip
	// above must have ended first, or it still counts as one of the two).
	waitFor(t, "the round trip to end", func() bool { st, _ := m.Stats("db"); return st.Active == 0 })
	s.PerClient, s.Connections = 2, 3
	if err := m.Apply([]TCP{s}); err != nil {
		t.Fatal(err)
	}
	var held []net.Conn
	defer func() {
		for _, c := range held {
			_ = c.Close()
		}
	}()
	for i := 0; i < 2; i++ {
		c, err := net.Dial("tcp", s.Bind.String())
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, c)
	}
	waitFor(t, "two open connections", func() bool { st, _ := m.Stats("db"); return st.Active == 2 })
	c, _ := net.Dial("tcp", s.Bind.String())
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := c.Read(make([]byte, 1)); err == nil {
		t.Fatal("a third connection of one client was served")
	}
	_ = c.Close()
	if st, _ := m.Stats("db"); st.RefusedLimit != 1 || st.Active != 2 {
		t.Fatal(st)
	}
	// Closing one frees its place.
	_ = held[0].Close()
	held = held[1:]
	waitFor(t, "a place to free", func() bool { st, _ := m.Stats("db"); return st.Active == 1 })
	if err := roundTrip(t, s.Bind, "again"); err != nil {
		t.Fatal(err)
	}
}

// With no backend, or none that dials, the client is closed at once; a
// second backend is tried.
func TestTCPBackendsAreTriedAndMissingOnesCloseTheClient(t *testing.T) {
	addr, _ := echoServer(t)
	d := &fakeDialer{down: map[string]bool{"dead": true}}
	m := NewManager(d)
	defer m.Close()
	s := spec(t, "db", Backend{ID: "dead", Address: addr}, Backend{ID: "live", Address: addr})
	if err := m.Apply([]TCP{s}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		if err := roundTrip(t, s.Bind, "ping"); err != nil {
			t.Fatal(i, err)
		}
	}
	none := spec(t, "empty")
	d.down = map[string]bool{}
	if err := m.Apply([]TCP{s, none}); err != nil {
		t.Fatal(err)
	}
	if roundTrip(t, none.Bind, "x") == nil {
		t.Fatal("served with no backend")
	}
	waitFor(t, "the no-backend count", func() bool { st, _ := m.Stats("empty"); return st.NoBackend == 1 && st.Active == 0 })
	alldown := spec(t, "down", Backend{ID: "a"}, Backend{ID: "b"})
	d.down = map[string]bool{"a": true, "b": true}
	if err := m.Apply([]TCP{s, none, alldown}); err != nil {
		t.Fatal(err)
	}
	if roundTrip(t, alldown.Bind, "x") == nil {
		t.Fatal("served with every backend down")
	}
	waitFor(t, "the dial failure", func() bool { st, _ := m.Stats("down"); return st.DialFailed == 1 && st.Active == 0 })
}

// Leaving a service out of Apply (a revoked port permit) closes its
// listener and its open connections; a new Apply brings it back.
func TestTCPApplyRemovesAndRestoresAService(t *testing.T) {
	addr, _ := echoServer(t)
	m := NewManager(&fakeDialer{})
	defer m.Close()
	s := spec(t, "db", Backend{ID: "b1", Address: addr})
	if err := m.Apply([]TCP{s}); err != nil {
		t.Fatal(err)
	}
	c, err := net.Dial("tcp", s.Bind.String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	waitFor(t, "the connection", func() bool { st, _ := m.Stats("db"); return st.Active == 1 })
	if err := m.Apply(nil); err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := c.Read(make([]byte, 1)); err == nil {
		t.Fatal("an open connection survived the removal")
	}
	if _, ok := m.Stats("db"); ok {
		t.Fatal("the service is still listed")
	}
	if _, err := net.DialTimeout("tcp", s.Bind.String(), 200*time.Millisecond); err == nil {
		t.Fatal("the port still listens")
	}
	if err := m.Apply([]TCP{s}); err != nil {
		t.Fatal(err)
	}
	if err := roundTrip(t, s.Bind, "back"); err != nil {
		t.Fatal(err)
	}
}

func TestTCPApplyReportsWhatItCannotServe(t *testing.T) {
	addr, _ := echoServer(t)
	m := NewManager(&fakeDialer{})
	defer m.Close()
	good := spec(t, "good", Backend{ID: "b", Address: addr})
	dupKey := spec(t, "good", Backend{ID: "b", Address: addr})
	dupBind := spec(t, "other", Backend{ID: "b", Address: addr})
	dupBind.Bind = good.Bind
	for name, bad := range map[string]TCP{
		"no key":      {Bind: good.Bind, Backends: good.Backends},
		"no port":     {Key: "p", Bind: netip.MustParseAddrPort("127.0.0.1:0"), Backends: good.Backends},
		"no backends": {Key: "n", Bind: freeBind(t)},
		"negative":    {Key: "neg", Bind: freeBind(t), Backends: good.Backends, PerClient: -1},
		"sources":     {Key: "src", Bind: freeBind(t), Backends: good.Backends, Sources: make([]netip.Prefix, MaxSources+1)},
	} {
		if err := m.Apply([]TCP{good, bad}); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if err := m.Apply([]TCP{good, dupKey, dupBind}); err == nil {
		t.Error("a duplicate key and bind were taken")
	}
	// The valid one kept serving through every failed Apply.
	if err := roundTrip(t, good.Bind, "still"); err != nil {
		t.Fatal(err)
	}
	// A bind that is taken is reported and the others still start.
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	clash := spec(t, "clash", Backend{ID: "b", Address: addr})
	clash.Bind = netip.MustParseAddrPort(taken.Addr().String())
	if err := m.Apply([]TCP{good, clash}); err == nil {
		t.Error("a taken port was reported as served")
	}
	if _, ok := m.Stats("clash"); ok {
		t.Error("a service that could not listen is listed")
	}
	if err := m.Apply([]TCP{good}); err != nil {
		t.Fatal(err)
	}
}

// An idle connection is closed, and Close leaves no goroutine behind.
func TestTCPIdleAndNoLeak(t *testing.T) {
	addr, _ := echoServer(t)
	before := runtime.NumGoroutine()
	m := NewManager(&fakeDialer{})
	s := spec(t, "db", Backend{ID: "b1", Address: addr})
	s.Idle = 200 * time.Millisecond
	if err := m.Apply([]TCP{s}); err != nil {
		t.Fatal(err)
	}
	c, err := net.Dial("tcp", s.Bind.String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := c.Read(make([]byte, 1)); err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("an idle connection was not closed:", err)
	}
	waitFor(t, "the idle connection to clear", func() bool { st, _ := m.Stats("db"); return st.Active == 0 })
	for i := 0; i < 20; i++ {
		_ = roundTrip(t, s.Bind, "x")
	}
	m.Close()
	waitFor(t, "goroutines to end", func() bool { return runtime.NumGoroutine() <= before+2 })
	if err := m.Apply(nil); err == nil {
		t.Error("a closed manager took an Apply")
	}
}

// A connection that flows one way only outlives the idle time: the other
// direction's read deadline must look at the shared last activity.
func TestTCPOneWayFlowIsNotIdle(t *testing.T) {
	sink, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer sink.Close()
	got := make(chan int, 1)
	go func() {
		c, err := sink.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		n, _ := io.Copy(io.Discard, c)
		got <- int(n)
	}()
	m := NewManager(&fakeDialer{})
	defer m.Close()
	s := spec(t, "up", Backend{ID: "b", Address: sink.Addr().String()})
	s.Idle = 300 * time.Millisecond
	if err := m.Apply([]TCP{s}); err != nil {
		t.Fatal(err)
	}
	c, err := net.Dial("tcp", s.Bind.String())
	if err != nil {
		t.Fatal(err)
	}
	// Send a byte every 100ms for 1s (over three idle times); the backend
	// never answers.
	for i := 0; i < 10; i++ {
		if _, err := c.Write([]byte("x")); err != nil {
			t.Fatal("the connection was cut while bytes still flowed:", i, err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	_ = c.Close()
	select {
	case n := <-got:
		if n != 10 {
			t.Fatal("backend got", n)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("backend never saw the end")
	}
}
