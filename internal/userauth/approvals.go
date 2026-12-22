// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// ApprovalsMethod: the approval items the reader may see, computed from the
// committed state (devel/design/approvals.md). A tenant read needs any
// permission in that tenant; the cluster read answers only system
// administrators with items.
var _ = define(api.ApprovalsMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, q api.ApprovalsQuery) (api.ApprovalsPage, string) {
	r := control.ApprovalReader{Session: session, At: time.Now().Unix()}
	var items []control.Approval
	var err error
	if q.Tenant == "" {
		items, err = s.Policy.ClusterApprovals(view.State, r, q.Filter())
	} else {
		if !s.mayAny(view, session, q.Tenant, access.Read, access.Deploy, access.ManageRoutes, access.ManageNetwork, access.ManageCD) {
			return api.ApprovalsPage{}, "denied"
		}
		items, err = s.Policy.TenantApprovals(view.State, r, q.Tenant, q.Filter())
	}
	if err != nil {
		return api.ApprovalsPage{}, "unavailable"
	}
	out := api.ApprovalsPage{}
	for _, key := range []string{control.CertRecordsKey, control.ACMEResponderKey, control.PortPermitsKey, control.TransitPermitsKey, control.ResourcesKey, control.AppsKey, control.VaultKey, control.CatalogKey, control.NodeShellKey} {
		out.Revision = max(out.Revision, view.State.Object(key).Revision)
	}
	for _, a := range items {
		if a.Key() <= q.After {
			continue
		}
		if len(out.Items) == api.ApprovalsPageSize {
			out.Next = out.Items[len(out.Items)-1].Key()
			break
		}
		out.Items = append(out.Items, a)
	}
	return out, "ok"
})

func (c Client) QueryApprovals(ctx context.Context, target sfcp.Peer, session access.Session, q api.ApprovalsQuery) (api.ApprovalsPage, error) {
	return call(ctx, c, target, session, api.ApprovalsMethod, q)
}
