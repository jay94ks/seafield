// SPDX-License-Identifier: Apache-2.0

package control

import (
	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// The ingress-list read: many mappings in one answer, with each owner server
// asked once for its rows.

// IngressListMax is the most mappings one answer holds.
const IngressListMax = 32

// Why a node did not answer for its rows.
const (
	// IngressSilentDisconnected: the server reading for the caller has no
	// session to the node, so it did not wait.
	IngressSilentDisconnected = "disconnected"
	// IngressSilentNoAnswer: the node is connected and did not answer in time.
	IngressSilentNoAnswer = "no-answer"
)

// IngressListQuery selects mappings. After is the Next of the previous
// answer. Metrics adds the first rows of each Runtime.Metrics dimension.
type IngressListQuery struct {
	Node, Tenant, App string
	Metrics           bool
	After             string
}

// Mappings is q as the query of the selection it lists.
func (q IngressListQuery) Mappings() IngressQuery {
	return IngressQuery{Node: q.Node, Tenant: q.Tenant, App: q.App, After: q.After}
}

func (q IngressListQuery) Valid() bool { return q.Mappings().Valid() }

type IngressSilentNode struct {
	Node, Reason string
}

// IngressList is one answer: the fields of an IngressPage, with up to
// IngressListMax mappings, and the nodes that did not answer.
type IngressList struct {
	IngressPage
	Silent []IngressSilentNode `json:",omitempty"`
}

// IngressListRead is what the reading server asks an owner: its rows of Keys
// (none: only its node summary), as Session may see them.
type IngressListRead struct {
	Session access.Session
	Query   IngressListQuery
	Keys    []string `json:",omitempty"`
}

// IngressList selects the first limit mappings of q that the session may see.
func (p Policy) IngressList(s state.State, session access.Session, at int64, q IngressListQuery, limit int) (IngressPage, error) {
	if !q.Valid() || limit < 1 || limit > IngressListMax {
		return IngressPage{}, access.ErrInvalid
	}
	return p.ingressPage(s, session, at, q.Mappings(), limit, nil)
}

// IngressRows is the rows of keys among the mappings of q that the session may
// see, with their node summaries.
func (p Policy) IngressRows(s state.State, session access.Session, at int64, q IngressListQuery, keys []string) (IngressPage, error) {
	if !q.Valid() || len(keys) > IngressListMax {
		return IngressPage{}, access.ErrInvalid
	}
	only := map[string]bool{}
	for _, key := range keys {
		only[key] = true
	}
	mappings := q.Mappings()
	mappings.After = ""
	return p.ingressPage(s, session, at, mappings, IngressListMax, only)
}
