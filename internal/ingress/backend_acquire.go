// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"errors"
	"time"
)

// Each backend is acquired on its own (root-fix problem 2, path by path).
// Before, Reconcile acquired every backend and started the instance only
// when all succeeded, so after an sfcd restart one backend whose server
// path was not open yet kept the whole app down (503) though its other
// backends were reachable. Now the instance starts with what it could
// acquire. A backend that this instance never acquired is held unhealthy
// until it is; a backend acquired once keeps serving through a later
// failed recheck (its borrow is still held), as before.

// ErrBackendsPending marks a Reconcile whose instance runs but some of
// whose backends are not acquired yet: the caller goes on (binding,
// observation) and retries later.
var ErrBackendsPending = errors.New("ingress backends not acquired yet")

// acquireBackends acquires every backend of s and reports the failures
// joined; it never stops at the first.
func (m *Manager) acquireBackends(ctx context.Context, i *instance, generation uint64, s Spec) error {
	var failed error
	for _, svc := range s.Services {
		for _, b := range svc.Backends {
			err := m.acquireBackend(ctx, b, backendConsumer(i.key, generation, s, b))
			i.noteAcquire(svc, b, err == nil)
			if err != nil {
				failed = errors.Join(failed, err)
			}
		}
	}
	return failed
}

// noteAcquire records one backend's acquisition.
func (i *instance) noteAcquire(svc Service, b BackendSpec, ok bool) {
	key := backendKey(svc.ID, b)
	i.mu.Lock()
	if i.acquired == nil {
		i.acquired, i.unacquired = map[string]bool{}, map[string]bool{}
	}
	if !ok {
		if i.acquired[key] {
			i.mu.Unlock()
			return
		}
		first := !i.unacquired[key]
		i.unacquired[key] = true
		i.mu.Unlock()
		if first {
			i.recordHealth(svc, b, healthResult{})
		}
		return
	}
	i.acquired[key] = true
	was := i.unacquired[key]
	delete(i.unacquired, key)
	i.mu.Unlock()
	if was {
		// Its checks ran while it was held: take the newest verdict now.
		if r, known := i.manager.health.latest(healthTargetKey(b)); known {
			i.recordHealth(svc, b, r)
		} else {
			i.manager.health.checkNow(healthTargetKey(b), time.Now(), false)
		}
	}
}

// heldUnacquired reports whether the backend waits for its acquisition.
// i.mu is held.
func (i *instance) heldUnacquiredLocked(service string, b BackendSpec) bool {
	return i.unacquired[backendKey(service, b)]
}
