// SPDX-License-Identifier: Apache-2.0

package sfcp

import (
	"errors"
	"slices"

	"github.com/jay94ks/seafield/internal/buildinfo"
)

// ErrUnsupported means the peer (or this build) lacks a feature the
// purpose/kind needs, so nothing was sent. Callers treat it like an absent
// capability, not a transport failure.
var ErrUnsupported = errors.New("SFCP peer does not support this feature")

// featureCache keeps each member's last announced feature set and the last
// cluster intersection. Feature sets are live per node (Jay 2026-11-28): the
// intersection is recomputed only when a member announces a different set or
// the member list changes, and is never stored in Raft. Caller holds t.mu.
type featureCache struct {
	// seen is each member's set from its latest session in this process; a
	// disconnected member keeps it (devel/design/upgrades.md 3-4).
	seen             map[Identity]buildinfo.Features
	gen, computedGen uint64
	members          []Identity
	set              buildinfo.Features
	valid            bool
}

func (c *featureCache) saw(key Identity, f buildinfo.Features) {
	if old, ok := c.seen[key]; ok && old == f {
		return
	}
	if c.seen == nil {
		c.seen = map[Identity]buildinfo.Features{}
	}
	c.seen[key] = f
	c.gen++
}

// ClusterFeatures is the intersection of this build's features and every
// given member's last announced set. A disconnected member counts with the
// set it last announced; one never seen since this process started counts
// as the empty set, so an old server that is away keeps a new feature off
// (upgrades.md 3-4). members is the current membership; this node's own key
// is skipped.
//
// The sets are read from the live sessions of every member each time, not
// only kept from session events: after a restart a member's connection can
// arrive before this node knows it is a member, and that session's
// handshake is still the member's current set.
func (t *Transport) ClusterFeatures(members []Identity) buildinfo.Features {
	sorted := slices.Clone(members)
	slices.SortFunc(sorted, compareKeys)
	sorted = slices.Compact(sorted)
	t.mu.Lock()
	defer t.mu.Unlock()
	c := &t.features
	self := Identity(t.self.Public)
	for _, key := range sorted {
		if key == self {
			continue
		}
		if s := t.newestSession(key); s != nil {
			c.saw(key, s.PeerFeatures())
		}
	}
	if c.valid && c.computedGen == c.gen && slices.Equal(c.members, sorted) {
		return c.set
	}
	set := t.own
	for _, key := range sorted {
		if key != self {
			set = set.And(c.seen[key]) // never seen: zero
		}
	}
	c.members, c.set, c.computedGen, c.valid = sorted, set, c.gen, true
	return set
}

// newestSession is key's most recently authenticated live QUIC session, or
// nil. Caller holds t.mu.
func (t *Transport) newestSession(key Identity) *Session {
	p := t.peerOf(key)
	if p == nil {
		return nil
	}
	var newest *Session
	for s := range p.sessions {
		if s.live() && (newest == nil || s.authenticatedAt > newest.authenticatedAt) {
			newest = s
		}
	}
	return newest
}

// PeerFeatures is the set key last announced, and whether it has a live
// session now.
func (t *Transport) PeerFeatures(key Identity) (buildinfo.Features, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	p := t.peerOf(key)
	return t.features.seen[key], p != nil && p.live > 0
}

func compareKeys(a, b Identity) int {
	for i := range a {
		if a[i] != b[i] {
			if a[i] < b[i] {
				return -1
			}
			return 1
		}
	}
	return 0
}
