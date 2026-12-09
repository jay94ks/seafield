// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// NodeCleanupPlanMethod plans the cleanup of a removed server's records.
var _ = define(api.NodeCleanupPlanMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.NodeCleanupPlanQuery) (control.NodeCleanupPlan, string) {
	plan, err := s.Policy.PlanNodeCleanup(view.State, session, time.Now().Unix(), control.NodeCleanupQuery{Node: q.Node})
	if err != nil {
		target := &api.RefusalTarget{Kind: "node", Name: q.Node}
		switch {
		case errors.Is(err, access.ErrConflict):
			refuseBecause(ctx, api.Refusal{Code: api.RefuseNodeNotRemoved, Reason: "this server was not removed from the cluster; node remove it first (sfcli node remove)", Target: target})
		case errors.Is(err, access.ErrDenied) || errors.Is(err, access.ErrInvalid):
		default:
			// A plan that cannot be read says so instead of "unavailable".
			reason := "the records of this server could not be read to plan the cleanup: " + err.Error()
			if len(reason) > api.MaxRefusalReason {
				reason = reason[:api.MaxRefusalReason]
			}
			refuseBecause(ctx, api.Refusal{Code: api.RefuseCleanupPlanning, Reason: strings.ToValidUTF8(reason, ""), Target: target})
		}
		return control.NodeCleanupPlan{}, tunnelRefusal(err)
	}
	return plan, "ok"
})

func (c Client) NodeCleanupPlan(ctx context.Context, peer sfcp.Peer, session access.Session, node string) (control.NodeCleanupPlan, error) {
	p, err := call(ctx, c, peer, session, api.NodeCleanupPlanMethod, api.NodeCleanupPlanQuery{Node: node})
	if err != nil {
		return control.NodeCleanupPlan{}, err
	}
	if !p.Valid() || p.Cluster != c.Cluster || p.Node != node {
		return control.NodeCleanupPlan{}, sfcp.ErrFrame
	}
	return p, nil
}
