// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// NodeShellSessionsQuery selects one page of server shell sessions: those
// after the session ID After, narrowed by State ("open" or "closed") and Node.
type NodeShellSessionsQuery struct {
	After string `json:",omitempty"`
	State string `json:",omitempty"`
	Node  string `json:",omitempty"`
}

func (q NodeShellSessionsQuery) Valid() bool {
	return len(q.After) <= 256 && (control.NodeShellSessionsQuery{State: q.State, Node: q.Node}).Valid()
}

var NodeShellPolicyMethod = Method[NoParams, control.NodeShellPolicyView]{Name: "node-shell-policy"}

var NodeShellSessionsMethod = Method[NodeShellSessionsQuery, control.NodeShellSessionsPage]{Name: "node-shell-sessions"}
