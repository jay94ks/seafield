// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/sfcp/sfcptest"
)

// restartRig is one app on node-a behind a gateway, with its backend on an
// address that can go away and come back.
type restartRig struct {
	m       *Manager
	address netip.AddrPort
	backend string
	handler http.Handler
	server  *httptest.Server
	client  *http.Client
	ctx     context.Context
	tree    tree.Tree
}

func newRestartRig(t *testing.T, replicas ...*httptest.Server) *restartRig {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") })
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	address := netip.MustParseAddrPort(sfcptest.Port(t))
	m, err := Open(ctx, filepath.Join(t.TempDir(), "ingress.db"), boundaryDependencies{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	if err = m.ConfigureGateways(GatewayConfiguration{Local: Gateway{Enabled: true, Addresses: []netip.Addr{address.Addr()}, Ports: []uint16{address.Port()}, AllowedSources: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}, Listeners: []Listener{{ID: "web", Address: address.String()}}}}, nil); err != nil {
		t.Fatal(err)
	}
	if err = m.SetBlocks(1, "node-a", nil, uint64(time.Now().Unix())); err != nil {
		t.Fatal(err)
	}
	s := sharedTestSpec("team", "app-b", "b.test", server.URL)
	s.Services[0].Source = &ServiceSource{Service: "web", Port: 8080}
	s.Services[0].Backends[0].HealthPath = "/health"
	for n, other := range replicas {
		b := s.Services[0].Backends[0]
		b.ID, b.Task, b.Node = "app-"+strconv.Itoa(n+2), "task/app-"+strconv.Itoa(n+2), "node-"+strconv.Itoa(n+2)
		address := netip.MustParseAddrPort(other.Listener.Addr().String())
		b.Address, b.Port = address.Addr(), address.Port()
		s.Services[0].Backends = append(s.Services[0].Backends, b)
	}
	s.HealthIntervalMS = 1000
	s.RequestTimeoutMS = 20000
	s.MaxRequests, s.BufferBytes = 8, 8*(64<<10)
	s.Services[0].Backends[0].Capacity = 8
	if err = m.Reconcile(ctx, "app-b", 1, 1, &s); err != nil {
		t.Fatal(err)
	}
	host := "b.test:" + strconv.Itoa(int(address.Port()))
	toB := tree.SlotValue{Kind: tree.SlotBalance, Entries: []tree.Entry{{ID: "e-b", Target: tree.Target{Kind: tree.TargetApp, Tenant: "team", Name: "app-b", Service: "web", Port: 8080}}}}
	tr := treeApply(t, tree.Tree{}, treeOp(t, tree.OpDomainAdd, "b.test", tree.DomainValue{}), treeOp(t, tree.OpSlotAdd, host+"/", toB))
	m.SetTree(2, tr, treeTestResolver)
	m.OpenTree()
	rig := &restartRig{m: m, address: address, backend: server.Listener.Addr().String(), handler: handler, server: server, client: &http.Client{Timeout: 20 * time.Second}, ctx: ctx, tree: tr}
	t.Cleanup(rig.client.CloseIdleConnections)
	for deadline := time.Now().Add(2 * time.Second); rig.get() != 200; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("backend never served")
		}
	}
	return rig
}

func (r *restartRig) get() int {
	req, _ := http.NewRequestWithContext(r.ctx, "GET", "http://"+r.address.String()+"/", nil)
	req.Host = "b.test"
	res, err := r.client.Do(req)
	if err != nil {
		return -1
	}
	res.Body.Close()
	return res.StatusCode
}

// comeBack starts the backend on its address again.
func (r *restartRig) comeBack(t *testing.T) *httptest.Server {
	t.Helper()
	back := httptest.NewUnstartedServer(r.handler)
	listener, err := net.Listen("tcp", r.backend)
	if err != nil {
		t.Skip("address not free again", err)
	}
	back.Listener = listener
	back.Start()
	t.Cleanup(back.Close)
	return back
}

// A request that finds its only backend gone while the node said it shuts
// down waits, and is answered when the node returns; one that arrives while
// it is down waits too. Nothing answers 503 in between.
func TestRequestsWaitForANodeThatSaidItShutsDown(t *testing.T) {
	healthRecheck = time.Minute
	t.Cleanup(func() { healthRecheck = 0 })
	r := newRestartRig(t)
	r.server.Close()
	r.m.NodeShutdown("node-a")
	var wg sync.WaitGroup
	codes := make([]int, 4)
	started := time.Now()
	for n := range codes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			time.Sleep(time.Duration(n) * 100 * time.Millisecond) // the first finds the backend gone, the rest arrive while it is down
			codes[n] = r.get()
		}()
	}
	time.Sleep(600 * time.Millisecond)
	r.comeBack(t)
	r.m.Returned("node-a")
	wg.Wait()
	for n, code := range codes {
		if code != 200 {
			t.Fatalf("request %d answered %d, want 200 after the node returned", n, code)
		}
	}
	if took := time.Since(started); took < 600*time.Millisecond || took > 5*time.Second {
		t.Fatal("the held requests took", took)
	}
}

// The hold ends after restartHold: a node that does not come back answers 503,
// and a node that never said anything answers 503 at once.
func TestTheHoldEndsAndANodeThatSaidNothingAnswers503AtOnce(t *testing.T) {
	healthRecheck = time.Minute
	t.Cleanup(func() { healthRecheck = 0 })
	restartHold = 700 * time.Millisecond
	t.Cleanup(func() { restartHold = 10 * time.Second })
	r := newRestartRig(t)
	r.server.Close()
	started := time.Now()
	if code := r.get(); code != 503 || time.Since(started) > 500*time.Millisecond {
		t.Fatalf("a node that said nothing: %d after %s", code, time.Since(started))
	}
	r.m.NodeShutdown("node-a")
	started = time.Now()
	if code := r.get(); code != 503 {
		t.Fatal("the hold over, the answer was", code)
	}
	if took := time.Since(started); took < 600*time.Millisecond || took > 3*time.Second {
		t.Fatal("held for", took)
	}
	// A second word inside the hold does not start a new one.
	r.m.NodeShutdown("node-a")
	time.Sleep(restartHold)
	started = time.Now()
	r.m.NodeShutdown("node-a")
	if code := r.get(); code != 503 || time.Since(started) > 3*time.Second {
		t.Fatal(code, time.Since(started))
	}
}

// Over the queue length the request answers 503 at once.
func TestTheHoldQueueIsBounded(t *testing.T) {
	healthRecheck = time.Minute
	t.Cleanup(func() { healthRecheck = 0 })
	r := newRestartRig(t)
	if err := r.m.SetLimits(Limits{QueueLength: 2}); err != nil {
		t.Fatal(err)
	}
	r.server.Close()
	r.m.NodeShutdown("node-a")
	results := make(chan int, 4)
	for range 4 {
		go func() { results <- r.get() }()
		time.Sleep(150 * time.Millisecond)
	}
	refused := 0
	for range 2 {
		if code := <-results; code == 503 {
			refused++
		}
	}
	if refused != 2 {
		t.Fatal("requests past the queue were not refused at once", refused)
	}
	r.comeBack(t)
	r.m.Returned("node-a")
	for range 2 {
		if code := <-results; code != 200 {
			t.Fatal("a held request answered", code)
		}
	}
}

// With another healthy replica a request never waits: the node that said it
// shuts down is passed over at once.
func TestAnotherHealthyReplicaTakesTheRequestAtOnce(t *testing.T) {
	healthRecheck = time.Minute
	t.Cleanup(func() { healthRecheck = 0 })
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "other") }))
	defer other.Close()
	r := newRestartRig(t, other)
	r.server.Close()
	r.m.NodeShutdown("node-a")
	started := time.Now()
	for n := range 6 {
		if code := r.get(); code != 200 {
			t.Fatalf("request %d answered %d with another replica up", n, code)
		}
	}
	if took := time.Since(started); took > 2*time.Second {
		t.Fatal("six requests took", took)
	}
}

// turnOff turns every slot of the rig's tree off, as an address that no longer
// serves its app.
func (r *restartRig) turnOff() {
	slots := make(map[string]tree.Slot, len(r.tree.Slots))
	for id, sl := range r.tree.Slots {
		sl.Off = true
		slots[id] = sl
	}
	r.tree.Slots = slots
	r.m.SetTree(3, r.tree, treeTestResolver)
}

// A request held for a restarting node ends at once when its address is turned
// off, not after the hold; one that arrives afterwards does not wait either.
func TestAHeldRequestEndsWhenItsAddressIsTurnedOff(t *testing.T) {
	healthRecheck = time.Minute
	t.Cleanup(func() { healthRecheck = 0 })
	r := newRestartRig(t)
	r.server.Close()
	// The backend is known to be down before the word comes: the request is
	// held before it has a backend, so it is on no list of running requests.
	if code := r.get(); code != 503 {
		t.Fatal("a node that said nothing:", code)
	}
	r.m.NodeShutdown("node-a")
	codes := make(chan int, 2)
	started := time.Now()
	go func() { codes <- r.get() }()
	time.Sleep(500 * time.Millisecond)
	select {
	case code := <-codes:
		t.Fatalf("the request was not held: %d after %s", code, time.Since(started))
	default:
	}
	r.turnOff()
	code := <-codes
	if code == 200 || time.Since(started) > 1500*time.Millisecond {
		t.Fatalf("the held request answered %d after %s", code, time.Since(started))
	}
	started = time.Now()
	if code := r.get(); code == 200 || time.Since(started) > time.Second {
		t.Fatalf("a request to the turned off address answered %d after %s", code, time.Since(started))
	}
}

// Turning maintenance on ends a held request at once, not after the hold.
func TestMaintenanceEndsARequestHeldForARestart(t *testing.T) {
	healthRecheck = time.Minute
	t.Cleanup(func() { healthRecheck = 0 })
	r := newRestartRig(t)
	on := r.tree.Clone()
	for id, p := range on.Points {
		p.Owner = tree.Owner{Kind: tree.OwnerTenant, Tenant: "team"}
		on.Points[id] = p
	}
	for id, s := range on.Slots {
		s.Owner = tree.Owner{Kind: tree.OwnerApp, Tenant: "team", App: "app-b"}
		s.Auto = &tree.Auto{By: "app/app-b"}
		on.Slots[id] = s
	}
	r.m.SetTree(3, on.Clone(), treeTestResolver)
	r.server.Close()
	r.m.NodeShutdown("node-a")
	answered := make(chan int, 1)
	go func() { answered <- r.get() }()
	select {
	case code := <-answered:
		t.Fatal("not held:", code)
	case <-time.After(500 * time.Millisecond):
	}
	on.Maintenance = map[string]tree.Maintenance{tree.MaintenanceKey("team", "app-b"): {Static: &tree.Static{Status: 503}, Revision: 4}}
	started := time.Now()
	r.m.SetTree(4, on, treeTestResolver)
	select {
	case code := <-answered:
		if code != 503 {
			t.Fatal("held request answered", code)
		}
	case <-time.After(restartHold / 2):
		t.Fatal("still held", time.Since(started))
	}
}

// An owner node that could not dial its own backend, or could not be reached,
// may be a node going away; a denied or switched-off grant is an answer, and a
// plain dial failure is judged by what the node said.
func TestOnlyAnUnreachableOrFailedOwnerMayBeANodeRestarting(t *testing.T) {
	for name, c := range map[string]struct {
		err  error
		want bool
	}{
		"grant dial failed": {&GrantError{Code: "dial-failed"}, true},
		"grant denied":      {&GrantError{Code: "denied"}, false},
		"grant off":         {&GrantError{Code: "grant-off"}, false},
		"grant unreachable": {&GrantError{Code: "unreachable"}, true},
		"plain dial":        {&net.OpError{Op: "dial"}, false},
		"plain error":       {errors.New("x"), false},
	} {
		if got := refusalMayBeRestart(c.err); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

// A request whose backend's owner node cannot be reached waits a moment for
// that node's word that it shuts down (a restarting node drops its
// connections before it says so), and is answered when the word does not come.
func TestAnUnreachableOwnerIsWaitedForBeforeItsWord(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	grantSpecTweak = func(s *Spec) { s.HealthIntervalMS, s.RequestTimeoutMS = 20000, 20000 }
	defer func() { grantSpecTweak = nil }()
	served := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") }))
	defer served.Close()
	for _, c := range []struct {
		code string
		wait bool
	}{{"unreachable", true}} {
		deps := &grantDeps{boundaryDependencies: boundaryDependencies{}, target: strings.TrimPrefix(served.URL, "http://")}
		_, address := startGrantAppAt(t, ctx, deps, served.URL, "grant/app-"+c.code+"#1.0", true)
		if status, _ := grantGet(t, ctx, address); status != 200 {
			t.Fatalf("%s: before the refusal: %d", c.code, status)
		}
		deps.code.Store(&c.code)
		started := time.Now()
		status, _ := grantGet(t, ctx, address)
		took := time.Since(started)
		if status != 503 && status != 502 {
			t.Fatalf("%s: status %d", c.code, status)
		}
		if c.wait && took < restartGrace-150*time.Millisecond {
			t.Fatalf("%s: answered after %s, want a wait for the node's word", c.code, took)
		}
		if !c.wait && took > restartGrace-300*time.Millisecond {
			t.Fatalf("%s: answered after %s, want at once", c.code, took)
		}
	}
}
