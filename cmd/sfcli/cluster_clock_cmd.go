// SPDX-License-Identifier: Apache-2.0

package main

import (
	"flag"
	"fmt"
	"strconv"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// clusterClockSkewCommand shows or sets the cluster's clock skew window
// (devel/design/clock-skew.md).
func clusterClockSkewCommand(g *globals) *cli.Command {
	var f changeFlags
	return &cli.Command{
		Name:  "clock-skew",
		Args:  "[WINDOW]",
		Short: "Show or set how far machines' clocks may differ (system administrator)",
		Long: fmt.Sprintf(`Times one machine stamps and another checks (logins, signed changes,
grants, reports) may differ by at most this window; anything beyond it is
refused with a clock skew error that says by how much. The default is %ds.
Change it only for a cluster on an unusual network.

WINDOW is seconds or a duration (90, 90s, 2m), from %ds to %ds. Without it,
shows the window and how far this computer's clock is from the cluster's.`, access.ClockSkewDefaultSeconds, access.ClockSkewMinSeconds, access.ClockSkewMaxSeconds),
		Flags: func(fs *flag.FlagSet) { f.register(fs, false, false) },
		Run: func(c *cli.Context, args []string) error {
			if len(args) > 1 {
				return cli.Usagef("clock-skew takes a window or nothing")
			}
			var seconds int64
			if len(args) == 1 {
				var ok bool
				if seconds, ok = parseClockSkew(args[0]); !ok {
					return cli.Usagef("clock-skew window must be %ds to %ds (for example 60, 90s or 2m)", access.ClockSkewMinSeconds, access.ClockSkewMaxSeconds)
				}
			}
			s, err := g.open(c)
			if err != nil {
				return err
			}
			defer s.Close()
			ctx, cancel := g.Deadline(c)
			defer cancel()
			sent := time.Now()
			view, err := s.Client.Whoami(ctx, s.Target, s.Stored.Session)
			if err != nil {
				return err
			}
			received := time.Now()
			if view.Now <= 0 {
				return fmt.Errorf("the server is older than the clock skew policy; upgrade it first")
			}
			if len(args) == 0 {
				offset := time.UnixMilli(view.Now).Sub(sent.Add(received.Sub(sent) / 2)).Round(time.Second)
				return cli.Print(c.Out, g.output.Format(), struct {
					Seconds      int64  `json:"seconds"`
					Revision     uint64 `json:"revision"`
					OffsetMillis int64  `json:"offset_ms"`
				}{view.ClockSkew, view.ClockRevision, offset.Milliseconds()}, func() cli.Rows {
					t := cli.Rows{Header: []string{"window", "revision", "this computer"}}
					t.Add(fmt.Sprintf("%ds", view.ClockSkew), view.ClockRevision, clockOffsetText(offset))
					return t
				})
			}
			if view.ClockRevision != 0 && view.ClockSkew == seconds {
				fmt.Fprintf(c.Out, "the clock skew window is already %ds\n", seconds)
				return nil
			}
			return g.apply(c, s, change{Summary: fmt.Sprintf("cluster clock-skew %ds", seconds), ID: f.id.Get(), Action: control.ClockSkewAction,
				Expected: f.expect(view.ClockRevision), Payload: control.ClockSkewChange{Seconds: seconds}}, false)
		},
	}
}

// parseClockSkew reads a window: whole seconds or a Go duration.
func parseClockSkew(v string) (int64, bool) {
	seconds, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		d, derr := time.ParseDuration(v)
		if derr != nil || d%time.Second != 0 {
			return 0, false
		}
		seconds = int64(d / time.Second)
	}
	return seconds, access.ValidClockSkew(seconds)
}

// clockOffsetText says how far this computer's clock is from the cluster's
// (offset = cluster - this computer).
func clockOffsetText(offset time.Duration) string {
	switch {
	case offset > 0:
		return offset.String() + " behind"
	case offset < 0:
		return (-offset).String() + " ahead"
	}
	return "in step"
}
