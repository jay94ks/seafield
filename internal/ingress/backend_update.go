// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/logsub"
)

// The listener stays owned by its original committed source. This journal
// records a derived backend view before network Acquire/Return and preserves
// the old Balancer until its exact requests settle. It is not a new rollout.
type backendUpdate struct {
	Target             Spec
	Released, Acquired []string `json:",omitempty"`
}

func backendToken(b BackendSpec) string {
	raw, _ := json.Marshal(backendSource(b))
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func backendSource(b BackendSpec) BackendSpec {
	b.Revision, b.Draining, b.Suspended = 0, false, false
	b.Node, b.Version = "", ""
	// Action names the Raft order that minted the generation, not the
	// endpoint: a backend that only gains it is the same backend.
	b.Labels, b.Action = nil, nil
	return b
}

func sameBackend(a, b BackendSpec) bool {
	return marshal(backendSource(a)) == marshal(backendSource(b))
}

// backendByID finds one exact generation of a backend ID: a same-node surge
// lists an older draining generation beside its successor under one ID.
func backendByID(s Spec, id string, generation uint64) (BackendSpec, bool) {
	for _, service := range s.Services {
		for _, b := range service.Backends {
			if b.ID == id && b.Generation == generation {
				return b, true
			}
		}
	}
	return BackendSpec{}, false
}

func backendDraining(r instanceRecord, b BackendSpec) bool {
	if r.Spec.Lifecycle.Drain || b.Draining {
		return true
	}
	if r.Update != nil {
		wanted, exists := backendByID(r.Update.Target, b.ID, b.Generation)
		return !exists || !sameBackend(b, wanted) || wanted.Draining && !successorEntering(r, b)
	}
	return false
}

// successorEntering says whether the pending update adds the newer generation
// that takes over from b. Until that one is in the balancer, b keeps serving.
func successorEntering(r instanceRecord, b BackendSpec) bool {
	if r.Update == nil {
		return false
	}
	for _, service := range r.Update.Target.Services {
		for _, next := range service.Backends {
			if next.ID == b.ID && next.Task == b.Task && next.Generation > b.Generation && !next.Draining && !next.Suspended {
				_, held := backendByID(r.Spec, next.ID, next.Generation)
				return !held
			}
		}
	}
	return false
}

// taskBound says whether the instance under key follows Raft task
// generations (an app's ingress step): a generation there is the task's, so
// it can come back, unlike a pool that takes a new generation each time.
func taskBound(key string) bool { return strings.HasPrefix(key, "ingress/app/") }

// returnedBackend says whether b, a backend the pending update lets go only
// because its target does not list it, may serve again: the instance follows
// Raft task generations and nothing ordered that generation to drain. A
// generation its owner or a newer one drains stays drained: the stop of its
// Task may already rest on that.
func returnedBackend(key string, r instanceRecord, b BackendSpec) bool {
	if !taskBound(key) || b.Task == "" || b.Draining || r.Update == nil || r.Spec.Lifecycle.Drain || r.Update.Target.Lifecycle.Drain {
		return false
	}
	_, listed := backendByID(r.Update.Target, b.ID, b.Generation)
	return !listed
}

func membershipValue(s Spec) string { s.BindingRevision = 0; return marshal(s) }

func validateBackendUpdate(key string, r instanceRecord) error {
	u := r.Update
	if u == nil {
		return nil
	}
	switch {
	case !r.Spec.DynamicBackends:
		return refuse("%s: pending backend update on a kept spec without dynamic backends", key)
	case r.Gone:
		return refuse("%s: pending backend update on a retired instance", key)
	case !u.Target.DynamicBackends:
		return refuse("%s: pending backend update target is not dynamic", key)
	case !r.Spec.Lifecycle.Drain && u.Target.BindingRevision < r.Spec.BindingRevision:
		return refuse("%s: pending backend update binding revision %d is below the kept %d", key, u.Target.BindingRevision, r.Spec.BindingRevision)
	case !sameNative(u.Target, r.Spec):
		return refuse("%s: pending backend update changes more than the backends (the source part of the spec differs from the kept one)", key)
	}
	if _, err := decodeFor(key, marshal(u.Target)); err != nil {
		return err
	}
	for _, pair := range []struct {
		tokens []string
		spec   Spec
	}{{u.Released, r.Spec}, {u.Acquired, u.Target}} {
		seen := map[string]bool{}
		for _, token := range pair.tokens {
			found := false
			for _, service := range pair.spec.Services {
				for _, b := range service.Backends {
					found = found || backendToken(b) == token
				}
			}
			if !found || seen[token] {
				return refuse("%s: pending backend update names backend token %s that is %s", key, token, map[bool]string{true: "listed twice", false: "not in the spec it belongs to"}[found])
			}
			seen[token] = true
		}
	}
	return nil
}

func backendConsumer(key string, generation uint64, s Spec, b BackendSpec) string {
	if !s.DynamicBackends {
		return consumer(key, generation, b.ID)
	}
	// An old Task generation's network return cannot release its replacement.
	return consumer(key, generation, b.ID+"/"+strconv.FormatUint(b.Generation, 10))
}

// withLeaving adds to desired, as draining, every backend of the kept spec that
// desired drops while a request is still pinned to it, so the rest of the
// move goes on without waiting for it. It reports the services that hold one.
func withLeaving(desired Spec, r instanceRecord) (Spec, []string) {
	var leaving []string
	if !desired.ServiceSet {
		return desired, nil
	}
	services := slices.Clone(desired.Services)
	for _, service := range r.Spec.Services {
		if slices.ContainsFunc(desired.Services, func(s Service) bool { return s.ID == service.ID }) {
			// A backend leaving a service that stays still waits for its
			// requests before the move goes on, as before.
			continue
		}
		for _, old := range service.Backends {
			if wanted, exists := backendByID(desired, old.ID, old.Generation); exists && sameBackend(old, wanted) {
				continue
			}
			pinned := false
			for _, record := range r.Balances[service.ID].Backends {
				pinned = pinned || record.Spec.ID == old.ID && record.Spec.Generation == old.Generation && len(record.Pins.Active) != 0
			}
			if !pinned {
				continue
			}
			old.Draining = true
			at := slices.IndexFunc(services, func(s Service) bool { return s.ID == service.ID })
			if at < 0 {
				kept := service
				kept.Backends = nil
				services = append(services, kept)
				at = len(services) - 1
			} else {
				services[at].Backends = slices.Clone(services[at].Backends)
			}
			services[at].Backends = append(services[at].Backends, old)
			if !slices.Contains(leaving, service.ID) {
				leaving = append(leaving, service.ID)
			}
		}
	}
	if len(leaving) != 0 {
		desired.Services = services
	}
	return desired, leaving
}

func (m *Manager) reconcileBackends(ctx context.Context, i *instance, revision, generation uint64, desired Spec) error {
	i.mu.Lock()
	given := desired
	// A service the list dropped keeps its pinned backends as draining ones;
	// the rest of the move does not wait for them.
	heldBefore := i.record.Held
	desired, leaving, err := i.effective(desired)
	if err != nil {
		i.mu.Unlock()
		return err
	}
	if len(leaving) != 0 {
		now := time.Now().UnixMilli()
		stamped := false
		for _, id := range leaving {
			// A clock that stepped back restarts the wait from now, so a step
			// cannot lengthen it by more than the limit.
			stamped = stamped || i.record.Leaving[id].StartedMS == 0 || i.record.Leaving[id].StartedMS > now
		}
		if stamped {
			r := i.copyRecord()
			if r.Leaving == nil {
				r.Leaving = map[string]leaveStamp{}
			}
			limit := m.leaveLimit(i, desired)
			for _, id := range leaving {
				if at := r.Leaving[id]; at.StartedMS == 0 || at.StartedMS > now {
					r.Leaving[id] = leaveStamp{StartedMS: now, LimitMS: limit}
				}
			}
			if err := i.save(r); err != nil {
				i.mu.Unlock()
				return err
			}
		}
	}
	// A completed request may have retained its exact return after a local DB
	// write failed. Settle it before checking whether a drained backend is busy;
	// otherwise a pending membership update would bypass Reconcile's retry.
	if err := i.retryReturns(); err != nil {
		i.mu.Unlock()
		return err
	}
	released := false
	for name, journal := range i.record.Balances {
		if _, leaving := i.record.Leaving[name]; leaving {
			// A service the list dropped and then names again serves over its
			// open streams: it left only for their sake, it was never drained.
			continue
		}
		for _, current := range journal.Backends {
			old, known := backendByID(i.record.Spec, current.Spec.ID, current.Spec.Generation)
			wanted, exists := backendByID(desired, current.Spec.ID, current.Spec.Generation)
			if known && exists && current.Spec.Draining && sameBackend(old, wanted) && !wanted.Draining {
				if returnedBackend(i.key, i.record, old) {
					released = released || slices.Contains(i.record.Update.Released, backendToken(old))
					continue
				}
				i.mu.Unlock()
				// A drained generation cannot become a serving generation again.
				return fmt.Errorf("%w: %s backend %s generation %d drained and cannot serve again", ErrRoute, i.key, wanted.ID, wanted.Generation)
			}
		}
	}
	if released {
		// The source of a returned backend is given back already: the pending
		// update ends first, then the backend joins again.
		pending, kept := i.record.Update.Target, i.record.Revision
		i.mu.Unlock()
		if err := m.reconcileBackends(ctx, i, kept, generation, pending); err != nil {
			return err
		}
		i.mu.Lock()
		ended := i.record.Update == nil
		i.mu.Unlock()
		if !ended {
			return nil
		}
		return m.reconcileBackends(ctx, i, revision, generation, given)
	}
	if desired.BindingRevision < i.record.Spec.BindingRevision || desired.BindingRevision == i.record.Spec.BindingRevision && membershipValue(desired) != membershipValue(i.record.Spec) && membershipValue(desired) != membershipValue(withoutLeaving(i.record)) && len(heldBefore) == 0 {
		i.mu.Unlock()
		return fmt.Errorf("%w: %s binding revision %d changed backends without moving past the kept %d", ErrRoute, i.key, desired.BindingRevision, i.record.Spec.BindingRevision)
	}
	if i.record.Update == nil && membershipValue(desired) == membershipValue(i.record.Spec) {
		// The revision moves with the spec as kept, which may hold services
		// the given one no longer lists: saved here so the caller does not
		// replace the kept spec with the given one.
		var err error
		if revision != i.record.Revision {
			r := i.copyRecord()
			r.Revision, r.Spec = revision, desired
			err = i.save(r)
		}
		i.mu.Unlock()
		return err
	}
	r := i.copyRecord()
	comeBack := map[string]bool{}
	for _, service := range r.Spec.Services {
		for _, b := range service.Backends {
			if wanted, exists := backendByID(desired, b.ID, b.Generation); exists && sameBackend(b, wanted) && !wanted.Draining && returnedBackend(i.key, r, b) {
				comeBack[backendToken(b)] = true
			}
		}
	}
	if r.Update == nil {
		r.Update = &backendUpdate{Target: desired}
	} else if membershipValue(r.Update.Target) != membershipValue(desired) {
		if desired.BindingRevision <= r.Update.Target.BindingRevision {
			i.mu.Unlock()
			return fmt.Errorf("%w: %s binding revision %d changed backends without moving past the pending %d", ErrRoute, i.key, desired.BindingRevision, r.Update.Target.BindingRevision)
		}
		// Return any superseded added source, including a lost Acquire reply,
		// before rebasing this derived view. The original pin ID is immutable;
		// no new request or observation of absence stands in for Return.
		i.mu.Unlock()
		for _, service := range r.Update.Target.Services {
			for _, added := range service.Backends {
				old, held := backendByID(r.Spec, added.ID, added.Generation)
				if held && sameBackend(old, added) {
					continue
				}
				wanted, retained := backendByID(desired, added.ID, added.Generation)
				if retained && sameBackend(wanted, added) {
					continue
				}
				if err := m.releaseBackend(ctx, added, backendConsumer(i.key, generation, r.Update.Target, added)); err != nil {
					return err
				}
			}
		}
		i.mu.Lock()
		r = i.copyRecord()
		acquired := r.Update.Acquired[:0]
		for _, token := range r.Update.Acquired {
			for _, service := range desired.Services {
				for _, b := range service.Backends {
					if backendToken(b) == token {
						acquired = append(acquired, token)
					}
				}
			}
		}
		r.Update.Acquired, r.Update.Target = acquired, desired
	}
	for name, journal := range r.Balances {
		balancer, err := RestoreBalancer(journal)
		if err != nil {
			i.mu.Unlock()
			return err
		}
		for _, record := range journal.Backends {
			b, _ := backendByID(r.Spec, record.Spec.ID, record.Spec.Generation)
			v := record.Spec
			v.Draining = v.Draining || backendDraining(r, b)
			if comeBack[backendToken(b)] && record.Spec.Draining && balancer.Resume(record.Spec.ID, record.Spec.Generation) {
				v.Draining = false
				logsub.Infof(logsub.Ingress, "%s: backend %s generation %d is listed again before its requests ended; it serves again", i.key, b.ID, b.Generation)
			}
			if _, leaving := r.Leaving[name]; leaving && v.Draining && record.Spec.Draining {
				if wanted, exists := backendByID(r.Update.Target, b.ID, b.Generation); exists && sameBackend(b, wanted) && !wanted.Draining && balancer.Resume(record.Spec.ID, record.Spec.Generation) {
					v.Draining = false
				}
			}
			if wanted, exists := backendByID(r.Update.Target, b.ID, b.Generation); exists && wanted.Suspended {
				if v.Healthy {
					logsub.Infof(logsub.Ingress, "ingress: %s/%s backend %s %s:%d held down: its owner is lost (suspended)", r.Update.Target.Tenant, r.Update.Target.App, b.ID, b.where(), b.Port)
				}
				v.Healthy = false
			}
			if err := balancer.Update(v); err != nil {
				i.mu.Unlock()
				return err
			}
		}
		r.Balances[name] = balancer.Checkpoint()
	}
	if err := i.save(r); err != nil {
		i.mu.Unlock()
		return err
	}
	// Only a backend leaving the view waits for its requests here; one that
	// stays listed as draining (an older surge generation) settles later
	// while its successor already serves.
	for _, journal := range r.Balances {
		for _, record := range journal.Backends {
			old, _ := backendByID(r.Spec, record.Spec.ID, record.Spec.Generation)
			wanted, retained := backendByID(r.Update.Target, old.ID, old.Generation)
			if record.Spec.Draining && len(record.Pins.Active) != 0 && !(retained && sameBackend(old, wanted)) {
				i.mu.Unlock()
				return nil
			}
		}
	}
	i.mu.Unlock()
	for _, service := range r.Spec.Services {
		for _, old := range service.Backends {
			wanted, exists := backendByID(r.Update.Target, old.ID, old.Generation)
			if exists && sameBackend(old, wanted) {
				continue
			}
			token := backendToken(old)
			if slices.Contains(r.Update.Released, token) {
				continue
			}
			if err := m.releaseBackend(ctx, old, backendConsumer(i.key, generation, r.Spec, old)); err != nil {
				return err
			}
			i.mu.Lock()
			r = i.copyRecord()
			r.Update.Released = append(r.Update.Released, token)
			err := i.save(r)
			i.mu.Unlock()
			if err != nil {
				return err
			}
		}
	}
	for _, service := range r.Update.Target.Services {
		for _, wanted := range service.Backends {
			old, exists := backendByID(r.Spec, wanted.ID, wanted.Generation)
			if exists && sameBackend(old, wanted) {
				continue
			}
			token := backendToken(wanted)
			if slices.Contains(r.Update.Acquired, token) {
				continue
			}
			if err := m.acquireBackend(ctx, wanted, backendConsumer(i.key, generation, r.Update.Target, wanted)); err != nil {
				return err
			}
			i.mu.Lock()
			r = i.copyRecord()
			r.Update.Acquired = append(r.Update.Acquired, token)
			err := i.save(r)
			i.mu.Unlock()
			if err != nil {
				return err
			}
		}
	}
	var returned []string
	defer func() {
		// The owner's return is one event: the hub's earlier healthy verdict
		// predates it, so the target is checked again and that verdict is
		// applied (a suspended backend got no request, so nothing else would
		// ever mark its hub row down).
		for _, target := range returned {
			i.manager.health.stale(target)
		}
	}()
	i.mu.Lock()
	defer i.mu.Unlock()
	r = i.copyRecord()
	for name, journal := range r.Balances {
		balancer, err := RestoreBalancer(journal)
		if err != nil {
			return err
		}
		for _, record := range journal.Backends {
			old, _ := backendByID(r.Spec, record.Spec.ID, record.Spec.Generation)
			wanted, exists := backendByID(r.Update.Target, old.ID, old.Generation)
			// A backend that came back, or one listed again under a changed
			// source, starts from a new check: the hub's earlier verdict was
			// applied to what the balancer held before.
			if exists && (old.Suspended && !wanted.Suspended || !sameBackend(old, wanted)) {
				returned = append(returned, healthTargetKey(wanted))
			}
			if !exists || !sameBackend(old, wanted) {
				if err := balancer.Remove(old.ID, old.Generation); err != nil {
					return err
				}
			}
		}
		for _, service := range r.Update.Target.Services {
			if service.ID != name {
				continue
			}
			// The older generation of an ID gives it up before its successor
			// takes it.
			ordered := slices.Clone(service.Backends)
			slices.SortStableFunc(ordered, func(a, b BackendSpec) int { return cmp.Compare(a.Generation, b.Generation) })
			for _, wanted := range ordered {
				v := Backend{ID: wanted.ID, Generation: wanted.Generation, Weight: wanted.Weight, Capacity: wanted.Capacity, Draining: wanted.Draining, TaskBound: taskBound(i.key) && wanted.Task != ""}
				if older, held := balancer.older(wanted.ID, wanted.Generation); held && older.spec.Healthy && !wanted.Draining && !wanted.Suspended {
					// The view lists a successor beside its original only once
					// its owner found it healthy: it serves from the switch on,
					// and this gateway's own check follows.
					v.Healthy, v.ObservedAt = true, older.spec.ObservedAt
				}
				if prior, held := balancer.entry(wanted.ID, wanted.Generation); held {
					v = prior.spec
					v.Draining = wanted.Draining
					if wanted.Suspended {
						v.Healthy = false
					}
				}
				if err := balancer.Update(v); err != nil {
					return err
				}
			}
		}
		r.Balances[name] = balancer.Checkpoint()
	}
	// A service that joined gets its balancer from the acquired backends; one
	// that left is gone once its backends are (the wait above held until no
	// request was pinned to them).
	for _, service := range r.Update.Target.Services {
		if _, held := r.Balances[service.ID]; held {
			continue
		}
		balancer, err := NewBalancer(uint64(r.Update.Target.HealthIntervalMS*3 + r.Update.Target.DialTimeoutMS + r.Update.Target.ResponseHeaderTimeoutMS))
		if err != nil {
			return err
		}
		ordered := slices.Clone(service.Backends)
		slices.SortStableFunc(ordered, func(a, b BackendSpec) int { return cmp.Compare(a.Generation, b.Generation) })
		for _, wanted := range ordered {
			if err := balancer.Update(Backend{ID: wanted.ID, Generation: wanted.Generation, Weight: wanted.Weight, Capacity: wanted.Capacity, Draining: wanted.Draining}); err != nil {
				return err
			}
		}
		r.Balances[service.ID] = balancer.Checkpoint()
	}
	for name := range r.Balances {
		if !slices.ContainsFunc(r.Update.Target.Services, func(s Service) bool { return s.ID == name }) {
			delete(r.Balances, name)
		}
	}
	r.Spec, r.Revision, r.Update = r.Update.Target, revision, nil
	for id := range r.Leaving {
		if !slices.ContainsFunc(r.Spec.Services, func(s Service) bool {
			return s.ID == id && len(s.Backends) != 0 && !slices.ContainsFunc(s.Backends, func(b BackendSpec) bool { return !b.Draining })
		}) {
			delete(r.Leaving, id)
		}
	}
	if len(r.Leaving) == 0 {
		r.Leaving = nil
	}
	return i.save(r)
}

// SpecDigest binds serving semantics. The read ordinal orders native updates
// but unrelated consensus progress does not change this permission digest.
func SpecDigest(s Spec) [32]byte {
	s.BindingRevision = 0
	s.Lifecycle.Proof = nil
	s.Lifecycle.Drain = false
	s.Lifecycle.Nonce = [16]byte{}
	raw, _ := json.Marshal(s)
	return sha256.Sum256(raw)
}

func (m *Manager) NeedsBackendUpdate(key string, target Spec) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.instances[key]
	if m.closed || i == nil {
		return true
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.record.Update != nil || membershipValue(i.record.Spec) != membershipValue(target)
}

func (m *Manager) returnPendingBackends(ctx context.Context, i *instance) error {
	i.mu.Lock()
	r := i.copyRecord()
	i.mu.Unlock()
	if r.Update == nil {
		return nil
	}
	for _, service := range r.Update.Target.Services {
		for _, backend := range service.Backends {
			if err := m.releaseBackend(ctx, backend, backendConsumer(i.key, r.Generation, r.Update.Target, backend)); err != nil {
				return err
			}
		}
	}
	return nil
}
