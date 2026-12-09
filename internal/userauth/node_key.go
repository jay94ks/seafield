// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// NodeKeyStatusMethod: a system administrator, or a user who may open the
// node's shell, asks the node what node key it holds now.
var _ = define(api.NodeKeyStatusMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.NodeKeyStatusQuery) (control.NodeKeyStatus, string) {
	if !lifecycle.ValidID(q.Node) {
		return control.NodeKeyStatus{}, "invalid"
	}
	owner, err := s.Policy.NodeKeyStatusRead(view.State, session, time.Now().Unix(), q.Node)
	if err != nil {
		return control.NodeKeyStatus{}, "denied"
	}
	if s.NodeKeyStatus == nil {
		return control.NodeKeyStatus{}, "unavailable"
	}
	out, err := s.NodeKeyStatus(ctx, q.Node, owner)
	if err != nil || !sameNode(out.Node, q.Node) {
		return control.NodeKeyStatus{}, "unavailable"
	}
	return out, "ok"
})

func (c Client) NodeKeyStatus(ctx context.Context, peer sfcp.Peer, session access.Session, q api.NodeKeyStatusQuery) (control.NodeKeyStatus, error) {
	return call(ctx, c, peer, session, api.NodeKeyStatusMethod, q)
}
