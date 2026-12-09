// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"net/netip"
	"path/filepath"
	"testing"
)

// Lab 2026-12-08 (x8app): a listener that already moved past a surge
// original (its view had only the successor, or the original under another
// source) is told again that the original drains beside its successor. The
// balancer's floor refused the re-listed original, and the whole listener
// stayed down with "invalid or unmatched route/backend". A draining
// generation never serves, so it rejoins as retiring.
func TestBackendUpdateRelistedSurgeOriginalDrains(t *testing.T) {
	for name, original := range map[string]func(BackendSpec) BackendSpec{
		"below the floor": func(b BackendSpec) BackendSpec { return b },
		"same generation, other source": func(b BackendSpec) BackendSpec {
			b.Address = netip.MustParseAddr("10.0.0.99")
			return b
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			path := filepath.Join(t.TempDir(), "ingress.db")
			deps := &backendTestDependencies{held: map[string]BackendSpec{}}
			m, err := Open(ctx, path, deps)
			if err != nil {
				t.Fatal(err)
			}
			spec := backendUpdateSpec()
			old := spec.Services[0].Backends[0]
			next := old
			next.Generation, next.Revision = 3, 3
			first := backendUpdateSpec()
			first.BindingRevision = 20
			if name == "below the floor" {
				// The view already holds only the successor.
				first.Services[0].Backends[0] = next
			} else {
				// The view holds the original under its earlier source.
				spec = first
			}
			r, err := newRecord(8, 7, first)
			if err != nil {
				t.Fatal(err)
			}
			i := newInstance(m, "listener", r)
			i.started = true
			m.instances["listener"] = i
			if err := i.save(r); err != nil {
				t.Fatal(err)
			}
			for _, b := range first.Services[0].Backends {
				_ = deps.Acquire(ctx, b, backendConsumer("listener", 7, first, b))
			}
			relisted := backendUpdateSpec()
			relisted.BindingRevision = 30
			drained := original(old)
			drained.Draining = true
			relisted.Services[0].Backends = []BackendSpec{next, drained, relisted.Services[0].Backends[1]}
			if err := m.reconcileBackends(ctx, i, 8, 7, relisted); err != nil {
				t.Fatal("re-listed original refused:", err)
			}
			if i.record.Update != nil || len(i.record.Spec.Services[0].Backends) != 3 {
				t.Fatal("view not adopted", i.record.Update != nil)
			}
			if err := validateRecord(i.copyRecord()); err != nil {
				t.Fatal("record", err)
			}
			active, err := RestoreBalancer(i.record.Balances["web"])
			if err != nil {
				t.Fatal(err)
			}
			if err := active.Update(Backend{ID: "a", Generation: 3, Weight: 1, Capacity: 2, Healthy: true, ObservedAt: 100}); err != nil {
				t.Fatal(err)
			}
			if err := active.Update(Backend{ID: "b", Generation: 2, Weight: 1, Capacity: 2, Healthy: true, ObservedAt: 100}); err != nil {
				t.Fatal(err)
			}
			for range 4 {
				lease, err := active.Acquire(100)
				if err != nil {
					t.Fatal(err)
				}
				if lease.Backend == "a" && lease.Lease.Generation != 3 {
					t.Fatal("draining original selected")
				}
				_ = active.Release(lease)
			}
			if err := m.Close(); err != nil {
				t.Fatal(err)
			}
			// The kept view reopens after a restart.
			m, err = Open(ctx, path, deps)
			if err != nil {
				t.Fatal("reopen", err)
			}
			if err := m.Close(); err != nil {
				t.Fatal(err)
			}
			_ = spec
		})
	}
}
