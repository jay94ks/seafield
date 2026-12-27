// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/observability"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

func (c Client) NodeSummary(ctx context.Context, peer sfcp.Peer, session access.Session, q api.NodeObservationQuery) (control.NodeSummaryPage, error) {
	return call(ctx, c, peer, session, api.NodeSummaryMethod, q)
}

func (c Client) NodeDisks(ctx context.Context, peer sfcp.Peer, session access.Session, q api.NodeObservationQuery) (control.NodeDisksPage, error) {
	return call(ctx, c, peer, session, api.NodeDisksMethod, q)
}

func (c Client) NodeTenantUsage(ctx context.Context, peer sfcp.Peer, session access.Session, q api.NodeTenantUsageQuery) (control.NodeTenantPage, error) {
	return call(ctx, c, peer, session, api.NodeTenantUsageMethod, q)
}

func (c Client) MeshLinks(ctx context.Context, peer sfcp.Peer, session access.Session, q api.NodeObservationQuery) (control.MeshLinksPage, error) {
	return call(ctx, c, peer, session, api.MeshLinksMethod, q)
}

// Each observation page is authorized by its control.Policy reader: the whole
// cluster needs ManageCluster, a tenant page Read (node-disks ManageVolumes)
// on each server it shows.
var (
	_ = define(api.NodeSummaryMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.NodeObservationQuery) (control.NodeSummaryPage, string) {
		return observe(ctx, s, view, func(now int64, reports []observability.Report, waiting []string) (control.NodeSummaryPage, error) {
			page, err := s.Policy.NodeSummary(view.State, session, now, q.Tenant, q.Node, q.After, reports, !view.Local)
			for i := range page.Nodes {
				page.Nodes[i].Waiting = slices.Contains(waiting, page.Nodes[i].Node)
			}
			return page, err
		})
	})
	_ = define(api.NodeDisksMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.NodeObservationQuery) (control.NodeDisksPage, string) {
		return observe(ctx, s, view, func(now int64, reports []observability.Report, waiting []string) (control.NodeDisksPage, error) {
			return s.Policy.NodeDisks(view.State, session, now, q.Tenant, q.Node, q.After, reports)
		})
	})
	_ = define(api.NodeTenantUsageMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.NodeTenantUsageQuery) (control.NodeTenantPage, string) {
		return observe(ctx, s, view, func(now int64, reports []observability.Report, waiting []string) (control.NodeTenantPage, error) {
			return s.Policy.NodeTenantUsage(view.State, session, now, q.Node, q.After, reports)
		})
	})
	_ = define(api.MeshLinksMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.NodeObservationQuery) (control.MeshLinksPage, string) {
		return observe(ctx, s, view, func(now int64, reports []observability.Report, waiting []string) (control.MeshLinksPage, error) {
			return s.Policy.MeshLinks(view.State, session, now, q.Tenant, q.Node, q.After, reports)
		})
	})
)

// observe loads the local authenticated measurements and runs one page reader.
func observe[R any](ctx context.Context, s Service, view cluster.View, read func(int64, []observability.Report, []string) (R, error)) (R, string) {
	var zero R
	if s.NodeObservations == nil {
		return zero, "unavailable"
	}
	reports, waiting, err := s.NodeObservations(ctx, view)
	if err != nil {
		return zero, "unavailable"
	}
	page, err := read(time.Now().Unix(), reports, waiting)
	switch {
	case err == nil:
		return page, "ok"
	case errors.Is(err, access.ErrDenied) || errors.Is(err, access.ErrInvalid):
		return zero, "denied"
	case errors.Is(err, access.ErrConflict):
		return zero, "conflict"
	}
	return zero, "unavailable"
}

// Keep the callback typed at the ownership boundary: Runtime loads local
// authenticated measurements, control owns authorization/public projections.
// The second result names the servers that did not answer in time; their
// reports may be missing or old, and views show them as waiting ("대기 중").
type NodeObservations func(context.Context, cluster.View) ([]observability.Report, []string, error)

// StoredObservations reads the reports this server already has.
type StoredObservations func(context.Context, cluster.View) ([]observability.Report, error)

// appStepFailures lists the steps of one app that servers report they fail
// on: the server, the step and a fixed code. The error text stays in that
// server's log.
func (s Service) appStepFailures(ctx context.Context, view cluster.View, tenant, app string) []string {
	if s.NodeObservations == nil || tenant == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	reports, _, err := s.NodeObservations(ctx, view)
	if err != nil {
		return nil
	}
	return appStepFailureLines(reports, uint64(time.Now().UnixMilli()), tenant, app)
}

func (s Service) appWaitReasons(ctx context.Context, view cluster.View, tenant, app string, waiting []string, images *imageWaiting) []string {
	if s.NodeObservations == nil || tenant == "" {
		return waiting
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	reports, _, err := s.NodeObservations(ctx, view)
	if err != nil {
		return waiting
	}
	return appWaitReasons(waiting, reports, uint64(time.Now().UnixMilli()), tenant, app, images)
}

func (s Service) restartWaiting(ctx context.Context, view cluster.View, tenant, app, key string) string {
	if s.NodeObservations == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	reports, _, err := s.NodeObservations(ctx, view)
	if err != nil {
		return ""
	}
	return restartWaiting(reports, uint64(time.Now().UnixMilli()), tenant, app, key)
}

// fillVolumeWaits adds to each app of tenant what its servers report about
// its volumes' disks. Rows of other tenants are never read into items.
func (s Service) fillVolumeWaits(ctx context.Context, view cluster.View, tenant string, items []control.AppView) {
	if s.StoredObservations == nil || tenant == "" || len(items) == 0 {
		return
	}
	// The app list is read often: a server that does not answer must not
	// slow it, and rows one round old are good enough.
	reports, err := s.StoredObservations(ctx, view)
	if err != nil {
		return
	}
	now := uint64(time.Now().UnixMilli())
	for i := range items {
		items[i].VolumeWaits = volumeWaitLines(reports, now, tenant, items[i].App)
	}
}

func volumeWaitLines(reports []observability.Report, now uint64, tenant, app string) []string {
	var out []string
	for _, r := range reports {
		if r.Host == nil || !access.FreshMillis(r.At, now, observability.MaxAge) {
			continue
		}
		for _, w := range r.Host.VolumeWaits {
			if w.Tenant != tenant || w.App != app || len(out) >= 8 {
				continue
			}
			var why string
			switch w.Code {
			case observability.VolumeRemoved:
				why = "its disk is not there; the service still runs, reads and writes fail"
			case observability.VolumeBack:
				service, _, _ := strings.Cut(w.Task, "/")
				why = "its disk is back; run `sfcli app restart " + app + " " + service + "`"
			default:
				continue
			}
			out = append(out, fmt.Sprintf("volume %s (server %s, task %s): %s", w.Volume, r.Node, w.Task, why))
		}
	}
	return out
}

func appStepFailureLines(reports []observability.Report, now uint64, tenant, app string) []string {
	var out []string
	for _, r := range reports {
		if r.Host == nil || r.Host.Unready == nil || !access.FreshMillis(r.At, now, observability.MaxAge) {
			continue
		}
		for _, c := range r.Host.Unready.Causes {
			if c.Tenant != tenant || c.App != app || len(out) >= 8 {
				continue
			}
			why := c.Code
			if why == "" {
				why = "no code; the server's log has why"
			}
			step := c.Task
			if step == "" {
				step = c.Step
			}
			out = append(out, fmt.Sprintf("server %s fails on step %s: %s", r.Node, step, why))
		}
	}
	return out
}

// tunnelWaits lists, for a deploy that waits, the tenant's own TUN networks a
// server reports it cannot open yet. Other tenants' rows are never included.
func (s Service) tunnelWaits(ctx context.Context, view cluster.View, tenant string) []string {
	if s.NodeObservations == nil || tenant == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	reports, _, err := s.NodeObservations(ctx, view)
	if err != nil {
		return nil
	}
	now := uint64(time.Now().UnixMilli())
	var out []string
	for _, r := range reports {
		if r.Host == nil || !access.FreshMillis(r.At, now, observability.MaxAge) {
			continue
		}
		for _, w := range r.Host.TunnelWaits {
			if w.Tenant == tenant && len(out) < 8 {
				out = append(out, fmt.Sprintf("server %s cannot open TUN network %s: %s", r.Node, w.Network, w.Reason))
			}
		}
	}
	return out
}

// addStartTries puts into the apps of tenant what servers report about the
// containers the engine stopped. A server that reports nothing adds nothing.
func (s Service) addStartTries(ctx context.Context, view cluster.View, tenant string, items []control.AppView) {
	if s.NodeObservations == nil || len(items) == 0 || !s.Engine.ClusterFeatures().Has(buildinfo.AppStartTriesV1) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	reports, _, err := s.NodeObservations(ctx, view)
	if err != nil {
		return
	}
	startTriesOf(reports, uint64(time.Now().UnixMilli()), tenant, items)
}

func startTriesOf(reports []observability.Report, now uint64, tenant string, items []control.AppView) {
	for _, r := range reports {
		if r.Host == nil || r.Host.StartTries == nil || !access.FreshMillis(r.At, now, observability.MaxAge) {
			continue
		}
		for _, t := range r.Host.StartTries.Rows {
			if t.Tenant != tenant {
				continue
			}
			for i := range items {
				if items[i].App == t.App {
					items[i].StartTries = append(items[i].StartTries, t)
				}
			}
		}
	}
}
