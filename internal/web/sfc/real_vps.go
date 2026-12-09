// SPDX-License-Identifier: Apache-2.0

package sfc

import (
	"context"
	"github.com/jay94ks/seafield/internal/userauth/api"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/nodeid"
	"github.com/jay94ks/seafield/internal/userauth"
	"github.com/jay94ks/seafield/internal/vps"
)

func (c *realConn) QueryVPS(ctx context.Context) (control.VPSPage, error) {
	return realCall(ctx, c, "vps", func(u userauth.Client, s access.Session) (control.VPSPage, error) {
		return u.QueryVPS(ctx, c.peer, s, control.VPSQuery{})
	})
}

func (c *realConn) QueryVPSStatus(ctx context.Context) (control.VPSStatus, error) {
	return realCall(ctx, c, "vps", func(u userauth.Client, s access.Session) (control.VPSStatus, error) {
		r, err := u.QueryVPSStatus(ctx, c.peer, s)
		if err != nil {
			return control.VPSStatus{}, err
		}
		return *r.Status, nil
	})
}

func (c *realConn) QueryVPSLogin(ctx context.Context, name string) (control.VPSLogin, error) {
	return realCall(ctx, c, "vps", func(u userauth.Client, s access.Session) (control.VPSLogin, error) {
		return u.QueryVPSLogin(ctx, c.peer, s, control.VPSServerQuery{Name: nodeid.Name(name)})
	})
}

func (c *realConn) RetryVPSJoin(ctx context.Context, name string) (control.VPSRetryJoin, error) {
	return realCall(ctx, c, "vps", func(u userauth.Client, s access.Session) (control.VPSRetryJoin, error) {
		return u.RetryVPSJoin(ctx, c.peer, s, control.VPSServerQuery{Name: nodeid.Name(name)})
	})
}

func (c *realConn) QueryVPSOffer(ctx context.Context, q control.VPSOfferQuery) (control.VPSOffer, error) {
	return realCall(ctx, c, "vps", func(u userauth.Client, s access.Session) (control.VPSOffer, error) {
		return u.QueryVPSOffer(ctx, c.peer, s, q)
	})
}

func (c *realConn) SealProviderCredential(ctx context.Context, in userauth.ProviderCredentialInput) (vps.SealedCredential, error) {
	return realCall(ctx, c, "provider-credential", func(u userauth.Client, s access.Session) (vps.SealedCredential, error) {
		return u.SealProviderCredential(ctx, c.peer, s, in)
	})
}

func (c *realConn) QueryOwnedVPS(ctx context.Context, status bool) (api.OwnedVPSReply, error) {
	return realCall(ctx, c, "owned-vps", func(u userauth.Client, s access.Session) (api.OwnedVPSReply, error) {
		return u.QueryOwnedVPS(ctx, c.peer, s, status)
	})
}

func (c *realConn) QueryOwnedVPSInstances(ctx context.Context, account string) ([]control.OwnedVPSInstance, error) {
	return realCall(ctx, c, "owned-vps", func(u userauth.Client, s access.Session) ([]control.OwnedVPSInstance, error) {
		reply, err := u.QueryOwnedVPSInstances(ctx, c.peer, s, account)
		if err != nil {
			return nil, err
		}
		if reply.Instances == nil {
			return nil, fail("owned-vps", CodeUnavailable, "instances")
		}
		return *reply.Instances, nil
	})
}
