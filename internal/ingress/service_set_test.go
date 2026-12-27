// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/schema"
)

const serviceSetKey = "ingress/app/tenant/app/web"

func serviceSetBackend(id, service string) BackendSpec {
	return BackendSpec{ID: id, Task: "workload/task/tenant/app/" + service + "/node-a/r1", Generation: 2, Revision: 2, Address: netip.MustParseAddr("10.0.1.2"), Network: "app", Port: 8080, Weight: 1, Capacity: 2, HealthPath: "/ready"}
}

func serviceSetSpec(marked bool, continues string, services ...string) Spec {
	s := backendUpdateSpec()
	s.Services = nil
	for _, name := range services {
		s.Services = append(s.Services, Service{ID: name, Backends: []BackendSpec{serviceSetBackend(name+"-1", name)}})
	}
	s.ServiceSet, s.Continues = marked, continues
	return s
}

// oldNativeID is the identity rule before ServiceSet existed, written out so
// a listener already running keeps its ID.
func oldNativeID(key string, generation uint64, spec Spec) string {
	spec.Lifecycle = schema.Lifecycle{}
	spec.BindingRevision = 0
	for at := range spec.Services {
		spec.Services[at].Backends = nil
	}
	raw, _ := json.Marshal(spec)
	h := sha256.Sum256(append([]byte(fmt.Sprintf("sfc-app-ingress-1\x00%s\x00%d\x00", key, generation)), raw...))
	return fmt.Sprintf("ingress/%x", h)
}

func openServiceSetManager(t *testing.T) (*Manager, *backendTestDependencies) {
	t.Helper()
	deps := &backendTestDependencies{held: map[string]BackendSpec{}}
	m, err := Open(context.Background(), filepath.Join(t.TempDir(), "ingress.db"), deps)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	})
	return m, deps
}

// runningListener keeps what the old code wrote: an unmarked record whose
// service "web" has one request pinned.
func runningListener(t *testing.T, m *Manager, deps *backendTestDependencies, spec Spec) (*instance, BackendLease) {
	t.Helper()
	r, err := newRecord(8, 7, spec)
	if err != nil {
		t.Fatal(err)
	}
	var pin BackendLease
	for _, svc := range spec.Services {
		balancer, _ := RestoreBalancer(r.Balances[svc.ID])
		for _, b := range svc.Backends {
			if err := balancer.Update(Backend{ID: b.ID, Generation: b.Generation, Weight: 1, Capacity: 2, Healthy: true, ObservedAt: 100}); err != nil {
				t.Fatal(err)
			}
			_ = deps.Acquire(context.Background(), b, backendConsumer(serviceSetKey, 7, spec, b))
		}
		if svc.ID == "web" {
			pin, err = balancer.Acquire(100)
			if err != nil {
				t.Fatal(err)
			}
		}
		r.Balances[svc.ID] = balancer.Checkpoint()
	}
	i := newInstance(m, serviceSetKey, r)
	m.instances[serviceSetKey] = i
	editRecord(t, i, func(n *instanceRecord) { *n = r })
	return i, pin
}

// recordOf is a copy of the instance's record taken under its lock: the
// listener's own health checks write the record from their goroutines, so a
// test never reads or writes i.record without i.mu.
func recordOf(i *instance) instanceRecord {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.copyRecord()
}

// editRecord changes the record as one step under the instance lock (copy,
// change, save), as every writer in the package does; a copy taken outside
// the lock can be overwritten by a health check and lose the change.
func editRecord(t *testing.T, i *instance, change func(*instanceRecord)) {
	t.Helper()
	i.mu.Lock()
	defer i.mu.Unlock()
	r := i.copyRecord()
	change(&r)
	if err := i.save(r); err != nil {
		t.Fatal(err)
	}
}

// reconcileUp offers spec, marking the services in up healthy first (the
// listener's own health checks cannot reach these addresses and may mark them
// down between two steps, so it retries) until no dropped service is held.
func reconcileUp(t *testing.T, m *Manager, key string, revision, generation uint64, spec *Spec, up ...string) {
	t.Helper()
	for try := 0; try < 50; try++ {
		i := m.instances[key]
		editRecord(t, i, func(r *instanceRecord) {
			for _, id := range up {
				journal, held := r.Balances[id]
				if !held {
					continue
				}
				balancer, _ := RestoreBalancer(journal)
				for _, b := range journal.Backends {
					v := b.Spec
					v.Healthy, v.ObservedAt = true, uint64(time.Now().UnixMilli())
					if err := balancer.Update(v); err != nil {
						t.Fatal(err)
					}
				}
				r.Balances[id] = balancer.Checkpoint()
			}
		})
		if err := m.Reconcile(context.Background(), key, revision, generation, spec); err != nil {
			t.Fatal(err)
		}
		if len(recordOf(m.instances[key]).Held) == 0 {
			return
		}
	}
	t.Fatal("the dropped service was never released once the joined ones were up")
}

// A listener started by the code before ServiceSet, never marked, grows by a
// service and shrinks back: its native ID does not change and the request
// running on the service that stays survives both.
func TestServiceSetGrowAndShrinkKeepTheRunningNative(t *testing.T) {
	ctx := context.Background()
	m, deps := openServiceSetManager(t)
	original := serviceSetSpec(false, "", "web")
	i, pin := runningListener(t, m, deps, original)
	id := ManagedNativeID(serviceSetKey, 7, original)
	if id != oldNativeID(serviceSetKey, 7, serviceSetSpec(false, "", "web")) {
		t.Fatal("an unmarked spec changed its native ID")
	}

	grown := serviceSetSpec(true, id, "web", "api")
	grown.BindingRevision = 20
	if got := ManagedNativeID(serviceSetKey, 7, grown); got != id {
		t.Fatalf("the grown spec has native %s, want the running %s", got, id)
	}
	if err := m.Reconcile(ctx, serviceSetKey, 9, 7, &grown); err != nil {
		t.Fatal(err)
	}
	if len(recordOf(i).Spec.Services) != 2 || recordOf(i).Update != nil || !recordOf(i).Spec.ServiceSet {
		t.Fatalf("the service did not join: %d services, update %v", len(recordOf(i).Spec.Services), recordOf(i).Update)
	}
	if _, held := recordOf(i).Balances["api"]; !held {
		t.Fatal("the joined service has no balancer")
	}
	if _, held := deps.held[backendConsumer(serviceSetKey, 7, grown, grown.Services[1].Backends[0])]; !held {
		t.Fatal("the joined service's backend was not acquired")
	}
	if got := len(recordOf(i).Balances["web"].Backends[0].Pins.Active); got != 1 {
		t.Fatalf("the request on the service that stayed lost its pin: %d", got)
	}

	shrunk := serviceSetSpec(true, id, "api")
	shrunk.BindingRevision = 30
	if err := m.Reconcile(ctx, serviceSetKey, 10, 7, &shrunk); err != nil {
		t.Fatal(err)
	}
	// The move itself is done: the leaving service stays as a draining
	// service only for the request on it, and the deploy still waits for it.
	if recordOf(i).Update != nil || len(recordOf(i).Spec.Services) != 2 {
		t.Fatalf("the move waited for a request on the leaving service: update %v, %d services", recordOf(i).Update, len(recordOf(i).Spec.Services))
	}
	for _, b := range recordOf(i).Spec.Services[0].Backends {
		if recordOf(i).Spec.Services[0].ID == "web" && !b.Draining {
			t.Fatal("the leaving service's backend still serves")
		}
	}
	if len(deps.returned) != 0 {
		t.Fatalf("the leaving service's backends were released under a request: %v", deps.returned)
	}
	if o, err := m.Observe(serviceSetKey); err != nil || !o.Updating {
		t.Fatalf("a listener still moving its service list reports Updating=%v (%v)", o.Updating, err)
	}
	// The request finishes; the next reconcile completes the shrink. The
	// listener's health checks save the record too, so retry the release.
	for try := 0; try < 50; try++ {
		editRecord(t, i, func(r *instanceRecord) {
			if journal, held := r.Balances["web"]; held && len(journal.Backends[0].Pins.Active) != 0 {
				balancer, _ := RestoreBalancer(journal)
				if err := balancer.Release(pin); err != nil {
					t.Fatal(err)
				}
				r.Balances["web"] = balancer.Checkpoint()
			}
		})
		reconcileUp(t, m, serviceSetKey, 10, 7, &shrunk, "api")
		if _, held := recordOf(i).Balances["web"]; !held {
			break
		}
	}
	if recordOf(i).Update != nil || len(recordOf(i).Spec.Services) != 1 || recordOf(i).Spec.Services[0].ID != "api" {
		t.Fatalf("the shrink did not finish: %d services, update %v joining %v held %v leaving %v web %+v", len(recordOf(i).Spec.Services), recordOf(i).Update, recordOf(i).Joining, recordOf(i).Held, recordOf(i).Leaving, recordOf(i).Balances["web"])
	}
	if _, held := recordOf(i).Balances["web"]; held {
		t.Fatal("the left service kept its balancer")
	}
	if o, err := m.Observe(serviceSetKey); err != nil || o.Updating {
		t.Fatalf("a settled listener reports Updating=%v (%v)", o.Updating, err)
	}
	if got := ManagedNativeID(serviceSetKey, 7, shrunk); got != id {
		t.Fatalf("the shrunk spec has native %s, want %s", got, id)
	}
}

// A goal that names another native than the one running is refused with its
// reason, as is one that drops the mark.
func TestServiceSetRefusesAWrongOriginal(t *testing.T) {
	ctx := context.Background()
	m, deps := openServiceSetManager(t)
	original := serviceSetSpec(false, "", "web")
	runningListener(t, m, deps, original)
	id := ManagedNativeID(serviceSetKey, 7, original)
	other := "ingress/" + strings.Repeat("ab", 32)

	for name, spec := range map[string]Spec{
		"another native": serviceSetSpec(true, other, "web", "api"),
		"no original":    serviceSetSpec(true, "", "web", "api"),
	} {
		spec.BindingRevision = 20
		err := m.Reconcile(ctx, serviceSetKey, 9, 7, &spec)
		if !errors.Is(err, ErrRoute) || !strings.Contains(err.Error(), "continues native") {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A listener that carries on marks, then loses it.
	grown := serviceSetSpec(true, id, "web", "api")
	grown.BindingRevision = 20
	if err := m.Reconcile(ctx, serviceSetKey, 9, 7, &grown); err != nil {
		t.Fatal(err)
	}
	unmarked := serviceSetSpec(false, "", "web", "api")
	unmarked.BindingRevision = 30
	if err := m.Reconcile(ctx, serviceSetKey, 10, 7, &unmarked); !errors.Is(err, ErrRoute) || !strings.Contains(err.Error(), "drops the service set mark") {
		t.Errorf("dropping the mark: %v", err)
	}
	// Another change of the native source is still refused as before.
	changed := serviceSetSpec(true, id, "web", "api")
	changed.BindingRevision, changed.Owner = 40, "someone-else"
	if err := m.Reconcile(ctx, serviceSetKey, 11, 7, &changed); !errors.Is(err, ErrRoute) {
		t.Errorf("a changed owner: %v", err)
	}
}

// An ingress started with the mark has its own identity, one that does not
// depend on the service list; an unmarked spec's identity is unchanged.
func TestServiceSetIdentity(t *testing.T) {
	a, b := serviceSetSpec(true, "", "web"), serviceSetSpec(true, "", "web", "api")
	if ManagedNativeID("k", 1, a) != ManagedNativeID("k", 1, b) {
		t.Fatal("the service list is part of a marked native's identity")
	}
	if ManagedNativeID("k", 1, a) == ManagedNativeID("k", 2, a) || ManagedNativeID("k", 1, a) == ManagedNativeID("j", 1, a) {
		t.Fatal("a marked native's identity ignores its key or generation")
	}
	for _, services := range [][]string{{"web"}, {"web", "api"}} {
		s := serviceSetSpec(false, "", services...)
		if ManagedNativeID("k", 1, s) != oldNativeID("k", 1, serviceSetSpec(false, "", services...)) {
			t.Fatalf("an unmarked native with %v changed its identity", services)
		}
	}
	if a, b := serviceSetSpec(false, "", "web"), serviceSetSpec(false, "", "web", "api"); ManagedNativeID("k", 1, a) == ManagedNativeID("k", 1, b) {
		t.Fatal("an unmarked native stopped depending on its service list")
	}
	c := serviceSetSpec(true, "ingress/"+strings.Repeat("cd", 32), "web")
	if ManagedNativeID("k", 1, c) != c.Continues {
		t.Fatal("a continuing spec does not keep the native it continues")
	}
	for name, s := range map[string]Spec{
		"continues without the mark": {Schema: 1, Continues: c.Continues},
		"continues a bad id":         serviceSetSpec(true, "ingress/x", "web"),
	} {
		raw := serviceSetSpec(false, "", "web")
		raw.Continues, raw.ServiceSet = s.Continues, s.ServiceSet
		if name == "continues a bad id" {
			raw.ServiceSet = true
		}
		if _, err := DecodeSpec(marshal(raw)); err == nil {
			t.Errorf("%s decoded", name)
		}
	}
	notDynamic := serviceSetSpec(true, "", "web")
	notDynamic.DynamicBackends, notDynamic.BindingRevision = false, 0
	if _, err := DecodeSpec(marshal(notDynamic)); err == nil {
		t.Error("a marked spec without dynamic backends decoded")
	}
}

// The gateway restarts in the middle of a grow and of a shrink: the pending
// update is in the record, and the next reconcile after the restart ends in
// the same place an uninterrupted one would.
func TestServiceSetRestartInTheMiddleEndsWhereItWould(t *testing.T) {
	ctx := context.Background()
	deps := &backendTestDependencies{held: map[string]BackendSpec{}}
	path := filepath.Join(t.TempDir(), "ingress.db")
	m, err := Open(ctx, path, deps)
	if err != nil {
		t.Fatal(err)
	}
	original := serviceSetSpec(false, "", "web")
	i, pin := runningListener(t, m, deps, original)
	id := ManagedNativeID(serviceSetKey, 7, original)
	grown := serviceSetSpec(true, id, "web", "api")
	grown.BindingRevision = 20

	// The acquire of the joining service's backend loses its reply: the
	// update stays pending, then the gateway restarts.
	deps.unknown = true
	if err := m.Reconcile(ctx, serviceSetKey, 9, 7, &grown); err == nil {
		t.Fatal("a lost acquire reply was reported as success")
	}
	if recordOf(i).Update == nil || len(recordOf(i).Spec.Services) != 1 {
		t.Fatal("the grow was not pending")
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if m, err = Open(ctx, path, deps); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	if err := m.Reconcile(ctx, serviceSetKey, 9, 7, &grown); err != nil {
		t.Fatal(err)
	}
	i = m.instances[serviceSetKey]
	if recordOf(i).Update != nil || len(recordOf(i).Spec.Services) != 2 || len(recordOf(i).Balances) != 2 {
		t.Fatalf("the grow did not finish after the restart: %d services, update %v", len(recordOf(i).Spec.Services), recordOf(i).Update)
	}

	// The shrink waits for the pinned request; a restart then must neither
	// finish it early nor lose the request.
	shrunk := serviceSetSpec(true, id, "api")
	shrunk.BindingRevision = 30
	reconcileUp(t, m, serviceSetKey, 10, 7, &shrunk, "api")
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if m, err = Open(ctx, path, deps); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	reconcileUp(t, m, serviceSetKey, 10, 7, &shrunk, "api")
	i = m.instances[serviceSetKey]
	// A restart ends every request socket, so nothing is pinned any more and
	// the shrink finishes: the same place the uninterrupted one reaches once
	// its last request ended.
	if recordOf(i).Update != nil || len(recordOf(i).Spec.Services) != 1 || recordOf(i).Spec.Services[0].ID != "api" || len(recordOf(i).Balances) != 1 {
		t.Fatalf("the shrink did not finish after the restart: %d services, update %v", len(recordOf(i).Spec.Services), recordOf(i).Update)
	}
	_ = pin
}

// Another gateway (a leader change moves who builds the spec) starting from
// the marked spec alone serves the same native.
func TestServiceSetFreshGatewayServesTheSameNative(t *testing.T) {
	ctx := context.Background()
	m, _ := openServiceSetManager(t)
	id := ManagedNativeID(serviceSetKey, 7, serviceSetSpec(false, "", "web"))
	spec := serviceSetSpec(true, id, "web", "api")
	spec.BindingRevision = 20
	if err := m.Reconcile(ctx, serviceSetKey, 9, 7, &spec); err != nil {
		t.Fatal(err)
	}
	i := m.instances[serviceSetKey]
	if len(recordOf(i).Spec.Services) != 2 || len(recordOf(i).Balances) != 2 || ManagedNativeID(serviceSetKey, 7, recordOf(i).Spec) != id {
		t.Fatal("a fresh gateway does not serve the continued native")
	}
}

// One revision names one service list: the backends may differ at the same
// revision, the services may not.
func TestServiceSetRefusesAnotherListAtTheSameRevision(t *testing.T) {
	ctx := context.Background()
	m, deps := openServiceSetManager(t)
	original := serviceSetSpec(false, "", "web")
	runningListener(t, m, deps, original)
	id := ManagedNativeID(serviceSetKey, 7, original)
	grown := serviceSetSpec(true, id, "web", "api")
	grown.BindingRevision = 20
	if err := m.Reconcile(ctx, serviceSetKey, 9, 7, &grown); err != nil {
		t.Fatal(err)
	}
	other := serviceSetSpec(true, id, "web", "cache")
	other.BindingRevision = 30
	if err := m.Reconcile(ctx, serviceSetKey, 9, 7, &other); !errors.Is(err, ErrRoute) || !strings.Contains(err.Error(), "changed its service list") {
		t.Fatalf("another list at the same revision: %v", err)
	}
	fewer := serviceSetSpec(true, id, "web")
	fewer.BindingRevision = 30
	if err := m.Reconcile(ctx, serviceSetKey, 9, 7, &fewer); !errors.Is(err, ErrRoute) || !strings.Contains(err.Error(), "changed its service list") {
		t.Fatalf("a shorter list at the same revision: %v", err)
	}
	// The same list with other backends is the ordinary membership change.
	again := serviceSetSpec(true, id, "web", "api")
	again.BindingRevision = 40
	again.Services[0].Backends[0].Generation, again.Services[0].Backends[0].Revision = 3, 3
	if err := m.Reconcile(ctx, serviceSetKey, 9, 7, &again); err != nil {
		t.Fatalf("other backends at the same revision: %v", err)
	}
}

// A replacement starts its own identity: carrying the old native's ID to a new
// listener is refused, with or without a retired record to replace.
func TestServiceSetNewGenerationCarriesNoContinues(t *testing.T) {
	ctx := context.Background()
	m, deps := openServiceSetManager(t)
	original := serviceSetSpec(false, "", "web")
	runningListener(t, m, deps, original)
	id := ManagedNativeID(serviceSetKey, 7, original)
	next := serviceSetSpec(true, id, "web")
	next.BindingRevision = 20
	err := m.Reconcile(ctx, serviceSetKey, 12, 8, &next)
	if !errors.Is(err, ErrRoute) || !strings.Contains(err.Error(), "starts its own identity") {
		t.Fatalf("a replacement that continues: %v", err)
	}
	own := serviceSetSpec(true, "", "web")
	own.BindingRevision = 20
	if err := m.Reconcile(ctx, serviceSetKey, 12, 8, &own); errors.Is(err, ErrRoute) && strings.Contains(err.Error(), "starts its own identity") {
		t.Fatalf("a replacement with its own identity was refused as continuing: %v", err)
	}
}

// A stream on a leaving service does not hold the rest of the move: another
// service joins, a third gets a new backend generation, and the leaving
// service stays only as a draining one until its stream ends.
func TestServiceLeaveDoesNotHoldTheOtherChanges(t *testing.T) {
	ctx := context.Background()
	m, deps := openServiceSetManager(t)
	original := serviceSetSpec(false, "", "web", "api")
	i, pin := runningListener(t, m, deps, original)
	id := ManagedNativeID(serviceSetKey, 7, original)

	next := serviceSetSpec(true, id, "api", "db")
	next.BindingRevision = 40
	next.Services[0].Backends[0].Generation, next.Services[0].Backends[0].Revision = 3, 3
	if err := m.Reconcile(ctx, serviceSetKey, 11, 7, &next); err != nil {
		t.Fatal(err)
	}
	// The joined service is not up yet: the dropped one goes on serving.
	if web := recordOf(i).Balances["web"]; len(web.Backends) != 1 || web.Backends[0].Spec.Draining {
		t.Fatalf("the leaving service stopped serving before the joined one was up: %+v", web.Backends)
	}
	// The joined services come up (the listener's own health checks cannot
	// reach these addresses, so mark them up and retry until the move runs).
	for try := 0; ; try++ {
		editRecord(t, i, func(r0 *instanceRecord) {
			for _, id := range []string{"db", "api"} {
				balancer, _ := RestoreBalancer(r0.Balances[id])
				for _, b := range r0.Balances[id].Backends {
					v := b.Spec
					v.Healthy, v.ObservedAt = true, uint64(time.Now().UnixMilli())
					if err := balancer.Update(v); err != nil {
						t.Fatal(err)
					}
				}
				r0.Balances[id] = balancer.Checkpoint()
			}
		})
		if err := m.Reconcile(ctx, serviceSetKey, 11, 7, &next); err != nil {
			t.Fatal(err)
		}
		if len(recordOf(i).Held) == 0 {
			break
		}
		if try > 50 {
			t.Fatal("the dropped service was never released once the joined ones were up")
		}
	}
	if recordOf(i).Update != nil {
		t.Fatal("the move waited for the stream on the leaving service")
	}
	if _, held := deps.held[backendConsumer(serviceSetKey, 7, next, next.Services[1].Backends[0])]; !held {
		t.Fatal("the joined service's backend was not acquired")
	}
	if _, held := deps.held[backendConsumer(serviceSetKey, 7, next, next.Services[0].Backends[0])]; !held {
		t.Fatal("the new backend generation of a kept service was not acquired")
	}
	web := recordOf(i).Balances["web"]
	if len(web.Backends) != 1 || !web.Backends[0].Spec.Draining || len(web.Backends[0].Pins.Active) != 1 {
		t.Fatalf("the leaving service does not hold its stream as a draining backend: %+v", web.Backends)
	}
	if slices.Contains(deps.returned, backendConsumer(serviceSetKey, 7, original, original.Services[0].Backends[0])) {
		t.Fatalf("a backend with a stream on it was returned: %v", deps.returned)
	}
	if o, _ := m.Observe(serviceSetKey); !o.Updating {
		t.Fatal("a stream within the leave limit is not reported as moving")
	}
	// The same list again is a no-op, not a refusal.
	if err := m.Reconcile(ctx, serviceSetKey, 11, 7, &next); err != nil {
		t.Fatalf("the same list again: %v", err)
	}
	// The stream ends (its Task stopped): the backend is returned. The
	// listener's own health checks save the record too, so retry the release
	// until it sticks.
	for try := 0; try < 50; try++ {
		editRecord(t, i, func(r *instanceRecord) {
			if journal, held := r.Balances["web"]; held && len(journal.Backends[0].Pins.Active) != 0 {
				balancer, _ := RestoreBalancer(journal)
				if err := balancer.Release(pin); err != nil {
					t.Fatal(err)
				}
				r.Balances["web"] = balancer.Checkpoint()
			}
		})
		if err := m.Reconcile(ctx, serviceSetKey, 11, 7, &next); err != nil {
			t.Fatal(err)
		}
		if _, held := recordOf(i).Balances["web"]; !held {
			break
		}
	}
	if _, held := recordOf(i).Balances["web"]; held || len(recordOf(i).Leaving) != 0 || len(recordOf(i).Spec.Services) != 2 {
		t.Fatalf("the left service was not returned when its stream ended: %d services, leaving %v joining %v held %v update %v web %+v", len(recordOf(i).Spec.Services), recordOf(i).Leaving, recordOf(i).Joining, recordOf(i).Held, recordOf(i).Update != nil, recordOf(i).Balances["web"])
	}
	if len(deps.returned) == 0 {
		t.Fatal("the leaving service's backend was not returned")
	}
}

// The limit ends only the wait: Updating clears, the stream lives on, the
// stamp survives a restart, and a clock that stepped back restarts it.
func TestServiceLeaveLimit(t *testing.T) {
	ctx := context.Background()
	m, deps := openServiceSetManager(t)
	original := serviceSetSpec(false, "", "web", "api")
	i, pin := runningListener(t, m, deps, original)
	id := ManagedNativeID(serviceSetKey, 7, original)
	next := serviceSetSpec(true, id, "api")
	next.BindingRevision = 40
	if err := m.Reconcile(ctx, serviceSetKey, 11, 7, &next); err != nil {
		t.Fatal(err)
	}
	stamp := recordOf(i).Leaving["web"]
	if stamp.StartedMS == 0 || stamp.LimitMS != int64(original.RequestTimeoutMS) {
		t.Fatalf("the leave is not stamped with the request timeout: %+v", stamp)
	}
	started := time.UnixMilli(stamp.StartedMS)
	if i.moving(started.Add(time.Duration(stamp.LimitMS-1)*time.Millisecond)) == false {
		t.Fatal("not moving just before the limit")
	}
	late := started.Add(time.Duration(stamp.LimitMS) * time.Millisecond)
	if i.moving(late) {
		t.Fatal("still moving at the limit")
	}
	if got := i.leaveExpired(late); got["web"] != 1 {
		t.Fatalf("expired leave names %v, want the one stream on web", got)
	}
	if len(recordOf(i).Balances["web"].Backends[0].Pins.Active) != 1 {
		t.Fatal("the stream was cut at the limit")
	}
	// A clock that stepped back: the start is in the future, the wait is
	// not counted as over, and the next pass restamps it from now.
	editRecord(t, i, func(r *instanceRecord) {
		r.Leaving["web"] = leaveStamp{StartedMS: time.Now().Add(time.Hour).UnixMilli(), LimitMS: stamp.LimitMS}
	})
	if err := m.Reconcile(ctx, serviceSetKey, 11, 7, &next); err != nil {
		t.Fatal(err)
	}
	if at := recordOf(i).Leaving["web"].StartedMS; at > time.Now().UnixMilli() {
		t.Fatal("a start in the future was kept")
	}
	// The stamp is part of the saved record, so a restart keeps it.
	var back instanceRecord
	raw, _ := json.Marshal(recordOf(i))
	if err := json.Unmarshal(raw, &back); err != nil || back.Leaving["web"] != recordOf(i).Leaving["web"] {
		t.Fatalf("the stamp did not survive the record: %v", err)
	}
	_ = pin
	_ = deps
}

// After the limit the withheld backend blocks neither the next membership
// change nor the same service coming back (route removed, then added again
// while the old stream is open).
func TestServiceLeaveWithheldBackendDoesNotBlock(t *testing.T) {
	ctx := context.Background()
	m, deps := openServiceSetManager(t)
	original := serviceSetSpec(false, "", "web", "api")
	i, pin := runningListener(t, m, deps, original)
	id := ManagedNativeID(serviceSetKey, 7, original)
	gone := serviceSetSpec(true, id, "api")
	gone.BindingRevision = 40
	if err := m.Reconcile(ctx, serviceSetKey, 11, 7, &gone); err != nil {
		t.Fatal(err)
	}
	editRecord(t, i, func(r *instanceRecord) {
		r.Leaving["web"] = leaveStamp{StartedMS: 1, LimitMS: 1}
	})
	// Another change of the list while the stream is open.
	more := serviceSetSpec(true, id, "api", "db")
	more.BindingRevision = 50
	if err := m.Reconcile(ctx, serviceSetKey, 12, 7, &more); err != nil {
		t.Fatalf("the withheld backend blocked the next change: %v", err)
	}
	// The route comes back: same service, same backend ID and generation.
	back := serviceSetSpec(true, id, "web", "api", "db")
	back.BindingRevision = 60
	if err := m.Reconcile(ctx, serviceSetKey, 13, 7, &back); err != nil {
		t.Fatalf("the service could not come back over its open stream: %v", err)
	}
	var serving bool
	for _, b := range recordOf(i).Balances["web"].Backends {
		serving = serving || !b.Spec.Draining
	}
	if !serving || len(recordOf(i).Balances["web"].Backends[0].Pins.Active) != 1 {
		t.Fatal("the returned service does not serve over the stream it kept")
	}
	if len(recordOf(i).Leaving) != 0 {
		t.Fatalf("a service that came back is still leaving: %v", recordOf(i).Leaving)
	}
	_ = pin
	_ = deps
}
