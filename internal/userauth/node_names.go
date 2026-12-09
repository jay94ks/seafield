// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"errors"
	"fmt"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/nodeid"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

var _ = define(api.NodeNamesMethod, true, func(_ context.Context, s Service, view cluster.View, _ access.Session, _ api.NodeNamesQuery) (api.NodeNamesReply, string) {
	d, err := s.Policy.Members(view.State)
	if err != nil {
		return api.NodeNamesReply{}, "unavailable"
	}
	out := api.NodeNamesReply{Nodes: make([]api.NodeName, 0, len(d.Entries))}
	for _, e := range d.Entries {
		_, gone := d.GonePhase(e.Peer.ID)
		out.Nodes = append(out.Nodes, api.NodeName{ID: e.Peer.ID, Name: string(e.Peer.Name), Gone: gone, Revision: e.Revision})
	}
	return out, "ok"
})

// NodeNames is the cluster's name<->id table.
func (c Client) NodeNames(ctx context.Context, target sfcp.Peer, session access.Session) (NodeTable, error) {
	r, err := call(ctx, c, target, session, api.NodeNamesMethod, api.NodeNamesQuery{})
	if err != nil {
		return NodeTable{}, err
	}
	if len(r.Nodes) > 1024 {
		return NodeTable{}, sfcp.ErrFrame
	}
	return NodeTable{Nodes: r.Nodes}, nil
}

// ErrNoNode: no server has the name or id a person gave.
var ErrNoNode = errors.New("no node of that name")

// NodeTable turns what people type into server ids and back.
type NodeTable struct{ Nodes []api.NodeName }

// ID is the server ref names: the live server of that name, else a server
// with that id, else the latest server of that name that left (the same
// rule as membership.Directory.Resolve).
func (t NodeTable) ID(ref string) (string, error) {
	if ref == "" {
		return "", nil
	}
	for _, n := range t.Nodes {
		if n.Name == ref && !n.Gone {
			return n.ID, nil
		}
	}
	for _, n := range t.Nodes {
		if n.ID == ref {
			return n.ID, nil
		}
	}
	id, latest := "", uint64(0)
	for _, n := range t.Nodes {
		if n.Name == ref && n.Revision >= latest {
			id, latest = n.ID, n.Revision
		}
	}
	if id != "" {
		return id, nil
	}
	if nodeid.Text(ref) {
		return ref, nil
	}
	return "", fmt.Errorf("%w: %s", ErrNoNode, ref)
}

// Name is how people call server id: its name, or the id when the table
// has no name for it.
func (t NodeTable) Name(id string) string {
	for _, n := range t.Nodes {
		if n.ID == id && n.Name != "" {
			return n.Name
		}
	}
	return id
}

// resolveChangeNodes is change with the node names in its payload turned
// into ids. It reads the table only when a reference is not already an id.
func (c Client) resolveChangeNodes(ctx context.Context, target sfcp.Peer, session access.Session, change control.Change) (control.Change, error) {
	var table *NodeTable
	return control.ResolveNodeRefs(change, func(ref string) (string, error) {
		if nodeid.Text(ref) {
			return ref, nil
		}
		if table == nil {
			t, err := c.NodeNames(ctx, target, session)
			if err != nil {
				return "", err
			}
			table = &t
		}
		return table.ID(ref)
	})
}

// sameNode reports whether server id in a reply is the one ref asked for:
// the same id, or any id for a name (the server turned the name into the
// id; only it holds the table).
func sameNode(id, ref string) bool {
	return id == ref || !nodeid.Text(ref) && nodeid.Text(id)
}
