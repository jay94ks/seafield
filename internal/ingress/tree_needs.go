// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"slices"
	"time"

	"github.com/jay94ks/seafield/internal/logsub"
)

// treeHoldLimit bounds how long a dropped service stays for the tree's sake:
// an Auto record that a refused sync leaves in place must not keep the
// listener moving.
const treeHoldLimit = 30 * time.Second

// treeNeeds lists the dropped services that this gateway's applied tree
// still needs. An Auto record of the app that names a service only the kept
// Spec has needs that service. One that names a service with no healthy
// backend here needs every dropped one: requests keep going to the old
// target until the new one can answer. Called with i.mu held.
func (i *instance) treeNeeds(desired Spec, dropped []string, clock uint64) []string {
	rt := i.manager.tree.Load()
	if rt == nil || rt.appOf == nil || desired.Lifecycle.Drain {
		return nil
	}
	kept := i.record.Spec
	need := map[string]bool{}
	for _, slot := range rt.view.Tree().Slots {
		if slot.Auto == nil || slot.Off {
			continue
		}
		for _, e := range slot.Entries {
			tenant, app, ok := rt.appOf(e.Target)
			if !ok || e.Off || tenant != desired.Tenant || app != desired.App {
				continue
			}
			if id, ok := targetService(desired, e.Target); !ok {
				if old, ok := targetService(kept, e.Target); ok {
					need[old] = true
				}
			} else if !i.serviceUpLocked(id, clock) {
				for _, old := range dropped {
					need[old] = need[old] || i.serviceUpLocked(old, clock)
				}
			}
		}
	}
	var out []string
	for _, id := range dropped {
		if need[id] {
			out = append(out, id)
		}
	}
	return out
}

// treeHeld is treeNeeds within the time limit of each service. Called with
// i.mu held.
func (i *instance) treeHeld(desired Spec, dropped []string, now time.Time) []string {
	needed := i.treeNeeds(desired, dropped, uint64(now.UnixMilli()))
	for id := range i.treeSince {
		if !slices.Contains(needed, id) {
			delete(i.treeSince, id)
		}
	}
	var out []string
	for _, id := range needed {
		since, ok := i.treeSince[id]
		if !ok {
			if i.treeSince == nil {
				i.treeSince = map[string]time.Time{}
			}
			since = now
			i.treeSince[id] = now
			logsub.Infof(logsub.Ingress, "ingress %s: service %s left the list and stays while the applied tree needs it", i.key, id)
		}
		if now.Sub(since) < treeHoldLimit {
			out = append(out, id)
		} else {
			logsub.Changed(logsub.Ingress, "tree-hold/"+i.key+"/"+id, "ingress %s: service %s was held %s for the tree and leaves; the tree still needs it", i.key, id, treeHoldLimit)
		}
	}
	return out
}
