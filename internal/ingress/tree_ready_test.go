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
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/sfcp/sfcptest"
)

// The first readiness needs both an installed tree and an open gate.
func TestTreeReadyNeedsTreeAndGate(t *testing.T) {
	m := &Manager{}
	ready := func() bool {
		select {
		case <-m.treeReady():
			return true
		default:
			return false
		}
	}
	m.OpenTree()
	if ready() {
		t.Fatal("ready with no tree")
	}
	m.CloseTree()
	m.SetTree(1, tree.Tree{}, treeTestResolver)
	if ready() {
		t.Fatal("ready with a closed gate")
	}
	m.OpenTree()
	if !ready() {
		t.Fatal("not ready with a tree and an open gate")
	}
	// Later closes do not make requests wait again.
	m.CloseTree()
	treeReadyWait = time.Hour
	defer func() { treeReadyWait = 20 * time.Second }()
	if !m.waitTreeReady(context.Background()) {
		t.Fatal("waited after the first readiness")
	}
}

// lab 2026-12-06 11:19 KST: a restarted sfcd listens once its tree is
// installed but keeps the gate closed until its applied report is in, so
// the first requests got 503. A request that arrives before the first
// open gate waits for it and is answered.
func TestRequestBeforeTreeWaitsForIt(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	if err = m.Reconcile(ctx, "app-b", 1, 1, &s); err != nil {
		t.Fatal(err)
	}
	host := "b.test:" + strconv.Itoa(int(address.Port()))
	toB := tree.SlotValue{Kind: tree.SlotBalance, Entries: []tree.Entry{{ID: "e-b", Target: tree.Target{Kind: tree.TargetApp, Tenant: "team", Name: "app-b", Service: "web", Port: 8080}}}}
	m.SetTree(2, treeApply(t, tree.Tree{}, treeOp(t, tree.OpDomainAdd, "b.test", tree.DomainValue{}), treeOp(t, tree.OpSlotAdd, host+"/", toB)), treeTestResolver)
	got := make(chan int, 1)
	go func() {
		client := &http.Client{Timeout: 10 * time.Second}
		defer client.CloseIdleConnections()
		req, _ := http.NewRequestWithContext(ctx, "GET", "http://"+address.String()+"/", nil)
		req.Host = "b.test"
		res, err := client.Do(req)
		if err != nil {
			got <- -1
			return
		}
		res.Body.Close()
		got <- res.StatusCode
	}()
	select {
	case code := <-got:
		t.Fatal("answered before the tree", code)
	case <-time.After(500 * time.Millisecond):
	}
	m.OpenTree()
	if code := <-got; code != 200 {
		t.Fatal("request before the tree answered", code)
	}
}

// #1631 review: the bound counts from Open. A node whose tree never comes
// waits once, then answers at once.
func TestTreeReadyWaitCountsFromOpen(t *testing.T) {
	m := &Manager{openedAt: time.Now()}
	saved := treeReadyWait
	treeReadyWait = 150 * time.Millisecond
	defer func() { treeReadyWait = saved }()
	if m.waitTreeReady(context.Background()) {
		t.Fatal("ready with no tree")
	}
	started := time.Now()
	if m.waitTreeReady(context.Background()) || time.Since(started) > 50*time.Millisecond {
		t.Fatal("waited again after the bound", time.Since(started))
	}
}
