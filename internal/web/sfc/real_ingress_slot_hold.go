// SPDX-License-Identifier: Apache-2.0

package sfc

import (
	"context"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/userauth"
)

func (c *realConn) IngressSlotHold(ctx context.Context, op control.IngressSlotHold) (control.IngressSlotHoldResult, error) {
	return realCall(ctx, c, "ingress-slot-hold", func(u userauth.Client, s access.Session) (control.IngressSlotHoldResult, error) {
		return u.IngressSlotHold(ctx, c.peer, s, op)
	})
}
