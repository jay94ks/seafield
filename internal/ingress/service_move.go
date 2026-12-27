// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"encoding/json"
	"slices"
	"time"
)

// leaveStamp: when a service's leave began and how long it counts (ms).
type leaveStamp struct{ StartedMS, LimitMS int64 }

// leaveLimit is the longest request the listener allows: its own request
// timeout or the largest of any tree route's of this app, whichever is more.
// Past it only a stream is left, or an answer its client is slow to take.
func (m *Manager) leaveLimit(i *instance, s Spec) int64 {
	limit := int64(s.RequestTimeoutMS)
	if rt := m.tree.Load(); rt != nil {
		for _, slot := range rt.view.Tree().Slots {
			if len(slot.Limits) == 0 {
				continue
			}
			var l RouteLimits
			if json.Unmarshal(slot.Limits, &l) != nil {
				continue
			}
			for _, e := range slot.Entries {
				if tenant, app, ok := rt.appOf(e.Target); ok && tenant == s.Tenant && app == s.App {
					limit = max(limit, l.TimeoutMS)
				}
			}
		}
	}
	return limit
}

// moving reports whether the listener's service list is still moving, as its
// deploy must see it: the services the pending update targets differ from the
// kept ones, or a service the list dropped still has a request on it and the
// leave limit has not passed. An ordinary backend change of the same services
// is not a move.
func (i *instance) moving(now time.Time) bool {
	r := i.record
	if len(r.Held) != 0 || len(r.Standing) != 0 {
		return true
	}
	if r.Update != nil {
		kept, target := serviceIDs(r.Spec), serviceIDs(r.Update.Target)
		if !slices.Equal(kept, target) {
			return true
		}
	}
	for id, stamp := range r.Leaving {
		if !stamp.expired(now) && i.serviceBusy(id) {
			return true
		}
	}
	return false
}

// expired: the leave has lasted its limit. A start in the future (the clock
// stepped back) counts as just begun; the next pass restamps it.
func (s leaveStamp) expired(now time.Time) bool {
	return now.UnixMilli()-s.StartedMS >= s.LimitMS && s.StartedMS <= now.UnixMilli()
}

// leaveExpired lists the services whose leave passed its limit with requests
// still on them, and how many.
func (i *instance) leaveExpired(now time.Time) map[string]int {
	var out map[string]int
	for id, stamp := range i.record.Leaving {
		if !stamp.expired(now) || !i.serviceBusy(id) {
			continue
		}
		if out == nil {
			out = map[string]int{}
		}
		for _, record := range i.record.Balances[id].Backends {
			out[id] += len(record.Pins.Active)
		}
	}
	return out
}

func serviceIDs(s Spec) []string {
	ids := make([]string, 0, len(s.Services))
	for _, service := range s.Services {
		ids = append(ids, service.ID)
	}
	slices.Sort(ids)
	return ids
}

// serviceBusy reports whether a request is pinned to one of the service's
// backends.
func (i *instance) serviceBusy(id string) bool {
	for _, record := range i.record.Balances[id].Backends {
		if len(record.Pins.Active) != 0 {
			return true
		}
	}
	return false
}

// effective is the view the move works toward. A move that adds services and
// drops others first holds the dropped ones (undrained, serving) until every
// added one has a healthy backend here, so a path that moved from one to the
// other never meets a service with nothing up; then the dropped ones leave
// (withLeaving). Called with i.mu held; the bookkeeping is saved only when it
// changed.
func (i *instance) effective(desired Spec) (Spec, []string, error) {
	r := i.record
	if !desired.ServiceSet {
		return desired, nil, nil
	}
	kept, want := serviceIDs(r.Spec), serviceIDs(desired)
	var dropped, joining []string
	for _, id := range kept {
		if !slices.Contains(want, id) {
			dropped = append(dropped, id)
		}
	}
	clock := uint64(time.Now().UnixMilli())
	// Joining: the services this move added, and the ones an earlier move
	// added that have not had a healthy backend yet and are still wanted.
	for _, id := range r.Joining {
		if slices.Contains(want, id) && !i.serviceUpLocked(id, clock) {
			joining = append(joining, id)
		}
	}
	for _, id := range want {
		if !slices.Contains(kept, id) && !slices.Contains(joining, id) {
			joining = append(joining, id)
		}
	}
	slices.Sort(joining)
	hold := false
	if len(dropped) != 0 {
		for _, id := range joining {
			hold = hold || !i.serviceUpLocked(id, clock)
		}
	}
	var held []string
	if hold {
		held = dropped
	} else {
		held = i.treeHeld(desired, dropped, time.Now())
	}
	desired, standing := i.standingBackends(desired, clock)
	if len(held) != 0 {
		services := slices.Clone(desired.Services)
		for _, id := range held {
			at := slices.IndexFunc(r.Spec.Services, func(s Service) bool { return s.ID == id })
			services = append(services, r.Spec.Services[at])
		}
		desired.Services = services
	}
	if !slices.Equal(r.Joining, joining) || !slices.Equal(r.Held, held) || !slices.Equal(r.Standing, standing) {
		n := i.copyRecord()
		n.Joining, n.Held, n.Standing = joining, held, standing
		if err := i.save(n); err != nil {
			return desired, nil, err
		}
	}
	if hold {
		return desired, nil, nil
	}
	out, leaving := withLeaving(desired, i.record)
	return out, leaving, nil
}

// standingBackends keeps a service that stays answering when the view replaces
// its backends: while none of the backends the view lists for it is healthy
// here, the ones it lists no longer stay beside them, and go once one is. A
// kept one stays also while its own check fails: requests only go to healthy
// backends. The move is not done until then, so the deploy waits and their servers
// keep them reachable. Called with i.mu held.
func (i *instance) standingBackends(desired Spec, clock uint64) (Spec, []string) {
	var standing []string
	services := slices.Clone(desired.Services)
	for n, service := range services {
		at := slices.IndexFunc(i.record.Spec.Services, func(s Service) bool { return s.ID == service.ID })
		if at < 0 {
			continue
		}
		healthy := func(b BackendSpec) bool {
			balancer, err := RestoreBalancer(i.record.Balances[service.ID])
			if err != nil {
				return false
			}
			entry, ok := balancer.entry(b.ID, b.Generation)
			return ok && entry.spec.Healthy && !entry.spec.Draining
		}
		if slices.ContainsFunc(service.Backends, healthy) {
			continue
		}
		backends := slices.Clone(service.Backends)
		for _, old := range i.record.Spec.Services[at].Backends {
			listed := slices.ContainsFunc(service.Backends, func(b BackendSpec) bool { return b.ID == old.ID })
			if !listed && !old.Suspended {
				backends = append(backends, old)
				standing = append(standing, backendKey(service.ID, old))
			}
		}
		services[n].Backends = backends
	}
	if len(standing) != 0 {
		desired.Services = services
		slices.Sort(standing)
	}
	return desired, standing
}

// clearJoining drops from Joining the services that have a healthy backend
// now, saving once when it changed. Called with i.mu held.
func (i *instance) clearJoining(now uint64) {
	if len(i.record.Joining) == 0 {
		return
	}
	var left []string
	for _, id := range i.record.Joining {
		if !i.serviceUpLocked(id, now) {
			left = append(left, id)
		}
	}
	if len(left) == len(i.record.Joining) {
		return
	}
	r := i.copyRecord()
	r.Joining = left
	_ = i.save(r)
}

// joining reports whether the service was added by a move and has not had a
// healthy backend here yet.
func (i *instance) joining(service string) bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	return slices.Contains(i.record.Joining, service)
}

// holding reports whether a move that drops services is under way: dropped
// services are held serving until the added ones are up.
func (i *instance) holding() bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	return len(i.record.Held) != 0
}
