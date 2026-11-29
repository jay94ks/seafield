// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"errors"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/sfcp"
)

var (
	_ = define(api.CompactPlanMethod, false, func(_ context.Context, s Service, view cluster.View, session access.Session, q api.CompactPlanQuery) (control.CompactPlanPage, string) {
		if !s.manageCluster(view, session) {
			return control.CompactPlanPage{}, "denied"
		}
		page, err := s.Policy.CompactPlanPage(view.State, session, time.Now().Unix(), q.CompactQuery())
		return page, compactCode(err)
	})
	_ = define(api.CompactStatusMethod, false, func(_ context.Context, s Service, view cluster.View, session access.Session, q api.CompactStatusQuery) (control.CompactStatusPage, string) {
		if !s.manageCluster(view, session) {
			return control.CompactStatusPage{}, "denied"
		}
		page, err := s.Policy.CompactStatusPage(view.State, session, time.Now().Unix(), q.CompactQuery())
		return page, compactCode(err)
	})
)

func compactCode(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, access.ErrDenied):
		return "denied"
	case errors.Is(err, access.ErrConflict):
		return refuse("conflict", "COMPACT_VIEW_CHANGED")
	}
	return "unavailable"
}

func (c Client) CompactPlan(ctx context.Context, peer sfcp.Peer, session access.Session, selection control.CompactSelection) (control.CompactPlan, error) {
	plan := control.CompactPlan{Schema: 1, Cluster: c.Cluster, Selection: selection}
	q := api.CompactPlanQuery{Selection: selection}
	total := 0
	for pages := 0; pages < 16; pages++ {
		page, err := c.CompactPlanPage(ctx, peer, session, q)
		if err != nil {
			return control.CompactPlan{}, err
		}
		if page.Schema != 1 || page.Cluster != c.Cluster || page.Total < 1 || page.Total > 1024 || len(page.Nodes) == 0 || len(page.Nodes) > 64 || total != 0 && page.Total != total || plan.Target != ([32]byte{}) && plan.Target != page.Target {
			return control.CompactPlan{}, sfcp.ErrFrame
		}
		total = page.Total
		plan.Target = page.Target
		plan.Nodes = append(plan.Nodes, page.Nodes...)
		if page.Next == "" {
			if len(plan.Nodes) != total || !plan.Valid() {
				return control.CompactPlan{}, sfcp.ErrFrame
			}
			return plan, nil
		}
		if page.Next == q.After {
			return control.CompactPlan{}, sfcp.ErrFrame
		}
		q.After = page.Next
	}
	return control.CompactPlan{}, sfcp.ErrFrame
}

// CompactPlanPage reads one preview page; CompactPlan collects and checks all.
func (c Client) CompactPlanPage(ctx context.Context, peer sfcp.Peer, session access.Session, q api.CompactPlanQuery) (control.CompactPlanPage, error) {
	return call(ctx, c, peer, session, api.CompactPlanMethod, q)
}

func (c Client) CompactStatus(ctx context.Context, peer sfcp.Peer, session access.Session, q api.CompactStatusQuery) (control.CompactStatusPage, error) {
	if !q.Valid() {
		return control.CompactStatusPage{}, sfcp.ErrAdmission
	}
	page, err := call(ctx, c, peer, session, api.CompactStatusMethod, q)
	if err != nil {
		return control.CompactStatusPage{}, err
	}
	if page.Schema != 1 || page.Cluster != c.Cluster || page.Summary.Operation != q.Operation || len(page.Nodes) > 4 || page.Summary.Total < 1 || page.Summary.Total > 1024 {
		return control.CompactStatusPage{}, sfcp.ErrFrame
	}
	return page, nil
}
