// SPDX-License-Identifier: Apache-2.0

package control

import (
	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

// DroppedRowStands says a backend that the listener ingressKey of gateway no
// longer lists may still be connected to: the listener is still in the goal
// there and has not reported healthy at its new revision, and the Task is
// committed at that generation, not draining, and still permitted.
func (p Policy) DroppedRowStands(s state.State, projected ResourceProjection, ingressKey string, gateway [32]byte, task string, generation uint64) bool {
	g, ok := projected.Goals[ingressKey]
	if !ok || g.Ingress == nil || g.Goal.Owner != gateway || g.Ingress.Lifecycle.Released() || g.Goal.Lifecycle != nil && g.Goal.Lifecycle.Drain {
		return false
	}
	o := s.Object(task)
	if !o.Present || o.Generation != generation {
		return false
	}
	resource, err := deployment.DecodeGoalResources(p.Cluster, task, o)
	if err != nil || resource.Goal.Tenant != g.Goal.Tenant || resource.Goal.App != g.Goal.App {
		return false
	}
	members, err := p.Members(s)
	if err != nil || !members.WorkKey(p.currentResourceKey(s, resource.Goal.Owner, true)) {
		return false
	}
	apps, err := p.readOnlyApps(s)
	if err != nil {
		return false
	}
	entry, ok := apps.entries[appKey(g.Goal.Tenant, g.Goal.App)]
	if !ok || entry.Down != nil {
		return false
	}
	if wave, retiring := entry.Inventory.Retirement(); retiring && (!wave.KeepExecution || wave.Drains(task, generation)) {
		return false
	}
	e, ok := entry.Inventory.Execution()
	if !ok || e.Status() == "Paused" || e.Status() == "Stopping" || e.Status() == "Closed" {
		return false
	}
	stage, ok := e.Stage(ingressKey)
	if !ok || stage.Command != nil && stage.Observation != nil && stage.Observation.Applied && stage.Observation.Healthy {
		return false
	}
	c, err := p.Catalog(s)
	if err != nil || p.authorizeAppSourceStep(s, c, entry, e, ingressKey) != nil {
		return false
	}
	if _, planned := e.Stage(task); planned {
		return p.authorizeAppSourceStep(s, c, entry, e, task) == nil
	}
	return c.AuthorizeAccepted(entry.Origin.Session, p.Cluster, entry.Origin.At, e.Scope().Tenant, access.Deploy, resource.Goal.Node) == nil
}
