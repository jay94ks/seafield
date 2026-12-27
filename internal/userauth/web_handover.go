// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// The named server keeps the mark in memory on its hand-over row. It needs
// Read in the tenant, and the request has to come from the web: see
// relayWebHandover.
var _ = defineLocal(define(api.WebHandoverTakenMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.WebHandover) (api.WebHandoverAnswer, string) {
	if !q.Valid() {
		return api.WebHandoverAnswer{}, "invalid"
	}
	if _, code := s.authorize(view, session, q.Tenant, access.Read, false); code != "ok" {
		return api.WebHandoverAnswer{}, code
	}
	if s.WebHandoverTaken == nil || !s.Engine.ClusterFeatures().Has(buildinfo.MemberWebDaemonV1) || !s.WebHandoverTaken(q) {
		return api.WebHandoverAnswer{}, "unavailable"
	}
	return api.WebHandoverAnswer{Node: q.Node}, "ok"
}))

// fromWeb says a web-handover-taken request is the web's: it came in on a
// socket sfcd opened for the web, or a member passed it on (which it does only
// for such a request). The right to read the app alone marks nothing.
func fromWeb(web bool, envelope Envelope) bool { return web || envelope.Relay != nil }

// relayWebHandover sends a request for another server to that server.
func (s Service) relayWebHandover(ctx context.Context, request Request, envelope Envelope, binding userBinding) (Reply, bool) {
	q, err := schema.Decode[api.WebHandover](request.Params)
	if err != nil || !q.Valid() || envelope.Relay != nil {
		return Reply{}, false
	}
	return s.relayToNode(ctx, q.Node, envelope, binding)
}

// WebHandoverTaken tells sfcd the web took one hand-over over.
func (c Client) WebHandoverTaken(ctx context.Context, peer sfcp.Peer, session access.Session, q api.WebHandover) (api.WebHandoverAnswer, error) {
	return call(ctx, c, peer, session, api.WebHandoverTakenMethod, q)
}
