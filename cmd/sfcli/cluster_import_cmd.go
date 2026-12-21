// SPDX-License-Identifier: Apache-2.0

package main

import (
	"flag"
	"fmt"
	"time"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/exportbundle"
)

// clusterImportCommand is `sfcli cluster import`: re-register the operating
// data of an old cluster, from a bundle `cluster export` wrote, into this
// cluster. Re-registration is its own operation (adopt), never re-entry.
func clusterImportCommand(g *globals) *cli.Command {
	var check bool
	return &cli.Command{
		Name:  "import",
		Args:  "BUNDLE_DIR",
		Short: "Re-register an old cluster's operating data from an export bundle (system administrator)",
		Long: `--check reads the bundle and verifies it against its manifest without
contacting any cluster, then prints what it carries per kind and the snapshot
it was taken from. Nothing is written.`,
		Flags: func(fs *flag.FlagSet) {
			fs.BoolVar(&check, "check", false, "verify the bundle and print its contents; contact no cluster")
		},
		Run: func(c *cli.Context, args []string) error {
			if len(args) != 1 {
				return cli.Usagef("import takes the bundle directory")
			}
			if !check {
				return cli.Usagef("only --check is available in this build")
			}
			b, m, err := exportbundle.Read(args[0])
			if err != nil {
				return err
			}
			counts := map[string]int{}
			sealed := 0
			for _, it := range b.Items {
				counts[it.Kind]++
				if len(it.Sealed) > 0 {
					sealed++
				}
			}
			fmt.Fprintf(c.Out, "bundle %s: verified (digest %s)\n", m.ID, m.Digest)
			fmt.Fprintf(c.Out, "snapshot index %d, taken at %d (unix ms) %s\n", m.SnapshotIndex, m.SnapshotAt, time.UnixMilli(int64(m.SnapshotAt)).UTC().Format(time.RFC3339))
			for _, k := range exportbundle.Kinds {
				fmt.Fprintf(c.Out, "  %-10s %d\n", k, counts[k])
			}
			fmt.Fprintf(c.Out, "%d item(s) carry a sealed secret; this check does not open them\n", sealed)
			return nil
		},
	}
}
