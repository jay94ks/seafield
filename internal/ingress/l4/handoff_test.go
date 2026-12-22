// SPDX-License-Identifier: Apache-2.0

package l4

import (
	"net"
	"net/netip"
	"runtime"
	"testing"
	"time"
)

func handoffSpec(key string, backends ...Backend) TCP {
	return TCP{Key: key, Handoff: true, Backends: func() []Backend { return backends }, DialTimeout: time.Second, Idle: 5 * time.Second}
}

// serveHandoff hands one end of a pipe to the service and returns the other.
func serveHandoff(t *testing.T, m *Manager, key string) (net.Conn, chan bool) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	client, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	accepted, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan bool, 1)
	go func() { served <- m.Handoff(key, accepted) }()
	return client, served
}

func TestHandoffServesAnAcceptedConnection(t *testing.T) {
	addr, _ := echoServer(t)
	m := NewManager(&fakeDialer{})
	defer m.Close()
	if err := m.ApplyHandoff([]TCP{handoffSpec("pt", Backend{ID: "b", Address: addr})}); err != nil {
		t.Fatal(err)
	}
	c, served := serveHandoff(t, m, "pt")
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := c.Write([]byte("tls bytes")); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 9)
	if _, err := readFull(c, got); err != nil || string(got) != "tls bytes" {
		t.Fatal(string(got), err)
	}
	_ = c.Close()
	if !<-served {
		t.Fatal("the service did not take the connection")
	}
	if st, _ := m.HandoffStats("pt"); st.Accepted != 1 {
		t.Fatal(st)
	}
	// A key the node does not serve is left to the caller.
	if m.Handoff("other", nil) {
		t.Fatal("a missing service took a connection")
	}
}

func readFull(c net.Conn, b []byte) (int, error) {
	n := 0
	for n < len(b) {
		r, err := c.Read(b[n:])
		n += r
		if err != nil {
			return n, err
		}
	}
	return n, nil
}

func TestHandoffRulesAndRemoval(t *testing.T) {
	addr, _ := echoServer(t)
	before := runtime.NumGoroutine()
	m := NewManager(&fakeDialer{})
	s := handoffSpec("pt", Backend{ID: "b", Address: addr})
	s.Sources = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	if err := m.ApplyHandoff([]TCP{s}); err != nil {
		t.Fatal(err)
	}
	c, served := serveHandoff(t, m, "pt")
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := c.Read(make([]byte, 1)); err == nil {
		t.Fatal("a client outside the sources was served")
	}
	<-served
	if st, _ := m.HandoffStats("pt"); st.RefusedSource != 1 {
		t.Fatal(st)
	}
	// Sources change live; an open connection survives a change, not a removal.
	s.Sources = nil
	if err := m.ApplyHandoff([]TCP{s}); err != nil {
		t.Fatal(err)
	}
	c, served = serveHandoff(t, m, "pt")
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	_, _ = c.Write([]byte("x"))
	if _, err := readFull(c, make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	if err := m.ApplyHandoff(nil); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Read(make([]byte, 1)); err == nil {
		t.Fatal("an open connection survived the removal")
	}
	<-served
	if m.Handoff("pt", nil) {
		t.Fatal("a removed service took a connection")
	}
	if err := m.ApplyHandoff([]TCP{{Key: "bad", Backends: s.Backends, Connections: -1}, {Key: "", Backends: s.Backends}, {Key: "nb"}}); err == nil {
		t.Fatal("invalid handoff specs were taken")
	}
	m.Close()
	waitFor(t, "goroutines to end", func() bool { return runtime.NumGoroutine() <= before+2 })
}
