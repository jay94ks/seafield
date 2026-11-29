// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// OwnedVPSMethod reads the owned VPS servers and the Owned-vendor accounts
// (system administrators). It is apart from VPSMethod, which shows only
// managed accounts and servers (Jay 2026-11-28 14:04 KST).
var _ = define(api.OwnedVPSMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q control.OwnedVPSQuery) (api.OwnedVPSReply, string) {
	page, err := s.Policy.OwnedVPSPage(view.State, session, time.Now().Unix(), q)
	if err != nil {
		return api.OwnedVPSReply{}, "denied"
	}
	reply := api.OwnedVPSReply{Page: page, RootRevision: view.State.Object(control.OwnedVPSKey).Revision}
	if q.Status {
		if s.OwnedVPSStatusReader == nil {
			return api.OwnedVPSReply{}, "unavailable"
		}
		status, err := s.OwnedVPSStatusReader(ctx)
		if err != nil {
			return api.OwnedVPSReply{}, "unavailable"
		}
		reply.Status = &status
	}
	if q.Instances != "" {
		if s.OwnedVPSInstancesReader == nil {
			return api.OwnedVPSReply{}, "unavailable"
		}
		list, err := s.OwnedVPSInstancesReader(ctx, q.Instances)
		if err != nil {
			return api.OwnedVPSReply{}, "unavailable"
		}
		reply.Instances = &list
	}
	return reply, "ok"
})

// QueryOwnedVPS reads the owned VPS screen through target; with status
// also the leader's vendor readings ("unavailable" when it cannot be
// reached).
func (c Client) QueryOwnedVPS(ctx context.Context, target sfcp.Peer, session access.Session, status bool) (api.OwnedVPSReply, error) {
	return call(ctx, c, target, session, api.OwnedVPSMethod, control.OwnedVPSQuery{Status: status})
}

// QueryOwnedVPSInstances reads the owned VPS screen and the VMs in account
// for the attach picker ("unavailable" when the leader or the vendor cannot
// be read now).
func (c Client) QueryOwnedVPSInstances(ctx context.Context, target sfcp.Peer, session access.Session, account string) (api.OwnedVPSReply, error) {
	return call(ctx, c, target, session, api.OwnedVPSMethod, control.OwnedVPSQuery{Instances: account})
}
