// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/nodedirs"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// NodeDirsMethod: a system administrator (ManageCluster) asks a node for the
// sub-directory names of one of its directories. The call is read only and
// kept nowhere; the node answers with a page or a code.
var _ = define(api.NodeDirsMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.NodeDirsQuery) (nodedirs.Reply, string) {
	req := nodedirs.Request{Schema: 1, Path: q.Path, After: q.After}
	if !lifecycle.ValidID(q.Node) || !req.Valid() {
		return nodedirs.Reply{}, "invalid"
	}
	owner, err := s.Policy.NodeDirsRead(view.State, session, time.Now().Unix(), q.Node)
	if err != nil {
		return nodedirs.Reply{}, "denied"
	}
	if s.NodeDirs == nil {
		return nodedirs.Reply{}, "unavailable"
	}
	out, err := s.NodeDirs(ctx, q.Node, owner, req)
	if err != nil {
		return nodedirs.Reply{}, "unavailable"
	}
	return out, "ok"
})

func (c Client) NodeDirs(ctx context.Context, peer sfcp.Peer, session access.Session, q api.NodeDirsQuery) (nodedirs.Reply, error) {
	return call(ctx, c, peer, session, api.NodeDirsMethod, q)
}
