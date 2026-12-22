// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"sync"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// transitRules is the committed transit permit book as this node's SFCP
// transit policy (relay-0.2.md 2-1). It is a pure function of the book and
// the member directory: a removed node stops counting, and nothing in it is
// live state. Both ends check Accept before using a relay, and the relay
// checks Relay on each datagram, so the relay's own view cannot widen what
// the ends allow.
type transitRules struct {
	book  control.TransitPermits
	self  string
	nodes map[sfcp.Identity]string // key of each current full member -> node id
}

func (t transitRules) current(node string) bool {
	for _, n := range t.nodes {
		if n == node {
			return true
		}
	}
	return false
}

// Relay: this node, as relay, may forward from -> to.
func (t transitRules) Relay(from, to sfcp.Identity) bool {
	a, ok1 := t.nodes[from]
	b, ok2 := t.nodes[to]
	return ok1 && ok2 && t.book.Carries(t.self, a, b, t.current)
}

// Accept: this node may take datagrams of origin through the relay via.
func (t transitRules) Accept(origin, via sfcp.Identity) bool {
	o, ok1 := t.nodes[origin]
	v, ok2 := t.nodes[via]
	return ok1 && ok2 && t.book.Carries(v, t.self, o, t.current)
}

// Limits: what this node's own permit lets it carry as a relay.
func (t transitRules) Limits() sfcp.TransitLimits {
	p, ok := t.book.PermitOf(t.self)
	if !ok {
		return sfcp.TransitLimits{}
	}
	return sfcp.TransitLimits{Rate: p.Rate, Flows: int(p.Flows)}
}

// transitRulesOf builds the rules from the committed book and directory.
func transitRulesOf(book control.TransitPermits, dir membership.Directory, self string) transitRules {
	rules := transitRules{book: book, self: self, nodes: map[sfcp.Identity]string{}}
	for _, e := range dir.Entries {
		if !membership.FullMember(e) || dir.Gone(e.Peer.ID) {
			continue
		}
		if key, err := identity.ParseKey(e.CurrentPeer().Key); err == nil {
			rules.nodes[sfcp.Identity(key)] = e.Peer.ID
		}
	}
	return rules
}

// transitState remembers what policy this node's transport was given.
type transitState struct {
	mu       sync.Mutex
	revision uint64
	on       bool
	have     bool
	nodes    map[sfcp.Identity]string
}

// reconcileTransitPolicy gives the transport the transit policy of the
// committed permit book. With no permit in the book there is no policy and
// transit stays off (the node status says so); a withdrawn permit closes
// the transit sessions it allowed. Nothing is written to Raft.
func (r *Runtime) reconcileTransitPolicy(_ context.Context, v cluster.View) error {
	if r.Mesh == nil {
		return nil
	}
	book, err := r.controlPolicy.TransitPermits(v.State)
	if err != nil {
		logsub.Changed(logsub.SFCP, "transit/permits", "transit is left as it is: the permit book does not read")
		return nil
	}
	dir, err := r.controlPolicy.Members(v.State)
	if err != nil {
		logsub.Changed(logsub.SFCP, "transit/permits", "transit is left as it is: the member directory does not read")
		return nil
	}
	logsub.ClearChanged(logsub.SFCP, "transit/permits")
	rules := transitRulesOf(book, dir, r.Engine().ObservedNodeID())
	on := len(book.Permits) > 0
	st := &r.transit
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.have && st.on == on && st.revision == book.Revision && sameNodes(st.nodes, rules.nodes) {
		return nil
	}
	st.have, st.on, st.revision, st.nodes = true, on, book.Revision, rules.nodes
	if !on {
		logsub.Infof(logsub.SFCP, "transit is off: the permit book (revision %d) names no relay", book.Revision)
		r.Mesh.SetTransitPolicy(nil)
		return nil
	}
	logsub.Infof(logsub.SFCP, "transit is on: the permit book (revision %d) names %d relay(s)", book.Revision, len(book.Permits))
	r.Mesh.SetTransitPolicy(rules)
	return nil
}

func sameNodes(a, b map[sfcp.Identity]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}
