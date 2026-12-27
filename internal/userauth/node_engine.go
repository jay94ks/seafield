// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/nodeengine"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// NodeEngineMethod: a system administrator (ManageCluster) reads a node's
// container engine. The call is read only and kept nowhere; the node answers
// with a report or a code.
var _ = define(api.NodeEngineMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.NodeEngineQuery) (nodeengine.Reply, string) {
	if !lifecycle.ValidID(q.Node) {
		return nodeengine.Reply{}, "invalid"
	}
	owner, err := s.Policy.NodeEngineRead(view.State, session, time.Now().Unix(), q.Node)
	if err != nil {
		return nodeengine.Reply{}, "denied"
	}
	if s.NodeEngine == nil {
		return nodeengine.Reply{}, "unavailable"
	}
	out, err := s.NodeEngine(ctx, q.Node, owner, nodeengine.Request{Schema: 1, Disk: q.Disk})
	if err != nil {
		return nodeengine.Reply{}, "unavailable"
	}
	return out, "ok"
})

// NodeEngineChangeMethod is answered by the named node from its own
// committed state: another server relays the user's signed envelope there
// (relayNodeEngineChange), so the node itself checks who asks.
var _ = defineLocal(define(api.NodeEngineChangeMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q nodeengine.Change) (nodeengine.ChangeResult, string) {
	if !lifecycle.ValidID(q.Node) || !q.Valid() {
		return nodeengine.ChangeResult{}, "invalid"
	}
	owner, err := s.Policy.NodeEngineChange(view.State, session, time.Now().Unix(), q.Node)
	if err != nil {
		logsub.Warnf(logsub.Engine, "engine change %s of %s by %s refused: not allowed", q.Action, q.Node, session.User)
		return nodeengine.ChangeResult{}, "denied"
	}
	if owner != s.Self.Public || s.NodeEngineChange == nil || s.NodeEngineChangeReady == nil || !s.NodeEngineChangeReady() {
		return nodeengine.ChangeResult{}, "unavailable"
	}
	return s.NodeEngineChange(ctx, session, q), "ok"
}))

// relayNodeEngineChange sends a change for another node to that node as the
// user's own request. ok false leaves the request to this server.
func (s Service) relayNodeEngineChange(ctx context.Context, request Request, envelope Envelope, binding userBinding) (Reply, bool) {
	q, err := schema.Decode[nodeengine.Change](request.Params)
	if err != nil || !lifecycle.ValidID(q.Node) || !q.Valid() {
		return Reply{}, false
	}
	return s.relayToNode(ctx, q.Node, envelope, binding)
}

func (c Client) NodeEngineChange(ctx context.Context, peer sfcp.Peer, session access.Session, q nodeengine.Change) (nodeengine.ChangeResult, error) {
	return call(ctx, c, peer, session, api.NodeEngineChangeMethod, q)
}

func (c Client) NodeEngine(ctx context.Context, peer sfcp.Peer, session access.Session, q api.NodeEngineQuery) (nodeengine.Reply, error) {
	return call(ctx, c, peer, session, api.NodeEngineMethod, q)
}
