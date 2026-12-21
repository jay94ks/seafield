// SPDX-License-Identifier: Apache-2.0

package main

import (
	"flag"
	"fmt"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// clusterExportableCommand shows or sets the cluster's exportable setting
// (next-version/exportable-flag.md).
func clusterExportableCommand(g *globals) *cli.Command {
	var f changeFlags
	return &cli.Command{
		Name:  "exportable",
		Args:  "[on|off]",
		Short: "Show or set whether the cluster may be exported (system administrator)",
		Long: `While the setting is off (the default) the cluster refuses seal-export and
snapshot-export. Turn it on only for the export window and off right after;
each change is recorded in the event log as exportable-changed.

Without on or off, shows the setting.`,
		Flags: func(fs *flag.FlagSet) { f.register(fs, false, false) },
		Run: func(c *cli.Context, args []string) error {
			if len(args) > 1 || len(args) == 1 && args[0] != "on" && args[0] != "off" {
				return cli.Usagef("exportable takes on, off or nothing")
			}
			s, err := g.open(c)
			if err != nil {
				return err
			}
			defer s.Close()
			ctx, cancel := g.Deadline(c)
			defer cancel()
			view, err := s.Client.Whoami(ctx, s.Target, s.Stored.Session)
			if err != nil {
				return err
			}
			if len(args) == 0 {
				return cli.Print(c.Out, g.output.Format(), struct {
					Exportable bool   `json:"exportable"`
					Revision   uint64 `json:"revision"`
				}{view.Exportable, view.ExportRevision}, func() cli.Rows {
					t := cli.Rows{Header: []string{"exportable", "revision"}}
					t.Add(map[bool]string{true: "on", false: "off"}[view.Exportable], view.ExportRevision)
					return t
				})
			}
			on := args[0] == "on"
			if view.Exportable == on {
				fmt.Fprintf(c.Out, "exportable is already %s\n", args[0])
				return nil
			}
			return g.apply(c, s, change{Summary: "cluster exportable " + args[0], ID: f.id.Get(), Action: control.ExportableAction,
				Expected: f.expect(view.ExportRevision), Payload: access.ExportPolicyChange{On: on}}, false)
		},
	}
}
