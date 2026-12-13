// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/sfcp"
)

func (c Client) NodeShellPolicy(ctx context.Context, peer sfcp.Peer, session access.Session) (control.NodeShellPolicyView, error) {
	p, err := call(ctx, c, peer, session, api.NodeShellPolicyMethod, api.NoParams{})
	if err == nil && (p.Account != access.NodeShellAccount || p.MaxSessions < 1 || p.MaxSessions > 16 || p.IdleSeconds < 60 || p.IdleSeconds > 86400) {
		return control.NodeShellPolicyView{}, sfcp.ErrFrame
	}
	return p, err
}

func (c Client) NodeShellSessions(ctx context.Context, peer sfcp.Peer, session access.Session, after string, filters ...control.NodeShellSessionsQuery) (control.NodeShellSessionsPage, error) {
	var q control.NodeShellSessionsQuery
	if len(filters) > 1 {
		return control.NodeShellSessionsPage{}, access.ErrInvalid
	}
	if len(filters) == 1 {
		q = filters[0]
	}
	query := api.NodeShellSessionsQuery{After: after, State: q.State, Node: q.Node}
	if !query.Valid() {
		return control.NodeShellSessionsPage{}, access.ErrInvalid
	}
	page, err := call(ctx, c, peer, session, api.NodeShellSessionsMethod, query)
	if err == nil && !validNodeShellSessionsPage(page, q, after) {
		return control.NodeShellSessionsPage{}, sfcp.ErrFrame
	}
	return page, err
}

func validNodeShellSessionsPage(page control.NodeShellSessionsPage, q control.NodeShellSessionsQuery, after string) bool {
	if page.Schema != 1 || len(page.Sessions) > 8 || page.Total < len(page.Sessions) {
		return false
	}
	previous := after
	for _, row := range page.Sessions {
		if !lifecycle.ValidID(row.SessionID) || row.SessionID <= previous || q.Node != "" && !sameNode(row.Node, q.Node) {
			return false
		}
		if row.State != "queued" && row.State != "opened" && row.State != "closing" && row.State != "closed" || q.State == "open" && row.State == "closed" || q.State == "closed" && row.State != "closed" {
			return false
		}
		previous = row.SessionID
	}
	return page.Next == "" || len(page.Sessions) == 8 && page.Total > 8 && page.Next == previous
}

// Both are authorized by their control.Policy reader. Each carries its book's
// RootRevision, the CAS root a node-shell change starts from.
var (
	_ = define(api.NodeShellPolicyMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, _ api.NoParams) (control.NodeShellPolicyView, string) {
		p, err := s.Policy.NodeShellPolicy(view.State, session, time.Now().Unix())
		if err != nil {
			return control.NodeShellPolicyView{}, "denied"
		}
		return p, "ok"
	})
	_ = define(api.NodeShellSessionsMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.NodeShellSessionsQuery) (control.NodeShellSessionsPage, string) {
		page, err := s.Policy.NodeShellSessions(view.State, session, time.Now().Unix(), q.After, control.NodeShellSessionsQuery{State: q.State, Node: q.Node})
		if err != nil {
			return control.NodeShellSessionsPage{}, "denied"
		}
		if s.NodeShellLiveReader != nil {
			// Best effort: without the leader's values the committed rows show.
			if live, err := s.NodeShellLiveReader(ctx); err == nil {
				page = control.OverlayNodeShellLive(page, live)
			}
		}
		return page, "ok"
	})
)
