// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/web/sfc"
)

// When the watcher starts to read (or reads again after a break, or incident
// response is switched on) it looks once at what is wrong now, whatever the
// events it can still read say: stopped containers and those failing their
// check, unreachable servers and servers that are low on disk or memory.
// A restart loop is left to its own events: the next exits count.

// A part that cannot be read is left out and read again on its own, at
// most every presentRetry; what was read stands.
const presentRetry = time.Minute

// presentPart is one read of the look: a tenant's apps and containers, the
// server summary, or one server's disks.
type presentPart struct{ kind, id string }

const (
	partTenant = "tenant"
	partNodes  = "nodes"
	partDisks  = "disks"
)

// presentLook is the look's unfinished business.
type presentLook struct {
	missing []presentPart
	tried   time.Time
	failed  bool // nothing could be read at all
	// switchedOn: incident response was switched on by the look that left
	// parts missing.
	switchedOn bool
}

// What lookNow did this round.
const (
	lookNone    = iota
	lookAll     // everything was asked for
	lookMissing // only the parts that were missing
)

// lookNow is the present conditions as events of the moment, when a look is
// due.
func (s *Server) lookNow(ctx context.Context, ws *webSession, now time.Time, switchedOn bool) ([]webEvent, int) {
	wait := now.Sub(s.look.tried) < presentRetry
	all := !s.startTriesRead || switchedOn
	switch {
	case all && s.look.failed && wait && !switchedOn:
		return nil, lookNone
	case !all && (len(s.look.missing) == 0 || wait):
		return nil, lookNone
	}
	var parts []presentPart
	if all {
		ts, err := tenantParts(ctx, ws)
		s.look.failed = err != nil
		s.look.tried = now
		if err != nil {
			s.log.Warn("incident watcher: present state", "err", err)
			return nil, lookNone
		}
		parts = ts
		// Servers are the system administrator's to see.
		if ws.user.SystemAdmin {
			parts = append(parts, presentPart{kind: partNodes})
		}
	} else {
		parts = s.look.missing
	}
	s.look.tried = now
	var out []webEvent
	var missing []presentPart
	for i := 0; i < len(parts); i++ {
		p := parts[i]
		events, more, err := s.readPart(ctx, ws, p, now.Unix())
		if err != nil {
			if all {
				s.log.Warn("incident watcher: present state", "part", p.kind, "id", p.id, "err", err)
			}
			missing = append(missing, p)
			continue
		}
		out = append(out, events...)
		parts = append(parts, more...)
	}
	s.look.missing, s.startTriesRead = missing, true
	if all {
		s.look.switchedOn = switchedOn
		return out, lookAll
	}
	return out, lookMissing
}

func tenantParts(ctx context.Context, ws *webSession) (out []presentPart, err error) {
	err = ws.do(ctx, func(ctx context.Context, c sfc.Conn) error {
		out = nil
		ts, err := c.Tenants(ctx)
		if err != nil {
			return err
		}
		for _, t := range ts {
			out = append(out, presentPart{kind: partTenant, id: t.ID})
		}
		return nil
	})
	return out, err
}

// readPart reads one part; more is what it says must be read after it (the
// disks of the servers that answer).
func (s *Server) readPart(ctx context.Context, ws *webSession, p presentPart, at int64) (out []webEvent, more []presentPart, err error) {
	err = ws.do(ctx, func(ctx context.Context, c sfc.Conn) (err error) {
		switch p.kind {
		case partTenant:
			out, err = s.tenantNow(ctx, c, p.id, at)
		case partNodes:
			out, more, err = nodesNow(ctx, c, at)
		default:
			out, err = disksNow(ctx, c, p.id, at)
		}
		return err
	})
	return out, more, err
}

// failingTask is the event a container that should run stands for now.
func failingTask(t sfc.Task) (kind string) {
	switch {
	case t.Desired != "running":
	case t.Observed == "exited" && t.ExitCode != 0:
		return "task-exited"
	case t.Observed == "running" && strings.HasSuffix(t.LastCheck, " fail"):
		return "probe-failed"
	}
	return ""
}

// failingTasks is the containers of tenant that fail now, without those
// whose starts sfcd itself holds or has given up (skip: app/instance).
func failingTasks(ctx context.Context, c sfc.Conn, tenant string, skip map[string]bool, at int64) ([]webEvent, error) {
	var out []webEvent
	after := ""
	for i := 0; i < incidentMaxPages; i++ {
		p, err := c.Tasks(ctx, sfc.TaskFilter{Tenant: tenant}, after)
		if err != nil {
			return nil, err
		}
		for _, t := range p.Items {
			kind := failingTask(t)
			if kind == "" || t.Tenant != tenant || skip[t.App+"/"+t.Instance] {
				continue
			}
			out = append(out, webEvent{Time: at, Kind: kind, Scope: "app", Tenant: t.Tenant, App: t.App, Node: t.Node,
				Target: t.Tenant + "/" + t.App + "/" + t.Service + "/" + t.Instance, Since: t.StartedAt})
		}
		if after = p.Next; after == "" {
			break
		}
	}
	return out, nil
}

// nodesNow is the unreachable servers and those low on memory, and the
// disk reads of the servers that answer.
func nodesNow(ctx context.Context, c sfc.Conn, at int64) (out []webEvent, disks []presentPart, err error) {
	after := ""
	for i := 0; i < incidentMaxPages; i++ {
		p, err := c.NodeSummary(ctx, "", "", after)
		if err != nil {
			return nil, nil, err
		}
		for _, r := range p.Nodes {
			if r.State == "unreachable" || r.State == "isolated" {
				out = append(out, webEvent{Time: at, Kind: "node-unreachable", Scope: "cluster", Node: r.Node, Target: r.Node})
				continue
			}
			if r.Stale || r.Waiting {
				continue
			}
			disks = append(disks, presentPart{kind: partDisks, id: r.Node})
			if h := r.Admin; h != nil && h.Host != nil && h.Host.MemoryUsed != nil && h.Host.MemoryTotal != nil && *h.Host.MemoryTotal > 0 &&
				*h.Host.MemoryUsed >= *h.Host.MemoryTotal-*h.Host.MemoryTotal/10 {
				out = append(out, webEvent{Time: at, Kind: "node-resource-low", Scope: "cluster", Node: r.Node, Resource: "memory", Target: r.Node})
			}
		}
		if after = p.Next; after == "" {
			break
		}
	}
	return out, disks, nil
}

// disksNow is the disks of node that are low, at the threshold of sfcd's
// own event.
func disksNow(ctx context.Context, c sfc.Conn, node string, at int64) (out []webEvent, err error) {
	after := ""
	for i := 0; i < incidentMaxPages; i++ {
		p, err := c.NodeDisks(ctx, "", node, after)
		if err != nil {
			return nil, err
		}
		for _, d := range p.Disks {
			if !d.Stale && d.Total != nil && d.Available != nil && *d.Total > 0 && *d.Available < *d.Total/10 {
				out = append(out, webEvent{Time: at, Kind: "node-resource-low", Scope: "cluster", Node: node, Resource: "disk", FS: d.ID, Target: node})
			}
		}
		if after = p.Next; after == "" {
			break
		}
	}
	return out, nil
}

// raisedSince: an incident of key is open, or was raised at since (Unix
// seconds) or later; since 0: any incident of key. What a person closed is
// not opened again while nothing changed.
func (s *Server) raisedSince(key string, since int64) (bool, error) {
	all, err := s.opt.Store.ListIncidents()
	if err != nil {
		return false, err
	}
	for _, in := range all {
		if in.Key == key && (in.State == incidentOpen || in.State == incidentMitigating || in.At.Unix() >= since) {
			return true, nil
		}
	}
	return false, nil
}

// alertSince is when the open operations alert of a server condition opened
// (0 without one).
func (s *Server) alertSince(e webEvent) int64 {
	key := alertNodeDown + "|" + e.Node
	switch {
	case e.Kind != "node-resource-low":
	case e.Resource == "disk":
		key = alertDiskLow + "|" + e.Node + "|" + e.FS
	default:
		key = alertMemoryLow + "|" + e.Node
	}
	if a, err := s.opt.Store.GetOpsAlert(key); err == nil && a.Open() {
		return a.OpenedAt.Unix()
	}
	return 0
}
