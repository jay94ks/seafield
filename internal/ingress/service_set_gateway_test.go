// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/sfcp/sfcptest"
)

type moveFixture struct {
	t        *testing.T
	ctx      context.Context
	m        *Manager
	address  netip.AddrPort
	port     string
	client   *http.Client
	spec     Spec
	bReady   *atomic.Bool
	a, b     *httptest.Server
	dbPath   string
	treeRev  uint64
	bBackend BackendSpec
}

// newMoveFixture opens a manager and a gateway over dbPath with app "app" whose
// listener is marked ServiceSet and holds service "a" (answers "A"); service
// "b" (answers "B" once bReady) is offered by joinB.
func newMoveFixture(t *testing.T, ctx context.Context, dbPath string, a, b *httptest.Server, bReady *atomic.Bool) *moveFixture {
	t.Helper()
	m, err := Open(ctx, dbPath, boundaryDependencies{})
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
	spec := sharedTestSpec("team", "app", "a.test", a.URL)
	spec.DynamicBackends, spec.ServiceSet, spec.BindingRevision = true, true, 5
	spec.Services[0].ID = "a"
	spec.Services[0].Source = &ServiceSource{Service: "a", Port: 8080}
	spec.Routes[0].Service = "a"
	spec.Services[0].Backends[0].Revision = 1
	bAddr := netip.MustParseAddrPort(strings.TrimPrefix(b.URL, "http://"))
	client := &http.Client{Timeout: 5 * time.Second}
	t.Cleanup(client.CloseIdleConnections)
	return &moveFixture{t: t, ctx: ctx, m: m, address: address, port: strconv.Itoa(int(address.Port())), client: client, spec: spec, bReady: bReady, a: a, b: b, dbPath: dbPath, treeRev: 1,
		bBackend: BackendSpec{ID: "b", Task: "task/b", Node: "node-a", Network: "net", Generation: 1, Revision: 1, Address: bAddr.Addr(), Port: bAddr.Port(), Weight: 1, Capacity: 2, HealthPath: "/"}}
}

func (f *moveFixture) get(path string) (int, string) {
	req, _ := http.NewRequestWithContext(f.ctx, "GET", "http://"+f.address.String()+path, nil)
	req.Host = "a.test"
	response, err := f.client.Do(req)
	if err != nil {
		return 0, err.Error()
	}
	defer response.Body.Close()
	raw, _ := io.ReadAll(response.Body)
	return response.StatusCode, string(raw)
}

func (f *moveFixture) setTree(tr tree.Tree) {
	f.treeRev++
	f.m.SetTree(f.treeRev, tr, treeTestResolver)
	f.m.OpenTree()
}

func (f *moveFixture) slot(path, service string) tree.Op {
	to := tree.SlotValue{Kind: tree.SlotBalance, Entries: []tree.Entry{{ID: "e", Target: tree.Target{Kind: tree.TargetApp, Tenant: "team", Name: "app", Service: service, Port: 8080}}}}
	return treeOp(f.t, tree.OpSlotAdd, "a.test:"+f.port+path, to)
}

func (f *moveFixture) ready() {
	f.t.Helper()
	for wait := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if o, _ := f.m.Observe("app"); o.Ready {
			return
		}
		if time.Now().After(wait) {
			f.t.Fatal("the instance did not become healthy")
		}
	}
}

// join offers the list: keepA says whether service a stays beside b.
func (f *moveFixture) join(revision uint64, keepA bool) {
	f.t.Helper()
	grown := f.spec
	grown.BindingRevision = 10 * revision
	b := Service{ID: "b", Source: &ServiceSource{Service: "b", Port: 8080}, Backends: []BackendSpec{f.bBackend}}
	grown.Services = nil
	for _, service := range f.spec.Services {
		if keepA || service.ID != "a" {
			grown.Services = append(grown.Services, service)
		}
	}
	grown.Services = append(grown.Services, b)
	if err := f.m.Reconcile(f.ctx, "app", revision, 1, &grown); err != nil {
		f.t.Fatal(err)
	}
}

func moveServers(t *testing.T) (a, b *httptest.Server, bReady *atomic.Bool) {
	a = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "A") }))
	bReady = new(atomic.Bool)
	b = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !bReady.Load() {
			http.Error(w, "starting", http.StatusServiceUnavailable)
			return
		}
		io.WriteString(w, "B")
	}))
	t.Cleanup(a.Close)
	t.Cleanup(b.Close)
	return
}

// steady asks path in a loop and reports the first answer that is neither A
// nor B, or one that goes back to A after B answered.
func (f *moveFixture) steady(path string) (stop func() (sawB bool, bad string)) {
	done := make(chan struct{})
	result := make(chan string, 1)
	var sawB atomic.Bool
	go func() {
		defer close(result)
		for {
			select {
			case <-done:
				return
			default:
			}
			code, body := f.get(path)
			if code != 200 || body != "A" && body != "B" {
				result <- strconv.Itoa(code) + " " + body
				return
			}
			if body == "B" {
				sawB.Store(true)
			} else if sawB.Load() {
				result <- "went back to A after B answered"
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	return func() (bool, string) {
		close(done)
		return sawB.Load(), <-result
	}
}

func (f *moveFixture) waitB(path string) {
	f.t.Helper()
	for wait := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, body := f.get(path); body == "B" {
			return
		}
		if time.Now().After(wait) {
			o, _ := f.m.Observe("app")
			f.t.Fatalf("%s never answered from B: %+v", path, o)
		}
	}
}

// A path moves from service A to a service B that joins the listener, under
// steady requests through the real gateway: every request is answered by A
// (never 503 or 404) until B has a healthy backend, and by B after. With A
// leaving the list the same holds: A serves on until B is up.
func TestPathMovesToAJoiningServiceWithoutAnError(t *testing.T) {
	for _, keepA := range []bool{true, false} {
		t.Run(map[bool]string{true: "A stays", false: "A leaves"}[keepA], func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			a, b, bReady := moveServers(t)
			f := newMoveFixture(t, ctx, filepath.Join(t.TempDir(), "ingress.db"), a, b, bReady)
			if err := f.m.Reconcile(ctx, "app", 1, 1, &f.spec); err != nil {
				t.Fatal(err)
			}
			f.ready()
			first := treeApply(t, tree.Tree{}, treeOp(t, tree.OpDomainAdd, "a.test", tree.DomainValue{}), f.slot("/p", "a"))
			f.setTree(first)
			if code, body := f.get("/p"); code != 200 || body != "A" {
				t.Fatal("the path did not answer from A first", code, body)
			}
			// The tree moves the path to B before B is in the listener at all.
			var slotAddress string
			for _, s := range first.Slots {
				slotAddress = s.Address.String()
			}
			_ = slotAddress
			moved := treeApply(t, first, treeOp(t, tree.OpSlotRemove, "a.test:"+f.port+"/p", nil), f.slot("/p", "b"))
			f.setTree(moved)
			for range 5 {
				if code, body := f.get("/p"); code != 200 || body != "A" {
					t.Fatal("before B joined, the path stopped answering from A", code, body)
				}
			}
			stop := f.steady("/p")
			f.join(2, keepA)
			time.Sleep(300 * time.Millisecond)
			if o, _ := f.m.Observe("app"); !o.Updating && !keepA {
				t.Fatal("a move waiting for B reports no move")
			}
			bReady.Store(true)
			f.waitB("/p")
			time.Sleep(100 * time.Millisecond)
			sawB, bad := stop()
			if bad != "" || !sawB {
				t.Fatalf("a request during the move was not answered: %q (B seen %v)", bad, sawB)
			}
			if !keepA {
				for wait := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
					f.join(2, keepA)
					o, _ := f.m.Observe("app")
					if !o.Updating {
						break
					}
					if time.Now().After(wait) {
						t.Fatalf("the move never finished after B was up: %+v", o)
					}
				}
				f.m.mu.Lock()
				services := serviceIDs(recordOf(f.m.instances["app"]).Spec)
				f.m.mu.Unlock()
				if len(services) != 1 || services[0] != "b" {
					t.Fatalf("A did not leave once B was up: %v", services)
				}
			}
		})
	}
}

// A path the parent served by fallback gets its own slot for a service that
// is not up yet: until it is, the request goes where the parent sent it.
func TestNewSlotUnderAServedParentAnswersAsTheParent(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b, bReady := moveServers(t)
	f := newMoveFixture(t, ctx, filepath.Join(t.TempDir(), "ingress.db"), a, b, bReady)
	if err := f.m.Reconcile(ctx, "app", 1, 1, &f.spec); err != nil {
		t.Fatal(err)
	}
	f.ready()
	parent := treeApply(t, tree.Tree{}, treeOp(t, tree.OpDomainAdd, "a.test", tree.DomainValue{}), f.slot("/p", "a"))
	f.setTree(parent)
	if code, body := f.get("/p/realtime/x"); code != 200 || body != "A" {
		t.Fatal("the parent did not serve the deeper path", code, body)
	}
	both := treeApply(t, parent, f.slot("/p/realtime/x", "b"))
	f.setTree(both)
	for range 3 {
		if code, body := f.get("/p/realtime/x"); code != 200 || body != "A" {
			t.Fatal("the new slot answered before its service joined", code, body)
		}
	}
	stop := f.steady("/p/realtime/x")
	f.join(2, true)
	time.Sleep(300 * time.Millisecond)
	bReady.Store(true)
	f.waitB("/p/realtime/x")
	time.Sleep(100 * time.Millisecond)
	if sawB, bad := stop(); bad != "" || !sawB {
		t.Fatalf("a request during the move was not answered: %q", bad)
	}
	if code, body := f.get("/p/other"); code != 200 || body != "A" {
		t.Fatal("the parent stopped serving its other paths", code, body)
	}
	// With nothing above to take it, the slot answers 503 as before.
	alone := treeApply(t, tree.Tree{}, treeOp(t, tree.OpDomainAdd, "a.test", tree.DomainValue{}), f.slot("/q/new", "zzz"))
	f.setTree(alone)
	if code, _ := f.get("/q/new"); code == 200 {
		t.Fatal("a slot of a service that does not exist answered 200")
	}
}

// After a restart the slot keeps what the tree and the stored record say: B
// is in the list but not up yet, so a slot under a served parent answers as
// the parent, and once B is up it moves to B.
func TestMoveAfterReopeningTheManager(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b, bReady := moveServers(t)
	dir := filepath.Join(t.TempDir(), "ingress.db")
	first := newMoveFixture(t, ctx, dir, a, b, bReady)
	if err := first.m.Reconcile(ctx, "app", 1, 1, &first.spec); err != nil {
		t.Fatal(err)
	}
	first.ready()
	first.join(2, true)
	if err := first.m.Close(); err != nil {
		t.Fatal(err)
	}
	second := newMoveFixture(t, ctx, dir, a, b, bReady)
	second.join(2, true)
	parent := treeApply(t, tree.Tree{}, treeOp(t, tree.OpDomainAdd, "a.test", tree.DomainValue{}), second.slot("/p", "a"))
	second.setTree(treeApply(t, parent, second.slot("/p/realtime/x", "b")))
	for wait := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if code, body := second.get("/p"); code == 200 && body == "A" {
			break
		}
		if time.Now().After(wait) {
			t.Fatal("the reopened listener never served A")
		}
	}
	if code, body := second.get("/p/realtime/x"); code != 200 || body != "A" {
		t.Fatal("after the restart the slot did not answer as its parent", code, body)
	}
	bReady.Store(true)
	second.waitB("/p/realtime/x")
}

// A service that served before the restart and is down after it answers 503,
// not the parent's 200: "joined and never healthy" is the record's, not the
// request history's.
func TestRestartWithAServedServiceDownAnswers503(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b, bReady := moveServers(t)
	bReady.Store(true)
	dir := filepath.Join(t.TempDir(), "ingress.db")
	first := newMoveFixture(t, ctx, dir, a, b, bReady)
	if err := first.m.Reconcile(ctx, "app", 1, 1, &first.spec); err != nil {
		t.Fatal(err)
	}
	first.join(2, true)
	for wait := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		o, _ := first.m.Observe("app")
		first.m.mu.Lock()
		joining := recordOf(first.m.instances["app"]).Joining
		first.m.mu.Unlock()
		if o.Ready && len(joining) == 0 {
			break
		}
		if time.Now().After(wait) {
			t.Fatalf("B never became healthy and left Joining: %+v %v", o, joining)
		}
	}
	if err := first.m.Close(); err != nil {
		t.Fatal(err)
	}
	b.Close() // B is down after the restart
	second := newMoveFixture(t, ctx, dir, a, b, bReady)
	second.join(2, true)
	parent := treeApply(t, tree.Tree{}, treeOp(t, tree.OpDomainAdd, "a.test", tree.DomainValue{}), second.slot("/p", "a"))
	second.setTree(treeApply(t, parent, second.slot("/p/x", "b")))
	for wait := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if code, body := second.get("/p"); code == 200 && body == "A" {
			break
		}
		if time.Now().After(wait) {
			t.Fatal("the reopened listener never served A")
		}
	}
	time.Sleep(200 * time.Millisecond)
	if code, body := second.get("/p/x"); code != 503 {
		t.Fatalf("a served service that is down answered %d %q, want 503 (never the parent app)", code, body)
	}
}

// Two nested new paths both fall to the slot above them, and a slot above
// that is not placed here is not used.
func TestNestedPendingSlotsAndPlacement(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b, bReady := moveServers(t)
	f := newMoveFixture(t, ctx, filepath.Join(t.TempDir(), "ingress.db"), a, b, bReady)
	if err := f.m.Reconcile(ctx, "app", 1, 1, &f.spec); err != nil {
		t.Fatal(err)
	}
	f.ready()
	base := treeApply(t, tree.Tree{}, treeOp(t, tree.OpDomainAdd, "a.test", tree.DomainValue{}), f.slot("/p", "a"))
	nested := treeApply(t, base, f.slot("/p/n", "b"), f.slot("/p/n/m", "b"))
	f.setTree(nested)
	f.join(2, true)
	for _, path := range []string{"/p/n", "/p/n/m", "/p/n/m/deep"} {
		if code, body := f.get(path); code != 200 || body != "A" {
			t.Fatalf("%s did not fall to the parent while B is not up: %d %q", path, code, body)
		}
	}
	// The slot above is placed on another node: the pending slot stays and
	// answers 503 instead of sending the request to an app not placed here.
	away := treeApply(t, nested, treeOp(t, tree.OpPlacementSet, "a.test:"+f.port+"/p", tree.PlacementValue{Kind: tree.PointPath, Placement: []tree.Place{{Node: "node-z"}}}), treeOp(t, tree.OpPlacementSet, "a.test:"+f.port+"/p/n", tree.PlacementValue{Kind: tree.PointPath, Placement: []tree.Place{{Node: "node-a"}}}))
	f.setTree(away)
	if code, body := f.get("/p/n"); code != 503 {
		t.Fatalf("a pending slot whose parent is not placed here answered %d %q, want 503", code, body)
	}
	bReady.Store(true)
	f.waitB("/p/n/m")
}

// {B} then {B, C} before B is up: the old service goes on serving until both
// are up.
func TestLaterJoinerHoldsTheLeavingService(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b, bReady := moveServers(t)
	_, c, cReady := moveServers(t)
	f := newMoveFixture(t, ctx, filepath.Join(t.TempDir(), "ingress.db"), a, b, bReady)
	if err := f.m.Reconcile(ctx, "app", 1, 1, &f.spec); err != nil {
		t.Fatal(err)
	}
	f.ready()
	cAddr := netip.MustParseAddrPort(strings.TrimPrefix(c.URL, "http://"))
	svcB := Service{ID: "b", Source: &ServiceSource{Service: "b", Port: 8080}, Backends: []BackendSpec{f.bBackend}}
	svcC := Service{ID: "c", Source: &ServiceSource{Service: "c", Port: 8080}, Backends: []BackendSpec{{ID: "c", Task: "task/c", Node: "node-a", Network: "net", Generation: 1, Revision: 1, Address: cAddr.Addr(), Port: cAddr.Port(), Weight: 1, Capacity: 2, HealthPath: "/"}}}
	offer := func(revision uint64, services ...Service) {
		spec := f.spec
		spec.BindingRevision = 10 * revision
		spec.Services = services
		if err := f.m.Reconcile(ctx, "app", revision, 1, &spec); err != nil {
			t.Fatal(err)
		}
	}
	ids := func() []string {
		f.m.mu.Lock()
		defer f.m.mu.Unlock()
		return serviceIDs(recordOf(f.m.instances["app"]).Spec)
	}
	offer(2, svcB)
	offer(3, svcB, svcC)
	bReady.Store(true) // B is up, C is not
	for wait := time.Now().Add(2 * time.Second); time.Now().Before(wait); time.Sleep(20 * time.Millisecond) {
		offer(3, svcB, svcC)
		if got := ids(); !slices.Contains(got, "a") {
			t.Fatalf("the old service left while C was not up: %v", got)
		}
	}
	cReady.Store(true)
	for wait := time.Now().Add(3 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		offer(3, svcB, svcC)
		if got := ids(); !slices.Contains(got, "a") {
			if !slices.Equal(got, []string{"b", "c"}) {
				t.Fatalf("after both were up the list is %v", got)
			}
			return
		}
		if time.Now().After(wait) {
			t.Fatalf("the old service never left once B and C were up: %v", ids())
		}
	}
}

// withParent adds service "par" (answers "P") to the fixture's listener.
func (f *moveFixture) withParent() {
	f.t.Helper()
	par := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "P") }))
	f.t.Cleanup(par.Close)
	addr := netip.MustParseAddrPort(strings.TrimPrefix(par.URL, "http://"))
	f.spec.Services = append(f.spec.Services, Service{ID: "par", Source: &ServiceSource{Service: "par", Port: 8080}, Backends: []BackendSpec{{ID: "par", Task: "task/par", Node: "node-a", Network: "net", Generation: 1, Revision: 1, Address: addr.Addr(), Port: addr.Port(), Weight: 1, Capacity: 2, HealthPath: "/"}}})
}

// An existing path moves from A to B with another app's slot above it: it is
// answered by A, then by B, never by the parent.
func TestMovedPathNeverFallsToTheParent(t *testing.T) {
	for _, keepA := range []bool{true, false} {
		t.Run(map[bool]string{true: "A stays", false: "A leaves"}[keepA], func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			a, b, bReady := moveServers(t)
			f := newMoveFixture(t, ctx, filepath.Join(t.TempDir(), "ingress.db"), a, b, bReady)
			f.withParent()
			if err := f.m.Reconcile(ctx, "app", 1, 1, &f.spec); err != nil {
				t.Fatal(err)
			}
			base := treeApply(t, tree.Tree{}, treeOp(t, tree.OpDomainAdd, "a.test", tree.DomainValue{}), f.slot("/p", "par"), f.slot("/p/x", "a"))
			f.setTree(base)
			for wait := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
				if code, body := f.get("/p/x"); code == 200 && body == "A" {
					break
				}
				if time.Now().After(wait) {
					t.Fatal("the path never served A")
				}
			}
			if code, body := f.get("/p"); code != 200 || body != "P" {
				t.Fatal("the parent does not answer P", code, body)
			}
			// The path is remembered once A is reported healthy (a request can
			// be served a moment before that).
			for wait := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
				f.get("/p/x")
				if _, ok := f.m.treeLast.Load("a.test:" + f.port + "/p/x"); ok {
					break
				}
				if time.Now().After(wait) {
					t.Fatal("the path was never remembered")
				}
			}
			f.setTree(treeApply(t, base, treeOp(t, tree.OpSlotRemove, "a.test:"+f.port+"/p/x", nil), f.slot("/p/x", "b")))
			stop := f.steady("/p/x")
			f.join(2, keepA)
			time.Sleep(300 * time.Millisecond)
			bReady.Store(true)
			f.waitB("/p/x")
			time.Sleep(100 * time.Millisecond)
			if sawB, bad := stop(); bad != "" || !sawB {
				t.Fatalf("a request during the move was not A then B: %q (B seen %v)", bad, sawB)
			}
		})
	}
}

// A restart in the middle of a move that drops a service has no old target to
// read: the moved path answers 503, not the parent.
func TestMovedPathAfterARestartMidMoveAnswers503(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b, bReady := moveServers(t)
	dir := filepath.Join(t.TempDir(), "ingress.db")
	first := newMoveFixture(t, ctx, dir, a, b, bReady)
	first.withParent()
	if err := first.m.Reconcile(ctx, "app", 1, 1, &first.spec); err != nil {
		t.Fatal(err)
	}
	first.join(2, false)
	if err := first.m.Close(); err != nil {
		t.Fatal(err)
	}
	second := newMoveFixture(t, ctx, dir, a, b, bReady)
	second.spec = first.spec
	second.join(2, false)
	second.setTree(treeApply(t, tree.Tree{}, treeOp(t, tree.OpDomainAdd, "a.test", tree.DomainValue{}), second.slot("/p", "par"), second.slot("/p/x", "b")))
	for wait := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if code, body := second.get("/p"); code == 200 && body == "P" {
			break
		}
		if time.Now().After(wait) {
			t.Fatal("the reopened listener never served the parent")
		}
	}
	if code, body := second.get("/p/x"); code != 503 {
		t.Fatalf("mid-move after a restart the path answered %d %q, want 503 (not the parent)", code, body)
	}
}

// A slot that is off answers by its status, not from the parent, even when its
// service has not joined yet.
func TestOffSlotOfAJoiningServiceAnswersAsOff(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b, bReady := moveServers(t)
	f := newMoveFixture(t, ctx, filepath.Join(t.TempDir(), "ingress.db"), a, b, bReady)
	f.withParent()
	if err := f.m.Reconcile(ctx, "app", 1, 1, &f.spec); err != nil {
		t.Fatal(err)
	}
	f.join(2, true)
	tr := treeApply(t, tree.Tree{}, treeOp(t, tree.OpDomainAdd, "a.test", tree.DomainValue{}), f.slot("/p", "par"), f.slot("/p/x", "b"))
	f.setTree(tr)
	for wait := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		code, body := f.get("/p/x")
		if code == 200 && body == "P" {
			break
		}
		if time.Now().After(wait) {
			t.Fatal("the pending slot did not answer as the parent", code, body)
		}
	}
	slots := make(map[string]tree.Slot, len(tr.Slots))
	for id, sl := range tr.Slots {
		if sl.Address.String() == "a.test:"+f.port+"/p/x" || strings.HasSuffix(sl.Address.String(), "/p/x") {
			sl.Off = true
		}
		slots[id] = sl
	}
	tr.Slots = slots
	f.setTree(tr)
	if code, body := f.get("/p/x"); code == 200 {
		t.Fatalf("an off slot answered %d %q from the parent", code, body)
	}
}
