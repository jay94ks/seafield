// SPDX-License-Identifier: Apache-2.0

package control

import (
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// Reads of many nodes in one call: the backends each holds down
// (ingress-health-list) and its drain (node-drains).

// IngressHealthListQuery selects one node, or every node the session may
// see; After is the Next of the previous answer.
type IngressHealthListQuery struct{ Node, After string }

func (q IngressHealthListQuery) Valid() bool {
	return (q.Node == "" || validID(q.Node)) && (q.After == "" || validID(q.After))
}

// IngressHealthList is one answer. Limited is true for a session that may
// not read the member list: Nodes then holds only nodes with a down backend
// it may see.
type IngressHealthList struct {
	Schema  uint8
	Limited bool                  `json:",omitempty"`
	Nodes   []IngressHealthResult `json:",omitempty"`
	// Truncated names the nodes whose Down does not fit one answer.
	Truncated []string            `json:",omitempty"`
	Silent    []IngressSilentNode `json:",omitempty"`
	Next      string              `json:",omitempty"`
}

type IngressHealthNode struct {
	Node  string
	Owner [32]byte
}

// IngressHealthNodes is the nodes the session may ask about, by name: every
// active member for a cluster manager, else the nodes of the ingresses it may
// see. Node narrows them to one.
func (p Policy) IngressHealthNodes(s state.State, session access.Session, at int64, q IngressHealthListQuery) (nodes []IngressHealthNode, limited bool, err error) {
	if !q.Valid() {
		return nil, false, access.ErrInvalid
	}
	p, err = p.Current(s)
	if err != nil {
		return nil, false, err
	}
	c, err := p.Catalog(s)
	if err != nil {
		return nil, false, err
	}
	if c.VerifySession(session, p.Cluster, p.Issuer(session.Issuer), at) != nil {
		return nil, false, access.ErrDenied
	}
	var names []string
	if c.AuthorizeSession(session, p.Cluster, p.Issuer(session.Issuer), at, "", access.ManageCluster, "") == nil {
		d, err := p.Members(s)
		if err != nil {
			return nil, false, err
		}
		for _, e := range d.Entries {
			if e.Phase == membership.Active {
				names = append(names, e.Peer.ID)
			}
		}
	} else {
		limited = true
		projection, err := p.ProjectResources(s)
		if err != nil {
			return nil, false, err
		}
		for _, g := range projection.Goals {
			if g.Ingress != nil && c.AuthorizeSession(session, p.Cluster, p.Issuer(session.Issuer), at, g.Goal.Tenant, access.Read, goalReadNode(g.Goal.Node, g.Ingress)) == nil {
				names = append(names, g.Goal.Node)
			}
		}
	}
	slices.SortFunc(names, strings.Compare)
	for _, name := range slices.Compact(names) {
		if q.Node != "" && name != q.Node || name <= q.After {
			continue
		}
		owner, err := p.nodeOwner(s, name)
		if err != nil {
			continue // no server of that name now
		}
		nodes = append(nodes, IngressHealthNode{Node: name, Owner: owner})
	}
	return nodes, limited, nil
}

// NodeDrainState is one server's in-progress, else newest, drain.
type NodeDrainState struct{ Node, Operation, State string }

type NodeDrains struct {
	Schema uint8
	Items  []NodeDrainState `json:",omitempty"`
}

// NodeDrains is what NodeDrainStatus without an operation says of every
// server that has a drain.
func (p Policy) NodeDrains(s state.State, session access.Session, at int64) (NodeDrains, error) {
	out := NodeDrains{Schema: 1}
	current, err := p.Current(s)
	if err != nil {
		return out, err
	}
	c, err := current.Catalog(s)
	if err != nil || c.AuthorizeSession(session, p.Cluster, current.Issuer(session.Issuer), at, "", access.ManageCluster, "") != nil {
		return out, access.ErrDenied
	}
	d, err := p.Members(s)
	if err != nil {
		return out, err
	}
	apps, err := p.Apps(s)
	if err != nil {
		return out, err
	}
	rows := map[string]int{}
	for i := len(d.Drains) - 1; i >= 0; i-- {
		drain := d.Drains[i]
		j, seen := rows[drain.Node]
		if seen && out.Items[j].State == "Draining" {
			continue
		}
		status, err := current.nodeDrainStatus(s, apps, drain)
		if err != nil {
			return out, err
		}
		row := NodeDrainState{Node: drain.Node, Operation: status.Operation, State: status.State}
		if !seen {
			rows[drain.Node] = len(out.Items)
			out.Items = append(out.Items, row)
		} else if row.State == "Draining" {
			out.Items[j] = row
		}
	}
	slices.SortFunc(out.Items, func(a, b NodeDrainState) int { return strings.Compare(a.Node, b.Node) })
	return out, nil
}
