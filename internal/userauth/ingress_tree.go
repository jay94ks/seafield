// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"errors"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// The ingress tree reads (devel/design/ingress-mappable-slots.md): sfcli
// and sfc-web read a scope's records, and plan a change before signing it
// so the person sees the INGRESS_* refusal (the FSM only answers
// ConditionFailed).

var _ = define(api.IngressTreeMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, q api.IngressTreeQuery) (api.IngressTreeReply, string) {
	v, err := s.Policy.ReadIngressTree(view.State, session, time.Now().Unix(), q.Scope)
	if errors.Is(err, access.ErrDenied) {
		return api.IngressTreeReply{}, "denied"
	}
	if err != nil {
		return api.IngressTreeReply{}, "unavailable"
	}
	return api.IngressTreeReply{View: v, RootRevision: view.State.Object(control.IngressTreeKey).Revision}, "ok"
})

// IngressTree reads the ingress tree of scope ("-" or a tenant).
func (c Client) IngressTree(ctx context.Context, target sfcp.Peer, session access.Session, scope string) (api.IngressTreeReply, error) {
	return call(ctx, c, target, session, api.IngressTreeMethod, api.IngressTreeQuery{Scope: scope})
}

var _ = define(api.IngressTreePlanMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, q api.IngressTreePlanQuery) (api.IngressTreePlanReply, string) {
	r, next, err := s.Policy.PlanIngressTree(view.State, session, time.Now().Unix(), q.Action, q.Change, q.Expected)
	var refused *tree.Error
	switch {
	case errors.As(err, &refused):
		return api.IngressTreePlanReply{Code: control.IngressTreeCode(err), At: refused.At, Why: refused.Why}, "ok"
	case errors.Is(err, access.ErrDenied):
		return api.IngressTreePlanReply{}, "denied"
	case err != nil:
		return api.IngressTreePlanReply{}, "unavailable"
	}
	return api.IngressTreePlanReply{Revision: next, Changed: r.Changed, Warnings: r.Warnings}, "ok"
})

// IngressTreePlan plans change as action at expected without writing it.
func (c Client) IngressTreePlan(ctx context.Context, target sfcp.Peer, session access.Session, action string, change control.IngressTreeChange, expected uint64) (api.IngressTreePlanReply, error) {
	return call(ctx, c, target, session, api.IngressTreePlanMethod, api.IngressTreePlanQuery{Action: action, Change: change, Expected: expected})
}
