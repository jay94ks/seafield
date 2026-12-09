// SPDX-License-Identifier: Apache-2.0

package main

import (
	"flag"
	"fmt"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
)

func nodeCleanupCommand(g *globals) *cli.Command {
	var f changeFlags
	return &cli.Command{
		Name:  "cleanup",
		Args:  "NODE",
		Short: "Let go of what a removed node left behind (system administrator)",
		Long: `After 'node remove --force', the cluster keeps the removed node's records
because nobody saw them closed. cleanup lets the ones that block other
nodes go: its network members and their TUN and bridge sources. They are
recorded as abandoned, not closed. Records that follow the node name
(quotas, storage roots, placements) stay for a node of the same name, and
volume data is never deleted. --dry-run lists everything first.`,
		Flags: func(fs *flag.FlagSet) { f.register(fs, false, true) },
		Run: func(c *cli.Context, args []string) error {
			node, err := nodeArg(args, "cleanup")
			if err != nil {
				return err
			}
			s, err := g.open(c)
			if err != nil {
				return err
			}
			defer s.Close()
			if node, err = g.node(c, s, node); err != nil {
				return err
			}
			shown := g.nodeShown(c, s, node)
			ctx, cancel := g.Deadline(c)
			defer cancel()
			plan, err := s.Client.NodeCleanupPlan(ctx, s.Target, s.Stored.Session, node)
			if err != nil {
				return err
			}
			abandon := 0
			for _, it := range plan.Items {
				if it.State == control.CleanupAbandon {
					abandon++
				}
			}
			if f.dryRun || abandon == 0 {
				if err := cli.Print(c.Out, g.output.Format(), plan, func() cli.Rows {
					t := cli.Rows{Header: []string{"kind", "target", "state", "reason"}}
					for _, it := range plan.Items {
						t.Add(it.Kind, it.Target, it.State, it.Reason)
					}
					return t
				}); err != nil {
					return err
				}
				if abandon == 0 && !f.dryRun {
					if plan.Done {
						fmt.Fprintf(c.Err, "node %s (%s): nothing left to clean up\n", shown, plan.Phase)
						return nil
					}
					return fmt.Errorf("node %s: nothing can be cleaned up yet; see the blocked rows", shown)
				}
				return nil
			}
			fmt.Fprintf(c.Err, "node %s (%s): letting go of %d records\n", shown, plan.Phase, abandon)
			return g.apply(c, s, change{Summary: "node cleanup " + shown, ID: f.id.Get(), Action: control.NodeCleanupAction,
				Expected: f.expect(plan.Expected), Payload: control.NodeCleanupChange{Node: node, Key: plan.Key}}, false)
		},
	}
}
