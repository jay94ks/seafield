// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/sfcp/sfcptest"
)

// A tree slot without limits of its own takes the app's: an event stream
// lives past the Spec's request time limit.
func TestTreeSlotTakesTheAppsRouteLimits(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/events" {
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for range 8 {
			_, _ = io.WriteString(w, "data: x\n\n")
			w.(http.Flusher).Flush()
			time.Sleep(200 * time.Millisecond)
		}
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
	spec := sharedTestSpec("team", "app", "a.test", backend.URL)
	spec.Routes, spec.RequestTimeoutMS = nil, 700
	spec.Services[0].Source = &ServiceSource{Service: "web", Port: 8080}
	if err = m.Reconcile(ctx, "app", 1, 1, &spec); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if o, _ := m.Observe("app"); o.Ready {
			break
		} else if time.Now().After(deadline) {
			t.Fatal("not healthy", o)
		}
	}
	port := strconv.Itoa(int(address.Port()))
	toApp := tree.SlotValue{Kind: tree.SlotBalance, Entries: []tree.Entry{{ID: "e", Target: tree.Target{Kind: tree.TargetApp, Tenant: "team", Name: "app", Service: "web", Port: 8080}}}}
	tr := treeApply(t, tree.Tree{},
		treeOp(t, tree.OpDomainAdd, "a.test", tree.DomainValue{}),
		treeOp(t, tree.OpSlotAdd, "a.test:"+port+"/", toApp))
	m.SetTree(1, tr, treeTestResolver)
	m.OpenTree()
	stream := func() (int, error) {
		req, _ := http.NewRequestWithContext(ctx, "GET", "http://"+address.String()+"/events", nil)
		req.Host = "a.test"
		response, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
		if err != nil {
			return 0, err
		}
		defer response.Body.Close()
		raw, err := io.ReadAll(response.Body)
		return len(raw) / len("data: x\n\n"), err
	}
	if got, err := stream(); got >= 8 && err == nil {
		t.Fatal("without limits the Spec's time limit applies", got)
	}
	if views, found := m.RouteLimitViews("app"); !found || len(views) != 1 || views[0].Source != LimitsDefault || views[0].TimeoutMS != 700 || views[0].IdleMS != 0 {
		t.Fatal("default limits", views, found)
	}
	slot := tree.SlotID(mustAddress(t, "a.test:"+port+"/"), false, "")
	m.SetAppLimits(map[AppSlot]RouteLimits{{"team", "app", slot}: {TimeoutMS: 20_000, IdleMS: 5000, ResponseMS: 500, BodyBytes: 1024, Requests: 64}})
	if got, err := stream(); got != 8 || err != nil {
		t.Fatal("stream under the app's limits", got, err)
	}
	// The line does not write requests, so the ingress's bound is listed.
	views, _ := m.RouteLimitViews("app")
	if len(views) != 1 || views[0].Source != LimitsFromApp || views[0].TimeoutMS != 20_000 || views[0].IdleMS != 5000 || views[0].ResponseMS != 500 || views[0].BodyBytes != 1024 || views[0].Requests != m.maxRequests(spec) || views[0].Route != "tree/"+slot+"/e" {
		t.Fatal("app limits", views)
	}
	if _, found := m.RouteLimitViews("other"); found {
		t.Fatal("a listener that is not here")
	}
	// The slot's own limits come first.
	own, _ := json.Marshal(RouteLimits{TimeoutMS: 700, IdleMS: 5000, ResponseMS: 500, BodyBytes: 1024, Requests: 2})
	got := m.slotLimits(tree.Slot{ID: slot, Limits: own}, AppSlot{"team", "app", slot}, spec)
	if got == nil || got.TimeoutMS != 700 {
		t.Fatal("slot limits", got)
	}
}

// A line that does not write `requests` has the instance's bound, not the
// default of 64 that its limits carry.
func TestTreeSlotBoundsALineWithoutRequestsByTheInstance(t *testing.T) {
	m := &Manager{}
	m.SetAppLimits(map[AppSlot]RouteLimits{{"team", "app", "s"}: {TimeoutMS: 20_000, IdleMS: 5000, ResponseMS: 500, BodyBytes: 1024, Requests: 64}})
	got := m.slotLimits(tree.Slot{ID: "s"}, AppSlot{"team", "app", "s"}, Spec{MaxRequests: 256})
	if got == nil || got.Requests != 256 {
		t.Fatal("route bound", got)
	}
	if err := m.SetLimits(Limits{MaxRequests: 512}); err != nil {
		t.Fatal(err)
	}
	if got = m.slotLimits(tree.Slot{ID: "s"}, AppSlot{"team", "app", "s"}, Spec{MaxRequests: 256}); got == nil || got.Requests != m.maxRequests(Spec{MaxRequests: 256}) {
		t.Fatal("route bound with node limits", got)
	}
}

// A written `requests` applies, within the instance's bound.
func TestTreeSlotAppliesAWrittenRequests(t *testing.T) {
	m := &Manager{}
	limits := RouteLimits{TimeoutMS: 20_000, IdleMS: 5000, ResponseMS: 500, BodyBytes: 1024, Requests: 64, RequestsWritten: true}
	m.SetAppLimits(map[AppSlot]RouteLimits{{"team", "app", "s"}: limits})
	for bound, want := range map[int]int{256: 64, 32: 32} {
		if got := m.slotLimits(tree.Slot{ID: "s"}, AppSlot{"team", "app", "s"}, Spec{MaxRequests: bound}); got == nil || got.Requests != want {
			t.Fatal("bound", bound, got)
		}
	}
}

// lineRequests serves one app slot whose line says `requests: 64` behind an
// instance bound of 256, holds n requests at the backend and returns how
// many reached it, what releases them and each request's status.
func lineRequests(t *testing.T, written bool, wait time.Duration, n int) (*atomic.Int32, func(), <-chan int) {
	t.Helper()
	served := newLineServer(t, written, 64, wait)
	return &served.running, served.release, served.send("/hold", n)
}

type lineServer struct {
	m       *Manager
	running atomic.Int32
	release func()
	send    func(path string, n int) <-chan int
	// open answers once the response headers are in and keeps the body open.
	open func(path string) *http.Response
}

func newLineServer(t *testing.T, written bool, limit int, wait time.Duration) *lineServer {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	served := &lineServer{}
	release := make(chan struct{})
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/events" {
			w.Header().Set("Content-Type", "text/event-stream")
			w.(http.Flusher).Flush()
			<-release
			return
		}
		if r.URL.Path == "/hold" {
			served.running.Add(1)
			<-release
		}
	}))
	t.Cleanup(backend.Close)
	open := sync.OnceFunc(func() { close(release) })
	t.Cleanup(open)
	m, err := Open(ctx, filepath.Join(t.TempDir(), "ingress.db"), boundaryDependencies{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	if err = m.SetLimits(Limits{QueueWait: wait}); err != nil {
		t.Fatal(err)
	}
	address := netip.MustParseAddrPort(sfcptest.Port(t))
	if err = m.ConfigureGateways(GatewayConfiguration{Local: Gateway{Enabled: true, Addresses: []netip.Addr{address.Addr()}, Ports: []uint16{address.Port()}, AllowedSources: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}, Listeners: []Listener{{ID: "web", Address: address.String()}}}}, nil); err != nil {
		t.Fatal(err)
	}
	spec := sharedTestSpec("team", "app", "a.test", backend.URL)
	spec.Routes = nil
	spec.MaxRequests, spec.MaxConnections, spec.BufferBytes = 256, 1024, 256*64<<10
	spec.Services[0].Source = &ServiceSource{Service: "web", Port: 8080}
	spec.Services[0].Backends[0].Capacity = 256
	if err = m.Reconcile(ctx, "app", 1, 1, &spec); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if o, _ := m.Observe("app"); o.Ready {
			break
		} else if time.Now().After(deadline) {
			t.Fatal("not healthy", o)
		}
	}
	port := strconv.Itoa(int(address.Port()))
	tr := treeApply(t, tree.Tree{},
		treeOp(t, tree.OpDomainAdd, "a.test", tree.DomainValue{}),
		treeOp(t, tree.OpSlotAdd, "a.test:"+port+"/", tree.SlotValue{Kind: tree.SlotBalance, Entries: []tree.Entry{{ID: "e", Target: tree.Target{Kind: tree.TargetApp, Tenant: "team", Name: "app", Service: "web", Port: 8080}}}}))
	m.SetAppLimits(map[AppSlot]RouteLimits{{"team", "app", tree.SlotID(mustAddress(t, "a.test:"+port+"/"), false, "")}: {TimeoutMS: 20_000, IdleMS: 10_000, ResponseMS: 10_000, BodyBytes: 1024, Requests: limit, RequestsWritten: written}})
	m.SetTree(1, tr, treeTestResolver)
	m.OpenTree()
	client := &http.Client{Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}}
	served.m, served.release = m, open
	served.open = func(path string) *http.Response {
		req, _ := http.NewRequestWithContext(ctx, "GET", "http://"+address.String()+path, nil)
		req.Host = "a.test"
		response, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { response.Body.Close() })
		return response
	}
	served.send = func(path string, n int) <-chan int {
		statuses := make(chan int, n)
		for range n {
			go func() {
				req, _ := http.NewRequestWithContext(ctx, "GET", "http://"+address.String()+path, nil)
				req.Host = "a.test"
				response, err := client.Do(req)
				if err != nil {
					statuses <- 0
					return
				}
				response.Body.Close()
				statuses <- response.StatusCode
			}()
		}
		return statuses
	}
	return served
}

func awaitRunning(t *testing.T, running *atomic.Int32, n int32) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); running.Load() < n; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("running at once", running.Load())
		}
	}
}

// With `requests: 64` written, the 65th request waits and is served when a
// place is free.
func TestTreeSlotQueuesPastAWrittenRequests(t *testing.T) {
	running, release, statuses := lineRequests(t, true, 10*time.Second, 65)
	awaitRunning(t, running, 64)
	time.Sleep(300 * time.Millisecond)
	if got := running.Load(); got != 64 || len(statuses) != 0 {
		t.Fatal("past the line's requests", got, len(statuses))
	}
	release()
	for range 65 {
		if code := <-statuses; code != 200 {
			t.Fatal("status", code)
		}
	}
}

// A request that waits longer than the queue allows is answered 503.
func TestTreeSlotEndsTheWaitPastAWrittenRequests(t *testing.T) {
	running, release, statuses := lineRequests(t, true, 500*time.Millisecond, 65)
	awaitRunning(t, running, 64)
	if code := <-statuses; code != http.StatusServiceUnavailable {
		t.Fatal("status", code)
	}
	release()
}

// The same line without a written `requests` serves all of them at once.
func TestTreeSlotServesPastALinesDefaultRequests(t *testing.T) {
	running, release, _ := lineRequests(t, false, time.Second, 65)
	awaitRunning(t, running, 65)
	release()
}

// A written `requests` does not bound the line's long-lived connections.
func TestTreeSlotKeepsStreamsOutOfAWrittenRequests(t *testing.T) {
	served := newLineServer(t, true, 1, time.Second)
	for range 3 {
		if response := served.open("/events"); response.StatusCode != http.StatusOK {
			t.Fatal("status", response.StatusCode)
		}
	}
}

// slowFailureLog takes its time over the line of a failed request.
type slowFailureLog struct{}

func (slowFailureLog) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte("failed after")) {
		time.Sleep(50 * time.Millisecond)
	}
	return len(p), nil
}

// A request that fails after it gave its backend back still wakes the one that
// waits for its place on the route.
func TestTreeSlotWakesTheWaitingAfterARequestWithoutABackend(t *testing.T) {
	const wait = 20 * time.Second
	served := newLineServer(t, true, 1, wait)
	served.m.mu.Lock()
	i := served.m.instances["app"]
	served.m.mu.Unlock()
	fail := make(chan struct{})
	var dialing atomic.Int32
	i.mu.Lock()
	i.transport.plain.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		dialing.Add(1)
		select {
		case <-fail:
		case <-ctx.Done():
		}
		return nil, &GrantError{Code: "test"}
	}
	i.mu.Unlock()
	// The failed request keeps the instance locked for a moment after it gave
	// its backend back, so the one that waits looks while the route still
	// counts it.
	previous := logsub.Default()
	logsub.SetDefault(logsub.New(slowFailureLog{}, 1<<16))
	t.Cleanup(func() { logsub.SetDefault(previous) })
	statuses := served.send("/", 2)
	for deadline := time.Now().Add(5 * time.Second); i.queue.waiting.Load() < 1 || dialing.Load() < 1; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("waiting", i.queue.waiting.Load(), "dialing", dialing.Load())
		}
	}
	started := time.Now()
	close(fail)
	for range 2 {
		select {
		case <-statuses:
		case <-time.After(wait / 2):
			t.Fatal("a request still waits", time.Since(started))
		}
	}
}

// The list shows the requests in force: a written value, and the ingress's
// bound where it is above that.
func TestRouteLimitViewsShowAWrittenRequests(t *testing.T) {
	for written, want := range map[int]struct {
		requests int
		from     string
	}{1: {1, LimitsFromApp}, 1000: {256, LimitsOfInstance}} {
		served := newLineServer(t, true, written, time.Second)
		if views, found := served.m.RouteLimitViews("app"); !found || len(views) != 1 || views[0].Requests != want.requests || views[0].RequestsFrom != want.from {
			t.Fatal(written, views)
		}
	}
}

// A node.yaml maxRequests below a written value is what the route serves, and
// the list says the number is the node's.
func TestRouteLimitViewsNameTheNodesBound(t *testing.T) {
	for written, want := range map[int]struct {
		requests int
		from     string
	}{64: {64, LimitsFromApp}, 192: {128, LimitsOfNode}} {
		served := newLineServer(t, true, written, time.Second)
		if err := served.m.SetLimits(Limits{QueueWait: time.Second, MaxRequests: 128}); err != nil {
			t.Fatal(err)
		}
		if views, found := served.m.RouteLimitViews("app"); !found || len(views) != 1 || views[0].Requests != want.requests || views[0].RequestsFrom != want.from {
			t.Fatal(written, views)
		}
	}
}
