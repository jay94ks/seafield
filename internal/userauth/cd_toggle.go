// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"github.com/jay94ks/seafield/internal/userauth/api"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/sfcp"
)

func (c Client) PlanCDToggle(ctx context.Context, peer sfcp.Peer, session access.Session, tenant string, q control.CDToggleQuery) (control.CDTogglePlan, error) {
	var out control.CDTogglePlan
	if tenant == "" || !q.Valid() {
		return out, sfcp.ErrAdmission
	}
	plan, err := call(ctx, c, peer, session, api.CDTogglePlanMethod, api.CDTogglePlanQuery{Tenant: tenant, Toggle: q})
	if err != nil {
		return out, err
	}
	p := &plan
	if p.Schema != 1 || p.Tenant != tenant || p.App != q.App || p.Action != q.Action || p.Expected == 0 || p.Epoch == 0 || p.WouldPause != (q.Action == "pause-app-cd") || !p.PreservesOriginal {
		return out, sfcp.ErrFrame
	}
	return *p, nil
}
