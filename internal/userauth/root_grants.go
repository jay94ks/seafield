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

var _ = define(api.RootGrantsMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, _ control.RootGrantQuery) (control.RootGrantView, string) {
	v, err := s.Policy.ReadRootGrants(view.State, session, time.Now().Unix())
	if err != nil {
		return control.RootGrantView{}, "denied"
	}
	return v, "ok"
})

// RootGrants reads the root container grants through target.
func (c Client) RootGrants(ctx context.Context, target sfcp.Peer, session access.Session) (control.RootGrantView, error) {
	r, err := call(ctx, c, target, session, api.RootGrantsMethod, control.RootGrantQuery{})
	if err == nil && !r.Valid() {
		return control.RootGrantView{}, sfcp.ErrFrame
	}
	return r, err
}
