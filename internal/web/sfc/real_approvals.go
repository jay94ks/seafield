// SPDX-License-Identifier: Apache-2.0

package sfc

import (
	"context"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/userauth"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

func (c *realConn) Approvals(ctx context.Context, q api.ApprovalsQuery) (api.ApprovalsPage, error) {
	return realCall(ctx, c, "approvals", func(u userauth.Client, s access.Session) (api.ApprovalsPage, error) {
		return u.QueryApprovals(ctx, c.peer, s, q)
	})
}
