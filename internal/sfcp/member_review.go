// SPDX-License-Identifier: Apache-2.0

package sfcp

import (
	"github.com/jay94ks/seafield/internal/cluster/nodeid"
	"github.com/jay94ks/seafield/internal/logsub"
)

// ReviewMembers re-judges the open sessions against the membership the
// caller has just read, so a change in the membership reaches the
// connections that were opened before it:
//
//   - A session that a member's key opened while it was still joining counts
//     as a member session from now on (OnPeerConnected, announced features),
//     rather than at its first member request, which may never come on a
//     connection that only the other side writes to. Its peer-lost then fires
//     when it ends.
//   - A session counted as a member's whose key evicted names as no member
//     any more is closed. It leaves the member count, and a close this node
//     makes itself is no peer-lost.
//
// evicted must answer true only for a key a readable membership no longer
// names (a restarting node that has not read its membership yet answers
// false for everyone). Each change is logged once, since a session is counted
// or closed once.
func (t *Transport) ReviewMembers(evicted func(Identity) bool) {
	type pending struct {
		s *Session
		p Peer
	}
	var promote, drop []pending
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	var open []*Session
	for _, p := range t.peers {
		for s := range p.sessions {
			if s.local == nil && s.live() {
				open = append(open, s)
			}
		}
	}
	t.mu.Unlock()
	for _, s := range open {
		peer, ok := t.lookup(s.peer.Key)
		switch {
		case ok && (peer.Member || peer.Replicate) && !s.memberSeen.Load():
			promote = append(promote, pending{s, peer})
		case s.memberSeen.Load() && evicted != nil && evicted(s.peer.Key) && (!ok || !peer.Member && !peer.Replicate):
			drop = append(drop, pending{s, s.peer})
		}
	}
	for _, d := range promote {
		logsub.Infof(logsub.SFCP, "SFCP session of %s counts as a member session: the membership names it now", nodeid.Label(d.p.ID))
		t.memberSession(d.s, d.p)
	}
	for _, d := range drop {
		logsub.Warnf(logsub.SFCP, "SFCP session of %s closed: the membership no longer names it", nodeid.Label(d.p.ID))
		_ = d.s.conn.CloseWithError(0, "no longer a member")
	}
}
