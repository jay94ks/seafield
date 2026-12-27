// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/network/services"
)

func policyView(raft uint64) dnsPolicyView { return dnsPolicyView{raftIndex: raft, index: raft} }

// gate counts how many resolves run at once and holds them until released.
type gate struct {
	running, peak, started atomic.Int64
	release                chan struct{}
}

func newGate() *gate { return &gate{release: make(chan struct{})} }

func (g *gate) resolve() (services.DNSOwnerPolicy, error) {
	n := g.running.Add(1)
	g.started.Add(1)
	for {
		p := g.peak.Load()
		if n <= p || g.peak.CompareAndSwap(p, n) {
			break
		}
	}
	<-g.release
	g.running.Add(-1)
	return services.DNSOwnerPolicy{}, nil
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for i := 0; i < 500; i++ {
		if ok() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// Queries for one name that read ever newer views never resolve side by side.
func TestDNSPolicyOneResolveForOneNameAcrossAdvancingViews(t *testing.T) {
	var c dnsPolicyCache
	g := newGate()
	name := dnsPolicyName{"t", "a"}
	var wg sync.WaitGroup
	for i := uint64(1); i <= 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := c.current(context.Background(), policyView(i), name, g.resolve); err != nil {
				t.Error(err)
			}
		}()
		if i == 1 {
			waitFor(t, "first resolve", func() bool { return g.started.Load() == 1 })
		}
	}
	time.Sleep(50 * time.Millisecond)
	close(g.release)
	wg.Wait()
	// Views newer than the in-flight one start at most one more resolve at
	// a time; none ever runs beside another resolve of the same name.
	if g.peak.Load() > 1 {
		t.Fatalf("peak concurrent resolves of one name = %d", g.peak.Load())
	}
}

// Queries for one name whose views are not newer than a resolution in flight
// share it: one resolve answers them all. (Queries with ever newer views may
// each need their own resolve, one at a time; the test above bounds that.)
func TestDNSPolicyOlderViewsShareNewerResolve(t *testing.T) {
	var c dnsPolicyCache
	g := newGate()
	name := dnsPolicyName{"t", "a"}
	var wg sync.WaitGroup
	query := func(i uint64) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := c.current(context.Background(), policyView(i), name, g.resolve); err != nil {
				t.Error(err)
			}
		}()
	}
	query(20)
	waitFor(t, "first resolve", func() bool { return g.started.Load() == 1 })
	for i := uint64(1); i < 20; i++ {
		query(i)
	}
	time.Sleep(50 * time.Millisecond)
	close(g.release)
	wg.Wait()
	if n := g.started.Load(); n != 1 {
		t.Fatalf("resolves = %d, want 1", n)
	}
}

// At most maxDNSPolicyResolves interpretations run at once on a node.
func TestDNSPolicyResolvesAreBounded(t *testing.T) {
	var c dnsPolicyCache
	g := newGate()
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			name := dnsPolicyName{"t", string(rune('a' + i))}
			if _, err := c.current(context.Background(), policyView(1), name, g.resolve); err != nil {
				t.Error(err)
			}
		}()
	}
	waitFor(t, "slots full", func() bool { return g.running.Load() == maxDNSPolicyResolves })
	time.Sleep(50 * time.Millisecond)
	if n := g.running.Load(); n != maxDNSPolicyResolves {
		t.Fatalf("running = %d, want %d", n, maxDNSPolicyResolves)
	}
	close(g.release)
	wg.Wait()
	if g.peak.Load() > maxDNSPolicyResolves {
		t.Fatalf("peak = %d, want <= %d", g.peak.Load(), maxDNSPolicyResolves)
	}
}

// A first query that is cancelled before it got a slot does not fail the
// queries waiting on its resolution: they resolve with their own context.
func TestDNSPolicyCancelledFirstQueryDoesNotFailWaiters(t *testing.T) {
	var c dnsPolicyCache
	g := newGate()
	var wg sync.WaitGroup
	for i := 0; i < maxDNSPolicyResolves; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.current(context.Background(), policyView(1), dnsPolicyName{"t", string(rune('a' + i))}, g.resolve)
		}()
	}
	waitFor(t, "slots full", func() bool { return g.running.Load() == maxDNSPolicyResolves })

	name := dnsPolicyName{"t", "x"}
	first, cancel := context.WithCancel(context.Background())
	firstErr := make(chan error, 1)
	go func() {
		_, err := c.current(first, policyView(1), name, g.resolve)
		firstErr <- err
	}()
	waitFor(t, "first registered", func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return len(c.working) > maxDNSPolicyResolves
	})
	waiterErr := make(chan error, 1)
	go func() {
		_, err := c.current(context.Background(), policyView(2), name, g.resolve)
		waiterErr <- err
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()
	if err := <-firstErr; !errors.Is(err, context.Canceled) {
		t.Fatalf("first err = %v", err)
	}
	close(g.release)
	if err := <-waiterErr; err != nil {
		t.Fatalf("waiter failed with the first query's cancellation: %v", err)
	}
	wg.Wait()
}

// The serving filter is reused within one second only for a view that is the
// same or newer than the one it was computed from.
func TestDNSUnavailableReuse(t *testing.T) {
	var c dnsPolicyCache
	name := dnsPolicyName{"t", "a"}
	var computed int
	compute := func() ([]services.DNSAddressReference, error) { computed++; return nil, nil }
	ask := func(raft uint64, now uint64) {
		t.Helper()
		if _, err := c.unavailable(context.Background(), policyView(raft), name, now, compute); err != nil {
			t.Fatal(err)
		}
	}
	ask(5, 100)
	ask(5, 100) // same view, same second: reused
	ask(4, 100) // older view, same second: reused
	if computed != 1 {
		t.Fatalf("computed = %d, want 1", computed)
	}
	ask(6, 100) // newer view than the cached one: computed again
	if computed != 2 {
		t.Fatalf("computed = %d, want 2 for a newer view", computed)
	}
	ask(6, 101) // next second: computed again
	if computed != 3 {
		t.Fatalf("computed = %d, want 3 for a new second", computed)
	}
}

// The DNS owner journal records its limits; a release that changes them
// cannot reopen the journal an older one wrote (0.1.2.5 exited at start).
func TestDNSOwnerLimitsStayAsJournalled(t *testing.T) {
	if dnsOwnerMaxViews != 1024 || dnsOwnerMaxQueries != 4096 || dnsOwnerMaxConnections != 4096 {
		t.Fatal("DNS owner limits are recorded in node journals; changing them breaks starting upgraded nodes")
	}
}

// A cached policy is handed to every query of its view as it is: the cost of
// a query does not grow with the size of the policy, and the cache's own copy
// is the one clone made when the policy was resolved.
func TestDNSPolicyHitDoesNotCloneThePolicy(t *testing.T) {
	var c dnsPolicyCache
	view := policyView(1)
	name := dnsPolicyName{"t", "a"}
	big := services.DNSOwnerPolicy{ProtectedZones: make([]string, 500), Unavailable: make([]services.DNSAddressReference, 500)}
	big.Config.Names = make([]services.DNSName, 500)
	big.Config.Leases = make([]services.DNSLeaseName, 500)
	big.Config.Members = []string{"a"}
	resolve := func() (services.DNSOwnerPolicy, error) { return big, nil }
	first, err := c.current(context.Background(), view, name, resolve)
	if err != nil {
		t.Fatal(err)
	}
	if &first.Config.Names[0] == &big.Config.Names[0] {
		t.Fatal("the cache kept the resolver's own slices instead of a copy")
	}
	allocs := testing.AllocsPerRun(100, func() {
		p, err := c.current(context.Background(), view, name, resolve)
		if err != nil || len(p.Config.Names) != 500 {
			t.Fatalf("hit: %v", err)
		}
	})
	if allocs > 2 {
		t.Fatalf("a hit made %v allocations for a policy of 1500 rows", allocs)
	}
	second, _ := c.current(context.Background(), view, name, resolve)
	if &second.Config.Names[0] != &first.Config.Names[0] {
		t.Fatal("two hits of one view should read the same cached rows")
	}
}

// The serving filter is reused within one second without a copy either.
func TestDNSUnavailableHitDoesNotClone(t *testing.T) {
	var c dnsPolicyCache
	view := policyView(1)
	name := dnsPolicyName{"t", "a"}
	refs := make([]services.DNSAddressReference, 300)
	for i := range refs {
		refs[i] = services.DNSAddressReference{Endpoint: "e", Generation: uint64(i + 1)}
	}
	compute := func() ([]services.DNSAddressReference, error) { return refs, nil }
	if _, err := c.unavailable(context.Background(), view, name, 5, compute); err != nil {
		t.Fatal(err)
	}
	allocs := testing.AllocsPerRun(100, func() {
		got, err := c.unavailable(context.Background(), view, name, 5, compute)
		if err != nil || len(got) != 300 {
			t.Fatalf("hit: %v", err)
		}
	})
	if allocs > 0 {
		t.Fatalf("a hit made %v allocations", allocs)
	}
}
