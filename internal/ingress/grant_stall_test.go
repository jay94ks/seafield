// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/sfcp/sfcptest"
)

// meshGrantDeps dials grants over a real mesh, as the node's ingress does.
type meshGrantDeps struct {
	grantDeps
	mesh  *sfcp.Transport
	owner sfcp.Peer
}

type meshConn struct{ sfcp.Stream }

func (meshConn) LocalAddr() net.Addr  { return &net.TCPAddr{} }
func (meshConn) RemoteAddr() net.Addr { return &net.TCPAddr{} }
func (c meshConn) SetReadDeadline(t time.Time) error {
	return c.Stream.(sfcp.DuplexStream).SetReadDeadline(t)
}
func (c meshConn) SetWriteDeadline(t time.Time) error {
	return c.Stream.(sfcp.DuplexStream).SetWriteDeadline(t)
}

func (d *meshGrantDeps) DialGrant(ctx context.Context, _ BackendSpec) (net.Conn, error) {
	session, err := d.mesh.Dial(ctx, d.owner)
	if err != nil {
		return nil, &GrantError{Code: "unreachable", Err: err}
	}
	stream, _, err := session.OpenIngressConnect(ctx, []byte(`{}`))
	if err != nil {
		return nil, &GrantError{Code: "unreachable", Err: err}
	}
	return meshConn{stream}, nil
}

// grantMesh is a gateway and an owner that connects every grant to target.
// With ownerDials the gateway dials nobody and accepts the owner's
// connection.
func grantMesh(t *testing.T, target string, ownerDials bool) (*sfcp.Transport, sfcp.Peer) {
	t.Helper()
	var ids [2]*identity.Identity
	for i := range ids {
		id, err := identity.Create(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		ids[i] = id
	}
	peers := map[sfcp.Identity]sfcp.Peer{}
	for i, name := range []string{"gateway", "owner"} {
		key := sfcp.Identity(ids[i].Public)
		peers[key] = sfcp.Peer{ID: name, Policy: sfcp.Policy{Key: key, Member: true, Respond: true, Report: true}}
	}
	lookup := func(key sfcp.Identity) (sfcp.Peer, bool) { p, ok := peers[key]; return p, ok }
	var nodes [2]*sfcp.Transport
	for i := range nodes {
		n, err := sfcp.NewTransport(ids[i], [32]byte{95}, lookup)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = n.Close() })
		if err = n.OnIngressConnect(func(ctx context.Context, _ *sfcp.Session, _ []byte) (io.ReadWriteCloser, []byte, error) {
			c, err := (&net.Dialer{}).DialContext(ctx, "tcp", target)
			return c, []byte(`{}`), err
		}); err != nil {
			t.Fatal(err)
		}
		if err = n.Listen("127.0.0.1:0"); err != nil {
			t.Fatal(err)
		}
		nodes[i] = n
	}
	for i := range ids {
		key := sfcp.Identity(ids[i].Public)
		p := peers[key]
		p.Endpoint = nodes[i].Addr().String()
		peers[key] = p
	}
	owner := peers[sfcp.Identity(ids[1].Public)]
	if ownerDials {
		nodes[0].SetInboundOnly(true)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := nodes[1].Dial(ctx, peers[sfcp.Identity(ids[0].Public)]); err != nil {
			t.Fatal(err)
		}
		for !nodes[0].Connected(owner.Key) {
			if ctx.Err() != nil {
				t.Fatal("the owner's connection did not arrive")
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	return nodes[0], owner
}

// Clients that stop reading hold only their own streams: a new request passes
// beside them at once, and the route's idle limit ends their backend streams.
func TestStalledGrantsLeaveOtherRequestsAndEndAtTheIdleLimit(t *testing.T) {
	const idle = 4 * time.Second
	for _, v := range []struct {
		name       string
		first      int64
		ownerDials bool
	}{
		{"gateway dialed, never read", 0, false},
		{"gateway dialed, read fast then stalled", 2 << 20, false},
		{"owner dialed, never read", 0, true},
		{"owner dialed, read fast then stalled", 2 << 20, true},
	} {
		t.Run(v.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var streaming atomic.Int64
			app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/stream" {
					io.WriteString(w, "ok")
					return
				}
				// The app does not look for a closed request side: only a
				// failed write ends this stream.
				c, buffered, err := w.(http.Hijacker).Hijack()
				if err != nil {
					return
				}
				defer c.Close()
				streaming.Add(1)
				defer streaming.Add(-1)
				_, _ = buffered.WriteString("HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\n\r\n")
				if buffered.Flush() != nil {
					return
				}
				chunk := make([]byte, 32<<10)
				for {
					if _, err := c.Write(chunk); err != nil {
						return
					}
				}
			}))
			defer app.Close()
			const stalled = 24
			gateway, owner := grantMesh(t, strings.TrimPrefix(app.URL, "http://"), v.ownerDials)
			deps := &meshGrantDeps{grantDeps: grantDeps{boundaryDependencies: boundaryDependencies{}}, mesh: gateway, owner: owner}
			address := startGrantOnly(t, ctx, deps, RouteLimits{TimeoutMS: 60_000, IdleMS: idle.Milliseconds(), ResponseMS: 2000, BodyBytes: 1024, Requests: stalled + 8})
			start := time.Now()
			var opened sync.WaitGroup
			for range stalled {
				c, err := net.Dial("tcp", address.String())
				if err != nil {
					t.Fatal(err)
				}
				defer c.Close()
				_ = c.(*net.TCPConn).SetReadBuffer(4 << 10)
				if _, err = io.WriteString(c, "GET /stream HTTP/1.1\r\nHost: g.test\r\n\r\n"); err != nil {
					t.Fatal(err)
				}
				opened.Add(1)
				go func() {
					defer opened.Done()
					_ = c.SetReadDeadline(time.Now().Add(time.Second))
					_, _ = io.CopyN(io.Discard, c, v.first)
				}()
			}
			opened.Wait()
			time.Sleep(500 * time.Millisecond)
			get := func(timeout time.Duration) bool {
				req, _ := http.NewRequestWithContext(ctx, "GET", "http://"+address.String()+"/", nil)
				req.Host = "g.test"
				response, err := (&http.Client{Timeout: timeout, Transport: &http.Transport{DisableKeepAlives: true}}).Do(req)
				if err != nil {
					return false
				}
				defer response.Body.Close()
				body, _ := io.ReadAll(response.Body)
				return string(body) == "ok"
			}
			t.Logf("setup %v, backend streams %d", time.Since(start), streaming.Load())
			if !get(time.Second) {
				t.Fatalf("a new request is held by the stalled clients; backend streams %d", streaming.Load())
			}
			deadline := time.Now().Add(3 * idle)
			for streaming.Load() != 0 {
				if time.Now().After(deadline) {
					t.Fatalf("backend still streams to %d ended requests", streaming.Load())
				}
				time.Sleep(50 * time.Millisecond)
			}
		})
	}
}

// startGrantOnly runs a gateway whose only backend is a granted one, on a slot
// with limits.
func startGrantOnly(t *testing.T, ctx context.Context, deps Dependencies, limits RouteLimits) netip.AddrPort {
	t.Helper()
	address, _ := startGrantOnlyManager(t, ctx, deps, limits)
	return address
}

const grantOnlyKey = "grant/app-g#1.0"

func startGrantOnlyManager(t *testing.T, ctx context.Context, deps Dependencies, limits RouteLimits) (netip.AddrPort, *Manager) {
	t.Helper()
	m, err := Open(ctx, filepath.Join(t.TempDir(), "ingress.db"), deps)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	address := netip.MustParseAddrPort(sfcptest.Port(t))
	if err = m.ConfigureGateways(GatewayConfiguration{Local: Gateway{Enabled: true, Addresses: []netip.Addr{address.Addr()}, Ports: []uint16{address.Port()}, AllowedSources: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}, Listeners: []Listener{{ID: "web", Address: address.String()}}}}, nil); err != nil {
		t.Fatal(err)
	}
	if err = m.SetBlocks(1, "node-a", nil, uint64(time.Now().Unix())); err != nil {
		t.Fatal(err)
	}
	const key = grantOnlyKey
	s := sharedTestSpec("team", key, "g.test", "http://127.0.0.1:1")
	s.Services[0].Source = &ServiceSource{Service: "web", Port: 8080}
	granted := grantBackend(s.Services[0].Backends[0], strings.Repeat("ab", 32))
	granted.ID, granted.Task, granted.Port, granted.Capacity = "w2", "task/w2", 8080, limits.Requests
	s.Services[0].Backends = []BackendSpec{granted}
	s.ViaGrant = true
	s.MaxRequests, s.MaxConnections, s.BufferBytes = limits.Requests, 4*limits.Requests, limits.Requests*64<<10
	if err = m.Reconcile(ctx, key, 1, 1, &s); err != nil {
		t.Fatal(err)
	}
	wait := time.Now().Add(5 * time.Second)
	for o, _ := m.Observe(key); !o.Started; o, _ = m.Observe(key) {
		if time.Now().After(wait) {
			t.Fatal("instance did not start", o)
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(300 * time.Millisecond)
	host := "g.test:" + strconv.Itoa(int(address.Port()))
	raw, err := json.Marshal(limits)
	if err != nil {
		t.Fatal(err)
	}
	entries := []tree.Entry{{ID: "e", Target: tree.Target{Kind: tree.TargetApp, Tenant: "team", Name: key, Service: "web", Port: 8080}}}
	m.SetTree(2, treeApply(t, tree.Tree{}, treeOp(t, tree.OpDomainAdd, "g.test", tree.DomainValue{}), treeOp(t, tree.OpSlotAdd, host+"/", tree.SlotValue{Kind: tree.SlotBalance, Entries: entries, Limits: raw})), treeTestResolver)
	m.OpenTree()
	return address, m
}
