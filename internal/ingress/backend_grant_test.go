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
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/sfcp/sfcptest"
)

// grantDeps is the node's dependencies plus a grant dialer that connects to
// target (the task's node, in a test the backend server itself) or refuses.
type grantDeps struct {
	boundaryDependencies
	target  string
	refuse  string
	second  bool                   // a second granted backend
	later   atomic.Bool            // refuse from now on
	code    atomic.Pointer[string] // refuse from now on with this code
	dials   atomic.Int64
	last    atomic.Pointer[BackendSpec]
	acquire atomic.Int64
	behind  time.Duration // denied this long from the first dial on; set before the dials it is for
	first   atomic.Int64
}

func (d *grantDeps) Acquire(ctx context.Context, b BackendSpec, c string) error {
	d.acquire.Add(1)
	return d.boundaryDependencies.Acquire(ctx, b, c)
}

func (d *grantDeps) DialGrant(ctx context.Context, b BackendSpec) (net.Conn, error) {
	d.dials.Add(1)
	d.last.Store(&b)
	d.first.CompareAndSwap(0, time.Now().UnixNano())
	if time.Since(time.Unix(0, d.first.Load())) < d.behind {
		return nil, &GrantError{Code: "denied"}
	}
	if d.refuse != "" {
		return nil, &GrantError{Code: d.refuse}
	}
	if d.later.Load() {
		return nil, &GrantError{Code: "denied"}
	}
	if code := d.code.Load(); code != nil {
		return nil, &GrantError{Code: *code}
	}
	return (&net.Dialer{}).DialContext(ctx, "tcp", d.target)
}

func grantBackend(base BackendSpec, owner string) BackendSpec {
	base.Address = netip.Addr{}
	base.Grant = &BackendGrant{Owner: owner, Key: "ingress/team/app-g", Service: "web"}
	return base
}

func startGrantApp(t *testing.T, ctx context.Context, deps *grantDeps, normalURL string) (*Manager, netip.AddrPort) {
	t.Helper()
	return startGrantAppAt(t, ctx, deps, normalURL, "grant/app-g#1.0", false)
}

// startGrantAppAt keeps the instance under key. viaGrant makes it the owned
// instance of a gateway-only node's goal (Spec.ViaGrant, no normal backend).
// grantSpecTweak changes the spec startGrantAppAt reconciles (a test sets it
// and puts it back).
var grantSpecTweak func(*Spec)

func startGrantAppAt(t *testing.T, ctx context.Context, deps *grantDeps, normalURL, key string, viaGrant bool) (*Manager, netip.AddrPort) {
	t.Helper()
	return startGrantAppIn(t, ctx, t.TempDir(), deps, normalURL, key, viaGrant)
}

// startGrantAppIn keeps the gateway's state in dir.
func startGrantAppIn(t *testing.T, ctx context.Context, dir string, deps *grantDeps, normalURL, key string, viaGrant bool) (*Manager, netip.AddrPort) {
	t.Helper()
	m, err := Open(ctx, filepath.Join(dir, "ingress.db"), deps)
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
	s := sharedTestSpec("team", key, "g.test", normalURL)
	if grantSpecTweak != nil {
		grantSpecTweak(&s)
	}
	s.Services[0].Source = &ServiceSource{Service: "web", Port: 8080}
	granted := grantBackend(s.Services[0].Backends[0], strings.Repeat("ab", 32))
	granted.ID, granted.Task, granted.Port = "w2", "task/w2", 8080
	s.Services[0].Backends = append(s.Services[0].Backends, granted)
	if viaGrant {
		s.Services[0].Backends = []BackendSpec{granted}
		s.ViaGrant = true
		if deps.second {
			other := granted
			other.ID, other.Task = "w3", "task/w3"
			s.Services[0].Backends = append(s.Services[0].Backends, other)
		}
	}
	if err = m.Reconcile(ctx, key, 1, 1, &s); err != nil {
		t.Fatal(err)
	}
	wait := time.Now().Add(3 * time.Second)
	for o, _ := m.Observe(key); !o.Started; o, _ = m.Observe(key) {
		if time.Now().After(wait) {
			t.Fatal("instance did not start", o)
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(300 * time.Millisecond)
	host := "g.test:" + strconv.Itoa(int(address.Port()))
	entries := []tree.Entry{{ID: "e", Target: tree.Target{Kind: tree.TargetApp, Tenant: "team", Name: key, Service: "web", Port: 8080}}}
	m.SetTree(2, treeApply(t, tree.Tree{}, treeOp(t, tree.OpDomainAdd, "g.test", tree.DomainValue{}), treeOp(t, tree.OpSlotAdd, host+"/", tree.SlotValue{Kind: tree.SlotBalance, Entries: entries})), treeTestResolver)
	m.OpenTree()
	return m, address
}

func grantGet(t *testing.T, ctx context.Context, address netip.AddrPort, path ...string) (int, string) {
	t.Helper()
	p := "/"
	if len(path) > 0 {
		p = path[0]
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", "http://"+address.String()+p, nil)
	req.Host = "g.test"
	response, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	raw, _ := io.ReadAll(response.Body)
	return response.StatusCode, string(raw)
}

// A granted backend and a normal one serve the same service: both answer,
// the granted one through DialGrant with the backend it was selected for,
// and the network dependency is acquired for the normal one only.
func TestGrantedAndNormalBackendServeOneService(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	normal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "normal") }))
	defer normal.Close()
	granted := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "granted") }))
	defer granted.Close()
	deps := &grantDeps{boundaryDependencies: boundaryDependencies{}, target: strings.TrimPrefix(granted.URL, "http://")}
	_, address := startGrantApp(t, ctx, deps, normal.URL)
	seen := map[string]int{}
	for range 20 {
		code, body := grantGet(t, ctx, address)
		if code != 200 {
			t.Fatalf("status %d %q", code, body)
		}
		seen[body]++
	}
	if seen["normal"] == 0 || seen["granted"] == 0 {
		t.Fatalf("both backends must serve: %v", seen)
	}
	if b := deps.last.Load(); b == nil || b.ID != "w2" || b.Grant == nil || b.Grant.Key != "ingress/team/app-g" || b.Task != "task/w2" || b.Generation != 1 {
		t.Fatalf("dialed backend: %+v", b)
	}
	if deps.acquire.Load() != 1 {
		t.Fatalf("network acquired %d times, want only the normal backend", deps.acquire.Load())
	}
}

// A refusal marks the granted backend unhealthy with its own reason, and the
// service keeps answering from the other backend.
func TestGrantRefusalLeavesTheNormalBackend(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	normal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "normal") }))
	defer normal.Close()
	for _, code := range []string{"denied", "grant-off", "dial-failed"} {
		t.Run(code, func(t *testing.T) {
			deps := &grantDeps{boundaryDependencies: boundaryDependencies{}, refuse: code}
			_, address := startGrantApp(t, ctx, deps, normal.URL)
			time.Sleep(300 * time.Millisecond)
			for range 10 {
				if status, body := grantGet(t, ctx, address); status != 200 || body != "normal" {
					t.Fatalf("%d %q", status, body)
				}
			}
			if deps.dials.Load() == 0 {
				t.Fatal("the granted backend was never tried")
			}
		})
	}
}

// A grant refused after the backend has served (its task is being stopped, or
// its server died) fails no request: the connection reached nothing, so each
// one goes to the other backend, body and all.
func TestGrantRefusedSuddenlyFailsNoRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	normal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		io.WriteString(w, "normal"+string(raw))
	}))
	defer normal.Close()
	granted := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "granted") }))
	defer granted.Close()
	for _, method := range []string{"GET", "POST"} {
		t.Run(method, func(t *testing.T) {
			deps := &grantDeps{boundaryDependencies: boundaryDependencies{}, target: strings.TrimPrefix(granted.URL, "http://")}
			_, address := startGrantApp(t, ctx, deps, normal.URL)
			time.Sleep(300 * time.Millisecond)
			deps.later.Store(true)
			client := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
			for range 20 {
				sent, want := io.Reader(nil), "normal"
				if method == "POST" {
					sent, want = strings.NewReader("-body"), "normal-body"
				}
				req, _ := http.NewRequestWithContext(ctx, method, "http://"+address.String()+"/", sent)
				req.Host = "g.test"
				response, err := client.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				raw, _ := io.ReadAll(response.Body)
				response.Body.Close()
				if response.StatusCode != 200 || string(raw) != want {
					t.Fatalf("%d %q", response.StatusCode, raw)
				}
			}
		})
	}
}

func TestGrantedBackendNeedsNoAddressAndAFullGrant(t *testing.T) {
	s := sharedTestSpec("team", "app-g", "g.test", "http://127.0.0.1:1")
	s.Services[0].Backends[0] = grantBackend(s.Services[0].Backends[0], strings.Repeat("cd", 32))
	s.Services[0].Backends[0].Port = 8080
	if _, err := DecodeLocalSpec(marshal(s)); err != nil {
		t.Fatalf("granted backend: %v", err)
	}
	for name, mutate := range map[string]func(*BackendSpec){
		"with an address": func(b *BackendSpec) { b.Address = netip.MustParseAddr("10.0.0.1") },
		"short owner":     func(b *BackendSpec) { b.Grant.Owner = "ab" },
		"no key":          func(b *BackendSpec) { b.Grant.Key = "" },
		"no service":      func(b *BackendSpec) { b.Grant.Service = "" },
	} {
		c := s
		c.Services = []Service{{ID: "web", Backends: []BackendSpec{s.Services[0].Backends[0]}}}
		g := *c.Services[0].Backends[0].Grant
		c.Services[0].Backends[0].Grant = &g
		mutate(&c.Services[0].Backends[0])
		if _, err := DecodeLocalSpec(marshal(c)); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
	if !errors.Is(&GrantError{Code: "x", Err: ErrRoute}, ErrRoute) {
		t.Fatal("GrantError does not unwrap")
	}
}

// Each refusal of the owner is its own failure kind, so the health record and
// the failure log say which one the backend is down for.
func TestGrantRefusalsAreDistinctFailureKinds(t *testing.T) {
	seen := map[string]bool{}
	for _, code := range []string{"denied", "grant-off", "dial-failed", "unreachable"} {
		kind := proxyFailureKind(context.Background(), &url.Error{Op: "Get", Err: &GrantError{Code: code}})
		if !strings.HasPrefix(kind, "grant-") || seen[kind] {
			t.Fatalf("%s: kind %q", code, kind)
		}
		seen[kind] = true
	}
}

// Retiring a grant instance drains it: a request in flight on the granted
// backend completes, then the instance is Gone; nothing new is accepted
// after the drain starts, and nothing is bound beyond the shared gateway
// listener the instance rides on.
func TestGrantInstanceDrainsInFlightRequestsBeforeGone(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	normal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "normal") }))
	defer normal.Close()
	entered, release := make(chan struct{}, 8), make(chan struct{})
	var once sync.Once
	open := func() { once.Do(func() { close(release) }) }
	defer open()
	granted := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			entered <- struct{}{}
			<-release
		}
		io.WriteString(w, "granted")
	}))
	defer granted.Close()
	deps := &grantDeps{boundaryDependencies: boundaryDependencies{}, target: strings.TrimPrefix(granted.URL, "http://")}
	m, address := startGrantApp(t, ctx, deps, normal.URL)
	if o, _ := m.Observe("grant/app-g#1.0"); len(o.Listeners) != 0 {
		t.Fatalf("the instance bound its own listener: %v", o.Listeners)
	}
	// Requests go out one at a time until one is held inside the granted
	// backend (round-robin sends the others to the normal backend).
	done := make(chan string, 16)
	started := 0
	for ; started < 12; started++ {
		go func() { _, body := grantGet(t, ctx, address, "/slow"); done <- body }()
		select {
		case <-entered:
		case <-time.After(300 * time.Millisecond):
			continue
		}
		break
	}
	if started == 12 {
		t.Fatal("no request reached the granted backend")
	}
	started++
	kept, _ := m.Kept("grant/app-g#1.0")
	o, _ := m.Observe("grant/app-g#1.0")
	// (a dynamic instance drains at the same revision; this fixture is not one)
	drain := kept
	drain.Lifecycle.Drain, drain.Lifecycle.Nonce = true, [16]byte{1}
	if err := m.Reconcile(ctx, "grant/app-g#1.0", o.Revision+1, o.Generation, &drain); err != nil {
		t.Fatal(err)
	}
	if o, _ = m.Observe("grant/app-g#1.0"); o.Gone {
		t.Fatal("gone with a request in flight")
	}
	open()
	grantedBodies := 0
	for range started {
		select {
		case body := <-done:
			if body != "granted" && body != "normal" {
				t.Fatalf("in-flight request: %q", body)
			}
			if body == "granted" {
				grantedBodies++
			}
		case <-time.After(5 * time.Second):
			t.Fatal("in-flight request did not finish")
		}
	}
	if grantedBodies == 0 {
		t.Fatal("the request held in the granted backend did not complete")
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		_ = m.Reconcile(ctx, "grant/app-g#1.0", o.Revision+1, o.Generation, &drain)
		if o, _ = m.Observe("grant/app-g#1.0"); o.Gone {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("never gone after the requests finished")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A committed spec never carries a grant; only a node-local one does.
func TestDecodeSpecRefusesGrantButLocalAccepts(t *testing.T) {
	s := sharedTestSpec("team", "app", "app.test", "http://127.0.0.1:1")
	s.DynamicBackends = true
	s.BindingRevision = 1
	b := s.Services[0].Backends[0]
	b.Address = netip.Addr{}
	b.Revision = b.Generation
	b.Grant = &BackendGrant{Owner: strings.Repeat("a", 64), Key: "k", Service: "web"}
	s.Services[0].Backends = []BackendSpec{b}
	raw := string(marshal(s))
	if _, err := DecodeSpec(raw); err == nil {
		t.Fatal("DecodeSpec accepted a granted backend")
	}
	if _, err := DecodeLocalSpec(raw); err != nil {
		t.Fatalf("DecodeLocalSpec refused it: %v", err)
	}
	if _, err := decodeFor("app", raw); err == nil {
		t.Fatal("a committed key accepted a grant")
	}
	if _, err := decodeFor(LocalInstancePrefix+"app#1.0", raw); err != nil {
		t.Fatalf("a local key refused it: %v", err)
	}
}

// The owned instance of a gateway-only node's goal (a committed key, spec marked
// ViaGrant) serves from granted backends and dials through the grant; the same
// spec without the mark is refused as before.
func TestViaGrantSpecServesFromGrantUnderACommittedKey(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	granted := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "granted") }))
	defer granted.Close()
	deps := &grantDeps{boundaryDependencies: boundaryDependencies{}, target: strings.TrimPrefix(granted.URL, "http://")}
	_, address := startGrantAppAt(t, ctx, deps, "http://127.0.0.1:1", "ingress/app/team/app/http/gw", true)
	if status, body := grantGet(t, ctx, address); status != 200 || body != "granted" {
		t.Fatalf("%d %q", status, body)
	}
	if b := deps.last.Load(); b == nil || b.Grant == nil || b.Task != "task/w2" {
		t.Fatalf("dialed backend: %+v", b)
	}
	if deps.acquire.Load() != 0 {
		t.Fatalf("a network was acquired %d times for a gateway with none", deps.acquire.Load())
	}
}

func TestViaGrantMarkIsWhatAllowsAGrantUnderACommittedKey(t *testing.T) {
	s := sharedTestSpec("team", "app", "app.test", "http://127.0.0.1:1")
	s.DynamicBackends = true
	s.BindingRevision = 1
	b := s.Services[0].Backends[0]
	b.Address = netip.Addr{}
	b.Revision = b.Generation
	b.Grant = &BackendGrant{Owner: strings.Repeat("a", 64), Key: "k", Service: "web"}
	s.Services[0].Backends = []BackendSpec{b}
	if _, err := decodeFor("ingress/app/team/app/http", string(marshal(s))); err == nil {
		t.Fatal("a committed key accepted a grant without the mark")
	}
	s.ViaGrant = true
	if _, err := decodeFor("ingress/app/team/app/http", string(marshal(s))); err != nil {
		t.Fatalf("the marked spec was refused: %v", err)
	}
	if _, err := DecodeSpec(string(marshal(s))); err == nil {
		t.Fatal("a committed spec decoded with a grant: the verdict on committed specs changed")
	}
}

// With no other backend the refusal is answered, and the failure line still
// names the backend that refused.
func TestGrantRefusalOfTheOnlyBackendIsNamedInTheLog(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var out lockedBuffer
	previous := logsub.Default()
	logsub.SetDefault(logsub.New(&out, 1<<16))
	defer logsub.SetDefault(previous)
	granted := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "granted") }))
	defer granted.Close()
	deps := &grantDeps{boundaryDependencies: boundaryDependencies{}, target: strings.TrimPrefix(granted.URL, "http://")}
	_, address := startGrantAppAt(t, ctx, deps, "http://127.0.0.1:1", "grant/app-g#1.0", true)
	deps.later.Store(true)
	if status, _ := grantGet(t, ctx, address); status != http.StatusServiceUnavailable {
		t.Fatal(status)
	}
	if line := out.String(); !strings.Contains(line, "request to backend w2 generation 1") {
		t.Fatalf("the refused backend is not named: %s", line)
	}
}

// With no other backend a refusal that passes is waited out; one that stays
// ends as 503.
func TestGrantRefusalWithoutAnotherBackendWaits(t *testing.T) {
	old := restartHold
	restartHold = 2 * time.Second
	defer func() { restartHold = old }()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	granted := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "granted") }))
	defer granted.Close()
	deps := &grantDeps{boundaryDependencies: boundaryDependencies{}, target: strings.TrimPrefix(granted.URL, "http://")}
	_, address := startGrantAppAt(t, ctx, deps, "http://127.0.0.1:1", "grant/app-g#1.0", true)
	time.Sleep(300 * time.Millisecond)
	if status, body := grantGet(t, ctx, address); status != 200 || body != "granted" {
		t.Fatalf("%d %q", status, body)
	}
	deps.later.Store(true)
	time.AfterFunc(1200*time.Millisecond, func() { deps.later.Store(false) })
	if status, body := grantGet(t, ctx, address); status != 200 || body != "granted" {
		t.Fatalf("a passing refusal: %d %q", status, body)
	}
	deps.later.Store(true)
	began := time.Now()
	if status, body := grantGet(t, ctx, address); status != http.StatusServiceUnavailable {
		t.Fatalf("a refusal that stays: %d %q", status, body)
	}
	if took := time.Since(began); took > 2900*time.Millisecond {
		t.Fatal("held for ", took)
	}
}

// Two backends behind grants that are both refused for a moment are waited
// for, and the one that is let in first takes the request.
func TestGrantRefusalOfBothBackendsWaits(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	granted := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "granted") }))
	defer granted.Close()
	deps := &grantDeps{boundaryDependencies: boundaryDependencies{}, target: strings.TrimPrefix(granted.URL, "http://"), second: true}
	_, address := startGrantAppAt(t, ctx, deps, "http://127.0.0.1:1", "grant/app-g#1.0", true)
	time.Sleep(300 * time.Millisecond)
	deps.later.Store(true)
	time.AfterFunc(1200*time.Millisecond, func() { deps.later.Store(false) })
	if status, body := grantGet(t, ctx, address); status != 200 || body != "granted" {
		t.Fatalf("%d %q", status, body)
	}
}

// A gateway that has just started holds a request until a backend is checked,
// also while the task's node is not connected yet.
func TestRequestAtGatewayStartWaitsForTheBackend(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	granted := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "granted") }))
	defer granted.Close()
	deps := &grantDeps{boundaryDependencies: boundaryDependencies{}, target: strings.TrimPrefix(granted.URL, "http://")}
	dir := t.TempDir()
	m, address := startGrantAppIn(t, ctx, dir, deps, "http://127.0.0.1:1", "grant/app-g#1.0", true)
	if status, body := grantGet(t, ctx, address); status != 200 {
		t.Fatalf("%d %q", status, body)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	deps.later.Store(true)
	time.AfterFunc(1200*time.Millisecond, func() { deps.later.Store(false) })
	_, address = startGrantAppIn(t, ctx, dir, deps, "http://127.0.0.1:1", "grant/app-g#1.0", true)
	if status, body := grantGet(t, ctx, address); status != 200 || body != "granted" {
		t.Fatalf("%d %q", status, body)
	}
}
