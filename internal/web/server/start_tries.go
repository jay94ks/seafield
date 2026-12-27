// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"

	"github.com/jay94ks/seafield/internal/web/sfc"
)

// The hand-over event of a container may be older than what the watcher
// reads (web was down, the cursor was lost) or may have come while incident
// response was off. The apps say which containers sfcd has given up now.

// gaveUpNow is the containers of the apps whose start tries are used up, as
// task-start-gave-up events of the moment.
func (s *Server) gaveUpNow(ctx context.Context, ws *webSession, at int64) ([]webEvent, error) {
	var out []webEvent
	err := ws.do(ctx, func(ctx context.Context, c sfc.Conn) error {
		out = nil
		ts, err := c.Tenants(ctx)
		if err != nil {
			return err
		}
		for _, tenant := range ts {
			after := ""
			for i := 0; i < incidentMaxPages; i++ {
				p, err := c.Apps(ctx, tenant.ID, after)
				if err != nil {
					return err
				}
				for _, a := range p.Items {
					events, err := gaveUpTasks(ctx, c, a, at)
					if err != nil {
						return err
					}
					out = append(out, events...)
				}
				if after = p.Next; after == "" {
					break
				}
			}
		}
		return nil
	})
	return out, err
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
