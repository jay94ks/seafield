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

var (
	_ = define(api.RegistriesMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, q api.RegistryPageQuery) (api.RegistriesPage, string) {
		book, err := s.Policy.Registries(view.State)
		if err != nil {
			return api.RegistriesPage{}, "unavailable"
		}
		// RegistryPage itself requires the system administrator for "".
		if q.Tenant != "" && !s.mayAny(view, session, q.Tenant, access.Read, access.ManageRegistry) {
			return api.RegistriesPage{}, "denied"
		}
		out := api.RegistriesPage{RootRevision: view.State.Object(control.RegistriesKey).Revision, Revision: book.Revision, MaintenanceRootRevision: view.State.Object(control.RegistryMaintenanceKey).Revision}
		if out.Items, out.Next, err = s.Policy.RegistryPage(view.State, session, time.Now().Unix(), q.Tenant, q.After); err != nil {
			return api.RegistriesPage{}, "denied"
		}
		if q.Tenant != "" {
			record, err := s.Policy.TenantRegistrySources(view.State, q.Tenant)
			if err != nil {
				return api.RegistriesPage{}, "unavailable"
			}
			out.SourcesRevision = record.Revision
		}
		return out, "ok"
	})
	_ = define(api.ExternalRegistriesMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, q api.RegistryPageQuery) (api.ExternalRegistriesPage, string) {
		// ExternalRegistryPage itself requires ManageCluster for "", the
		// cluster page that also counts the tenants that turned each off.
		if q.Tenant != "" && !s.mayAny(view, session, q.Tenant, access.Read, access.ManageRegistry) {
			return api.ExternalRegistriesPage{}, "denied"
		}
		out := api.ExternalRegistriesPage{RootRevision: view.State.Object(control.ExternalRegistriesKey).Revision}
		var err error
		if out.Items, out.Next, err = s.Policy.ExternalRegistryPage(view.State, session, time.Now().Unix(), q.Tenant, q.After); err != nil {
			return api.ExternalRegistriesPage{}, "denied"
		}
		if q.Tenant != "" {
			record, err := s.Policy.TenantRegistrySources(view.State, q.Tenant)
			if err != nil {
				return api.ExternalRegistriesPage{}, "unavailable"
			}
			out.SourcesRevision = record.Revision
		}
		return out, "ok"
	})
)

func (c Client) RegistryPage(ctx context.Context, target sfcp.Peer, session access.Session, tenant, after string) (api.RegistriesPage, error) {
	return call(ctx, c, target, session, api.RegistriesMethod, api.RegistryPageQuery{Tenant: tenant, After: after})
}

func (c Client) ExternalRegistryPage(ctx context.Context, target sfcp.Peer, session access.Session, tenant, after string) (api.ExternalRegistriesPage, error) {
	return call(ctx, c, target, session, api.ExternalRegistriesMethod, api.RegistryPageQuery{Tenant: tenant, After: after})
}
