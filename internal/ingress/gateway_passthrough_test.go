// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/netip"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// passBackend answers the instance's plain health probe and, on a TLS
// connection, completes the handshake with its own certificate and says who
// it is: a client that verifies that certificate was passed through.
func passBackend(t *testing.T) (addr string, roots *x509.CertPool, tlsConns func() int) {
	t.Helper()
	cert, trust := ingressCertificate(t)
	pair, err := tls.LoadX509KeyPair(cert.CertFile, cert.KeyFile)
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	var count atomicCounter
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				r := bufio.NewReader(c)
				first, err := r.Peek(1)
				if err != nil {
					return
				}
				if first[0] != 0x16 {
					_, _ = io.WriteString(c, "HTTP/1.0 200 OK\r\n\r\nok")
					return
				}
				count.add()
				s := tls.Server(&bufferedConn{Conn: c, r: r}, &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS13})
				if s.Handshake() == nil {
					_, _ = io.WriteString(s, "from-the-backend")
					_ = s.CloseWrite()
				}
			}()
		}
	}()
	return l.Addr().String(), trust.RootCAs, count.get
}

type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (b *bufferedConn) Read(p []byte) (int, error) { return b.r.Read(p) }

type atomicCounter struct{ n atomic.Int64 }

func (c *atomicCounter) add()     { c.n.Add(1) }
func (c *atomicCounter) get() int { return int(c.n.Load()) }

type passFixture struct {
	m    *Manager
	g    string
	port uint16
	hits func() int
	pool *x509.CertPool
}

// newPassFixture stands a TLS gateway on a loopback port with a passthrough
// seat db.example.test:PORT (and a terminated host on the same port when
// terminated is set) whose slot targets an app with the passBackend.
func newPassFixture(t *testing.T, seat bool) *passFixture {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	addr, pool, hits := passBackend(t)
	certificate, _ := ingressCertificate(t)
	m, err := openWithCertificates(ctx, filepath.Join(t.TempDir(), "ingress.db"), boundaryDependencies{}, certificate)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	endpoint := netip.MustParseAddrPort(ingressPort(t))
	if err = m.ConfigureGateways(GatewayConfiguration{Local: Gateway{Enabled: true, Addresses: []netip.Addr{endpoint.Addr()}, Ports: []uint16{endpoint.Port()}, AllowedSources: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}, Listeners: []Listener{{ID: "web", Address: endpoint.String(), TLS: true}}}}, nil); err != nil {
		t.Fatal(err)
	}
	m.SetNodeBind("127.0.0.1:1")
	spec := sharedTestSpec("team", "app-db", "db.example.test", "http://"+addr)
	spec.Services[0].Source = &ServiceSource{Service: "web", Port: 8080}
	if err = m.Reconcile(ctx, "app-db", 1, 1, &spec); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if o, _ := m.Observe("app-db"); o.Ready {
			break
		} else if time.Now().After(end) {
			t.Fatal("the instance did not become healthy", o)
		}
	}
	p := strconv.Itoa(int(endpoint.Port()))
	address := "db.example.test:" + p
	ops := []tree.Op{
		treeOp(t, tree.OpDomainAdd, "example.test", tree.DomainValue{}),
		treeOp(t, tree.OpSlotAdd, address, tree.SlotValue{Kind: tree.SlotBalance, Entries: []tree.Entry{{ID: "e", Target: tree.Target{Kind: tree.TargetApp, Tenant: "team", Name: "app-db", Service: "web", Port: 8080}}}}),
	}
	if seat {
		ops = append(ops, treeOp(t, tree.OpRoutableSet, address, tree.RoutableValue{Kind: tree.PointPort, Routable: &tree.RoutableRef{Kind: "ingress/tls-passthrough:v1", Resolved: "ingress/tls-passthrough:v1"}}))
	}
	m.SetTree(2, treeApply(t, tree.Tree{}, ops...), treeTestResolver)
	m.OpenTree()
	if err = m.SyncL4("node-a", nil); err != nil {
		t.Fatal(err)
	}
	return &passFixture{m: m, g: endpoint.String(), port: endpoint.Port(), hits: hits, pool: pool}
}

func (f *passFixture) handshake(name string) (string, error) {
	// The test certificate names example.test whatever the SNI, so the
	// chain is checked by hand: it must verify against the backend's own
	// root, which only a passed-through handshake can show.
	c, err := tls.DialWithDialer(&net.Dialer{Timeout: time.Second}, "tcp", f.g, &tls.Config{ServerName: name, InsecureSkipVerify: true, MinVersion: tls.VersionTLS13})
	if err != nil {
		return "", err
	}
	defer c.Close()
	if _, err = c.ConnectionState().PeerCertificates[0].Verify(x509.VerifyOptions{Roots: f.pool, DNSName: "example.test"}); err != nil {
		return "", err
	}
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	b, err := io.ReadAll(c)
	return string(b), err
}

func (f *passFixture) unmatched() uint64 {
	f.m.gatewayMu.Lock()
	defer f.m.gatewayMu.Unlock()
	var n uint64
	for _, g := range f.m.gateways {
		n += g.unmatched.Load()
	}
	return n
}

// The seat's host is passed through untouched: the client verifies the
// backend's own certificate, and the gateway never terminated TLS.
func TestGatewayPassesATLSHostThroughToItsBackend(t *testing.T) {
	f := newPassFixture(t, true)
	got, err := f.handshake("db.example.test")
	if err != nil || got != "from-the-backend" {
		t.Fatalf("passthrough: %q %v", got, err)
	}
	if f.hits() != 1 {
		t.Fatalf("the backend saw %d TLS connections, want 1", f.hits())
	}
	if f.unmatched() != 0 {
		t.Fatal("the HTTP server took a passed-through connection")
	}
}

// What is not a seat's host reaches the HTTP server as before, byte for
// byte: another name, no name, and plain HTTP on the TLS port.
func TestGatewayReplaysOtherConnectionsToTheHTTPServer(t *testing.T) {
	f := newPassFixture(t, true)
	if _, err := f.handshake("other.example.test"); err == nil {
		t.Fatal("an unknown host completed a handshake")
	}
	c, err := net.DialTimeout("tcp", f.g, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	_, _ = io.WriteString(c, "GET / HTTP/1.0\r\n\r\n")
	b, _ := io.ReadAll(c)
	if !strings.Contains(string(b), "HTTP/1.0 400") && !strings.Contains(string(b), "HTTP/1.1 400") {
		t.Fatalf("plain HTTP on the TLS port: %q", b)
	}
	if f.hits() != 0 {
		t.Fatal("a connection that is not the seat's reached the backend")
	}
	if f.unmatched() == 0 {
		t.Fatal("the unknown host did not reach the HTTP server's handshake")
	}
}

// A seat that is switched off never falls back to terminating the host.
func TestGatewayEndsAPassthroughHostWhoseSeatIsNotServed(t *testing.T) {
	f := newPassFixture(t, true)
	tr := f.m.tree.Load().view.Tree()
	for id, s := range tr.Slots {
		s.Off = true
		tr.Slots[id] = s
	}
	f.m.SetTree(3, tr, treeTestResolver)
	if err := f.m.SyncL4("node-a", nil); err != nil {
		t.Fatal(err)
	}
	if got, err := f.handshake("db.example.test"); err == nil {
		t.Fatalf("a switched-off seat answered: %q", got)
	}
	if f.hits() != 0 || f.unmatched() != 0 {
		t.Fatal("the connection was passed on or terminated")
	}
}

// Without a seat the gateway reads nothing: the port's connections go to the
// HTTP server directly.
func TestGatewayWithoutASeatDoesNotReadServerNames(t *testing.T) {
	f := newPassFixture(t, false)
	for _, g := range f.m.gateways {
		if g.readsServerNames() {
			t.Fatal("a gateway with no passthrough seat reads server names")
		}
	}
}

// A ClientHello that claims more than the limit ends the connection (one
// reason line per port, not per client) and never reaches the HTTP server.
func TestGatewayClosesAHelloOverTheLimit(t *testing.T) {
	f := newPassFixture(t, true)
	c, err := net.DialTimeout("tcp", f.g, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	_, _ = c.Write([]byte{0x16, 3, 1, 0, 4, 1, 0xff, 0xff, 0xff})
	if n, err := c.Read(make([]byte, 16)); err == nil || n != 0 {
		t.Fatalf("the connection was kept: %d %v", n, err)
	}
	if f.unmatched() != 0 || f.hits() != 0 {
		t.Fatal("an oversized hello was passed on")
	}
}

func TestPeekCounterBoundsTheConnectionsBeingRead(t *testing.T) {
	var c peekCounter
	for i := 0; i < 3; i++ {
		if !c.tryAdd(3) {
			t.Fatal("under the limit")
		}
	}
	if c.tryAdd(3) {
		t.Fatal("over the limit")
	}
	c.done()
	if !c.tryAdd(3) {
		t.Fatal("a finished read frees its place")
	}
}

func TestFallbackListenerEndsOnCloseAndClosesWhatWaits(t *testing.T) {
	f := newFallbackListener(&net.TCPAddr{})
	a, b := net.Pipe()
	defer b.Close()
	if !f.put(a) {
		t.Fatal("put")
	}
	_ = f.Close()
	if _, err := f.Accept(); err == nil {
		t.Fatal("accept after close")
	}
	if f.put(a) {
		t.Fatal("put after close")
	}
	_ = b.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := b.Read(make([]byte, 1)); err == nil {
		t.Fatal("a waiting connection was kept open")
	}
}
