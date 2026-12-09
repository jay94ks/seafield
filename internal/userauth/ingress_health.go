// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// IngressHealthMethod is answered by the named node from its own
// committed state, like a slot hold: a server that is not the named node
// relays the user's signed envelope there (relayIngressHealth).
var _ = defineLocal(define(api.IngressHealthMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, op control.IngressHealth) (control.IngressHealthResult, string) {
	if !op.Valid() {
		return control.IngressHealthResult{}, "invalid"
	}
	if s.IngressHealth == nil {
		return control.IngressHealthResult{}, "unavailable"
	}
	result, err := s.IngressHealth(ctx, session, op)
	if err != nil || !result.Valid() || result.Node != op.Node || result.Action != op.Action {
		return control.IngressHealthResult{}, "unavailable"
	}
	return result, "ok"
}))

// relayIngressHealth sends a request for another node to that node as the
// user's own request. ok false leaves the request to this server.
func (s Service) relayIngressHealth(ctx context.Context, request Request, envelope Envelope, binding userBinding) (Reply, bool) {
	op, err := schema.Decode[control.IngressHealth](request.Params)
	if err != nil || !op.Valid() {
		return Reply{}, false
	}
	return s.relayToNode(ctx, op.Node, envelope, binding)
}

// IngressHealth sends one request through target.
func (c Client) IngressHealth(ctx context.Context, target sfcp.Peer, session access.Session, op control.IngressHealth) (control.IngressHealthResult, error) {
	r, err := call(ctx, c, target, session, api.IngressHealthMethod, op)
	if err == nil && (!r.Valid() || r.Node != op.Node || r.Action != op.Action) {
		return control.IngressHealthResult{}, sfcp.ErrFrame
	}
	return r, err
}
