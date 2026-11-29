// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"

	"github.com/jay94ks/seafield/internal/sfcp"
)

// ExternalRegistryBindPlanMethod: the policy planner authorizes the bind.
var _ = define(api.ExternalRegistryBindPlanMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, q api.ExternalRegistryBindQuery) (control.ExternalRegistryBindPlan, string) {
	plan, err := s.Policy.PlanExternalRegistryBind(view.State, session, time.Now().Unix(), q.Tenant, q.Query.ID, q.Query.Node)
	if err != nil {
		return control.ExternalRegistryBindPlan{}, "denied"
	}
	return plan, "ok"
})

func (c Client) PlanExternalRegistryBind(ctx context.Context, peer sfcp.Peer, session access.Session, tenant string, q control.ExternalRegistryBindQuery) (control.ExternalRegistryBindPlan, error) {
	plan, err := call(ctx, c, peer, session, api.ExternalRegistryBindPlanMethod, api.ExternalRegistryBindQuery{Tenant: tenant, Query: q})
	if err == nil && (plan.Cluster != c.Cluster || !plan.Valid(session, tenant, q)) {
		return control.ExternalRegistryBindPlan{}, sfcp.ErrFrame
	}
	return plan, err
}
