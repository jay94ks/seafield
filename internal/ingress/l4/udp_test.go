// SPDX-License-Identifier: Apache-2.0

package l4

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"runtime"
	"sync"
	"testing"
	"time"
)

// udpEcho answers every datagram with itself.
func udpEcho(t *testing.T) string {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pc.Close() })
	go func() {
		buf := make([]byte, MaxDatagram)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			_, _ = pc.WriteTo(buf[:n], from)
		}
	}()
	return pc.LocalAddr().String()
}

// packetDialer is a Dialer and a PacketDialer: a UDP socket to the backend's
// address, which keeps the datagram boundaries.
type packetDialer struct {
	fakeDialer
	mu    sync.Mutex
	dials []string
}

func (d *packetDialer) DialPacket(ctx context.Context, b Backend) (net.Conn, error) {
	d.mu.Lock()
	d.dials = append(d.dials, b.ID)
	bad := d.down[b.ID]
	d.mu.Unlock()
	if bad {
		return nil, errors.New("backend " + b.ID + " is down")
	}
	var nd net.Dialer
	return nd.DialContext(ctx, "udp", b.Address)
}

func freeUDP(t *testing.T) netip.AddrPort {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ap := netip.MustParseAddrPort(pc.LocalAddr().String())
	_ = pc.Close()
	return ap
}

func udpSpec(t *testing.T, key string, backends ...Backend) UDP {
	return UDP{Key: key, Bind: freeUDP(t), Backends: func() []Backend { return backends }, Idle: 5 * time.Second}
}

func udpClient(t *testing.T, to netip.AddrPort) *net.UDPConn {
	t.Helper()
	c, err := net.DialUDP("udp", nil, net.UDPAddrFromAddrPort(to))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// echo sends msg and waits for the reply; an error is no reply in time.
func echo(c *net.UDPConn, msg string, wait time.Duration) error {
	if _, err := c.Write([]byte(msg)); err != nil {
		return err
	}
	_ = c.SetReadDeadline(time.Now().Add(wait))
	b := make([]byte, 128)
	n, err := c.Read(b)
	if err != nil {
		return err
	}
	if string(b[:n]) != msg {
		return errors.New("echo differs: " + string(b[:n]))
	}
	return nil
}

// echoRetry sends until the flow is up (the first datagrams drop while it
// dials) or the time runs out.
func echoRetry(t *testing.T, c *net.UDPConn, msg string) {
	t.Helper()
	for i := 0; i < 40; i++ {
		if echo(c, msg, 100*time.Millisecond) == nil {
			return
		}
	}
	t.Fatal("no reply through the seat")
}

func TestUDPCarriesDatagramsBothWays(t *testing.T) {
	m := NewManager(&packetDialer{})
	defer m.Close()
	s := udpSpec(t, "wg", Backend{ID: "b1", Address: udpEcho(t)})
	if err := m.ApplyUDP([]UDP{s}); err != nil {
		t.Fatal(err)
	}
	c := udpClient(t, s.Bind)
	echoRetry(t, c, "hello")
	// Boundaries hold: two datagrams come back as two.
	for _, msg := range []string{"a", "bb", "ccc"} {
		if err := echo(c, msg, time.Second); err != nil {
			t.Fatal(msg, err)
		}
	}
	st, _ := m.UDPStats("wg")
	if st.Flows != 1 || st.BytesToClient < 11 {
		t.Fatal(st)
	}
}

func TestUDPSourcesAndLimits(t *testing.T) {
	m := NewManager(&packetDialer{})
	defer m.Close()
	s := udpSpec(t, "wg", Backend{ID: "b1", Address: udpEcho(t)})
	s.Sources = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	if err := m.ApplyUDP([]UDP{s}); err != nil {
		t.Fatal(err)
	}
	c := udpClient(t, s.Bind)
	if echo(c, "x", 200*time.Millisecond) == nil {
		t.Fatal("a client outside the sources was served")
	}
	if st, _ := m.UDPStats("wg"); st.RefusedSource == 0 || st.Flows != 0 {
		t.Fatal(st)
	}
	// Flow limit: a second client is dropped while the first holds the flow.
	s.Sources = nil
	s.Flows = 1
	if err := m.ApplyUDP([]UDP{s}); err != nil {
		t.Fatal(err)
	}
	echoRetry(t, c, "one")
	c2 := udpClient(t, s.Bind)
	if echo(c2, "two", 300*time.Millisecond) == nil {
		t.Fatal("a flow over the limit was served")
	}
	if st, _ := m.UDPStats("wg"); st.RefusedFlows == 0 || st.Flows != 1 {
		t.Fatal(st)
	}
	// Rate: a burst past the per-flow pps is cut.
	s.Flows, s.PPS = 0, 5
	if err := m.ApplyUDP([]UDP{s}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 50; i++ {
		_, _ = c.Write([]byte("burst"))
	}
	time.Sleep(200 * time.Millisecond)
	if st, _ := m.UDPStats("wg"); st.DroppedPPS == 0 {
		t.Fatal("a burst was not limited", st)
	}
}

// A silent flow ends after the idle time and a later datagram starts a new
// one; Apply without the service closes its socket and flows.
func TestUDPIdleAndRemoval(t *testing.T) {
	before := runtime.NumGoroutine()
	d := &packetDialer{}
	m := NewManager(d)
	s := udpSpec(t, "wg", Backend{ID: "b1", Address: udpEcho(t)})
	s.Idle = 150 * time.Millisecond
	if err := m.ApplyUDP([]UDP{s}); err != nil {
		t.Fatal(err)
	}
	c := udpClient(t, s.Bind)
	echoRetry(t, c, "hi")
	waitFor(t, "the idle flow to end", func() bool { st, _ := m.UDPStats("wg"); return st.Flows == 0 })
	echoRetry(t, c, "again")
	d.mu.Lock()
	n := len(d.dials)
	d.mu.Unlock()
	if n < 2 {
		t.Fatal("the second flow did not dial again", n)
	}
	if err := m.ApplyUDP(nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.UDPStats("wg"); ok {
		t.Fatal("the service is still listed")
	}
	if echo(c, "gone", 300*time.Millisecond) == nil {
		t.Fatal("a removed service answered")
	}
	if err := m.ApplyUDP([]UDP{s}); err != nil {
		t.Fatal(err)
	}
	echoRetry(t, c, "back")
	m.Close()
	waitFor(t, "goroutines to end", func() bool { return runtime.NumGoroutine() <= before+2 })
}

func TestUDPBackendsRotateAndMissingOnesCloseTheFlow(t *testing.T) {
	d := &packetDialer{fakeDialer: fakeDialer{down: map[string]bool{"dead": true}}}
	m := NewManager(d)
	defer m.Close()
	addr := udpEcho(t)
	s := udpSpec(t, "wg", Backend{ID: "dead", Address: addr}, Backend{ID: "live", Address: addr})
	none := udpSpec(t, "none")
	all := udpSpec(t, "down", Backend{ID: "dead", Address: addr})
	if err := m.ApplyUDP([]UDP{s, none, all}); err != nil {
		t.Fatal(err)
	}
	echoRetry(t, udpClient(t, s.Bind), "x")
	c := udpClient(t, none.Bind)
	_, _ = c.Write([]byte("x"))
	waitFor(t, "no-backend count", func() bool { st, _ := m.UDPStats("none"); return st.NoBackend == 1 && st.Flows == 0 })
	c = udpClient(t, all.Bind)
	_, _ = c.Write([]byte("x"))
	waitFor(t, "dial failure", func() bool { st, _ := m.UDPStats("down"); return st.DialFailed == 1 && st.Flows == 0 })
}

func TestUDPApplyReportsWhatItCannotServe(t *testing.T) {
	m := NewManager(&packetDialer{})
	defer m.Close()
	good := udpSpec(t, "good", Backend{ID: "b", Address: udpEcho(t)})
	dup := udpSpec(t, "good", Backend{ID: "b", Address: "x"})
	for name, bad := range map[string]UDP{
		"no key":      {Bind: good.Bind, Backends: good.Backends},
		"no port":     {Key: "p", Bind: netip.MustParseAddrPort("127.0.0.1:0"), Backends: good.Backends},
		"no backends": {Key: "n", Bind: freeUDP(t)},
		"negative":    {Key: "neg", Bind: freeUDP(t), Backends: good.Backends, PPS: -1},
	} {
		if err := m.ApplyUDP([]UDP{good, bad}); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if err := m.ApplyUDP([]UDP{good, dup}); err == nil {
		t.Error("a duplicate key was taken")
	}
	echoRetry(t, udpClient(t, good.Bind), "still")
	taken, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	clash := udpSpec(t, "clash", Backend{ID: "b", Address: "x"})
	clash.Bind = netip.MustParseAddrPort(taken.LocalAddr().String())
	if err := m.ApplyUDP([]UDP{good, clash}); err == nil {
		t.Error("a taken port was reported as served")
	}
	if _, ok := m.UDPStats("clash"); ok {
		t.Error("a service that could not listen is listed")
	}
}
