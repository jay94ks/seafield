// SPDX-License-Identifier: Apache-2.0

package sfc

import (
	"context"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/userauth"
)

// ActionConfigureEgress changes the cluster or one tenant's outbound
// connection record: payload control.EgressChange, Expected the record's
// revision (devel/proposals/app-egress.md).
const ActionConfigureEgress = control.EgressAction

func (c *realConn) Egress(ctx context.Context, q control.EgressQuery) (control.EgressView, error) {
	return realCall(ctx, c, "egress", func(u userauth.Client, s access.Session) (control.EgressView, error) {
		return u.Egress(ctx, c.peer, s, q)
	})
}

// The fake does not model outbound connection lists (real adapter only,
// W1.2).
func (c *fakeConn) Egress(ctx context.Context, _ control.EgressQuery) (control.EgressView, error) {
	return control.EgressView{}, fail("egress", CodeUnsupported, "")
}
