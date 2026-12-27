// SPDX-License-Identifier: Apache-2.0

package ingress

import "sort"

// Where the limits of a RouteLimitView come from.
const (
	LimitsFromTreeSlot = "tree slot"
	LimitsFromApp      = "app.yaml"
	LimitsDefault      = "default"
)

// RouteLimitView is the limits in force on one route of a listener, as this
// node applies them.
type RouteLimitView struct {
	Route, Address string
	// Zero means no limit of that kind.
	TimeoutMS, IdleMS, ResponseMS, BodyBytes int64
	// Requests is the route's own bound on concurrent requests; zero where
	// only the ingress's bound and queue hold.
	Requests int `json:",omitempty"`
	Source   string
}

func limitView(spec Spec, route, address, source string, l *RouteLimits) RouteLimitView {
	b := budgetFor(spec, l)
	v := RouteLimitView{Route: route, Address: address, TimeoutMS: b.timeout.Milliseconds(), IdleMS: b.idle.Milliseconds(), ResponseMS: b.response.Milliseconds(), BodyBytes: b.body, Source: source}
	if l == nil {
		v.Source = LimitsDefault
	} else if source != LimitsFromApp {
		v.Requests = l.Requests
	}
	return v
}

// RouteLimitViews lists the limits in force on the routes of the listener
// key, its own and the ingress tree's; false when it is not here.
func (m *Manager) RouteLimitViews(key string) ([]RouteLimitView, bool) {
	m.mu.Lock()
	i := m.instances[key]
	m.mu.Unlock()
	if i == nil {
		return nil, false
	}
	i.mu.Lock()
	spec := i.record.Spec
	i.mu.Unlock()
	var out []RouteLimitView
	for _, r := range spec.Routes {
		address := r.Host + r.Prefix
		v := limitView(spec, r.ID, address, LimitsFromApp, r.Limits)
		if r.Limits != nil {
			v.Requests = r.Limits.Requests
		}
		out = append(out, v)
		if r.BlobLimits != nil {
			blob := limitView(spec, r.ID+" (blobs)", address, LimitsFromApp, r.BlobLimits)
			blob.Requests = r.BlobLimits.Requests
			out = append(out, blob)
		}
	}
	rt := m.tree.Load()
	if rt == nil || rt.appOf == nil {
		return out, true
	}
	ids := make([]string, 0, len(rt.view.Tree().Slots))
	for id := range rt.view.Tree().Slots {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		slot := rt.view.Tree().Slots[id]
		for _, e := range slot.Entries {
			tenant, app, ok := rt.appOf(e.Target)
			if !ok || tenant != spec.Tenant || app != spec.App {
				continue
			}
			if _, ok := targetService(spec, e.Target); !ok {
				continue
			}
			source := LimitsFromApp
			if len(slot.Limits) != 0 {
				source = LimitsFromTreeSlot
			}
			limits := m.slotLimits(slot, AppSlot{tenant, app, slot.ID}, spec)
			out = append(out, limitView(spec, "tree/"+slot.ID+"/"+e.ID, slot.Address.String(), source, limits))
		}
	}
	return out, true
}
