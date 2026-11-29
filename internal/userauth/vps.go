// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"github.com/jay94ks/seafield/internal/userauth/api"
	"time"

	"context"
	"github.com/jay94ks/seafield/internal/cluster"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// QueryVPS reads the VPS provider accounts (system administrators).
func (c Client) QueryVPS(ctx context.Context, target sfcp.Peer, session access.Session, q control.VPSQuery) (control.VPSPage, error) {
	r, err := call(ctx, c, target, session, api.VPSMethod, q)
	return r.Page, err
}

// QueryVPSOffer asks the target, which must be a current voter, to read
// what an account's vendor sells now. It changes nothing.
func (c Client) QueryVPSOffer(ctx context.Context, target sfcp.Peer, session access.Session, q control.VPSOfferQuery) (control.VPSOffer, error) {
	if !q.Valid() {
		return control.VPSOffer{}, sfcp.ErrAdmission
	}
	r, err := call(ctx, c, target, session, api.VPSMethod, control.VPSQuery{Offer: &q})
	if err != nil {
		return control.VPSOffer{}, err
	}
	if r.Offer == nil || r.Offer.Account != q.Account {
		return control.VPSOffer{}, sfcp.ErrFrame
	}
	return *r.Offer, nil
}

// QueryVPSStatus reads the leader's live cost watch through target.
func (c Client) QueryVPSStatus(ctx context.Context, target sfcp.Peer, session access.Session) (api.VPSReply, error) {
	r, err := call(ctx, c, target, session, api.VPSMethod, control.VPSQuery{Status: true})
	if err != nil {
		return api.VPSReply{}, err
	}
	if r.Status == nil {
		return api.VPSReply{}, sfcp.ErrFrame
	}
	return r, nil
}

var _ = define(api.VPSMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q control.VPSQuery) (api.VPSReply, string) {
	page, err := s.Policy.VPSPage(view.State, session, time.Now().Unix(), q)
	if err != nil {
		return api.VPSReply{}, "denied"
	}
	reply := api.VPSReply{Page: page, RootRevision: view.State.Object(control.VPSKey).Revision}
	if q.Offer != nil {
		if s.VPSOfferReader == nil {
			return api.VPSReply{}, "unavailable"
		}
		offer, err := s.VPSOfferReader(ctx, session, *q.Offer)
		if err != nil {
			return api.VPSReply{}, "unavailable"
		}
		reply.Offer = &offer
	}
	if q.Status {
		if s.VPSStatusReader == nil {
			return api.VPSReply{}, "unavailable"
		}
		status, err := s.VPSStatusReader(ctx)
		if err != nil {
			return api.VPSReply{}, "unavailable"
		}
		reply.Status = &status
	}
	return reply, "ok"
})
