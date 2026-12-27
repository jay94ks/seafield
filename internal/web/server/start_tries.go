// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"

	"github.com/jay94ks/seafield/internal/web/sfc"
)

// The hand-over event of a container may be older than what the watcher
// reads (web was down, the cursor was lost) or may have come while incident
// response was off. The apps say which containers sfcd has given up now.

// tenantNow is what is wrong with a tenant's containers now: those whose
// start tries are used up, as task-start-gave-up events of the moment, and
// the others that fail (present_state.go).
func (s *Server) tenantNow(ctx context.Context, c sfc.Conn, tenant string, at int64) ([]webEvent, error) {
	var out []webEvent
	held := map[string]bool{} // app/instance: sfcd's own starts
	after := ""
	for i := 0; i < incidentMaxPages; i++ {
		p, err := c.Apps(ctx, tenant, after)
		if err != nil {
			return nil, err
		}
		for _, a := range p.Items {
			events, err := gaveUpTasks(ctx, c, a, at)
			if err != nil {
				return nil, err
			}
			out = append(out, events...)
			for _, row := range a.StartTries {
				if row.WaitingSince != 0 {
					s.noteStartWait(a.Tenant)
				}
				held[a.App+"/"+row.Task] = true
			}
		}
		if after = p.Next; after == "" {
			break
		}
	}
	failing, err := failingTasks(ctx, c, tenant, held, at)
	return append(out, failing...), err
}

// gaveUpTasks matches the handed-over rows of an app to its Tasks: a row
// names the instance, the alert and the incident name the service too.
func gaveUpTasks(ctx context.Context, c sfc.Conn, a sfc.AppView, at int64) ([]webEvent, error) {
	left := map[string]string{} // instance → node
	for _, t := range a.StartTries {
		if t.HandedOver {
			left[t.Task] = t.Node
		}
	}
	var out []webEvent
	after := ""
	for i := 0; i < incidentMaxPages && len(left) > 0; i++ {
		p, err := c.Tasks(ctx, sfc.TaskFilter{Tenant: a.Tenant, App: a.App}, after)
		if err != nil {
			return nil, err
		}
		for _, t := range p.Items {
			node, ok := left[t.Instance]
			// A handed-over container is not running.
			if !ok || t.Tenant != a.Tenant || t.App != a.App || t.Node != node || t.Observed == "running" {
				continue
			}
			delete(left, t.Instance)
			out = append(out, webEvent{Time: at, Kind: "task-start-gave-up", Scope: "app", Tenant: a.Tenant, App: a.App, Node: node,
				Target: a.Tenant + "/" + a.App + "/" + t.Service + "/" + t.Instance})
		}
		if after = p.Next; after == "" {
			break
		}
	}
	return out, nil
}
