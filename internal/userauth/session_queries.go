// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"slices"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"

	"github.com/jay94ks/seafield/internal/sfcp"
)

// whoamiRoots are the books whose root revision whoami reports.
var whoamiRoots = []string{
	control.CatalogKey, control.AppsKey, control.ResourcesKey, control.VolumesKey, control.VaultKey,
	control.LifecycleKey, control.RegistriesKey, control.ExternalRegistriesKey, control.RegistryMaintenanceKey,
	control.ImageBuildKey, control.ImageCacheKey, control.NodeStorageKey, control.StorageKey,
	control.CertificatesKey, control.TransitPermitsKey, control.ProviderAccountsKey, control.VPSKey, control.OwnedVPSKey, control.IngressManagementKey, control.CompactKey,
	control.ClusterBackupKey, control.TunnelReconnectKey, control.MembersKey, control.NodeShellKey, control.DNSUpstreamsKey,
	control.DiagnosticsReadKey, control.RootGrantsKey, control.EgressKey, control.TenantRegistrySourcesKey,
	control.ClusterFirewallKey, control.VolumeSharesKey, control.ImageMergeKey, control.IngressTreeKey, control.BackupStoresKey, control.VPNAddressesKey, control.VirtualAppsKey, control.DNSRecordsKey, control.NodeCleanupsKey,
}

// rootsOf reads each book's root revision from the one committed view; it
// never loads or decodes a book.
func rootsOf(view cluster.View) map[string]uint64 {
	roots := make(map[string]uint64, len(whoamiRoots))
	for _, key := range whoamiRoots {
		roots[key] = view.State.Object(key).Revision
	}
	return roots
}

func (c Client) Whoami(ctx context.Context, target sfcp.Peer, session access.Session) (api.WhoamiReply, error) {
	r, _, err := c.WhoamiRoute(ctx, target, session)
	return r, err
}

// WhoamiRoute is Whoami that also says which server answered.
func (c Client) WhoamiRoute(ctx context.Context, target sfcp.Peer, session access.Session) (api.WhoamiReply, api.Route, error) {
	r, route, err := callRoute(ctx, c, target, session, api.WhoamiMethod, api.NoParams{})
	if err == nil && (r.User.ID != session.User || r.ModuleEpoch == 0) {
		return api.WhoamiReply{}, api.Route{}, sfcp.ErrFrame
	}
	return r, route, err
}

func (c Client) Tenants(ctx context.Context, target sfcp.Peer, session access.Session) (api.TenantsReply, error) {
	r, err := call(ctx, c, target, session, api.TenantsMethod, api.NoParams{})
	if err == nil && r.User.ID != session.User {
		return api.TenantsReply{}, sfcp.ErrFrame
	}
	return r, err
}

func (c Client) TenantSummaries(ctx context.Context, target sfcp.Peer, session access.Session, after string) (api.TenantSummariesReply, error) {
	return call(ctx, c, target, session, api.TenantSummariesMethod, api.TenantSummariesQuery{After: after})
}

func (c Client) SelectTenant(ctx context.Context, target sfcp.Peer, session access.Session, tenant string) (api.SelectTenantReply, error) {
	r, err := call(ctx, c, target, session, api.SelectTenantMethod, api.SelectTenantQuery{Tenant: tenant})
	if err == nil && (r.User.ID != session.User || r.Tenant != tenant) {
		return api.SelectTenantReply{}, sfcp.ErrFrame
	}
	return r, err
}

// sessionUser reads the session's account from the current catalog.
func (s Service) sessionUser(view cluster.View, session access.Session) (access.Catalog, api.UserView, bool) {
	c, err := s.Policy.Catalog(view.State)
	if err != nil {
		return access.Catalog{}, api.UserView{}, false
	}
	u, ok := c.User(session.User)
	return c, api.UserView{ID: u.ID, Username: u.Username, Revision: u.Revision, SystemAdmin: u.SystemAdmin}, ok
}

var (
	_ = define(api.WhoamiMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, _ api.NoParams) (api.WhoamiReply, string) {
		c, user, ok := s.sessionUser(view, session)
		if !ok {
			return api.WhoamiReply{}, "denied"
		}
		return api.WhoamiReply{User: user, ModuleEpoch: max(view.State.ModuleEpoch(), 1), Roots: rootsOf(view), Now: time.Now().UnixMilli(), ClockSkew: c.ClockSkew(), ClockRevision: c.Clock().Revision, Exportable: c.Exportable(), ExportRevision: c.Export().Revision, VPSCreateMinutes: uint32(c.VPS().CreateWait().Minutes()), VPSRevision: c.VPS().Revision, Access: new(c.Access()), LedgerRelease: s.Engine.ClusterFeatures().Has(buildinfo.StateLedgerReleaseV1)}, "ok"
	})
	_ = define(api.TenantsMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, _ api.NoParams) (api.TenantsReply, string) {
		c, user, ok := s.sessionUser(view, session)
		if !ok {
			return api.TenantsReply{}, "denied"
		}
		return s.tenantsOf(c, user, session, time.Now().Unix()), "ok"
	})
	_ = define(api.TenantSummariesMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, q api.TenantSummariesQuery) (api.TenantSummariesReply, string) {
		c, user, ok := s.sessionUser(view, session)
		if !ok {
			return api.TenantSummariesReply{}, "denied"
		}
		counts, err := s.Policy.TenantCounts(view.State)
		if err != nil {
			return api.TenantSummariesReply{}, "unavailable"
		}
		return s.tenantSummaries(c, user, session, time.Now().Unix(), q.After, counts), "ok"
	})
	_ = define(api.TenantSinceMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, _ api.NoParams) (api.TenantSinceReply, string) {
		c, user, ok := s.sessionUser(view, session)
		if !ok {
			return api.TenantSinceReply{}, "denied"
		}
		out := api.TenantSinceReply{Since: map[string]int64{}}
		for _, v := range s.tenantsOf(c, user, session, time.Now().Unix()).Tenants {
			if t, ok := c.Tenant(v.ID); ok && t.Since != 0 {
				out.Since[v.ID] = t.Since
			}
		}
		return out, "ok"
	})
	_ = define(api.SelectTenantMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, q api.SelectTenantQuery) (api.SelectTenantReply, string) {
		c, user, ok := s.sessionUser(view, session)
		if !ok {
			return api.SelectTenantReply{}, "denied"
		}
		return s.selectTenantOf(c, user, session, time.Now().Unix(), q.Tenant)
	})
)

// TenantSince reads which of the session's tenants were made under a used
// name, and when.
func (c Client) TenantSince(ctx context.Context, target sfcp.Peer, session access.Session) (map[string]int64, error) {
	r, err := call(ctx, c, target, session, api.TenantSinceMethod, api.NoParams{})
	return r.Since, err
}

// tenantsOf lists the tenants the session may read now, with the servers in
// each it may read. A system administrator manages every tenant.
func (s Service) tenantsOf(c access.Catalog, user api.UserView, session access.Session, now int64) api.TenantsReply {
	policy := s.Policy.Issuer(session.Issuer)
	out := api.TenantsReply{User: user, Tenants: []api.TenantView{}}
	for _, tenant := range c.VisibleTenants(user.ID) {
		if c.AuthorizeSession(session, s.Policy.Cluster, policy, now, tenant.ID, access.Read, "") != nil {
			continue
		}
		membership, _ := c.Membership(tenant.ID, user.ID)
		if user.SystemAdmin {
			membership.Role = access.Manager
		}
		out.Tenants = append(out.Tenants, api.TenantView{ID: tenant.ID, Revision: tenant.Revision, Role: membership.Role, AllowedNodes: s.readableNodes(c, session, now, tenant)})
	}
	return out
}

const tenantSummaryPage = 64

// tenantSummaries is one page of the tenants tenantsOf lists, with counts.
func (s Service) tenantSummaries(c access.Catalog, user api.UserView, session access.Session, now int64, after string, counts map[string]control.TenantCounts) api.TenantSummariesReply {
	members := map[string]int{}
	for _, m := range c.Memberships() {
		members[m.Tenant]++
	}
	out := api.TenantSummariesReply{Items: []api.TenantSummary{}}
	visible := s.tenantsOf(c, user, session, now).Tenants
	slices.SortFunc(visible, func(a, b api.TenantView) int { return strings.Compare(a.ID, b.ID) })
	for _, v := range visible {
		if v.ID <= after {
			continue
		}
		if len(out.Items) == tenantSummaryPage {
			out.Next = out.Items[len(out.Items)-1].ID
			break
		}
		t, _ := c.Tenant(v.ID)
		n := counts[v.ID]
		out.Items = append(out.Items, api.TenantSummary{ID: v.ID, Phase: t.Phase, Enabled: t.Enabled, Members: members[v.ID], Nodes: len(v.AllowedNodes), Apps: n.Apps, Networks: n.Networks, Volumes: n.Volumes})
	}
	return out
}

func (s Service) selectTenantOf(c access.Catalog, user api.UserView, session access.Session, now int64, id string) (api.SelectTenantReply, string) {
	if c.AuthorizeSession(session, s.Policy.Cluster, s.Policy.Issuer(session.Issuer), now, id, access.Read, "") != nil {
		return api.SelectTenantReply{}, "denied"
	}
	tenant, _ := c.Tenant(id)
	return api.SelectTenantReply{User: user, Tenant: id, Revision: tenant.Revision, AllowedNodes: s.readableNodes(c, session, now, tenant)}, "ok"
}

func (s Service) readableNodes(c access.Catalog, session access.Session, now int64, tenant access.Tenant) []string {
	nodes := []string{}
	for _, node := range tenant.AllowedNodes {
		if c.AuthorizeSession(session, s.Policy.Cluster, s.Policy.Issuer(session.Issuer), now, tenant.ID, access.Read, node) == nil {
			nodes = append(nodes, node)
		}
	}
	return nodes
}
