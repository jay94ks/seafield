// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"maps"

	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/logsub"
)

// AppEntry names one entry of an app's tree slot.
type AppEntry struct{ Tenant, App, Slot, Entry string }

// SetAppGateways installs the gateway kind ("external", "local", "both") each
// app's own ingress line is served on. The tree's Auto slots do not carry it.
// An entry the installed tree still has keeps the kind it had when gateways no
// longer names it, so a line being taken out does not open on the other
// gateway. An entry of an app.yaml's slot that was never named is served on
// local gateways only, an entry of a slot made by hand on both.
func (m *Manager) SetAppGateways(gateways map[AppEntry]string) {
	last, rt := m.appGateways.Load(), m.tree.Load()
	if last != nil && rt != nil {
		slots, copied := rt.view.Tree().Slots, false
		for key, kind := range *last {
			if _, ok := gateways[key]; ok || !slotHasEntry(slots[key.Slot], key.Entry) {
				continue
			}
			if !copied {
				gateways, copied = maps.Clone(gateways), true
				if gateways == nil {
					gateways = map[AppEntry]string{}
				}
			}
			gateways[key] = kind
		}
	}
	m.appGateways.Store(&gateways)
	m.noteUnnamed()
}

// noteUnnamed logs, once when it starts and once when it ends, each app.yaml
// slot with an entry that no ingress line names.
func (m *Manager) noteUnnamed() {
	m.unnamedMu.Lock()
	defer m.unnamedMu.Unlock()
	rt, gateways := m.tree.Load(), m.appGateways.Load()
	if rt == nil || gateways == nil || rt.appOf == nil {
		return
	}
	now := map[string]string{}
	for id, slot := range rt.view.Tree().Slots {
		if slot.Auto == nil {
			continue
		}
		for _, e := range slot.Entries {
			if tenant, app, ok := rt.appOf(e.Target); ok {
				if _, named := (*gateways)[AppEntry{tenant, app, id, e.ID}]; !named {
					now[id] = slot.Address.String() + " of " + slot.Auto.By
				}
			}
		}
	}
	for id, what := range now {
		if _, ok := m.unnamed[id]; !ok {
			logsub.Warnf(logsub.Ingress, "ingress: %s: no ingress line names it, so external gateways do not serve it", what)
		}
	}
	for id, what := range m.unnamed {
		if _, ok := now[id]; !ok {
			logsub.Infof(logsub.Ingress, "ingress: %s: no longer closed to external gateways", what)
		}
	}
	m.unnamed = now
}

func slotHasEntry(slot tree.Slot, entry string) bool {
	for _, e := range slot.Entries {
		if e.ID == entry {
			return true
		}
	}
	return false
}

// entryGateway is the gateway kind entry e of slot is served on.
func (rt *treeRouter) entryGateway(m *Manager, slot tree.Slot, e tree.Entry) string {
	gateways := m.appGateways.Load()
	if gateways == nil || rt.appOf == nil {
		return "both"
	}
	tenant, app, ok := rt.appOf(e.Target)
	if !ok {
		return "both"
	}
	if kind, ok := (*gateways)[AppEntry{tenant, app, slot.ID, e.ID}]; ok {
		return kind
	}
	// Which gateway the line is for is not known, so the path stays closed
	// to the outside.
	if slot.Auto != nil {
		return "local"
	}
	return "both"
}

// slotOpen reports whether a gateway of this kind serves the slot: it has no
// entries, or one of them is served there.
func (rt *treeRouter) slotOpen(m *Manager, slot tree.Slot, gateway string) bool {
	for _, e := range slot.Entries {
		if gatewayIncludes(rt.entryGateway(m, slot, e), gateway) {
			return true
		}
	}
	return len(slot.Entries) == 0
}

// hostOpen reports whether a gateway of this kind serves the match's slot or
// another slot of the same host: a TLS name is known when any path of it is
// served.
func (rt *treeRouter) hostOpen(m *Manager, match tree.Match, gateway string) bool {
	if match.Slot == "" {
		return true
	}
	slots := rt.view.Tree().Slots
	at := slots[match.Slot]
	if rt.slotOpen(m, at, gateway) {
		return true
	}
	for _, slot := range slots {
		if slot.Address.Host == at.Address.Host && rt.slotOpen(m, slot, gateway) {
			return true
		}
	}
	return false
}
