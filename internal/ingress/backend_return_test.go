// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
)

// A backend that left the view while a request ran on it, and is listed again
// under the same Task generation, serves again. One that is ordered to drain
// does not.
func TestBackendListedAgainBeforeItsRequestsEnded(t *testing.T) {
	const key = "ingress/app/tenant/app/http"
	for _, c := range []struct {
		name string
		// drained: the pending view lists b as draining instead of leaving it out.
		// released: its request ended and the update went on, but the other
		// backend's acquire failed.
		// reopened: the gateway restarts in between.
		drained, released, reopened, refused bool
	}{
		{name: "request still running"},
		{name: "restart in between", reopened: true},
		{name: "source already given back", released: true},
		{name: "ordered to drain", drained: true, refused: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx := context.Background()
			deps := &backendTestDependencies{held: map[string]BackendSpec{}}
			path := filepath.Join(t.TempDir(), "ingress.db")
			m, err := Open(ctx, path, deps)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = m.Close() })
			spec := backendUpdateSpec()
			r, err := newRecord(8, 7, spec)
			if err != nil {
				t.Fatal(err)
			}
			balancer, _ := RestoreBalancer(r.Balances["web"])
			for _, b := range spec.Services[0].Backends {
				if err := balancer.Update(Backend{ID: b.ID, Generation: 2, Weight: 1, Capacity: 2, Healthy: true, ObservedAt: 100}); err != nil {
					t.Fatal(err)
				}
				_ = deps.Acquire(ctx, b, backendConsumer(key, 7, spec, b))
			}
			if !c.released {
				_, _ = balancer.Acquire(100)
				if pin, _ := balancer.Acquire(100); pin.Backend != "b" {
					t.Fatal("no request on b")
				}
			}
			r.Balances["web"] = balancer.Checkpoint()
			i := newInstance(m, key, r)
			m.instances[key] = i
			if err := i.save(r); err != nil {
				t.Fatal(err)
			}
			away := backendUpdateSpec()
			away.BindingRevision = 20
			switch {
			case c.drained:
				away.Services[0].Backends[1].Draining = true
				// The view stays pending on the other backend's new source.
				away.Services[0].Backends[0].Generation, away.Services[0].Backends[0].Revision = 3, 3
			case c.released:
				away.Services[0].Backends = away.Services[0].Backends[:1]
				away.Services[0].Backends[0].Generation, away.Services[0].Backends[0].Revision = 3, 3
				deps.unknown = true
			default:
				away.Services[0].Backends = away.Services[0].Backends[:1]
			}
			if err := m.reconcileBackends(ctx, i, 8, 7, away); (err != nil) != c.released {
				t.Fatal(err)
			}
			if i.record.Update == nil {
				t.Fatal("the view did not wait")
			}
			if c.reopened {
				if err := m.Close(); err != nil {
					t.Fatal(err)
				}
				if m, err = Open(ctx, path, deps); err != nil {
					t.Fatal(err)
				}
				i = m.instances[key]
			}
			back := backendUpdateSpec()
			back.BindingRevision = 30
			if c.released || c.drained {
				back.Services[0].Backends[0].Generation, back.Services[0].Backends[0].Revision = 3, 3
			}
			err = m.reconcileBackends(ctx, i, 8, 7, back)
			if c.refused {
				if !errors.Is(err, ErrRoute) {
					t.Fatal("a generation ordered to drain serves again", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if i.record.Update != nil || membershipValue(i.record.Spec) != membershipValue(back) {
				t.Fatalf("the view is not adopted: pending=%t", i.record.Update != nil)
			}
			at := slices.IndexFunc(i.record.Balances["web"].Backends, func(b BackendRecord) bool { return b.Spec.ID == "b" })
			if at < 0 || i.record.Balances["web"].Backends[at].Spec.Draining || i.record.Balances["web"].Backends[at].Pins.Draining {
				t.Fatal("b does not serve")
			}
			if _, held := deps.held[backendConsumer(key, 7, back, back.Services[0].Backends[1])]; !held || len(deps.held) != 2 {
				t.Fatal("b's source is not held", len(deps.held))
			}
			if err := validateRecord(i.record); err != nil {
				t.Fatal(err)
			}
		})
	}
}
