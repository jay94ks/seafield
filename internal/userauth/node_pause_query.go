// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// The receiving server answers from its own committed state and asks the
// paused server, so it works without a quorum.
var _ = defineLocal(define(api.NodePauseStatusMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.NodePauseStatusQuery) (control.PauseStatus, string) {
	no := func(code, why string, args ...any) (control.PauseStatus, string) {
		logsub.Warnf(logsub.Engine, "node pause status refused (%s): "+why, append([]any{code}, args...)...)
		return control.PauseStatus{}, code
	}
	current, err := s.Policy.Current(view.State)
	if err != nil {
		return no("unavailable", "%v", err)
	}
	c, err := current.Catalog(view.State)
	if err != nil || c.AuthorizeSession(session, s.Policy.Cluster, current.Issuer(session.Issuer), time.Now().Unix(), "", access.ManageCluster, "") != nil {
		return no("denied", "the session may not manage the cluster")
	}
	members, err := s.Policy.Members(view.State)
	if err != nil {
		return no("unavailable", "%v", err)
	}
	mark := members.Pause(q.Node)
	if !mark.Enabled {
		return control.PauseStatus{Schema: 1, Node: q.Node, Mark: mark.Revision}, "ok"
	}
	if s.NodePauseStatus == nil {
		return no("unavailable", "this server cannot ask a node")
	}
	out, err := s.NodePauseStatus(ctx, view, q.Node)
	if err != nil {
		return no("unavailable", "node %s: %v", q.Node, err)
	}
	out.Mark, out.Paused = mark.Revision, mark.Enabled
	return out, "ok"
}))

// NodePauseStatus is how far the pause of a node is.
func (c Client) NodePauseStatus(ctx context.Context, peer sfcp.Peer, session access.Session, node string) (control.PauseStatus, error) {
	return call(ctx, c, peer, session, api.NodePauseStatusMethod, api.NodePauseStatusQuery{Node: node})
}
