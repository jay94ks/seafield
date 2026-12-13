// SPDX-License-Identifier: Apache-2.0

package main

import (
	"flag"
	"fmt"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// diagnosticsCommand is `sfcli diagnostics`: who may read which server's
// diagnostic records (the bundle, sfcd's log ring, inspect topics). A
// system administrator grants it; a system administrator needs a grant to
// read too. Debug logs themselves are switched on only in each server's
// node.yaml (devel/design/diagnostics.md).
func diagnosticsCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "diagnostics",
		Short: "Show or change who may read nodes' diagnostic records (system administrator)",
		Sub: []*cli.Command{
			diagnosticsGrantsCommand(g),
			diagnosticsChangeCommand(g, "grant"),
			diagnosticsChangeCommand(g, "revoke"),
		},
	}
}

func diagnosticsGrantsCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "grants",
		Short: "List accounts and the nodes whose diagnostics they may read",
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 0 {
				return cli.Usagef("grants takes no arguments")
			}
			ctx, cancel := g.Deadline(c)
			defer cancel()
			v, err := s.Client.DiagnosticsReads(ctx, s.Target, s.Stored.Session)
			if err != nil {
				return err
			}
			return cli.Print(c.Out, g.output.Format(), v, func() cli.Rows {
				rows := cli.Rows{Header: []string{"user", "nodes"}}
				for _, gr := range v.Book.Grants {
					rows.Add(gr.User, diagnosticsNodesText(gr.Nodes))
				}
				if len(v.Book.Grants) == 0 {
					rows.Add("-", fmt.Sprintf("no grants (revision %d)", v.Book.Revision))
				}
				return rows
			})
		}),
	}
}

// resolveDiagnosticsNodes maps node names (or ids) to ids; sorting and
// de-duplicating come after, on the ids.
func resolveDiagnosticsNodes(g *globals, c *cli.Context, s *session, refs []string) ([]string, error) {
	ids := make([]string, 0, len(refs))
	for _, ref := range refs {
		id, err := g.node(c, s, ref)
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// canonicalDiagnosticsNodes is the order the book requires: ids sorted, no
// repeats. It runs on ids, after names are resolved (lab 2026-12-13: names
// sorted by name were not sorted by id and the change was refused).
func canonicalDiagnosticsNodes(ids []string) []string {
	ids = slices.Clone(ids)
	slices.Sort(ids)
	return slices.Compact(ids)
}

func diagnosticsNodesText(nodes []string) string {
	out := make([]string, len(nodes))
	for i, n := range nodes {
		if n == control.DiagnosticsAllNodes {
			n = "all nodes"
		} else {
			n = cli.NodeName(n)
		}
		out[i] = n
	}
	return strings.Join(out, ", ")
}

func diagnosticsChangeCommand(g *globals, verb string) *cli.Command {
	var id cli.IDFlag
	var nodes listFlag
	var all bool
	short := "Let an account read the diagnostics of nodes"
	if verb == "revoke" {
		short = "Stop an account reading the diagnostics of nodes"
	}
	return &cli.Command{
		Name:  verb,
		Args:  "USER (--node NODE... | --all)",
		Short: short,
		Flags: func(fs *flag.FlagSet) {
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.Var(&nodes, "node", "node `name`; repeat for more")
			fs.BoolVar(&all, "all", false, "every node, also ones added later")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 1 {
				return cli.Usagef("%s takes one USER", verb)
			}
			if all == (len(nodes) > 0) {
				return cli.Usagef("give --node NODE (one or more) or --all")
			}
			list := slices.Clone([]string(nodes))
			if all {
				list = []string{control.DiagnosticsAllNodes}
			} else {
				// People give names; the book holds ids, sorted by id.
				ids, err := resolveDiagnosticsNodes(g, c, s, list)
				if err != nil {
					return err
				}
				list = ids
			}
			list = canonicalDiagnosticsNodes(list)
			ctx, cancel := g.Deadline(c)
			v, err := s.Client.DiagnosticsReads(ctx, s.Target, s.Stored.Session)
			cancel()
			if err != nil {
				return err
			}
			grant := []control.DiagnosticsReadGrant{{User: args[0], Nodes: list}}
			var d control.DiagnosticsReadDelta
			if verb == "grant" {
				d.Grant = grant
			} else {
				d.Revoke = grant
			}
			opID := id.Get()
			summary := fmt.Sprintf("diagnostics %s %s %s", verb, args[0], diagnosticsNodesText(list))
			if _, err := g.send(c, s, change{Summary: summary, ID: opID, Action: control.DiagnosticsReadAction, Expected: v.Book.Revision, Payload: d}); err != nil {
				return err
			}
			fmt.Fprintf(c.Out, "diagnostics read %s: %s on %s (revision %d -> %d, %s)\n", verb, args[0], diagnosticsNodesText(list), v.Book.Revision, v.Book.Revision+1, opID)
			return nil
		}),
	}
}
