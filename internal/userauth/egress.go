// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"errors"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

var _ = define(api.EgressMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q control.EgressQuery) (control.EgressView, string) {
	v, err := s.Policy.ReadEgress(view.State, session, time.Now().Unix(), q)
	if errors.Is(err, control.ErrNoSuchTenant) {
		refuseBecause(ctx, api.Refusal{Code: api.RefuseNotFound, Reason: "this tenant does not exist (sfcli tenant create)", Target: &api.RefusalTarget{Kind: "tenant", Name: q.Scope.Tenant}})
	}
	if err != nil {
		return control.EgressView{}, "denied"
	}
	return v, "ok"
})

// Egress reads the outbound-connection lists through target.
func (c Client) Egress(ctx context.Context, target sfcp.Peer, session access.Session, q control.EgressQuery) (control.EgressView, error) {
	r, err := call(ctx, c, target, session, api.EgressMethod, q)
	if err == nil && !r.Valid() {
		return control.EgressView{}, sfcp.ErrFrame
	}
	return r, err
}
