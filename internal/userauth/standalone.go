// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"github.com/jay94ks/seafield/internal/userauth/api"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// StandalonePage reads one page of a tenant's standalone containers, or
// the one named.
func (c Client) StandalonePage(ctx context.Context, peer sfcp.Peer, session access.Session, tenant, name, after string) (api.StandalonesPage, error) {
	if name != "" {
		return call(ctx, c, peer, session, api.StandaloneGetMethod, api.StandaloneGetQuery{Tenant: tenant, Name: name})
	}
	return call(ctx, c, peer, session, api.StandaloneListMethod, api.StandaloneListQuery{Tenant: tenant, After: after})
}

// StandalonePlan names the typed finite-query alias of the same app compiler.
// Larger inputs use StreamAppPlan with the identical explicit owner field.
func (c Client) StandalonePlan(ctx context.Context, peer sfcp.Peer, session access.Session, tenant string, q control.AppPlanRequest) (control.AppPlanPart, error) {
	if q.Standalone == nil {
		return control.AppPlanPart{}, sfcp.ErrAdmission
	}
	return call(ctx, c, peer, session, api.StandalonePlanMethod, api.StandalonePlanQuery{Tenant: tenant, Plan: q})
}
