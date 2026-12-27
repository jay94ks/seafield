// SPDX-License-Identifier: Apache-2.0

package ingress

import "sort"

// Where the limits of a RouteLimitView come from.
const (
	LimitsFromTreeSlot = "tree slot"
	LimitsFromApp      = "app.yaml"
	LimitsDefault      = "default"
	LimitsOfInstance   = "instance"
	LimitsOfNode       = "node"
)

// RouteLimitView is the limits in force on one route of a listener, as this
// node applies them.
type RouteLimitView struct {
	Route, Address string
	// Zero means no limit of that kind.
	TimeoutMS, IdleMS, ResponseMS, BodyBytes int64
	// Requests is how many concurrent requests the route serves: its own
	// bound, or the ingress's where it has none.
	Requests int `json:",omitempty"`
	// RequestsFrom says which bound Requests is: LimitsFromApp,
	// LimitsFromTreeSlot, LimitsOfInstance, or LimitsOfNode where node.yaml
	// lowers the instance's.
	RequestsFrom string `json:",omitempty"`
	Source       string
}

func limitView(spec Spec, route, address, source string, l *RouteLimits) RouteLimitView {
	b := budgetFor(spec, l)
	v := RouteLimitView{Route: route, Address: address, TimeoutMS: b.timeout.Milliseconds(), IdleMS: b.idle.Milliseconds(), ResponseMS: b.response.Milliseconds(), BodyBytes: b.body, Source: source}
	if l == nil {
		v.Source = LimitsDefault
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
		v.Requests, v.RequestsFrom = m.servedRequests(r.Limits, LimitsFromApp, spec)
		out = append(out, v)
		if r.BlobLimits != nil {
			blob := limitView(spec, r.ID+" (blobs)", address, LimitsFromApp, r.BlobLimits)
			blob.Requests, blob.RequestsFrom = m.servedRequests(r.BlobLimits, LimitsFromApp, spec)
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
			row := limitView(spec, "tree/"+slot.ID+"/"+e.ID, slot.Address.String(), source, limits)
			row.Requests, row.RequestsFrom = m.servedRequests(limits, source, spec)
			if source == LimitsFromApp && limits != nil {
				// The line's value as the file has it: slotLimits lowers it
				// to the bound.
				if declared := m.appLimits.Load(); declared != nil && (*declared)[AppSlot{tenant, app, slot.ID}].Requests > row.Requests {
					row.RequestsFrom = m.boundFrom(spec)
				}
			}
			out = append(out, row)
		}
	}
	return out, true
}

// servedRequests is how many concurrent requests a route with limits l, set
// by source, serves on this node, and which bound that is. An app's line
// bounds them only when its file writes `requests`.
func (m *Manager) servedRequests(l *RouteLimits, source string, spec Spec) (int, string) {
	bound := m.maxRequests(spec)
	if l == nil || l.Requests <= 0 || l.Requests > bound || source == LimitsFromApp && !l.RequestsWritten {
		return bound, m.boundFrom(spec)
	}
	return l.Requests, source
}

// boundFrom says whose number maxRequests(spec) is.
func (m *Manager) boundFrom(spec Spec) string {
	if m.maxRequests(spec) < spec.MaxRequests {
		return LimitsOfNode
	}
	return LimitsOfInstance
}
