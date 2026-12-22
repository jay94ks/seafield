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
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// NodeRemovePlan reads the same reducer-owned blockers used by remove-node.
// Reading it neither reserves removal nor turns the result into a permission:
// the original signed change still checks exact Expected and Epoch at commit.
func (c Client) NodeRemovePlan(ctx context.Context, peer sfcp.Peer, session access.Session, node string) (control.NodeRemovePlan, error) {
	if !lifecycle.ValidID(node) {
		return control.NodeRemovePlan{}, access.ErrInvalid
	}
	plan, err := call(ctx, c, peer, session, api.NodeRemovePlanMethod, api.NodeQuery{Node: node})
	if err != nil {
		return control.NodeRemovePlan{}, err
	}
	if plan.Node != node || plan.Schema != 1 {
		return control.NodeRemovePlan{}, sfcp.ErrAdmission
	}
	return plan, nil
}

func (c Client) NodeDemotePlan(ctx context.Context, peer sfcp.Peer, session access.Session, node string) (control.NodeVotingPlan, error) {
	if !lifecycle.ValidID(node) {
		return control.NodeVotingPlan{}, access.ErrInvalid
	}
	plan, err := call(ctx, c, peer, session, api.NodeDemotePlanMethod, api.NodeQuery{Node: node})
	if err != nil {
		return control.NodeVotingPlan{}, err
	}
	if plan.Node != node || plan.Schema != 1 {
		return control.NodeVotingPlan{}, sfcp.ErrAdmission
	}
	return plan, nil
}

var (
	_ = define(api.NodeRemovePlanMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.NodeQuery) (control.NodeRemovePlan, string) {
		if !s.manageCluster(view, session) {
			return control.NodeRemovePlan{}, "denied"
		}
		plan, err := s.Policy.PlanNodeRemoval(view.State, session, time.Now().Unix(), q.Node)
		notMember(ctx, err, q.Node)
		if err == nil && len(plan.Blockers) == 0 {
			plan.Holders = s.holders(ctx, view, q.Node)
		}
		return plan, planCode(err)
	})
	_ = define(api.NodeDemotePlanMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.NodeQuery) (control.NodeVotingPlan, string) {
		if !s.manageCluster(view, session) {
			return control.NodeVotingPlan{}, "denied"
		}
		plan, err := s.Policy.PlanNodeDemotion(view.State, session, time.Now().Unix(), q.Node)
		if err == nil && len(plan.Blockers) == 0 {
			plan.Holders = s.holders(ctx, view, q.Node)
		}
		return plan, planCode(err)
	})
)

// planCode maps a Policy read error: ErrDenied and ErrInvalid both answer
// "denied", because an invalid that comes from a target the session cannot
// see would tell it the target exists; any other error is a state this
// server could not read ("unavailable").
func planCode(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, access.ErrDenied) || errors.Is(err, access.ErrInvalid):
		return "denied"
	}
	return "unavailable"
}

// holders collects the holder evidence of taking node away. A failure leaves it
// out: the operation is then refused by the reducer with the holder reason, which
// is the truthful answer.
func (s Service) holders(ctx context.Context, view cluster.View, node string) *control.HolderEvidence {
	if s.HolderEvidence == nil {
		return nil
	}
	ev, err := s.HolderEvidence(ctx, view, node)
	if err != nil {
		logsub.Changed(logsub.Engine, "holder-evidence/"+node, "node %s: holder receipts could not be collected: %v", node, err)
		return nil
	}
	logsub.ClearChanged(logsub.Engine, "holder-evidence/"+node)
	return ev
}
