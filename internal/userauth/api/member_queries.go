// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/cluster/membership"
)

// MembersQuery selects one page of the member directory: the entries after
// the node ID After.
type MembersQuery struct {
	After string `json:",omitempty"`
}

func (q MembersQuery) Valid() bool { return q.After == "" || lifecycle.ValidID(q.After) }

// MembersReply is one page of at most eight member entries, all read at the
// same committed members root revision. A caller joining pages must reject a
// changed RootRevision.
type MembersReply struct {
	RootRevision       uint64
	RuntimeRevision    uint64 `json:",omitempty"`
	OperationEpoch     uint64 `json:",omitempty"`
	ConfigurationIndex uint64 `json:",omitempty"`
	Voters             int    `json:",omitempty"`
	Quorum             int    `json:",omitempty"`
	Members            []membership.Entry
	// Nodes are the runtime views of the page's members that have one.
	Nodes []membership.NodeView `json:",omitempty"`
	Next  string                `json:",omitempty"`
}

// NodeInvitationQuery names the registered server whose invitation to sign.
type NodeInvitationQuery struct{ Node string }

func (q NodeInvitationQuery) Valid() bool { return lifecycle.ValidID(q.Node) }

var MembersMethod = Method[MembersQuery, MembersReply]{Name: "members"}

// NodeInvitationMethod signs, as this voter, the invitation of a server
// that is registered and has not finished joining.
var NodeInvitationMethod = Method[NodeInvitationQuery, membership.Invitation]{Name: "node-invitation"}
