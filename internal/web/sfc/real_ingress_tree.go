// SPDX-License-Identifier: Apache-2.0

package sfc

import (
	"context"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/userauth"
)

func (c *realConn) IngressTree(ctx context.Context, scope string) (IngressTreeRead, error) {
	return realCall(ctx, c, "ingress-tree", func(u userauth.Client, s access.Session) (IngressTreeRead, error) {
		r, err := u.IngressTree(ctx, c.peer, s, scope)
		return r, err
	})
}

func (c *realConn) PlanIngressTree(ctx context.Context, action string, change control.IngressTreeChange, expected uint64) (IngressTreePlan, error) {
	return realCall(ctx, c, "ingress-tree-plan", func(u userauth.Client, s access.Session) (IngressTreePlan, error) {
		r, err := u.IngressTreePlan(ctx, c.peer, s, action, change, expected)
		return r, err
	})
}
