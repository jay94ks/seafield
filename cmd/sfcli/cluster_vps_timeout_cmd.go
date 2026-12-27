// SPDX-License-Identifier: Apache-2.0

package main

import (
	"flag"
	"fmt"
	"strconv"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// clusterVPSCreateWaitCommand shows or sets how long a VPS create may take.
func clusterVPSCreateWaitCommand(g *globals) *cli.Command {
	var f changeFlags
	return &cli.Command{
		Name:  "vps-create-timeout",
		Args:  "[MINUTES|default]",
		Short: "Show or set how long a VPS create may take (system administrator)",
		Long: `A VPS server that is not running with a public address after this many
minutes (10 unless set) is reported failed and deleted. The same wait holds a
delete of a server whose create reply was lost.

Without an argument, shows the setting.`,
		Flags: func(fs *flag.FlagSet) { f.register(fs, false, false) },
		Run: func(c *cli.Context, args []string) error {
			minutes := uint64(0)
			if len(args) > 1 {
				return cli.Usagef("vps-create-timeout takes MINUTES, default or nothing")
			}
			if len(args) == 1 && args[0] != "default" {
				n, err := strconv.ParseUint(args[0], 10, 32)
				if err != nil || n < 1 || n > access.MaxVPSCreateMinutes {
					return cli.Usagef("MINUTES is 1 to %d", access.MaxVPSCreateMinutes)
				}
				minutes = n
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
			if view.VPSCreateMinutes == 0 {
				return fmt.Errorf("the server does not have this setting yet: update it first")
			}
			if len(args) == 0 {
				return cli.Print(c.Out, g.output.Format(), struct {
					Minutes  uint32 `json:"minutes"`
					Revision uint64 `json:"revision"`
				}{view.VPSCreateMinutes, view.VPSRevision}, func() cli.Rows {
					t := cli.Rows{Header: []string{"minutes", "revision"}}
					t.Add(view.VPSCreateMinutes, view.VPSRevision)
					return t
				})
			}
			return g.apply(c, s, change{Summary: "cluster vps-create-timeout " + args[0], ID: f.id.Get(), Action: control.VPSCreateTimeoutAction,
				Expected: f.expect(view.VPSRevision), Payload: access.VPSPolicyChange{CreateMinutes: uint32(minutes)}}, false)
		},
	}
}
