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

// TenantDomainsMethod lets a tenant user (read, deploy or routes on that
// tenant) see its own domains; the whole list stays system-admin only
// (certificates). devel/design/tenant-domains.md.
var _ = define(api.TenantDomainsMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, q api.TenantDomainsQuery) (api.TenantDomainsReply, string) {
	if !s.mayAny(view, session, q.Tenant, access.Read, access.Deploy, access.ManageRoutes) {
		return api.TenantDomainsReply{}, "denied"
	}
	users, err := s.Policy.Catalog(view.State)
	if err != nil {
		return api.TenantDomainsReply{}, "unavailable"
	}
	c, err := s.Policy.Certificates(view.State)
	if err != nil {
		return api.TenantDomainsReply{}, "unavailable"
	}
	out := api.TenantDomainsReply{Revision: c.Revision, RootRevision: view.State.Object(control.CertificatesKey).Revision}
	for _, d := range c.TenantDomains(q.Tenant) {
		if control.DomainTenant(users, d) == q.Tenant {
			out.Domains = append(out.Domains, d)
		}
	}
	return out, "ok"
})

func (c Client) QueryTenantDomains(ctx context.Context, target sfcp.Peer, session access.Session, tenant string) (api.TenantDomainsReply, error) {
	return call(ctx, c, target, session, api.TenantDomainsMethod, api.TenantDomainsQuery{Tenant: tenant})
}

var _ = define(api.HostRequestsMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, q api.HostRequestsQuery) (api.HostRequestsReply, string) {
	if q.Tenant == "" {
		if s.Policy.CertificateAllowed(view.State, session, time.Now().Unix(), "certificates") != nil {
			return api.HostRequestsReply{}, "denied"
		}
	} else if !s.mayAny(view, session, q.Tenant, access.Read, access.Deploy, access.ManageRoutes) {
		return api.HostRequestsReply{}, "denied"
	}
	rows, revision, err := s.Policy.HostRequests(view.State, q.Tenant)
	if err != nil {
		return api.HostRequestsReply{}, "unavailable"
	}
	return api.HostRequestsReply{Revision: revision, Requests: rows, RootRevision: view.State.Object(control.CertificatesKey).Revision}, "ok"
})

func (c Client) QueryHostRequests(ctx context.Context, target sfcp.Peer, session access.Session, tenant string) (api.HostRequestsReply, error) {
	return call(ctx, c, target, session, api.HostRequestsMethod, api.HostRequestsQuery{Tenant: tenant})
}

// TenantCertificatesMethod: a tenant user (read, deploy or routes) reads the
// certificates serving its own domains and approved hosts. Uploads, ACME and
// keys stay system-admin only.
var _ = define(api.TenantCertificatesMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, q api.TenantDomainsQuery) (api.TenantCertificatesReply, string) {
	if !s.mayAny(view, session, q.Tenant, access.Read, access.Deploy, access.ManageRoutes) {
		return api.TenantCertificatesReply{}, "denied"
	}
	rows, revision, err := s.Policy.TenantCertificates(view.State, q.Tenant, time.Now().Unix())
	if err != nil {
		return api.TenantCertificatesReply{}, "unavailable"
	}
	return api.TenantCertificatesReply{Revision: revision, Certificates: rows, RootRevision: view.State.Object(control.CertificatesKey).Revision}, "ok"
})

func (c Client) QueryTenantCertificates(ctx context.Context, target sfcp.Peer, session access.Session, tenant string) (api.TenantCertificatesReply, error) {
	return call(ctx, c, target, session, api.TenantCertificatesMethod, api.TenantDomainsQuery{Tenant: tenant})
}
