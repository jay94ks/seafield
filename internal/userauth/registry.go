// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"slices"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"

	"github.com/jay94ks/seafield/internal/registry"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// RegistryCredentialMethod issues a login for one registry. It is served only
// by servers that run workloads, since registries live there.
var _ = define(api.RegistryCredentialMethod, false, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.RegistryCredentialQuery) (api.RegistryCredential, string) {
	return s.registryCredential(ctx, view, session, q)
})

func (s Service) registryCredential(ctx context.Context, view cluster.View, session access.Session, q api.RegistryCredentialQuery) (api.RegistryCredential, string) {
	tenant := q.Tenant
	p, err := s.Policy.Current(view.State)
	if err != nil {
		return api.RegistryCredential{}, "denied"
	}
	book, err := p.Registries(view.State)
	if err != nil {
		return api.RegistryCredential{}, "denied"
	}
	entry, known := book.Entry(tenant, q.ID)
	if !known || entry.Deleted || !entry.Spec.Enabled || entry.Active == nil || entry.Active.Draining || entry.Active.SpecRevision != entry.Revision || entry.Active.Spec != entry.Spec {
		return api.RegistryCredential{}, "denied"
	}
	c, err := p.Catalog(view.State)
	if err != nil {
		return api.RegistryCredential{}, "denied"
	}
	now := time.Now().Unix()
	for _, action := range q.Actions {
		if action == "push" && p.RegistryPushAvailable(view.State, entry.Spec) != nil {
			return api.RegistryCredential{}, "conflict"
		}
		if action == "push" && c.OperationAllowed(session, "registry-push") != nil {
			return api.RegistryCredential{}, "denied"
		}
		if tenant == "" {
			if p.ClusterRegistryAllowed(c, session, action, now) != nil {
				return api.RegistryCredential{}, "denied"
			}
			continue
		}
		permission := access.ManageRegistry
		node := entry.Spec.Node
		if action == "pull" {
			permission = access.Deploy
			node = ""
		}
		err = c.AuthorizeSession(session, p.Cluster, p.Issuer(session.Issuer), now, tenant, permission, node)
		if action == "pull" && err != nil {
			err = c.AuthorizeSession(session, p.Cluster, p.Issuer(session.Issuer), now, tenant, access.ManageRegistry, entry.Spec.Node)
		}
		if err != nil {
			return api.RegistryCredential{}, "denied"
		}
	}
	grant := registry.Grant{Cluster: p.Cluster, Tenant: tenant, Registry: q.ID, Authority: entry.Spec.Authority, Repository: q.Repository, Actions: slices.Clone(q.Actions), Subject: registry.Subject{Session: &session}, IssuedAt: now, ExpiresAt: min(session.ExpiresAt, now+int64(entry.Spec.TokenSeconds))}
	credential, err := registry.IssueLogin(grant, s.Self.Private)
	if err != nil {
		return api.RegistryCredential{}, "denied"
	}
	if ctx.Err() != nil {
		return api.RegistryCredential{}, "unavailable"
	}
	return api.RegistryCredential{Credential: credential.Bytes(), Authority: entry.Spec.Authority, ExpiresAt: grant.ExpiresAt}, "ok"
}

func (c Client) RegistryCredential(ctx context.Context, target sfcp.Peer, session access.Session, q api.RegistryCredentialQuery) (api.RegistryCredential, error) {
	cred, err := call(ctx, c, target, session, api.RegistryCredentialMethod, q)
	if err == nil && (len(cred.Credential) == 0 || cred.Authority == "" || cred.ExpiresAt <= 0) {
		clear(cred.Credential)
		return api.RegistryCredential{}, sfcp.ErrFrame
	}
	return cred, err
}
