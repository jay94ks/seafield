// SPDX-License-Identifier: Apache-2.0

// Package permit is the one form of a limited permit: a node that is not a
// member of an app network (an ingress gateway, a relay, a VPN entrance) is
// let to do one narrow thing, and both ends judge it the same way.
//
// A permit is decided from what Raft committed (which node holds which
// permit, under which key) and from what is live (the table is rebuilt as
// things run and stop, and goes stale on its own). The kinds do not widen
// each other: a relay permit lets a node carry a pair of members' packets and
// nothing else, a backend-stream permit lets a gateway reach one live backend
// of the slot it is placed for, and so on. A kind is checked on its own.
package permit

import (
	"fmt"
	"time"
)

// Kind is what a permit lets its holder do.
type Kind string

const (
	// BackendStream lets an ingress gateway placed for an app slot open a
	// connection to a live backend of that app (derived from the routes).
	BackendStream Kind = "backend-stream"
	// Relay lets a node carry packets between two members over a network
	// it is not a member of (issued by an administrator).
	Relay Kind = "relay"
	// VPNForward lets a VPN entrance node forward a user's packets into a
	// virtual network (issued by an administrator).
	VPNForward Kind = "vpn-forward"
)

// scopeNoun is how a refusal names the scope of a kind.
func (k Kind) scopeNoun() string {
	switch k {
	case BackendStream:
		return "the app"
	case Relay:
		return "the network"
	case VPNForward:
		return "the virtual network"
	}
	return "the scope"
}

// Holders is, per scope (an app, a network), the key each node holding the
// permit currently has in the committed membership. A node whose entry is not
// a current member is absent: a node id alone proves nothing, the session's
// key must be the committed one.
type Holders[K comparable] map[string]map[string]K

// Add records that node holds the permit for scope under key.
func (h Holders[K]) Add(scope, node string, key K) {
	if h[scope] == nil {
		h[scope] = map[string]K{}
	}
	h[scope][node] = key
}

// Check judges one holder: it returns "" when node, under key, holds the
// permit of kind for scope, otherwise the reason it does not (never a key).
func (h Holders[K]) Check(kind Kind, scope, node string, key K) string {
	want, placed := h[scope][node]
	if !placed {
		return fmt.Sprintf("the node is not placed for %s %s", kind.scopeNoun(), scope)
	}
	if want != key {
		return "the session key is not the node's committed key"
	}
	return ""
}

// Fresh judges a table's age: "" when a table made at `at` is still in force
// at now, otherwise the reason it grants nothing. A stalled pass must not
// leave a permit standing on a row that has changed since.
func Fresh(at, now time.Time, maxAge time.Duration) string {
	if now.Sub(at) > maxAge {
		return "the grant table is older than " + maxAge.String()
	}
	return ""
}
