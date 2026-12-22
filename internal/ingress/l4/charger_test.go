// SPDX-License-Identifier: Apache-2.0

package l4

import (
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

// fakeCharger is a node budget of limit units.
type fakeCharger struct {
	limit, used atomic.Int64
	// bytes held by open items, and the last cost asked.
	bytes, last atomic.Int64
}

func (c *fakeCharger) Use(bytes int64) error {
	if c.used.Add(1) > c.limit.Load() {
		c.used.Add(-1)
		return errors.New("share used up")
	}
	c.bytes.Add(bytes)
	c.last.Store(bytes)
	return nil
}
func (c *fakeCharger) Release(bytes int64) { c.used.Add(-1); c.bytes.Add(-bytes) }

// A connection takes one unit of the node budget while it is open; one that
// finds the share used up is refused as a limit, and the unit comes back when
// the connection ends.
func TestTCPConnectionsShareTheNodeBudget(t *testing.T) {
	addr, _ := echoServer(t)
	m := NewManager(&fakeDialer{})
	defer m.Close()
	ch := &fakeCharger{}
	ch.limit.Store(2)
	m.SetCharger(ch)
	s := spec(t, "db", Backend{ID: "b1", Address: addr})
	if err := m.Apply([]TCP{s}); err != nil {
		t.Fatal(err)
	}
	open := func() net.Conn {
		c, err := net.DialTimeout("tcp", s.Bind.String(), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		_ = c.SetDeadline(time.Now().Add(2 * time.Second))
		return c
	}
	a, b := open(), open()
	defer a.Close()
	defer b.Close()
	for _, c := range []net.Conn{a, b} {
		_, _ = c.Write([]byte("x"))
		buf := make([]byte, 1)
		if _, err := c.Read(buf); err != nil {
			t.Fatal("a connection inside the share was not served:", err)
		}
	}
	if ch.used.Load() != 2 || ch.bytes.Load() != 2*TCPConnBytes {
		t.Fatal(ch.used.Load(), ch.bytes.Load())
	}
	if err := roundTrip(t, s.Bind, "x"); err == nil {
		t.Fatal("a connection past the share was served")
	}
	if st, _ := m.Stats("db"); st.RefusedLimit != 1 {
		t.Fatal(st)
	}
	_ = a.Close()
	waitFor(t, "the unit coming back", func() bool { return ch.used.Load() == 1 })
	if err := roundTrip(t, s.Bind, "y"); err != nil {
		t.Fatal("a freed unit was not usable:", err)
	}
	waitFor(t, "all units back", func() bool { return ch.used.Load() == 1 && ch.bytes.Load() == TCPConnBytes })
	// Without a charger nothing is counted.
	m.SetCharger(nil)
	if err := roundTrip(t, s.Bind, "z"); err != nil {
		t.Fatal(err)
	}
}

// A udp flow takes a unit while it lasts; a second client's flow past the
// share is dropped, and the unit returns when the idle flow ends.
func TestUDPFlowsShareTheNodeBudget(t *testing.T) {
	m := NewManager(&packetDialer{})
	defer m.Close()
	ch := &fakeCharger{}
	ch.limit.Store(1)
	m.SetCharger(ch)
	s := udpSpec(t, "wg", Backend{ID: "b1", Address: udpEcho(t)})
	s.Idle = 200 * time.Millisecond
	if err := m.ApplyUDP([]UDP{s}); err != nil {
		t.Fatal(err)
	}
	first := udpClient(t, s.Bind)
	echoRetry(t, first, "hi")
	if ch.used.Load() != 1 || ch.last.Load() != UDPFlowBytes {
		t.Fatal(ch.used.Load(), ch.last.Load())
	}
	second := udpClient(t, s.Bind)
	if echo(second, "no", 300*time.Millisecond) == nil {
		t.Fatal("a flow past the share was served")
	}
	waitFor(t, "the idle flow's unit to come back", func() bool { return ch.used.Load() == 0 })
	echoRetry(t, second, "now")
}
