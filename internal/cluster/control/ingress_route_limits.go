// SPDX-License-Identifier: Apache-2.0

package control

import (
	"sync"
	"sync/atomic"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/logsub"
)

// ingressRouteLimitsRead is the result for one revision of the app records.
type ingressRouteLimitsRead struct {
	policy   [32]byte
	revision uint64
	raw      []byte
	limits   map[ingress.AppSlot]ingress.RouteLimits
	gateways map[ingress.AppEntry]string
	rules    map[ingress.AppSlot][]ingress.FileRule
}

var (
	ingressRouteLimitsLast atomic.Pointer[ingressRouteLimitsRead]
	// ingressRouteLimitsBad is the reason last logged for an app whose
	// lines cannot be read.
	ingressRouteLimitsBad sync.Map
)

// IngressRouteLimits are the route `limits` of every running app's settled
// ingress lines. The tree's Auto slots do not carry them, so each node
// applies them from the app records it already holds. The result is kept
// until the app records change; callers do not modify it.
func (p Policy) IngressRouteLimits(s state.State) (map[ingress.AppSlot]ingress.RouteLimits, error) {
	read, err := p.ingressLines(s)
	if err != nil {
		return nil, err
	}
	return read.limits, nil
}

// IngressErrorRules are the `errors` of every running app's settled ingress
// lines; read and kept as IngressRouteLimits.
func (p Policy) IngressErrorRules(s state.State) (map[ingress.AppSlot][]ingress.FileRule, error) {
	read, err := p.ingressLines(s)
	if err != nil {
		return nil, err
	}
	return read.rules, nil
}

// IngressLineGateways are the gateway kinds of every running app's settled
// ingress lines, by tree entry; read and kept as IngressRouteLimits.
func (p Policy) IngressLineGateways(s state.State) (map[ingress.AppEntry]string, error) {
	read, err := p.ingressLines(s)
	if err != nil {
		return nil, err
	}
	return read.gateways, nil
}

func (p Policy) ingressLines(s state.State) (*ingressRouteLimitsRead, error) {
	raw, revision, err := readCheckpointShared(s, AppsKey, p.Cluster, p.TrustRoot)
	if err != nil {
		return nil, ErrCatalog
	}
	id := p.ID()
	if last := ingressRouteLimitsLast.Load(); last != nil && last.policy == id && last.revision == revision && sameBytes(last.raw, raw) {
		return last, nil
	}
	apps, err := p.readOnlyApps(s)
	if err != nil {
		return nil, err
	}
	sources := make([]ingressLimitSource, 0, len(apps.entries))
	gateways := map[ingress.AppEntry]string{}
	rules := map[ingress.AppSlot][]ingress.FileRule{}
	for _, entry := range apps.entries {
		if entry.Down != nil {
			continue
		}
		sources = append(sources, entry.Inventory)
		standalone := ""
		if entry.Standalone != nil {
			standalone = entry.Standalone.Name
		}
		scope := entry.Inventory.Scope()
		// An app whose lines cannot be read is logged with its limits.
		if own, err := entry.Inventory.IngressErrorRules(); err == nil {
			for slot, r := range own {
				rules[ingress.AppSlot{Tenant: scope.Tenant, App: scope.App, Slot: slot}] = r
			}
		}
		lines, err := entry.Inventory.IngressLineGateways(standalone)
		if err != nil {
			// Read from the same lines as the limits below, which log it.
			continue
		}
		for slot, entries := range lines {
			for id, kind := range entries {
				gateways[ingress.AppEntry{Tenant: scope.Tenant, App: scope.App, Slot: slot, Entry: id}] = kind
			}
		}
	}
	read := &ingressRouteLimitsRead{id, revision, raw, collectIngressRouteLimits(sources), gateways, rules}
	ingressRouteLimitsLast.Store(read)
	return read, nil
}

// ingressLimitSource is what an app's record gives (deployment.Inventory).
type ingressLimitSource interface {
	Scope() deployment.AppScope
	IngressRouteLimits() (map[string]ingress.RouteLimits, error)
}

// collectIngressRouteLimits leaves out an app whose lines cannot be read:
// one app's record must not keep a node from the tree of the others.
func collectIngressRouteLimits(sources []ingressLimitSource) map[ingress.AppSlot]ingress.RouteLimits {
	out := map[ingress.AppSlot]ingress.RouteLimits{}
	for _, source := range sources {
		scope := source.Scope()
		key := scope.Tenant + "/" + scope.App
		limits, err := source.IngressRouteLimits()
		if err != nil {
			if last, _ := ingressRouteLimitsBad.Swap(key, err.Error()); last != err.Error() {
				logsub.Warnf(logsub.Ingress, "ingress: the route limits of app %s are not applied: its ingress lines cannot be read: %v", key, err)
			}
			continue
		}
		ingressRouteLimitsBad.Delete(key)
		for slot, l := range limits {
			out[ingress.AppSlot{Tenant: scope.Tenant, App: scope.App, Slot: slot}] = l
		}
	}
	return out
}
