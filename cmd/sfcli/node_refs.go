// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/nodeid"
	"github.com/jay94ks/seafield/internal/userauth"
)

// People name servers; the cluster keys them by id
// (devel/design/node-internal-id.md). A command turns every server a person
// typed into its id before it compares it with what it read or computes a
// change from it, and shows ids by name. The table is read once per
// session, on first use.

// nodeTable is the cluster's name<->id table.
func (s *session) nodeTable(ctx context.Context) (userauth.NodeTable, error) {
	s.nodesMu.Lock()
	defer s.nodesMu.Unlock()
	if s.nodes != nil {
		return *s.nodes, nil
	}
	t, err := s.Client.NodeNames(ctx, s.Target, s.Stored.Session)
	if err != nil {
		return userauth.NodeTable{}, fmt.Errorf("read node names: %w", err)
	}
	s.nodes = &t
	return t, nil
}

// nodeID is the id of the server ref names (a name or an id).
func (s *session) nodeID(ctx context.Context, ref string) (string, error) {
	if ref == "" {
		return "", nil
	}
	t, err := s.nodeTable(ctx)
	if err != nil {
		return "", err
	}
	id, err := t.ID(ref)
	if errors.Is(err, userauth.ErrNoNode) {
		return "", noNodeError(ref)
	}
	return id, err
}

// noNodeError: no server has the name or id a person gave.
type noNodeError string

func (e noNodeError) Error() string { return "no node " + string(e) }
func (e noNodeError) Unwrap() error { return userauth.ErrNoNode }

// nodeIDs is nodeID for each ref, in order.
func (s *session) nodeIDs(ctx context.Context, refs []string) ([]string, error) {
	out := make([]string, 0, len(refs))
	for _, ref := range refs {
		id, err := s.nodeID(ctx, ref)
		if err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, nil
}

// nodeName is how a server id is shown: its name, or the id when the
// table has none (or cannot be read).
func (s *session) nodeName(ctx context.Context, id string) string {
	t, err := s.nodeTable(ctx)
	if err != nil {
		return id
	}
	return t.Name(id)
}

// nodeNames is nodeName for each id, in order.
func (s *session) nodeNames(ctx context.Context, ids []string) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, s.nodeName(ctx, id))
	}
	return out
}

// node is nodeID under the command's deadline: a command calls it on the
// server a person named before anything else uses it.
func (g *globals) node(c *cli.Context, s *session, ref string) (string, error) {
	ctx, cancel := g.Deadline(c)
	defer cancel()
	return s.nodeID(ctx, ref)
}

// nodeShown is how server id is shown under the command's deadline.
func (g *globals) nodeShown(c *cli.Context, s *session, id string) string {
	ctx, cancel := g.Deadline(c)
	defer cancel()
	return s.nodeName(ctx, id)
}

// showNode is cli.ShowNode for this session: a server id by name. The
// table is read the first time a table shows a server.
func (s *session) showNode(timeout time.Duration) func(string) string {
	return func(id string) string {
		if !nodeid.Text(id) {
			return id
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		return s.nodeName(ctx, id)
	}
}
