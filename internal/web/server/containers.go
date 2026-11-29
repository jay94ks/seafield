// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"net/http"
	"sort"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/web/sfc"
)

// A tenant's containers in one list (canvas v2 TenantContainersAll): the
// standalone containers and the containers of the apps the caller can see.
// Every value is sfcd's: the standalone list, the tasks list and the
// ingress mappings (for the route counts). The web keeps nothing.

const (
	containersMaxPages = 40 // per source; sfcd pages hold up to 100 rows
)

type containerRow struct {
	// Kind is standalone-fixed, standalone-temp or app.
	Kind string `json:"kind"`
	// Name: the standalone container's name, or the app task's instance.
	Name      string `json:"name"`
	App       string `json:"app,omitempty"`
	Service   string `json:"service,omitempty"`
	ExpiresAt int64  `json:"expiresAt,omitempty"` // standalone-temp, Unix seconds
	Image     string `json:"image"`
	Node      string `json:"node"`
	// State: a standalone's state, or an app task's observed state.
	State    string `json:"state"`
	Health   string `json:"health,omitempty"`
	Restarts int    `json:"restarts"`
	// Routes: the ingress routes of the standalone container, or of its app.
	Routes int `json:"routes"`
}

type containersPage struct {
	Items []containerRow `json:"items"`
	// Truncated: a source had more pages than the web reads at once.
	Truncated bool   `json:"truncated,omitempty"`
	AsOf      string `json:"asOf"`
}

// ingressRouteCounts is each app's (or standalone's) route count from the
// tenant's ingress mappings; the first page of each mapping carries it.
func ingressRouteCounts(ctx context.Context, c sfc.Conn, tenant string) (map[string]int, error) {
	out := map[string]int{}
	q := control.IngressQuery{Tenant: tenant}
	for range ingressMaxPages {
		p, err := c.QueryIngresses(ctx, q)
		if err != nil {
			return nil, err
		}
		for _, m := range p.Mappings {
			if m.Offset == 0 {
				out[m.App] += m.RoutesTotal
			}
		}
		if p.Next == "" {
			break
		}
		q.After = p.Next
	}
	return out, nil
}

// GET /t/{t}/containers?all=1 → {items, truncated?, asOf}: standalone rows
// first (as GET /standalone: without all=1 the fixed ones and the caller's
// own temp ones), then every app task the caller can read, each sorted by
// name. An app's standalone tasks are not listed twice.
func (s *Server) handleContainers(w http.ResponseWriter, r *http.Request, ws *webSession) {
	tenant, all := r.PathValue("t"), r.URL.Query().Get("all") == "1"
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (containersPage, error) {
		out := containersPage{Items: []containerRow{}}
		// A reader without ingress read rights still gets the list, with
		// every route count 0.
		routes, err := ingressRouteCounts(ctx, c, tenant)
		if isSfcCode(err, sfc.CodeDenied) {
			routes, err = map[string]int{}, nil
		}
		if err != nil {
			return out, err
		}
		var standalone []containerRow
		after := ""
		for i := 0; ; i++ {
			if i == containersMaxPages {
				out.Truncated = true
				break
			}
			p, err := c.Standalones(ctx, tenant, after)
			if err != nil {
				return out, err
			}
			for _, v := range p.Items {
				if !all && v.Lifetime != sfc.LifetimeFixed && v.Owner != ws.user.ID {
					continue
				}
				row := containerRow{Kind: "standalone-fixed", Name: v.Name, Image: v.Image, Node: v.Node, State: v.State, Restarts: v.Restarts, Routes: routes[v.Name]}
				if v.Lifetime == sfc.LifetimeTemp {
					row.Kind, row.ExpiresAt = "standalone-temp", v.ExpiresAt
				}
				standalone = append(standalone, row)
			}
			if after = p.Next; after == "" {
				break
			}
		}
		var apps []containerRow
		after = ""
		for i := 0; ; i++ {
			if i == containersMaxPages {
				out.Truncated = true
				break
			}
			p, err := c.Tasks(ctx, sfc.TaskFilter{Tenant: tenant}, after)
			if err != nil {
				return out, err
			}
			for _, t := range p.Items {
				if t.Standalone {
					continue
				}
				apps = append(apps, containerRow{Kind: "app", Name: t.Instance, App: t.App, Service: t.Service, Image: t.Image, Node: t.Node,
					State: t.Observed, Health: t.Health, Restarts: t.Restarts, Routes: routes[t.App]})
			}
			if after = p.Next; after == "" {
				break
			}
		}
		sort.SliceStable(standalone, func(i, j int) bool { return standalone[i].Name < standalone[j].Name })
		sort.SliceStable(apps, func(i, j int) bool {
			a, b := apps[i], apps[j]
			if a.App != b.App {
				return a.App < b.App
			}
			if a.Service != b.Service {
				return a.Service < b.Service
			}
			return a.Name < b.Name
		})
		out.Items = append(append(out.Items, standalone...), apps...)
		out.AsOf = rfc3339(s.now())
		return out, nil
	})
}
