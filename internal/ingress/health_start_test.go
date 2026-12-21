// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/sfcp/sfcptest"
)

// lab 2026-12-01 19:29 KST: after sfcd restarted, a backend whose node
// was still coming up failed its first check and answered 503 for the
// whole recheck wait (3 minutes) though it was up seconds later. A
// target not yet seen healthy retries at the check interval for one
// wait; once seen healthy, a failure holds it down a wait as before.
func TestHealthStartingTargetRetries(t *testing.T) {
	const wait = 4 * time.Second
	healthRecheck = wait
	defer func() { healthRecheck = 0 }()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var up atomic.Bool
	var probes atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			probes.Add(1)
		}
		if !up.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		io.WriteString(w, "ok")
	}))
	defer backend.Close()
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
	s.Services[0].Backends[0].HealthPath = "/health"
	if err = m.Reconcile(ctx, "app-b", 1, 1, &s); err != nil {
		t.Fatal(err)
	}
	host := "b.test:" + strconv.Itoa(int(address.Port()))
	toB := tree.SlotValue{Kind: tree.SlotBalance, Entries: []tree.Entry{{ID: "e-b", Target: tree.Target{Kind: tree.TargetApp, Tenant: "team", Name: "app-b", Service: "web", Port: 8080}}}}
	m.SetTree(2, treeApply(t, tree.Tree{}, treeOp(t, tree.OpDomainAdd, "b.test", tree.DomainValue{}), treeOp(t, tree.OpSlotAdd, host+"/", toB)), treeTestResolver)
	m.OpenTree()
	client := &http.Client{Timeout: 2 * time.Second}
	defer client.CloseIdleConnections()
	get := func() int {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, "GET", "http://"+address.String()+"/", nil)
		req.Host = "b.test"
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	for deadline := time.Now().Add(2 * time.Second); probes.Load() == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("no first probe")
		}
	}
	started := time.Now()
	if code := get(); code != 503 {
		t.Fatal("starting backend answered before its check", code)
	}
	time.Sleep(1500 * time.Millisecond)
	up.Store(true)
	for get() != 200 {
		if time.Since(started) > wait-500*time.Millisecond {
			t.Fatal("starting backend held down for the whole wait", probes.Load())
		}
		time.Sleep(50 * time.Millisecond)
	}
	// Seen healthy: a failure now holds it down for the wait, with no
	// retries at the interval.
	up.Store(false)
	key := healthTargetKey(s.Services[0].Backends[0])
	m.health.down(key, "", time.Now())
	before := probes.Load()
	time.Sleep(2500 * time.Millisecond)
	if n := probes.Load(); n != before {
		t.Fatal("a target seen healthy retried before its recheck", before, n)
	}
	if code := get(); code != 503 {
		t.Fatal("down backend answered", code)
	}
}
