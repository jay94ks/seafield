// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/sfcp/sfcptest"
)

// After the connection to a backend's server came back, a request that still
// cannot reach the backend costs a retry at the check interval, not a whole
// recheck wait.
func TestReturnedServerBackendIsRetriedSoon(t *testing.T) {
	healthRecheck = time.Minute
	defer func() { healthRecheck = 0 }()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "ok") })
	backend := httptest.NewServer(handler)
	at := backend.Listener.Addr().String()
	m, err := Open(ctx, filepath.Join(t.TempDir(), "ingress.db"), boundaryDependencies{})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	address := netip.MustParseAddrPort(sfcptest.Port(t))
	if err = m.ConfigureGateways(GatewayConfiguration{Local: Gateway{Enabled: true, Addresses: []netip.Addr{address.Addr()}, Ports: []uint16{address.Port()}, AllowedSources: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}, Listeners: []Listener{{ID: "web", Address: address.String()}}}}, nil); err != nil {
		t.Fatal(err)
	}
	if err = m.SetBlocks(1, "node-a", nil, uint64(time.Now().Unix())); err != nil {
		t.Fatal(err)
	}
	s := sharedTestSpec("team", "app-b", "b.test", backend.URL)
	s.Services[0].Source = &ServiceSource{Service: "web", Port: 8080}
	s.Services[0].Backends[0].Node = "node-b"
	s.HealthIntervalMS = 1000
	if err = m.Reconcile(ctx, "app-b", 1, 1, &s); err != nil {
		t.Fatal(err)
	}
	host := "b.test:" + strconv.Itoa(int(address.Port()))
	entries := []tree.Entry{{ID: "e", Target: tree.Target{Kind: tree.TargetApp, Tenant: "team", Name: "app-b", Service: "web", Port: 8080}}}
	m.SetTree(2, treeApply(t, tree.Tree{}, treeOp(t, tree.OpDomainAdd, "b.test", tree.DomainValue{}), treeOp(t, tree.OpSlotAdd, host+"/", tree.SlotValue{Kind: tree.SlotBalance, Entries: entries})), treeTestResolver)
	m.OpenTree()
	client := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	get := func() int {
		req, _ := http.NewRequestWithContext(ctx, "GET", "http://"+address.String()+"/", nil)
		req.Host = "b.test"
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	served := func(within time.Duration) {
		t.Helper()
		for deadline := time.Now().Add(within); get() != 200; time.Sleep(50 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("not served within", within)
			}
		}
	}
	served(5 * time.Second)
	// Past the backend's own start, a failure holds it down a whole wait.
	m.health.mu.Lock()
	for _, target := range m.health.targets {
		target.startUntil = time.Time{}
	}
	m.health.mu.Unlock()
	backend.Close()
	if n := m.Returned("node-b"); n != 0 {
		t.Fatal("checked a backend that is not down", n)
	}
	if code := get(); code != 503 {
		t.Fatal("unreachable backend answered", code)
	}
	listener, err := net.Listen("tcp", at)
	if err != nil {
		t.Fatal(err)
	}
	again := &httptest.Server{Listener: listener, Config: &http.Server{Handler: handler}}
	again.Start()
	defer again.Close()
	served(5 * time.Second)
}
