// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// StandIn is what a maintenance target looks like on the nodes that serve the
// hidden app's own lines. Each field lists node ids.
type StandIn struct {
	Nodes, Missing, Unhealthy, Unknown []string
}

// Text is one line about h; "healthy" when every node has a healthy instance.
func (h StandIn) Text() string {
	if len(h.Nodes) == 0 {
		return "the app is down"
	}
	var out []string
	for _, p := range []struct {
		word  string
		nodes []string
	}{{"no instance", h.Missing}, {"unhealthy", h.Unhealthy}, {"unknown", h.Unknown}} {
		if len(p.nodes) != 0 {
			out = append(out, p.word+" on "+strings.Join(p.nodes, ", "))
		}
	}
	if len(out) == 0 && len(h.Nodes) != 0 {
		return "healthy"
	}
	return strings.Join(out, "; ")
}

// StandInHealth reads, live from each node with a line of app, whether target
// has an instance there and whether it has a healthy backend. timeout bounds
// each read.
func (c Client) StandInHealth(ctx context.Context, peer sfcp.Peer, session access.Session, timeout time.Duration, scope, app string, target tree.Target) (StandIn, error) {
	var h StandIn
	var rows []control.IngressMapping
	list := control.IngressListQuery{Tenant: scope}
	for range 1024 {
		read, cancel := context.WithTimeout(ctx, timeout)
		page, err := c.IngressList(read, peer, session, list)
		cancel()
		if err != nil {
			return h, err
		}
		rows = append(rows, page.Mappings...)
		if page.Next == "" || page.Next == list.After {
			break
		}
		list.After = page.Next
	}
	for _, m := range rows {
		if m.App == app && !slices.Contains(h.Nodes, m.Node) {
			h.Nodes = append(h.Nodes, m.Node)
		}
	}
	slices.Sort(h.Nodes)
	want := ingress.ServiceSource{Service: target.Service, Port: target.Port}
	for _, node := range h.Nodes {
		found, answered, healthy, silent := false, false, false, false
		for _, row := range rows {
			if row.App != target.Name || row.Node != node {
				continue
			}
			backends, live := map[string]bool{}, map[string]bool{}
			q := control.IngressQuery{Tenant: scope, Key: row.Key, Part: "mappings"}
			for more := true; more; {
				read, cancel := context.WithTimeout(ctx, timeout)
				page, err := c.Ingresses(read, peer, session, q)
				cancel()
				if err != nil {
					return h, err
				}
				if len(page.Mappings) != 1 {
					break
				}
				m := page.Mappings[0]
				silent = silent || m.Unreachable != ""
				// The pages leave out a service without a backend, so an
				// ingress with none at all counts as having it.
				found = found || m.BackendsTotal == 0
				for _, sv := range m.Spec.Services {
					if sv.Source != nil && *sv.Source == want {
						found = true
						for _, b := range sv.Backends {
							backends[b.ID] = true
						}
					}
				}
				if m.Runtime != nil {
					answered = true
					for _, b := range m.Runtime.Backends {
						if b.Healthy && !b.Draining {
							live[b.ID] = true
						}
					}
				}
				more = m.Next > q.Offset
				q.Offset = m.Next
				if q.Offset > 4096 {
					return h, errors.New("too many pages")
				}
			}
			for id := range live {
				healthy = healthy || backends[id]
			}
		}
		switch {
		case !found && silent:
			h.Unknown = append(h.Unknown, node)
		case !found:
			h.Missing = append(h.Missing, node)
		case !answered:
			h.Unknown = append(h.Unknown, node)
		case !healthy:
			h.Unhealthy = append(h.Unhealthy, node)
		}
	}
	return h, nil
}
