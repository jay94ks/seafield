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

// AppHistoryStatusMethod needs Read in the tenant. The receiving server
// answers from its own committed state, so it is never relayed to a server of
// another build.
var _ = defineLocal(define(api.AppHistoryStatusMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, q api.AppHistoryStatusQuery) (control.AppHistoryStatus, string) {
	if _, code := s.authorize(view, session, q.Tenant, access.Read, false); code != "ok" {
		return control.AppHistoryStatus{}, code
	}
	out, err := s.Policy.AppHistoryStatus(view.State, session, time.Now().Unix(), q.Tenant, q.App)
	if err != nil {
		return control.AppHistoryStatus{}, appSourceCode(err)
	}
	return out, "ok"
}))

// AppHistoryStatus: a server without the read refuses it as invalid.
func (c Client) AppHistoryStatus(ctx context.Context, peer sfcp.Peer, session access.Session, tenant, app string) (control.AppHistoryStatus, error) {
	q := api.AppHistoryStatusQuery{Tenant: tenant, App: app}
	if !q.Valid() {
		return control.AppHistoryStatus{}, access.ErrInvalid
	}
	out, err := call(ctx, c, peer, session, api.AppHistoryStatusMethod, q)
	if err == nil && out.Schema != 1 {
		return control.AppHistoryStatus{}, sfcp.ErrFrame
	}
	return out, err
}
