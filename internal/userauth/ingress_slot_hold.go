// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"errors"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// IngressSlotHoldMethod is answered by the named node from its own
// committed state, never forwarded to the leader: a hold must work while
// the cluster has no quorum. A server that is not the named node relays
// the user's signed envelope there (relayIngressSlotHold), and that node
// checks the user's signature and the session
// (control.AuthorizeIngressSlotHold).
var _ = defineLocal(define(api.IngressSlotHoldMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, op control.IngressSlotHold) (control.IngressSlotHoldResult, string) {
	if !op.Valid() {
		return control.IngressSlotHoldResult{}, "invalid"
	}
	if s.IngressSlotHold == nil {
		return control.IngressSlotHoldResult{}, "unavailable"
	}
	result, err := s.IngressSlotHold(ctx, session, op)
	if err != nil || !result.Valid() || result.Node != op.Node || result.Action != op.Action {
		return control.IngressSlotHoldResult{}, "unavailable"
	}
	return result, "ok"
}))

// relayIngressSlotHold sends a hold for another node to that node as the
// user's own request. ok false leaves the request to this server.
func (s Service) relayIngressSlotHold(ctx context.Context, request Request, envelope Envelope, binding userBinding) (Reply, bool) {
	if s.IngressSlotHoldPeer == nil {
		return Reply{}, false
	}
	op, err := schema.Decode[control.IngressSlotHold](request.Params)
	if err != nil || !op.Valid() {
		return Reply{}, false
	}
	return s.relayToNode(ctx, op.Node, envelope, binding)
}

// relayToNode forwards a node-local request to node unless it is this
// server (ok false).
func (s Service) relayToNode(ctx context.Context, node string, envelope Envelope, binding userBinding) (Reply, bool) {
	if s.IngressSlotHoldPeer == nil {
		return Reply{}, false
	}
	peer, local, err := s.IngressSlotHoldPeer(ctx, node)
	if local {
		return Reply{}, false
	}
	if err != nil {
		code := "unavailable"
		if errors.Is(err, sfcp.ErrAdmission) {
			code = "denied"
		}
		return Reply{Schema: 1, Code: code}, true
	}
	return s.forwardTo(ctx, peer, envelope, binding), true
}

// IngressSlotHold sends one hold request through target.
func (c Client) IngressSlotHold(ctx context.Context, target sfcp.Peer, session access.Session, op control.IngressSlotHold) (control.IngressSlotHoldResult, error) {
	r, err := call(ctx, c, target, session, api.IngressSlotHoldMethod, op)
	if err == nil && (!r.Valid() || r.Node != op.Node || r.Action != op.Action) {
		return control.IngressSlotHoldResult{}, sfcp.ErrFrame
	}
	return r, err
}
