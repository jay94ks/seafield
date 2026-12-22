// SPDX-License-Identifier: Apache-2.0

package workload

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/moby/moby/api/types/container"
)

// withReservation gives the fixture's original container a reservation: the
// spec, the engine's container and the identity the spec's JSON derives.
func withReservation(t *testing.T, f *startFixture, reservation int64) {
	t.Helper()
	f.spec.MemoryReservation = reservation
	f.native.HostConfig.MemoryReservation = reservation
	raw, _ := json.Marshal(f.spec)
	id, err := f.engine.Identity("container", "task", reconcile.Resource{Present: true, Generation: 1, Spec: string(raw)})
	if err != nil {
		t.Fatal(err)
	}
	f.native.Name, f.native.Config.Labels = "/"+id.Name, id.Labels
}

// The reservation of a running container changes in place through the real
// Manager and apply path: adding it when nothing else changes, raising and
// lowering it, and changing it together with the limit each call the engine's
// update with both values; an engine that zeroes it (no soft limit in the
// kernel) neither loops nor replaces the container, and the operator sees the
// drift.
func TestManagerChangesTheReservationInPlace(t *testing.T) {
	const mib = 1 << 20
	for _, c := range []struct {
		name                                  string
		limit0, res0, limit1, res1            int64
		zeroed                                bool
		wantUpdates                           int
		wantReservation, wantLimit, wantDrift int64
	}{
		{name: "add only", limit0: 32 * mib, res0: 0, limit1: 32 * mib, res1: 16 * mib, wantUpdates: 1, wantReservation: 16 * mib, wantLimit: 32 * mib},
		{name: "raise", limit0: 32 * mib, res0: 8 * mib, limit1: 32 * mib, res1: 16 * mib, wantUpdates: 1, wantReservation: 16 * mib, wantLimit: 32 * mib},
		{name: "lower", limit0: 32 * mib, res0: 16 * mib, limit1: 32 * mib, res1: 8 * mib, wantUpdates: 1, wantReservation: 8 * mib, wantLimit: 32 * mib},
		{name: "limit and reservation together", limit0: 32 * mib, res0: 8 * mib, limit1: 64 * mib, res1: 32 * mib, wantUpdates: 1, wantReservation: 32 * mib, wantLimit: 64 * mib},
		{name: "engine zeroes it", limit0: 32 * mib, res0: 0, limit1: 32 * mib, res1: 16 * mib, zeroed: true, wantUpdates: 1, wantReservation: 0, wantLimit: 32 * mib, wantDrift: 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := makeStartFixture(t)
			withReservation(t, f, c.res0)
			f.onStart = func() error {
				f.native.State = &container.State{Running: true, Status: container.StateRunning, StartedAt: "2026-11-28T07:00:00Z", Pid: 77}
				return nil
			}
			var updates []container.Resources
			f.onUpdate = func(body []byte) error {
				var r container.Resources
				if err := json.Unmarshal(body, &r); err != nil {
					return err
				}
				updates = append(updates, r)
				// As the engine: 0 leaves a value as it is.
				if r.Memory != 0 {
					f.native.HostConfig.Memory = r.Memory
				}
				if r.MemoryReservation != 0 && !c.zeroed {
					f.native.HostConfig.MemoryReservation = r.MemoryReservation
				}
				return nil
			}
			m, err := OpenManager(filepath.Join(t.TempDir(), "workload.db"), f.engine, &f.bridge)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = m.Close() }()
			ctx := context.Background()
			base := f.spec
			if err = m.Desired("task", 1, 1, &base, 4); err != nil {
				t.Fatal(err)
			}
			if err = m.Step(ctx, "task"); err != nil {
				t.Fatal("original start", err)
			}
			next := base.WithSettings(CreatedSettings{Memory: c.limit1, MemoryReservation: c.res1, NanoCPU: base.NanoCPU, Stop: base.Stop, Readiness: base.Readiness})
			if err = m.Desired("task", 2, 1, &next, 4); err != nil {
				t.Fatal(err)
			}
			if err = m.Step(ctx, "task"); err != nil {
				t.Fatal("in-place change", err)
			}
			if len(updates) != c.wantUpdates || f.starts != 1 || f.removes != 0 {
				t.Fatalf("updates %d starts %d removes %d: the change was not an in-place update of the same container", len(updates), f.starts, f.removes)
			}
			if updates[0].Memory != c.limit1 || updates[0].MemoryReservation != c.res1 {
				t.Fatalf("the update sent limit %d reservation %d, want both of %d / %d together", updates[0].Memory, updates[0].MemoryReservation, c.limit1, c.res1)
			}
			if f.native.HostConfig.MemoryReservation != c.wantReservation || f.native.HostConfig.Memory != c.wantLimit {
				t.Fatalf("the container holds limit %d reservation %d", f.native.HostConfig.Memory, f.native.HostConfig.MemoryReservation)
			}
			// Maintenance after it neither updates again nor replaces the
			// container, also when the engine zeroed the reservation.
			if err = m.Step(ctx, "task"); err != nil {
				t.Fatal("maintenance after the change", err)
			}
			if len(updates) != c.wantUpdates || f.starts != 1 || f.removes != 0 {
				t.Fatal("maintenance looped or replaced the container", len(updates), f.starts, f.removes)
			}
			drifted := f.native.HostConfig.MemoryReservation != c.res1
			if drifted != (c.wantDrift == 1) {
				t.Fatalf("drift expectation %v for held reservation %d", drifted, f.native.HostConfig.MemoryReservation)
			}
		})
	}
}

// Removing the reservation is not an in-place change: the deployment layer
// sends it without the settings record, which is a new identity (a new
// container), because the engine reads 0 as "leave it" and the old container
// would keep its reservation. Adding or changing one is in place.
func TestRemovedReservationIsANewContainer(t *testing.T) {
	const mib = 1 << 20
	raw := func(s ContainerSpec) reconcile.Resource {
		b, _ := json.Marshal(s)
		return reconcile.Resource{Present: true, Generation: 1, Spec: string(b)}
	}
	base := makeStartFixture(t).spec
	base.MemoryReservation = 16 * mib
	removed := base
	removed.MemoryReservation = 0
	if inPlaceSettings(raw(base), raw(removed)) {
		t.Fatal("a removed reservation was treated as an in-place settings change")
	}
	if TaskIdentityResource(raw(base)).Spec == TaskIdentityResource(raw(removed)).Spec {
		t.Fatal("a removed reservation kept the container's identity, so the old container would keep it")
	}
	raised := base.WithSettings(CreatedSettings{Memory: base.Memory, MemoryReservation: 24 * mib, NanoCPU: base.NanoCPU, Stop: base.Stop, Readiness: base.Readiness})
	if !inPlaceSettings(raw(base), raw(raised)) {
		t.Fatal("a raised reservation is not an in-place change")
	}
}
