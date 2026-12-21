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
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/sfcp/sfcptest"
)

// Jay 2026-12-01: a backend that fails its probe answers 503 until its
// check one recheck later; still down then, it is not probed again until
// a request comes, and that request starts another recheck.
func TestHealthRecheckAfterFailure(t *testing.T) {
	const wait = 600 * time.Millisecond
	healthRecheck = wait
	defer func() { healthRecheck = 0 }()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var up atomic.Bool
	var mu sync.Mutex
	var probes []time.Time
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			mu.Lock()
			probes = append(probes, time.Now())
			mu.Unlock()
		}
		if !up.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		io.WriteString(w, "ok")
	}))
	defer backend.Close()
	count := func() int { mu.Lock(); defer mu.Unlock(); return len(probes) }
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
	for deadline := time.Now().Add(2 * time.Second); count() == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("no first probe")
		}
	}
	// Down: 503, and no probe before the recheck (the interval is 50ms).
	if code := get(); code != 503 {
		t.Fatal("down backend answered", code)
	}
	time.Sleep(wait / 2)
	if n := count(); n != 1 {
		t.Fatal("probed again before the recheck", n)
	}
	time.Sleep(wait/2 + 300*time.Millisecond)
	if n := count(); n != 2 {
		t.Fatal("recheck", n)
	}
	// Still down at the recheck: no probe until a request, then one a
	// recheck after it.
	time.Sleep(wait + 200*time.Millisecond)
	if n := count(); n != 2 {
		t.Fatal("probed with no request", n)
	}
	up.Store(true)
	asked := time.Now()
	if code := get(); code != 503 {
		t.Fatal("down backend answered before its recheck", code)
	}
	for deadline := asked.Add(wait + time.Second); count() < 3; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("no recheck after the request")
		}
	}
	mu.Lock()
	third := probes[2]
	mu.Unlock()
	if third.Sub(asked) < wait-50*time.Millisecond {
		t.Fatal("recheck too early", third.Sub(asked))
	}
	for deadline := time.Now().Add(time.Second); get() != 200; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("recovered backend not serving")
		}
	}
}

// A request that cannot reach its backend answers 503, takes the backend
// down at once and starts its recheck: a backend back on its address is
// not probed (nor sent to) before then.
func TestHealthRecheckAfterUnreachableRequest(t *testing.T) {
	const wait = 600 * time.Millisecond
	healthRecheck = wait
	defer func() { healthRecheck = 0 }()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var probes atomic.Int32
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			probes.Add(1)
		}
		io.WriteString(w, "ok")
	})
	backend := httptest.NewServer(handler)
	address := netip.MustParseAddrPort(sfcptest.Port(t))
	m, err := Open(ctx, filepath.Join(t.TempDir(), "ingress.db"), boundaryDependencies{})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if err = m.ConfigureGateways(GatewayConfiguration{Local: Gateway{Enabled: true, Addresses: []netip.Addr{address.Addr()}, Ports: []uint16{address.Port()}, AllowedSources: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}, Listeners: []Listener{{ID: "web", Address: address.String()}}}}, nil); err != nil {
		t.Fatal(err)
	}
	if err = m.SetBlocks(1, "node-a", nil, uint64(time.Now().Unix())); err != nil {
		t.Fatal(err)
	}
	s := sharedTestSpec("team", "app-b", "b.test", backend.URL)
	s.Services[0].Source = &ServiceSource{Service: "web", Port: 8080}
	s.Services[0].Backends[0].HealthPath = "/health"
	s.HealthIntervalMS = 1000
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
	for deadline := time.Now().Add(2 * time.Second); get() != 200; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("backend never served")
		}
	}
	// The backend goes away between probes; the request finds it.
	backendAddress := backend.Listener.Addr().String()
	backend.Close()
	if code := get(); code != 503 {
		t.Fatal("unreachable backend answered", code)
	}
	down := time.Now()
	// Back on its address at once, but down until the recheck.
	back := httptest.NewUnstartedServer(handler)
	listener, err := net.Listen("tcp", backendAddress)
	if err != nil {
		t.Skip("address not free again", err)
	}
	back.Listener = listener
	back.Start()
	defer back.Close()
	before := probes.Load()
	if code := get(); code != 503 {
		t.Fatal("down backend served before its recheck", code)
	}
	time.Sleep(wait / 2)
	if probes.Load() != before {
		t.Fatal("probed before the recheck")
	}
	for deadline := down.Add(wait + 1500*time.Millisecond); get() != 200; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("not back after the recheck")
		}
	}
	if since := time.Since(down); since < wait-50*time.Millisecond {
		t.Fatal("back too early", since)
	}
}

// A healthy backend is checked once when it appears, never again on its
// own; a target two services (and two instances) name is checked once.
func TestHealthCheckedOncePerTarget(t *testing.T) {
	healthRecheck = 600 * time.Millisecond
	defer func() { healthRecheck = 0 }()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var probes atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			probes.Add(1)
		}
	}))
	defer backend.Close()
	m, err := Open(ctx, filepath.Join(t.TempDir(), "ingress.db"), boundaryDependencies{})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	for _, app := range []string{"app-a", "app-b"} {
		s := sharedTestSpec("team", app, app+".test", backend.URL)
		s.Services[0].Source = &ServiceSource{Service: "web", Port: 8080}
		s.Services[0].Backends[0].HealthPath = "/health"
		second := s.Services[0]
		second.ID, second.Source = "other", &ServiceSource{Service: "other", Port: 8080}
		second.Backends = []BackendSpec{s.Services[0].Backends[0]}
		second.Backends[0].ID, second.Backends[0].Task = "other", "task/other"
		s.Services = append(s.Services, second)
		if err = m.Reconcile(ctx, app, 1, 1, &s); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(700 * time.Millisecond) // many intervals of 50ms, past one recheck
	if n := probes.Load(); n != 1 {
		t.Fatal("checks of one healthy target", n)
	}
	for _, app := range []string{"app-a", "app-b"} {
		if o, _ := m.Observe(app); !o.Ready {
			t.Fatal("healthy backend went stale", app, o)
		}
	}
}

// With no request after a failed recheck, the target is checked once five
// waits later (Jay 2026-12-01 18:23 KST).
func TestHealthLateRecheckWithoutRequests(t *testing.T) {
	const wait = 200 * time.Millisecond
	healthRecheck = wait
	defer func() { healthRecheck = 0 }()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var probes atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		probes.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer backend.Close()
	m, err := Open(ctx, filepath.Join(t.TempDir(), "ingress.db"), boundaryDependencies{})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	s := sharedTestSpec("team", "app-b", "b.test", backend.URL)
	start := time.Now()
	if err = m.Reconcile(ctx, "app-b", 1, 1, &s); err != nil {
		t.Fatal(err)
	}
	// First check, recheck one wait later, then nothing until five waits
	// after the recheck.
	time.Sleep(wait + 5*wait - 300*time.Millisecond)
	if n := probes.Load(); n != 2 {
		t.Fatal("checks before the late recheck", n, time.Since(start))
	}
	for deadline := time.Now().Add(time.Second); probes.Load() < 3; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("no late recheck")
		}
	}
}

// The node lists what it holds down, and checking now cancels the
// schedule: the target is checked at once (Jay 2026-12-01 18:21–18:25).
func TestHealthDownListAndCheckNow(t *testing.T) {
	healthRecheck = time.Minute
	defer func() { healthRecheck = 0 }()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var probes atomic.Int32
	var up atomic.Bool
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		probes.Add(1)
		if !up.Load() {
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer backend.Close()
	m, err := Open(ctx, filepath.Join(t.TempDir(), "ingress.db"), boundaryDependencies{})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	var eventsMu sync.Mutex
	var kinds []string
	m.SetEventSink(func(e Event) {
		if strings.HasPrefix(e.Kind, "ingress-backend-") {
			eventsMu.Lock()
			kinds = append(kinds, e.Kind+"/"+e.App)
			eventsMu.Unlock()
		}
	})
	s := sharedTestSpec("team", "app-b", "b.test", backend.URL)
	if err = m.Reconcile(ctx, "app-b", 1, 1, &s); err != nil {
		t.Fatal(err)
	}
	var down []BackendDown
	for deadline := time.Now().Add(2 * time.Second); len(down) == 0; down = m.DownBackends() {
		if time.Now().After(deadline) {
			t.Fatal("never down")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Never seen healthy, it is starting: rechecked at the interval (at
	// least a second), not a whole wait later.
	if d := down[0]; len(down) != 1 || d.Key != "app-b" || d.Tenant != "team" || d.Backend != "app-b" || d.RecheckAt <= d.At || d.RecheckAt-d.At > 1_000 || d.LateAt != 0 {
		t.Fatalf("down list %+v", down)
	}
	if n := m.CheckDownNow(func(tenant string) bool { return tenant == "other" }); n != 0 {
		t.Fatal("another tenant's backend checked", n)
	}
	// A path opening to another server checks nothing here (Jay
	// 2026-12-03: only the server that came back).
	if n := m.CheckDownOn("node-b"); n != 0 {
		t.Fatal("another server's path checked", n)
	}
	// Even with nothing down there it marks that server's path as
	// settling, and only that server's.
	m.health.mu.Lock()
	_, bSettles := m.health.settle["node-b"]
	m.health.mu.Unlock()
	if !bSettles {
		t.Fatal("a path opening did not mark its server as settling")
	}
	m.health.mu.Lock()
	_, aSettles := m.health.settle["node-a"]
	m.health.mu.Unlock()
	if aSettles {
		t.Fatal("a server whose path did not open is settling")
	}
	up.Store(true)
	if n := m.CheckDownOn("node-a"); n != 1 {
		t.Fatal("check on the backend's server", n)
	}
	for deadline := time.Now().Add(time.Second); len(m.DownBackends()) != 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("not checked at once", probes.Load(), m.DownBackends())
		}
	}
	if o, _ := m.Observe("app-b"); !o.Ready {
		t.Fatal("checked healthy but not ready", o)
	}
	// Going down and coming back reach the event log (the web's notice).
	eventsMu.Lock()
	defer eventsMu.Unlock()
	if strings.Join(kinds, ",") != "ingress-backend-down/app-b,ingress-backend-up/app-b" {
		t.Fatal("events", kinds)
	}
}
