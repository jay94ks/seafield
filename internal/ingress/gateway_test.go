// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/ingress/tree"
)

func TestSharedGatewayRejectsCrossHostSNIAndLocalSourceBeforeHTTP(t *testing.T) {
	m := &Manager{}
	slot := tree.SlotValue{Kind: tree.SlotStatic, Static: &tree.Static{Status: 200}}
	m.SetTree(1, treeApply(t, tree.Tree{},
		treeOp(t, tree.OpDomainAdd, "a.test", tree.DomainValue{}),
		treeOp(t, tree.OpDomainAdd, "b.test", tree.DomainValue{}),
		treeOp(t, tree.OpSlotAdd, "a.test:443/admin", slot),
		treeOp(t, tree.OpSlotAdd, "b.test:443/admin", slot),
	), treeTestResolver)
	m.OpenTree()
	g := &sharedGateway{manager: m, kind: "local", definition: Listener{ID: "web", Address: "10.0.0.1:443", TLS: true}, allowed: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}}
	request := httptest.NewRequest("GET", "https://a.test/admin", nil)
	request.TLS = &tls.ConnectionState{ServerName: "b.test"}
	request.RemoteAddr = "10.1.2.3:1234"
	response := httptest.NewRecorder()
	g.ServeHTTP(response, request)
	if response.Code != 421 {
		t.Fatal("another host's TLS authority accepted", response.Code)
	}
	for _, row := range []struct {
		address string
		allowed bool
	}{{"10.1.2.3:1", true}, {"192.0.2.1:1", false}} {
		address := netip.MustParseAddrPort(row.address)
		if g.sourceAllowed(net.UDPAddrFromAddrPort(address)) != row.allowed {
			t.Fatal("source gate", row)
		}
	}
}

func sharedTestSpec(tenant, app, hostname, backend string) Spec {
	address := netip.MustParseAddrPort(strings.TrimPrefix(backend, "http://"))
	return Spec{Schema: 1, Owner: "owner", Tenant: tenant, App: app, Listeners: []Listener{{ID: "shared", Shared: "web"}}, Routes: []Route{{ID: "root", Host: hostname, Prefix: "/", Service: "web"}}, Services: []Service{{ID: "web", Backends: []BackendSpec{{ID: app, Task: "task/" + app, Node: "node-a", Network: "net", Generation: 1, Address: address.Addr(), Port: address.Port(), Weight: 1, Capacity: 2, HealthPath: "/"}}}}, MaxRequests: 2, MaxConnections: 8, MaxHeaderBytes: 4096, BufferBytes: 128 << 10, MaxBodyBytes: 1024, RequestTimeoutMS: 2000, DialTimeoutMS: 200, ResponseHeaderTimeoutMS: 500, HealthIntervalMS: 50}
}
func TestGatewayConfigurationRejectsUnspecifiedOverlappingAndForeignAddresses(t *testing.T) {
	for _, configuration := range []GatewayConfiguration{{Local: Gateway{Enabled: true, Addresses: []netip.Addr{netip.IPv4Unspecified()}, Ports: []uint16{443}, Listeners: []Listener{{ID: "web", Address: "0.0.0.0:443", TLS: true}}}}, {Local: Gateway{Addresses: []netip.Addr{netip.MustParseAddr("192.0.2.1")}}, External: Gateway{Addresses: []netip.Addr{netip.MustParseAddr("192.0.2.1")}}}, {Local: Gateway{Enabled: true, Addresses: []netip.Addr{netip.MustParseAddr("192.0.2.1")}, Ports: []uint16{443}, Listeners: []Listener{{ID: "web", Address: "192.0.2.2:443", TLS: true}}}}} {
		if configuration.Validate() == nil {
			t.Fatal("unsafe gateway accepted", configuration)
		}
	}
}
func TestSharedGatewayTwoTenantsRetainSocketAndSelectedRouteBlock(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "tenant-a") }))
	defer first.Close()
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "tenant-b") }))
	defer second.Close()
	m, err := Open(ctx, filepath.Join(t.TempDir(), "ingress.db"), boundaryDependencies{})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	address := netip.MustParseAddrPort(ingressPort(t))
	if err = m.ConfigureGateways(GatewayConfiguration{Local: Gateway{Enabled: true, Addresses: []netip.Addr{address.Addr()}, Ports: []uint16{address.Port()}, AllowedSources: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}, Listeners: []Listener{{ID: "web", Address: address.String()}}}}, nil); err != nil {
		t.Fatal(err)
	}
	if err = m.SetBlocks(1, "node-a", nil, uint64(time.Now().Unix())); err != nil {
		t.Fatal(err)
	}
	a := sharedTestSpec("tenant-a", "app-a", "a.test", first.URL)
	b := sharedTestSpec("tenant-b", "app-b", "b.test", second.URL)
	routeSpecsViaTree(t, m, []uint16{address.Port()}, a, b)
	if err = m.Reconcile(ctx, "app-a", 1, 1, &a); err != nil {
		t.Fatal(err)
	}
	if err = m.Reconcile(ctx, "app-b", 1, 1, &b); err != nil {
		t.Fatal(err)
	}
	wait := time.Now().Add(3 * time.Second)
	for {
		oa, _ := m.Observe("app-a")
		ob, _ := m.Observe("app-b")
		if oa.Ready && ob.Ready {
			break
		}
		if time.Now().After(wait) {
			t.Fatal("shared instances did not become healthy", oa, ob)
		}
		time.Sleep(10 * time.Millisecond)
	}
	client := &http.Client{Timeout: time.Second}
	defer client.CloseIdleConnections()
	request := func(host string) (int, string) {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, "GET", "http://"+address.String()+"/", nil)
		req.Host = host
		response, e := client.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		defer response.Body.Close()
		raw, e := io.ReadAll(io.LimitReader(response.Body, 1024))
		if e != nil {
			t.Fatal(e)
		}
		return response.StatusCode, string(raw)
	}
	if code, body := request("a.test"); code != 200 || body != "tenant-a" {
		t.Fatal(code, body)
	}
	if code, body := request("b.test"); code != 200 || body != "tenant-b" {
		t.Fatal(code, body)
	}
	if code, _ := request("unknown.test"); code != 404 {
		t.Fatal("unknown host admitted", code)
	}
	now := uint64(time.Now().Unix())
	block := Block{ID: "only-a", Scope: "route", Tenant: "tenant-a", App: "app-a", Key: "app-a", Route: "root", Host: "a.test", Prefix: "/", Gateway: "local", Response: "503", CreatedAt: now, Actor: "admin"}
	if err = m.SetBlocks(2, "node-a", []Block{block}, now); err != nil {
		t.Fatal(err)
	}
	if code, _ := request("a.test"); code != 503 {
		t.Fatal("route block ineffective", code)
	}
	if code, body := request("b.test"); code != 200 || body != "tenant-b" {
		t.Fatal("other tenant interrupted", code, body)
	}
	blocked, ok := m.Snapshot("app-a", uint64(time.Now().UnixMilli()))
	if !ok || blocked.BlockRevision != 2 || len(blocked.Blocks) != 1 || blocked.Blocks[0].ID != block.ID {
		t.Fatal("pending unblock lost the actual older policy receipt", blocked)
	}
	if err = m.SetBlocks(3, "node-a", nil, now); err != nil {
		t.Fatal(err)
	}
	if code, _ := request("a.test"); code != 200 {
		t.Fatal("unblock ineffective", code)
	}
	// A request is recorded when its handler returns, which can be after the
	// client already has the response: wait for the three tenant-a requests to
	// be recorded instead of reading the metrics at once.
	var snapshot InstanceSnapshot
	deadline := time.Now().Add(10 * time.Second)
	for {
		snapshot, ok = m.Snapshot("app-a", uint64(time.Now().UnixMilli()))
		if ok && snapshot.Metrics.Instance.Requests >= 3 || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !ok || snapshot.BlockRevision != 3 || len(snapshot.Blocks) != 0 || snapshot.Metrics.Instance.Requests < 3 || snapshot.Metrics.Instance.Blocked != 1 {
		t.Fatal("actual request instrumentation missing", snapshot)
	}
}

func TestBlockedRetryAfter(t *testing.T) {
	response := httptest.NewRecorder()
	blockResponse(response, httptest.NewRequest("GET", "http://app.test/", nil), Block{Response: "503", ExpiresAt: uint64(time.Now().Unix()) + 60})
	if response.Code != 503 || response.Header().Get("Retry-After") == "" {
		t.Fatal("temporary denial lacks retry delay", response)
	}
}

// Ingress on with no gateways set (a server that joined with the engine,
// A716) opens no port, whatever the tree holds.
func TestNoGatewaysOpenNoPort(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m, err := Open(ctx, filepath.Join(t.TempDir(), "ingress.db"), boundaryDependencies{})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if err = m.ConfigureGateways(GatewayConfiguration{}, nil); err != nil {
		t.Fatal(err)
	}
	m.SetTree(1, treeApply(t, tree.Tree{},
		treeOp(t, tree.OpDomainAdd, "a.test", tree.DomainValue{}),
		treeOp(t, tree.OpSlotAdd, "a.test:443/", tree.SlotValue{Kind: tree.SlotStatic, Static: &tree.Static{Status: 200}}),
	), treeTestResolver)
	m.OpenTree()
	m.SettleGateways()
	if got := m.ListenEndpoints(); len(got) != 0 || len(m.Gateways()) != 0 {
		t.Fatal("listens without a gateway", got)
	}
}
