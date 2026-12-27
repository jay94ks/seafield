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
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/sfcp/sfcptest"
)

// A gateway whose backend owner restarts: the owner is lost (the backend is
// suspended), then back. Nothing sends a request to a suspended backend, so the
// health hub keeps its healthy verdict and never checks it again; the balancer
// must take that verdict back when the backend resumes instead of answering
// 503 forever (hsim-sfc after the 0.1.2.36 roll).
func TestGrantGatewayServesAgainAfterTheOwnerWasSuspended(t *testing.T) {
	gatewayOwnerRestart(t, true)
}

// The owner is back but the backend does not answer: the old healthy verdict
// is not trusted, the new check fails, and the gateway keeps answering 503.
func TestGrantGatewayStaysDownWhenTheBackendDoesNotAnswerAfterTheOwnerReturns(t *testing.T) {
	gatewayOwnerRestart(t, false)
}

// The owner is back before it can pass connections on: the first check fails,
// and the backend is checked again at the check interval, as for one that is
// starting, not a whole recheck wait later.
func TestGrantGatewayServesSoonWhenTheFirstCheckAfterTheOwnerReturnsFails(t *testing.T) {
	f := grantGateway(t)
	f.reconcile(101, true)
	f.eventually(503, "owner lost")
	f.alive.Store(false)
	target := healthTargetKey(f.mk(102, false).Services[0].Backends[0])
	before, _ := f.m.health.latest(target)
	f.reconcile(102, false)
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if r, probed := f.m.health.latest(target); probed && !r.healthy && r.seq > before.seq {
			break
		} else if time.Now().After(end) {
			t.Fatal("not checked after the owner came back")
		}
	}
	f.alive.Store(true)
	f.eventually(200, "backend answers after a failed first check")
}

type gatewayFixture struct {
	m          *Manager
	key        string
	alive      *atomic.Bool
	mk         func(uint64, bool, ...func(*BackendSpec)) Spec
	reconcile  func(uint64, bool, ...func(*BackendSpec))
	get        func() int
	eventually func(int, string)
}

// grantGateway serves g.test through one granted backend that has been
// checked healthy once.
func grantGateway(t *testing.T) gatewayFixture {
	t.Helper()
	// Production checks a healthy target once and then only on a failure; the
	// package tests default to a periodic check that would hide the stall.
	healthRecheck = tree.RecheckDefault * time.Second
	t.Cleanup(func() { healthRecheck = 0 })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	alive := &atomic.Bool{}
	alive.Store(true)
	granted := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !alive.Load() {
			http.Error(w, "down", http.StatusInternalServerError)
			return
		}
		io.WriteString(w, "granted")
	}))
	t.Cleanup(granted.Close)
	deps := &grantDeps{boundaryDependencies: boundaryDependencies{}, target: strings.TrimPrefix(granted.URL, "http://")}
	m, err := Open(ctx, filepath.Join(t.TempDir(), "ingress.db"), deps)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	address := netip.MustParseAddrPort(sfcptest.Port(t))
	if err = m.ConfigureGateways(GatewayConfiguration{Local: Gateway{Enabled: true, Addresses: []netip.Addr{address.Addr()}, Ports: []uint16{address.Port()}, AllowedSources: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}, Listeners: []Listener{{ID: "web", Address: address.String()}}}}, nil); err != nil {
		t.Fatal(err)
	}
	if err = m.SetBlocks(1, "node-a", nil, uint64(time.Now().Unix())); err != nil {
		t.Fatal(err)
	}
	key := "ingress/app/team/app/http/gw"
	base := sharedTestSpec("team", key, "g.test", "http://127.0.0.1:1").Services[0].Backends[0]
	mk := func(binding uint64, suspended bool, change ...func(*BackendSpec)) Spec {
		s := sharedTestSpec("team", key, "g.test", "http://127.0.0.1:1")
		s.Services[0].Source = &ServiceSource{Service: "web", Port: 8080}
		b := grantBackend(base, strings.Repeat("ab", 32))
		b.ID, b.Task, b.Port, b.Generation, b.Revision, b.Suspended = "coord", "task/coord", 8080, 3, 3, suspended
		for _, f := range change {
			f(&b)
		}
		s.Services[0].Backends = []BackendSpec{b}
		s.ViaGrant, s.DynamicBackends, s.BindingRevision = true, true, binding
		return s
	}
	reconcile := func(binding uint64, suspended bool, change ...func(*BackendSpec)) {
		t.Helper()
		s := mk(binding, suspended, change...)
		if err := m.Reconcile(ctx, key, binding, 1, &s); err != nil {
			t.Fatal(err)
		}
	}
	reconcile(100, false)
	wait := time.Now().Add(3 * time.Second)
	for o, _ := m.Observe(key); !o.Started; o, _ = m.Observe(key) {
		if time.Now().After(wait) {
			t.Fatal("instance did not start", o)
		}
		time.Sleep(10 * time.Millisecond)
	}
	host := "g.test:" + strconv.Itoa(int(address.Port()))
	entries := []tree.Entry{{ID: "e", Target: tree.Target{Kind: tree.TargetApp, Tenant: "team", Name: key, Service: "web", Port: 8080}}}
	m.SetTree(2, treeApply(t, tree.Tree{}, treeOp(t, tree.OpDomainAdd, "g.test", tree.DomainValue{}), treeOp(t, tree.OpSlotAdd, host+"/", tree.SlotValue{Kind: tree.SlotBalance, Entries: entries})), treeTestResolver)
	m.OpenTree()
	get := func() int {
		req, _ := http.NewRequestWithContext(ctx, "GET", "http://"+address.String()+"/", nil)
		req.Host = "g.test"
		res, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		io.Copy(io.Discard, res.Body)
		return res.StatusCode
	}
	eventually := func(want int, what string) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
			if get() == want {
				return
			}
		}
		t.Fatalf("%s: still %d, want %d", what, get(), want)
	}
	eventually(200, "first served")
	// The hub's first healthy verdict is applied before the test goes on.
	target := healthTargetKey(mk(100, false).Services[0].Backends[0])
	for end := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if r, probed := m.health.latest(target); probed && r.healthy {
			break
		} else if time.Now().After(end) {
			t.Fatal("the backend was never checked")
		}
	}
	time.Sleep(200 * time.Millisecond)
	return gatewayFixture{m: m, key: key, alive: alive, mk: mk, reconcile: reconcile, get: get, eventually: eventually}
}

func gatewayOwnerRestart(t *testing.T, backendAnswers bool) {
	t.Helper()
	f := grantGateway(t)
	m, key, alive, reconcile, get, eventually := f.m, f.key, f.alive, f.reconcile, f.get, f.eventually
	reconcile(101, true)
	eventually(503, "owner lost")
	alive.Store(backendAnswers)
	reconcile(102, false)
	if backendAnswers {
		eventually(200, "owner back")
		return
	}
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		if status := get(); status != 503 {
			t.Fatalf("owner back, backend not answering: %d", status)
		}
	}
	// It is checked again at most once a second, and only a check saves.
	saves := observedSaves(t, m, key)
	time.Sleep(time.Second)
	if again := observedSaves(t, m, key); again > saves+2 {
		t.Fatalf("a held backend saved the record %d times in a second", again-saves)
	}
}

// observedSaves is the instance record's revision counter the store keeps,
// which every save advances.
func observedSaves(t *testing.T, m *Manager, key string) uint64 {
	t.Helper()
	m.mu.Lock()
	i := m.instances[key]
	m.mu.Unlock()
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.saves
}
