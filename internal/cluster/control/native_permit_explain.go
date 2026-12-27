// SPDX-License-Identifier: Apache-2.0

package control

import (
	"fmt"
	"strings"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/network/services"
)

// ExplainNativePermit names the stage at which a refused native permit stopped,
// for the leader's log: the member only sees "current app read denied". It
// re-reads the same state through the same projections and decides nothing.
func (p Policy) ExplainNativePermit(s state.State, caller [32]byte, r NativeRequest) string {
	var out []string
	note := func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) }
	o := s.Object(r.Source.Key)
	note("object present=%t gen=%d/%d rev=%d/%d", o.Present, o.Generation, r.Source.Generation, o.Revision, r.Source.Revision)
	apps, err := p.readOnlyApps(s)
	if err != nil {
		note("apps: %v", err)
		return strings.Join(out, "; ")
	}
	if strings.HasPrefix(r.Source.Key, services.ManagedDNSPrefix) {
		sources, err := p.ManagedDNS(s)
		_, found := sources[r.Source.Key]
		note("managed dns sources: found=%t err=%v", found, err)
		projection, err := p.projectResourcesFromApps(s, apps)
		note("resource projection: compatible=%t err=%v", projection.Compatible, err)
		if err == nil {
			group, _, err := p.managedDNSProjectionFromApps(s, apps, projection, r.Source.Key, false)
			published := false
			if apps.network != nil {
				for _, g := range apps.network.Groups {
					published = published || dnsGroupKey(g) == dnsGroupKey(group) && g.Digest == group.Digest
				}
			}
			note("current group: err=%v published=%t", err, published)
		}
		return strings.Join(out, "; ")
	}
	projection, err := p.readOnlyProjection(s)
	if err != nil {
		note("projection: %v", err)
		return strings.Join(out, "; ")
	}
	goal, ok := projection.Goals[r.Source.Key]
	note("goal found=%t kind=%q ingress=%t", ok, goal.Goal.Kind, goal.Ingress != nil)
	if !ok {
		return strings.Join(out, "; ")
	}
	if goal.Goal.Lifecycle != nil {
		note("goal lifecycle drain=%t", goal.Goal.Lifecycle.Drain)
	}
	entry, ok := apps.entries[appKey(goal.Goal.Tenant, goal.Goal.App)]
	note("app entry=%t", ok)
	if !ok {
		return strings.Join(out, "; ")
	}
	wave, retiring := entry.Inventory.Retirement()
	note("retiring=%t keep=%t down=%t preserves=%t", retiring, wave.KeepExecution, wave.Down, wave.Preserves(r.Source.Key))
	e, active := entry.Inventory.Execution()
	if active {
		_, staged := e.Stage(r.Source.Key)
		note("execution status=%s stage=%t", e.Status(), staged)
	} else {
		note("no execution")
	}
	if goal.Goal.Kind != "volume" {
		note("admit consumers: %v", admitIngressConsumers(*projection, goal))
	}
	if goal.Ingress != nil {
		for _, service := range goal.Ingress.Services {
			serving := 0
			for _, backend := range service.Backends {
				if !backend.Suspended && !backend.Draining {
					serving++
				}
			}
			note("service %s backends=%d serving=%d", service.ID, len(service.Backends), serving)
		}
	}
	return strings.Join(out, "; ")
}
