// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"slices"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"

	"github.com/jay94ks/seafield/internal/registry"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// RegistryCredentialMethod issues a login for one registry. It is served only
// by servers that run workloads, since registries live there. The server the
// client asked signs it itself: the client accepts only a credential signed
// by a server it pinned, and the Raft leader may be one it never pinned. The
// registry owner checks the grant again on its quorum view at token time.
var _ = defineLocal(define(api.RegistryCredentialMethod, false, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.RegistryCredentialQuery) (api.RegistryCredential, string) {
	return s.registryCredential(ctx, view, session, q)
}))

func (s Service) registryCredential(ctx context.Context, view cluster.View, session access.Session, q api.RegistryCredentialQuery) (api.RegistryCredential, string) {
	tenant := q.Tenant
	p, err := s.Policy.Current(view.State)
	if err != nil {
		return api.RegistryCredential{}, "unavailable"
	}
	book, err := p.Registries(view.State)
	if err != nil {
		return api.RegistryCredential{}, "unavailable"
	}
	c, err := p.Catalog(view.State)
	if err != nil {
		return api.RegistryCredential{}, "unavailable"
	}
	now := time.Now().Unix()
	entry, known := book.Entry(tenant, q.ID)
	known = known && !entry.Deleted
	check := registryCheck{Known: known}
	if known {
		check.Authorized = registryActionsAllowed(p, c, session, now, entry, q)
		check.NotRunning = registryNotRunning(entry)
		check.PushBlocked = slices.Contains(q.Actions, "push") && p.RegistryPushAvailable(view.State, entry.Spec) != nil
	} else {
		check.Readable = registryScopeReadable(p, c, session, now, tenant)
	}
	if code, why := check.verdict(); code != "ok" {
		if why != nil {
			why.Target = &api.RefusalTarget{Tenant: tenant, Kind: "registry", Name: q.ID}
			refuseBecause(ctx, *why)
		}
		return api.RegistryCredential{}, code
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

// registryCheck is what decides a registry login, in the order it is
// decided: permission first, so a session that may not use the registry
// learns nothing about it (refusal-reasons-todo.md rules 1, 3); then
// whether it runs; then whether push is open. A docker client never sees
// this answer: it talks to the registry's token endpoint
// (internal/app/registry_auth.go), which checks the same again.
type registryCheck struct {
	Known       bool   // the registry exists and is not deleted
	Readable    bool   // !Known: the session may pull from the scope
	Authorized  bool   // Known: every requested action is allowed
	NotRunning  string // Known: why it cannot serve now, "" when it can
	PushBlocked bool   // Known: push asked while maintenance runs
}

func (c registryCheck) verdict() (string, *api.Refusal) {
	switch {
	case !c.Known && c.Readable:
		return "denied", &api.Refusal{Code: api.RefuseNotFound, Reason: "this registry does not exist (sfcli registry list)"}
	case !c.Known, !c.Authorized:
		return "denied", nil
	case c.NotRunning != "":
		return "denied", &api.Refusal{Code: api.RefuseNotRunning, Reason: c.NotRunning}
	case c.PushBlocked:
		return "conflict", nil
	}
	return "ok", nil
}

// registryActionsAllowed is whether session may take every action of q on
// entry.
func registryActionsAllowed(p control.Policy, c access.Catalog, session access.Session, now int64, entry control.RegistryEntry, q api.RegistryCredentialQuery) bool {
	for _, action := range q.Actions {
		if action == "push" && c.OperationAllowed(session, "registry-push") != nil {
			return false
		}
		if q.Tenant == "" {
			if p.ClusterRegistryAllowed(c, session, action, now) != nil {
				return false
			}
			continue
		}
		permission := access.ManageRegistry
		node := entry.Spec.Node
		if action == "pull" {
			permission = access.Deploy
			node = ""
		}
		err := c.AuthorizeSession(session, p.Cluster, p.Issuer(session.Issuer), now, q.Tenant, permission, node)
		if action == "pull" && err != nil {
			err = c.AuthorizeSession(session, p.Cluster, p.Issuer(session.Issuer), now, q.Tenant, access.ManageRegistry, entry.Spec.Node)
		}
		if err != nil {
			return false
		}
	}
	return true
}

// registryScopeReadable is whether session may pull from registries of
// tenant ("" the cluster's): only then may it learn that one is missing.
func registryScopeReadable(p control.Policy, c access.Catalog, session access.Session, now int64, tenant string) bool {
	if tenant == "" {
		return p.ClusterRegistryAllowed(c, session, "pull", now) == nil
	}
	issuer := p.Issuer(session.Issuer)
	return c.AuthorizeSession(session, p.Cluster, issuer, now, tenant, access.Deploy, "") == nil || c.AuthorizeSession(session, p.Cluster, issuer, now, tenant, access.ManageRegistry, "") == nil
}

// registryNotRunning says why an existing registry cannot serve now, "" when
// it can: switched off, draining, or its spec not yet applied by its owner.
func registryNotRunning(entry control.RegistryEntry) string {
	switch {
	case !entry.Spec.Enabled:
		return "this registry is stopped (sfcli registry start)"
	case entry.Active == nil:
		return "this registry has not started on its server yet; wait until its status is running"
	case entry.Active.Draining:
		return "this registry is draining for removal"
	case entry.Active.SpecRevision != entry.Revision || entry.Active.Spec != entry.Spec:
		return "this registry's latest change is not applied on its server yet; wait until its status is running"
	}
	return ""
}

func (c Client) RegistryCredential(ctx context.Context, target sfcp.Peer, session access.Session, q api.RegistryCredentialQuery) (api.RegistryCredential, error) {
	cred, err := call(ctx, c, target, session, api.RegistryCredentialMethod, q)
	if err == nil && (len(cred.Credential) == 0 || cred.Authority == "" || cred.ExpiresAt <= 0) {
		clear(cred.Credential)
		return api.RegistryCredential{}, sfcp.ErrFrame
	}
	return cred, err
}
