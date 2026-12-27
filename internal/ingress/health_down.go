// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"maps"
	"slices"
	"sort"
	"time"
)

// BackendDown is one backend this node holds down (health_hub.go): it
// takes no request until its recheck finds it healthy.
type BackendDown struct {
	// Key is the ingress instance; Tenant and App its Spec's.
	Key, Tenant, App string
	Service, Backend string
	Generation       uint64
	// At (unix ms) is when it was last found down. RecheckAt is its
	// scheduled recheck, 0 while it waits for a request; LateAt is the
	// check it falls back to with no request (0 when RecheckAt is set).
	At, RecheckAt, LateAt int64 `json:",omitempty"`
}

// DownBackends lists the backends this node holds down now, by key,
// service and backend.
func (m *Manager) DownBackends() []BackendDown {
	type pending struct {
		row    BackendDown
		target string
	}
	var rows []pending
	m.mu.Lock()
	for key, i := range m.instances {
		i.mu.Lock()
		r := i.record
		for _, svc := range r.Spec.Services {
			j, ok := r.Balances[svc.ID]
			if !ok {
				continue
			}
			for _, b := range j.Backends {
				declared, exists := backendByID(r.Spec, b.Spec.ID, b.Spec.Generation)
				if !exists || declared.Suspended || b.Spec.Healthy || b.Spec.Draining || r.Gone {
					continue
				}
				rows = append(rows, pending{BackendDown{Key: key, Tenant: r.Spec.Tenant, App: r.Spec.App, Service: svc.ID, Backend: b.Spec.ID, Generation: b.Spec.Generation}, healthTargetKey(declared)})
			}
		}
		i.mu.Unlock()
	}
	m.mu.Unlock()
	out := make([]BackendDown, 0, len(rows))
	for _, p := range rows {
		at, recheck, late := m.health.state(p.target)
		p.row.At, p.row.RecheckAt, p.row.LateAt = unixMS(at), unixMS(recheck), unixMS(late)
		out = append(out, p.row)
	}
	sort.Slice(out, func(a, b int) bool {
		if out[a].Key != out[b].Key {
			return out[a].Key < out[b].Key
		}
		if out[a].Service != out[b].Service {
			return out[a].Service < out[b].Service
		}
		return out[a].Backend < out[b].Backend
	})
	return out
}

// CheckDownNow has every backend held down in the instances allowed
// admits checked at once, its schedule cancelled; it returns how many
// targets were rescheduled.
func (m *Manager) CheckDownNow(allowed func(tenant string) bool) int {
	return m.checkDown(false, func(tenant string, _ BackendSpec) bool { return allowed(tenant) })
}

// CheckDownOn has every backend held down on server node checked at once:
// the path to that server just opened again (a server that restarted), so
// its backends need not wait out their recheck (Jay 2026-12-03). They are
// starting again: one still down (its task not up yet) is retried at the
// check interval, at least a second, for one wait (Jay 2026-12-03 15:38
// KST), then follows the usual rule.
func (m *Manager) CheckDownOn(node string) int {
	if node == "" {
		return 0
	}
	// The path to node is settling for one wait, whether or not a backend
	// is down there yet: the first request that fails in this window (the
	// path opened a moment before it, as after this server restarted) is a
	// starting target's failure, not a whole wait of 503.
	if healthRecheck > 0 {
		now := time.Now()
		m.health.unsettle(node, now, now.Add(healthRecheck))
	}
	return m.checkDown(true, func(_ string, b BackendSpec) bool { return b.Node == node })
}

// Returned is CheckDownOn for a server whose connection to this node is back
// after having ended. It also counts the server's backends that are not down
// as starting again: the connection can be back before the path to a backend
// is, and a request that fails in between must not cost a whole wait.
func (m *Manager) Returned(node string) int {
	if node == "" {
		return 0
	}
	on := func(_ string, b BackendSpec) bool { return b.Node == node }
	now := time.Now()
	for _, target := range m.targets(false, on) {
		m.health.restarting(target, now)
	}
	return m.checkDown(true, on)
}

// targets are the health targets of the allowed backends, only the ones held
// down when down is set.
func (m *Manager) targets(down bool, allowed func(tenant string, b BackendSpec) bool) []string {
	targets := map[string]bool{}
	m.mu.Lock()
	for _, i := range m.instances {
		i.mu.Lock()
		r := i.record
		for _, svc := range r.Spec.Services {
			for _, b := range r.Balances[svc.ID].Backends {
				declared, exists := backendByID(r.Spec, b.Spec.ID, b.Spec.Generation)
				if exists && allowed(r.Spec.Tenant, declared) && !(down && (declared.Suspended || b.Spec.Healthy)) && !b.Spec.Draining {
					targets[healthTargetKey(declared)] = true
				}
			}
		}
		i.mu.Unlock()
	}
	m.mu.Unlock()
	return slices.Collect(maps.Keys(targets))
}

func (m *Manager) checkDown(restart bool, allowed func(tenant string, b BackendSpec) bool) int {
	now, n := time.Now(), 0
	for _, t := range m.targets(true, allowed) {
		if m.health.checkNow(t, now, restart) {
			n++
		}
	}
	return n
}

func unixMS(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}
