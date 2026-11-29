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

// nodeRootCommandTree is `sfcli node root`: which tenants a system
// administrator lets run root-mode containers on which node
// (devel/design/root-containers.md). A grant only narrows the node's own
// node.yaml containers.root; without that the node never runs one.
func nodeRootCommandTree(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "root",
		Short: "Show or change which tenants may run root containers on a node (system administrator)",
		Sub: []*cli.Command{
			nodeRootListCommand(g),
			nodeRootChangeCommand(g, "allow"),
			nodeRootChangeCommand(g, "revoke"),
		},
	}
}

func nodeRootListCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "list",
		Short: "List nodes and the tenants granted root containers there",
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 0 {
				return cli.Usagef("list takes no arguments")
			}
			ctx, cancel := g.Deadline(c)
			defer cancel()
			v, err := s.Client.RootGrants(ctx, s.Target, s.Stored.Session)
			if err != nil {
				return err
			}
			return cli.Print(c.Out, g.output.Format(), v, func() cli.Rows {
				rows := cli.Rows{Header: []string{"node", "tenants"}}
				for _, gr := range v.Book.Grants {
					rows.Add(gr.Node, strings.Join(gr.Tenants, ", "))
				}
				if len(v.Book.Grants) == 0 {
					rows.Add("-", fmt.Sprintf("no grants (revision %d)", v.Book.Revision))
				}
				return rows
			})
		}),
	}
}

func nodeRootChangeCommand(g *globals, verb string) *cli.Command {
	var id cli.IDFlag
	short := "Let tenants run root containers on a node (its node.yaml containers.root must list them too)"
	if verb == "revoke" {
		short = "Stop tenants running root containers on a node; their running root containers stop now"
	}
	return &cli.Command{
		Name:  verb,
		Args:  "NODE TENANT...",
		Short: short,
		Flags: func(fs *flag.FlagSet) {
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) < 2 {
				return cli.Usagef("%s takes NODE and one or more TENANT", verb)
			}
			tenants := slices.Clone(args[1:])
			slices.Sort(tenants)
			tenants = slices.Compact(tenants)
			ctx, cancel := g.Deadline(c)
			v, err := s.Client.RootGrants(ctx, s.Target, s.Stored.Session)
			cancel()
			if err != nil {
				return err
			}
			grant := []control.RootGrant{{Node: args[0], Tenants: tenants}}
			var d control.RootGrantDelta
			if verb == "allow" {
				d.Grant = grant
			} else {
				d.Revoke = grant
			}
			opID := id.Get()
			summary := fmt.Sprintf("root containers %s %s: %s", verb, args[0], strings.Join(tenants, ", "))
			if _, err := g.send(c, s, change{Summary: summary, ID: opID, Action: control.RootGrantAction, Expected: v.Book.Revision, Payload: d}); err != nil {
				return err
			}
			fmt.Fprintf(c.Out, "root containers %s: %s on %s (revision %d -> %d, %s)\n", verb, strings.Join(tenants, ", "), args[0], v.Book.Revision, v.Book.Revision+1, opID)
			if verb == "allow" {
				fmt.Fprintf(c.Out, "the node runs them only if its node.yaml containers.root lists the tenant (or \"*\")\n")
			}
			return nil
		}),
	}
}
