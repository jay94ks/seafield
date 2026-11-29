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

// LifecyclesMethod needs ManageServices in the tenant (checked by
// control.Policy.LifecyclePage).
var _ = define(api.LifecyclesMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, q api.LifecyclesQuery) (api.LifecyclesPage, string) {
	book, err := s.Policy.Lifecycles(view.State)
	if err != nil {
		return api.LifecyclesPage{}, "unavailable"
	}
	items, next, err := s.Policy.LifecyclePage(view.State, session, time.Now().Unix(), q.Tenant, q.After)
	if errors.Is(err, access.ErrDenied) {
		return api.LifecyclesPage{}, "denied"
	} else if err != nil {
		return api.LifecyclesPage{}, "unavailable"
	}
	return api.LifecyclesPage{Items: items, Next: next, Revision: book.Revision(), RootRevision: view.State.Object(control.LifecycleKey).Revision}, "ok"
})

// Lifecycles reads one page of a tenant's lifecycle book.
func (c Client) Lifecycles(ctx context.Context, target sfcp.Peer, session access.Session, q api.LifecyclesQuery) (api.LifecyclesPage, error) {
	return call(ctx, c, target, session, api.LifecyclesMethod, q)
}
