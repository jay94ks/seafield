// SPDX-License-Identifier: Apache-2.0

package sfc

import (
	"context"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/userauth"
)

// ActionSetRootGrant allows or revokes root containers for tenants on a
// node: payload control.RootGrantDelta, Expected the book's revision.
const ActionSetRootGrant = control.RootGrantAction

func (c *realConn) RootGrants(ctx context.Context) (control.RootGrantView, error) {
	return realCall(ctx, c, "root-grants", func(u userauth.Client, s access.Session) (control.RootGrantView, error) {
		return u.RootGrants(ctx, c.peer, s)
	})
}

func (c *fakeConn) RootGrants(ctx context.Context) (control.RootGrantView, error) {
	return control.RootGrantView{}, fail("root-grants", CodeUnsupported, "")
}
