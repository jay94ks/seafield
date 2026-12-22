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

// VPNMethod reads the virtual apps and the client addresses reserved in them
// from this server's view (both are committed Raft books). A system
// administrator reads every tenant; anyone else names a tenant they may read
// and sees the apps of it and their own addresses only.
var _ = define(api.VPNMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, q control.VPNQuery) (control.VPNPage, string) {
	c, issuer, ok := s.accountCatalog(view, session)
	if !ok {
		return control.VPNPage{}, "unavailable"
	}
	now := time.Now().Unix()
	all := c.AuthorizeSession(session, s.Policy.Cluster, issuer, now, "", access.ManageCluster, "") == nil
	own := !all && q.Tenant == ""
	if !all && !own && c.AuthorizeSession(session, s.Policy.Cluster, issuer, now, q.Tenant, access.Read, "") != nil {
		return control.VPNPage{}, "denied"
	}
	apps, err := s.Policy.VirtualApps(view.State)
	if err != nil {
		return control.VPNPage{}, "unavailable"
	}
	addresses, err := s.Policy.VPNAddresses(view.State)
	if err != nil {
		return control.VPNPage{}, "unavailable"
	}
	if own {
		// Without a tenant a reader sees nothing of the tenants' declarations,
		// only the addresses their own keys hold (a revoke gives them back).
		apps.Apps, addresses.Pools = nil, nil
	}
	return control.VPNPageOf(apps, addresses, q, all, session.User), "ok"
})

// VPN reads the virtual apps and the reserved client addresses.
func (c Client) VPN(ctx context.Context, peer sfcp.Peer, session access.Session, q control.VPNQuery) (control.VPNPage, error) {
	if !q.Valid() {
		return control.VPNPage{}, sfcp.ErrAdmission
	}
	page, err := call(ctx, c, peer, session, api.VPNMethod, q)
	if err != nil {
		return control.VPNPage{}, err
	}
	if page.Schema != 1 {
		return control.VPNPage{}, sfcp.ErrFrame
	}
	for _, a := range page.Apps {
		if q.Tenant != "" && a.Tenant != q.Tenant {
			return control.VPNPage{}, sfcp.ErrFrame
		}
	}
	for _, a := range page.Addresses {
		if q.Tenant != "" && a.Tenant != q.Tenant {
			return control.VPNPage{}, sfcp.ErrFrame
		}
	}
	return page, nil
}
