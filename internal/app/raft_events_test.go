// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/eventlog"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth"
)

func TestRQ4RaftEventUsesActualSDKTermAndNode(t *testing.T) {
	testRealManagedJoin(t, false, "raft-events")
}

func verifyRaftEventIdentity(t *testing.T, ctx context.Context, r *Runtime, c userauth.Client, admin access.Session, peer sfcp.Peer, wait func(string, func() bool)) {
	t.Helper()
	wait("actual SDK candidate event identity", func() bool {
		page, err := c.EventsPage(ctx, peer, admin, eventlog.Query{Kind: "quorum-degraded", Limit: 100})
		if err != nil {
			return false
		}
		observations, _ := r.Engine().ElectionObservations()
		for _, event := range page.Items {
			if event.Target.Node != r.Engine().ObservedNodeID() {
				continue
			}
			for _, row := range observations {
				if row.Term == event.Target.Term && row.ObservedAt == event.At && row.Role == "candidate" {
					status, err := c.RaftStatus(ctx, peer, admin)
					if err != nil || status.ObservedBy != event.Target.Node {
						t.Fatal("event/raft-status observer identity mismatch", err)
					}
					t.Log("actual SDK observer and User event keep same node, term and observation time", event.Target.Node, event.Target.Term, event.At)
					return true
				}
			}
		}
		return false
	})
}

// verifyLeaderRaftStatusThroughFollower: a client that knows only the
// follower still reads the leader's view (leader-raft-status is forwarded),
// while raft-status stays the follower's own.
func verifyLeaderRaftStatusThroughFollower(t *testing.T, ctx context.Context, leader, follower *Runtime, c userauth.Client, session access.Session, peer sfcp.Peer, wait func(string, func() bool)) {
	t.Helper()
	wait("leader view through a follower", func() bool {
		if !leader.Engine().IsLeader() || follower.Engine().IsLeader() {
			return false
		}
		status, err := c.LeaderRaftStatusPage(ctx, peer, session, "")
		if err != nil || status.ObservedBy != leader.Engine().ObservedNodeID() {
			return false
		}
		own, err := c.RaftStatus(ctx, peer, session)
		if err != nil || own.ObservedBy != follower.Engine().ObservedNodeID() {
			t.Fatal("raft-status must stay the follower's own view", own.ObservedBy, err)
		}
		return true
	})
}
