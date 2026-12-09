// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

// A cluster app pool's single backend leaves (its server left sfc-system)
// while a request still holds it, so it drains under its generation. When
// it comes back the same generation is refused for good (lab 2026-12-01:
// cluster-app-ingress "invalid or unmatched route/backend" on jay2 and
// vps1); the generation Pool gives is accepted and the pool keeps its owner.
func TestPoolBackendThatComesBackTakesANewGeneration(t *testing.T) {
	ctx := context.Background()
	deps := &backendTestDependencies{held: map[string]BackendSpec{}}
	m, err := Open(ctx, filepath.Join(t.TempDir(), "ingress.db"), deps)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	})
	spec := backendUpdateSpec()
	spec.Services[0].Backends = spec.Services[0].Backends[:1]
	backend := spec.Services[0].Backends[0]
	r, err := newRecord(8, 7, spec)
	if err != nil {
		t.Fatal(err)
	}
	balancer, _ := RestoreBalancer(r.Balances["web"])
	if err := balancer.Update(Backend{ID: backend.ID, Generation: backend.Generation, Weight: 1, Capacity: 2, Healthy: true, ObservedAt: 100}); err != nil {
		t.Fatal(err)
	}
	_ = deps.Acquire(ctx, backend, backendConsumer("pool", 7, spec, backend))
	if _, err := balancer.Acquire(100); err != nil {
		t.Fatal(err)
	}
	r.Balances["web"] = balancer.Checkpoint()
	i := newInstance(m, "pool", r)
	m.instances["pool"] = i
	if err := i.save(r); err != nil {
		t.Fatal(err)
	}
	if p, ok := m.Pool("pool", backend.ID); !ok || p.Owner != "owner" || p.NextBackendGeneration() != backend.Generation {
		t.Fatalf("serving pool: %+v %v", p, ok)
	}

	gone := backendUpdateSpec()
	gone.BindingRevision = 20
	gone.Services[0].Backends = nil
	if err := m.reconcileBackends(ctx, i, 8, 7, gone); err != nil {
		t.Fatal(err)
	}
	if i.record.Update == nil {
		t.Fatal("the held request did not keep the backend draining")
	}

	back := spec
	back.BindingRevision = 30
	if err := m.reconcileBackends(ctx, i, 8, 7, back); !errors.Is(err, ErrRoute) {
		t.Fatal("the drained generation came back", err)
	}
	p, ok := m.Pool("pool", backend.ID)
	if !ok || p.Live != 0 || p.Top != backend.Generation || p.NextBackendGeneration() != backend.Generation+1 {
		t.Fatalf("draining pool: %+v %v", p, ok)
	}
	again := backendUpdateSpec()
	again.BindingRevision = 30
	again.Services[0].Backends = again.Services[0].Backends[:1]
	again.Services[0].Backends[0].Generation = p.NextBackendGeneration()
	if err := m.reconcileBackends(ctx, i, 8, 7, again); err != nil {
		t.Fatal("the backend under its new generation was refused", err)
	}
	if p, _ = m.Pool("pool", backend.ID); p.NextBackendGeneration() != backend.Generation+1 {
		t.Fatalf("serving again: %+v", p)
	}
	if _, ok := m.Pool("missing", backend.ID); ok {
		t.Fatal("a pool without an instance")
	}
}

// The lab record (jay2 and vps1, 2026-12-01): the source holds no backend,
// a pending update adds web generation 1 at binding 33, its Acquire is
// done, and the balancer's floor for web is already 1 (the generation was
// removed when jay2 left sfc-system). Generation 1 can never enter the
// balancer again; the pool takes generation 2 and moves past binding 33
// even while the networks revision is still 33, and the update completes.
func TestPoolPendingUpdateBelowTheBalancerFloorTakesANewGeneration(t *testing.T) {
	ctx := context.Background()
	deps := &backendTestDependencies{held: map[string]BackendSpec{}}
	m, err := Open(ctx, filepath.Join(t.TempDir(), "ingress.db"), deps)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	})
	pool := func(binding, generation uint64) Spec {
		s := backendUpdateSpec()
		s.BindingRevision = binding
		s.Services[0].Backends = s.Services[0].Backends[:1]
		s.Services[0].Backends[0].Generation, s.Services[0].Backends[0].Revision = generation, binding
		return s
	}
	source := pool(25, 1)
	source.Services[0].Backends = nil
	r, err := newRecord(25, 1, source)
	if err != nil {
		t.Fatal(err)
	}
	r.Balances["web"] = BalanceJournal{Schema: 1, MaxAge: r.Balances["web"].MaxAge, Floors: map[string]uint64{"a": 1}}
	target := pool(33, 1)
	r.Update = &backendUpdate{Target: target, Acquired: []string{backendToken(target.Services[0].Backends[0])}}
	_ = deps.Acquire(ctx, target.Services[0].Backends[0], backendConsumer("pool", 1, target, target.Services[0].Backends[0]))
	if err := validateRecord(r); err != nil {
		t.Fatal(err)
	}
	i := newInstance(m, "pool", r)
	m.instances["pool"] = i
	if err := i.save(r); err != nil {
		t.Fatal(err)
	}
	if err := m.reconcileBackends(ctx, i, 33, 1, target); !errors.Is(err, ErrRoute) {
		t.Fatal("the floor took generation 1 again", err)
	}

	p, ok := m.Pool("pool", "a")
	if !ok || p.Live != 0 || p.Top != 1 || p.Binding != 33 || p.NextBackendGeneration() != 2 {
		t.Fatalf("lab pool: %+v %v", p, ok)
	}
	desired := pool(33, p.NextBackendGeneration())
	if !p.Changes(desired) {
		t.Fatal("a new generation is no change")
	}
	desired = pool(34, p.NextBackendGeneration())
	if err := m.reconcileBackends(ctx, i, 34, 1, desired); err != nil {
		t.Fatal(err)
	}
	if i.record.Update != nil || i.record.Spec.BindingRevision != 34 || len(i.record.Spec.Services[0].Backends) != 1 {
		t.Fatalf("update did not complete: %+v", i.record.Update)
	}
	if _, held := deps.held[backendConsumer("pool", 1, target, target.Services[0].Backends[0])]; held {
		t.Fatal("the superseded generation 1 source was not returned")
	}
	p, _ = m.Pool("pool", "a")
	if p.Live != 2 || p.Binding != 34 || p.Changes(pool(34, 2)) {
		t.Fatalf("settled pool: %+v", p)
	}
	if err := m.reconcileBackends(ctx, i, 34, 1, pool(34, 2)); err != nil {
		t.Fatal("the settled pool refused itself", err)
	}
}
