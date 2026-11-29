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

// ImageResolveMethod needs the tenant's Read or ManageRegistry; the source
// read can take a while, so the tenant's authority is checked again on a
// fresh view after it.
var _ = define(api.ImageResolveMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.ImageResolveQuery) (control.ImageResolveResult, string) {
	if !s.mayAny(view, session, q.Tenant, access.Read, access.ManageRegistry) {
		return control.ImageResolveResult{}, "denied"
	}
	if s.ImageResolver == nil || s.Self == nil {
		return control.ImageResolveResult{}, "unavailable"
	}
	read, err := s.Policy.PlanImageResolve(view.State, session, time.Now().Unix(), q.Tenant, q.Query, s.Self.Public)
	if err != nil {
		return control.ImageResolveResult{}, "denied"
	}
	result, err := s.ImageResolver(ctx, read)
	if err != nil || !result.Valid(read) {
		return control.ImageResolveResult{}, "unavailable"
	}
	latest, err := s.Engine.Read(ctx, true)
	if err != nil || latest.Local {
		return control.ImageResolveResult{}, "unavailable"
	}
	current, err := s.Policy.CurrentImageResolve(latest.State, read, time.Now().Unix())
	if err != nil || !result.Valid(current) {
		return control.ImageResolveResult{}, "denied"
	}
	return result, "ok"
})

func (c Client) ResolveImage(ctx context.Context, peer sfcp.Peer, session access.Session, tenant string, q control.ImageResolveQuery) (control.ImageResolveResult, error) {
	r, err := call(ctx, c, peer, session, api.ImageResolveMethod, api.ImageResolveQuery{Tenant: tenant, Query: q})
	if err != nil {
		return control.ImageResolveResult{}, err
	}
	if !r.ValidQuery(q) {
		return control.ImageResolveResult{}, sfcp.ErrFrame
	}
	return r, nil
}
