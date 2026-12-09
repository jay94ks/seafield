// SPDX-License-Identifier: Apache-2.0

package sfc

import (
	"context"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/userauth"
)

func (c *realConn) IngressHealth(ctx context.Context, op control.IngressHealth) (control.IngressHealthResult, error) {
	return realCall(ctx, c, "ingress-health", func(u userauth.Client, s access.Session) (control.IngressHealthResult, error) {
		return u.IngressHealth(ctx, c.peer, s, op)
	})
}
