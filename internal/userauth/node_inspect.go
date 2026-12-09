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

// NodeInspect reads one diagnostics topic of a server
// (devel/design/diagnostics.md C4). It needs that server's
// diagnostics-read grant. The envelope is checked here; Data is the topic
// result as that server wrote it.
func (c Client) NodeInspect(ctx context.Context, peer sfcp.Peer, session access.Session, q control.NodeInspectQuery) (control.NodeInspectReply, error) {
	if !q.Valid() {
		return control.NodeInspectReply{}, access.ErrInvalid
	}
	reply, err := call(ctx, c, peer, session, api.NodeInspectMethod, q)
	if err != nil {
		return control.NodeInspectReply{}, err
	}
	if !reply.Valid(q) {
		return control.NodeInspectReply{}, sfcp.ErrAdmission
	}
	return reply, nil
}

var _ = define(api.NodeInspectMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q control.NodeInspectQuery) (control.NodeInspectReply, string) {
	if !q.Valid() {
		return control.NodeInspectReply{}, "invalid"
	}
	read, err := s.Policy.ReadNodeDiagnostics(view.State, session, time.Now().Unix(), q.Node, control.NodeReadDiagnostics)
	if err != nil {
		diagnosticsRefusal(ctx, s, view, session, q.Node)
		return control.NodeInspectReply{}, "denied"
	}
	if s.NodeInspect == nil {
		return control.NodeInspectReply{}, "unavailable"
	}
	reply, err := s.NodeInspect(ctx, control.NodeInspectRead{Read: read, Query: q})
	if err != nil || !reply.Valid(q) {
		return control.NodeInspectReply{}, "unavailable"
	}
	return reply, "ok"
})
