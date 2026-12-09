// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

var _ = define(api.UserDeletePlanMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, q control.UserDeletePlanQuery) (control.UserDeletePlan, string) {
	var features buildinfo.Features
	if s.Engine != nil {
		features = s.Engine.ClusterFeatures()
	}
	v, err := s.Policy.ReadUserDeletePlan(view.State, session, time.Now().Unix(), features, q)
	if err != nil {
		return control.UserDeletePlan{}, "denied"
	}
	return v, "ok"
})

// UserDeletePlan reads the plan for deleting user through target.
func (c Client) UserDeletePlan(ctx context.Context, target sfcp.Peer, session access.Session, user string) (control.UserDeletePlan, error) {
	r, err := call(ctx, c, target, session, api.UserDeletePlanMethod, control.UserDeletePlanQuery{User: user})
	if err == nil && (r.Schema != 1 || r.User != user) {
		return control.UserDeletePlan{}, sfcp.ErrFrame
	}
	return r, err
}
