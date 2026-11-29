// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"crypto/ed25519"
	"errors"
	"github.com/jay94ks/seafield/internal/userauth/api"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"

	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// MemberPage returns at most eight entries with the same committed root CAS.
func (c Client) MemberPage(ctx context.Context, target sfcp.Peer, session access.Session, after string) (api.MembersReply, error) {
	r, err := call(ctx, c, target, session, api.MembersMethod, api.MembersQuery{After: after})
	if err == nil && (len(r.Members) > 8 || r.Next != "" && (len(r.Members) != 8 || r.Next != r.Members[7].Peer.ID)) {
		return api.MembersReply{}, sfcp.ErrFrame
	}
	return r, err
}

func (c Client) NodeInvitation(ctx context.Context, target sfcp.Peer, session access.Session, node string) (membership.Invitation, error) {
	inv, err := call(ctx, c, target, session, api.NodeInvitationMethod, api.NodeInvitationQuery{Node: node})
	if err != nil {
		return membership.Invitation{}, err
	}
	err = c.verifyNodeInvitation(inv, node, nil)
	var untrusted *UntrustedSourceError
	if errors.As(err, &untrusted) {
		// The node the CLI talks to relays the request to the leader, which
		// signs as itself. That leader need not be pinned: the pinned node's
		// own member list vouches for it.
		var members []membership.Entry
		if members, err = c.memberEntry(ctx, target, session, inv.Source.ID); err == nil {
			err = c.verifyNodeInvitation(inv, node, members)
		}
	}
	if err != nil {
		return membership.Invitation{}, err
	}
	return inv, nil
}

// memberEntry pages the member list of target (a pinned node) up to the
// entry for id. It returns that one entry, or none.
func (c Client) memberEntry(ctx context.Context, target sfcp.Peer, session access.Session, id string) ([]membership.Entry, error) {
	after := ""
	for range 512 {
		page, err := c.MemberPage(ctx, target, session, after)
		if err != nil {
			return nil, err
		}
		for _, e := range page.Members {
			if e.Peer.ID == id {
				return []membership.Entry{e}, nil
			}
		}
		if page.Next == "" || page.Next <= after {
			return nil, nil
		}
		after = page.Next
	}
	return nil, nil
}

var (
	_ = define(api.MembersMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, q api.MembersQuery) (api.MembersReply, string) {
		if !s.manageCluster(view, session) {
			return api.MembersReply{}, "denied"
		}
		d, err := s.Policy.Members(view.State)
		if err != nil {
			return api.MembersReply{}, "unavailable"
		}
		out := api.MembersReply{RootRevision: view.State.Object(control.MembersKey).Revision, Members: []membership.Entry{}}
		if topology, err := d.Topology(); err == nil {
			configuration := topology.Configuration()
			out.RuntimeRevision, out.OperationEpoch = topology.Revision(), topology.Epoch()
			out.ConfigurationIndex, out.Voters, out.Quorum = configuration.Index, configuration.Voters(), configuration.Quorum()
		}
		for _, entry := range d.Entries {
			if entry.Peer.ID <= q.After {
				continue
			}
			if len(out.Members) == 8 {
				out.Next = out.Members[len(out.Members)-1].Peer.ID
				break
			}
			out.Members = append(out.Members, entry)
			node, found := s.Policy.PublicNodeView(view.State, entry.Peer.ID)
			if !found {
				continue
			}
			if d.MemberKey(node.Node.Member.Key) {
				activity, err := s.Policy.NodeActivity(view.State, node.Node.Member.Key)
				if err != nil {
					return api.MembersReply{}, "unavailable"
				}
				node.SharedActivity = &activity
			}
			out.Nodes = append(out.Nodes, node)
		}
		return out, "ok"
	})
	// NodeInvitationMethod signs, as this voter, the invitation of a server
	// that is registered and has not finished joining.
	_ = define(api.NodeInvitationMethod, false, func(_ context.Context, s Service, view cluster.View, session access.Session, q api.NodeInvitationQuery) (membership.Invitation, string) {
		if !s.manageCluster(view, session) {
			return membership.Invitation{}, "denied"
		}
		d, err := s.Policy.Members(view.State)
		target, found := d.Entry(q.Node)
		var source config.Peer
		for _, entry := range d.Entries {
			if entry.CurrentPeer().Key == s.Self.Actor() && membership.FullMember(entry) {
				source = entry.Peer
			}
		}
		if err != nil || !found || target.Phase != membership.Invited && target.Phase != membership.Learner && target.Phase != membership.Ready || !source.Voter {
			return membership.Invitation{}, "denied"
		}
		inv := membership.Invitation{Schema: 1, Cluster: s.Policy.Cluster, Admin: s.Policy.BootstrapKey, Genesis: d.Genesis, Source: source, Target: target.Peer, JoinID: target.JoinID, ApprovalRevision: target.Job.Desired.Revision, MinimumIndex: view.RaftIndex}
		inv.Signature = ed25519.Sign(s.Self.Private, membership.InvitationBytes(inv))
		return inv, "ok"
	})
)
