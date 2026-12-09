// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"errors"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"time"

	"github.com/jay94ks/seafield/internal/access"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// accountCatalog is the catalog and the session's issuer policy, or false.
func (s Service) accountCatalog(view cluster.View, session access.Session) (access.Catalog, access.Issuer, bool) {
	c, err := s.Policy.Catalog(view.State)
	if err != nil {
		return access.Catalog{}, access.Issuer{}, false
	}
	return c, s.Policy.Issuer(session.Issuer), true
}

// systemAdmin is the catalog when the session may manage the cluster now.
func (s Service) systemAdmin(view cluster.View, session access.Session) (access.Catalog, bool) {
	c, issuer, ok := s.accountCatalog(view, session)
	if !ok || c.AuthorizeSession(session, s.Policy.Cluster, issuer, time.Now().Unix(), "", access.ManageCluster, "") != nil {
		return access.Catalog{}, false
	}
	return c, true
}

func pageRefusal(err error) string {
	if errors.Is(err, access.ErrConflict) {
		return "conflict"
	}
	return "denied"
}

var (
	_ = define(api.UsersMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, q api.PageQuery) (api.UsersReply, string) {
		c, ok := s.systemAdmin(view, session)
		if !ok {
			return api.UsersReply{}, "denied"
		}
		users, next, err := c.UsersPage(session.User, q.After)
		if err != nil {
			return api.UsersReply{}, pageRefusal(err)
		}
		return api.UsersReply{Users: users, Next: next, Revision: c.Revision()}, "ok"
	})
	_ = define(api.TenantMembersMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, q api.TenantPageQuery) (api.TenantMembersReply, string) {
		c, issuer, ok := s.accountCatalog(view, session)
		if !ok || c.AuthorizeSession(session, s.Policy.Cluster, issuer, time.Now().Unix(), q.Tenant, access.ManageMembers, "") != nil {
			return api.TenantMembersReply{}, "denied"
		}
		members, allowed, next, err := c.TenantMembersPage(session.User, q.Tenant, q.After)
		if err != nil {
			return api.TenantMembersReply{}, pageRefusal(err)
		}
		tenant, _ := c.Tenant(q.Tenant)
		return api.TenantMembersReply{Tenant: q.Tenant, Members: members, AllowedNodes: allowed, Next: next, TenantRevision: tenant.Revision, Revision: c.Revision()}, "ok"
	})
	_ = define(api.MyCredentialsMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, _ api.NoParams) (access.PublicUser, string) {
		c, _, ok := s.accountCatalog(view, session)
		if !ok {
			return access.PublicUser{}, "denied"
		}
		u, ok := c.User(session.User)
		if !ok {
			return access.PublicUser{}, "denied"
		}
		return access.PublicUserOf(u), "ok"
	})
	_ = define(api.UserCredentialsMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.UserCredentialsQuery) (access.User, string) {
		c, ok := s.systemAdmin(view, session)
		if !ok {
			return access.User{}, "denied"
		}
		u, exists := c.Username(q.Username)
		if !exists {
			// Only a system administrator reaches here, who may list users.
			refuseBecause(ctx, api.Refusal{Code: api.RefuseNotFound, Reason: "no user has this name (sfcli user list)", Target: &api.RefusalTarget{Kind: "user", Name: q.Username}})
			return access.User{}, "denied"
		}
		return u, "ok"
	})
	_ = define(api.NodeCLIPolicyMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, _ api.NoParams) (access.NodeCLIPolicy, string) {
		c, ok := s.systemAdmin(view, session)
		if !ok {
			return access.NodeCLIPolicy{}, "denied"
		}
		return c.NodeCLI(), "ok"
	})
	_ = define(api.TenantRetirementMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, q api.TenantPageQuery) (control.TenantRetirementStatus, string) {
		if _, ok := s.systemAdmin(view, session); !ok {
			return control.TenantRetirementStatus{}, "denied"
		}
		status, err := s.Policy.TenantRetirementStatus(view.State, q.Tenant, q.After)
		if err != nil {
			return control.TenantRetirementStatus{}, "unavailable"
		}
		return status, "ok"
	})
)

// Users reads one page of public account records (system administrator).
func (c Client) Users(ctx context.Context, peer sfcp.Peer, session access.Session, after string) (api.UsersReply, error) {
	return call(ctx, c, peer, session, api.UsersMethod, api.PageQuery{After: after})
}

// TenantMembers reads one page of a tenant's members (ManageMembers).
func (c Client) TenantMembers(ctx context.Context, peer sfcp.Peer, session access.Session, tenant, after string) (api.TenantMembersReply, error) {
	r, err := call(ctx, c, peer, session, api.TenantMembersMethod, api.TenantPageQuery{Tenant: tenant, After: after})
	if err == nil && r.Tenant != tenant {
		return api.TenantMembersReply{}, sfcp.ErrFrame
	}
	return r, err
}

// MyCredentials reads the session's own public account record.
func (c Client) MyCredentials(ctx context.Context, peer sfcp.Peer, session access.Session) (access.PublicUser, error) {
	u, err := call(ctx, c, peer, session, api.MyCredentialsMethod, api.NoParams{})
	if err == nil && u.ID != session.User {
		return access.PublicUser{}, sfcp.ErrFrame
	}
	return u, err
}

// UserCredentials reads a single owned public account record for a system
// administrator. Username selects the target, not the current actor/session.
func (c Client) UserCredentials(ctx context.Context, peer sfcp.Peer, session access.Session, username string) (access.User, error) {
	u, err := call(ctx, c, peer, session, api.UserCredentialsMethod, api.UserCredentialsQuery{Username: username})
	if err == nil && u.Username != username {
		return access.User{}, sfcp.ErrFrame
	}
	return u, err
}

// NodeCLIPolicy reads whether node-local CLI operation is blocked.
func (c Client) NodeCLIPolicy(ctx context.Context, peer sfcp.Peer, session access.Session) (access.NodeCLIPolicy, error) {
	return call(ctx, c, peer, session, api.NodeCLIPolicyMethod, api.NoParams{})
}

// TenantRetirement is an authenticated system-admin observation, including
// a Deleted tombstone. It never creates or resumes a deletion.
func (c Client) TenantRetirement(ctx context.Context, peer sfcp.Peer, session access.Session, tenant, after string) (control.TenantRetirementStatus, error) {
	return call(ctx, c, peer, session, api.TenantRetirementMethod, api.TenantPageQuery{Tenant: tenant, After: after})
}
