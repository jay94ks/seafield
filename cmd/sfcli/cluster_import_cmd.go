// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/exportbundle"
)

// clusterImportCommand is `sfcli cluster import`: re-register the operating
// data of an old cluster, from a bundle `cluster export` wrote, into this
// cluster. Re-registration is its own operation (adopt), never re-entry.
func clusterImportCommand(g *globals) *cli.Command {
	var check, dryRun bool
	var only string
	return &cli.Command{
		Name:  "import",
		Args:  "BUNDLE_DIR",
		Short: "Re-register an old cluster's operating data from an export bundle (system administrator)",
		Long: `--check reads the bundle and verifies it against its manifest without
contacting any cluster, then prints what it carries per kind and the snapshot
it was taken from. Nothing is written.

--dry-run reads the bundle, then asks this cluster what it has adopted of each
kind and prints, in re-registration order, what an import would adopt and what
it would skip because it is already adopted from the same export. It changes
nothing. It stops with an error when an item was adopted from a different
export, or when this cluster holds an adopted item the bundle does not.`,
		Flags: func(fs *flag.FlagSet) {
			fs.BoolVar(&check, "check", false, "verify the bundle and print its contents; contact no cluster")
			fs.BoolVar(&dryRun, "dry-run", false, "print what an import would adopt and skip; change nothing")
			fs.StringVar(&only, "only", "", "adopt or plan only these `kinds` (comma-separated); the rest are left alone")
		},
		Run: func(c *cli.Context, args []string) error {
			if len(args) != 1 {
				return cli.Usagef("import takes the bundle directory")
			}
			if check && dryRun {
				return cli.Usagef("--check and --dry-run are different modes; give one")
			}
			var kinds []string
			for _, k := range strings.Split(only, ",") {
				if k = strings.TrimSpace(k); k == "" {
					continue
				}
				if !slices.Contains(exportbundle.Kinds, k) {
					return cli.Usagef("--only: %q is not a kind of the bundle (%s)", k, strings.Join(exportbundle.Kinds, ", "))
				}
				kinds = append(kinds, k)
			}
			if check && len(kinds) > 0 {
				return cli.Usagef("--only goes with --dry-run or a real import, not --check")
			}
			if dryRun {
				b, _, err := exportbundle.Read(args[0])
				if err != nil {
					return err
				}
				sess, err := g.open(c)
				if err != nil {
					return err
				}
				defer sess.Close()
				ctx, cancel := g.Deadline(c)
				defer cancel()
				return dryRunImport(ctx, c.Out, importTarget{send: clusterSender{g: g, c: c, s: sess}, only: kinds}, keepKinds(b, kinds))
			}
			if !check {
				return realImport(c, g, args[0], kinds)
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

// dryRunImport prints the plan of an import of b into t, in order, and the
// totals per kind. It calls Adopted only.
func dryRunImport(ctx context.Context, out io.Writer, t exportbundle.Target, b exportbundle.Bundle) error {
	steps, err := exportbundle.Plan(ctx, t, b)
	if err != nil {
		return err
	}
	adopt := map[string]int{}
	skip := map[string]int{}
	for _, s := range steps {
		fmt.Fprintf(out, "%-6s %s/%s\n", s.Action, s.Kind, s.OldID)
		if s.Action == "adopt" {
			adopt[s.Kind]++
		} else {
			skip[s.Kind]++
		}
	}
	fmt.Fprintln(out, "dry run: nothing was changed")
	total := 0
	for _, k := range exportbundle.Kinds {
		if adopt[k]+skip[k] > 0 {
			fmt.Fprintf(out, "  %-16s adopt %d, skip %d\n", k, adopt[k], skip[k])
		}
		total += adopt[k]
	}
	fmt.Fprintf(out, "%d item(s) would be adopted\n", total)
	return nil
}

// realImport adopts the bundle into this cluster, in kind order. Re-running it
// continues where it stopped: what is adopted is recorded in the cluster.
func realImport(c *cli.Context, g *globals, dir string, kinds []string) error {
	b, m, err := exportbundle.Read(dir)
	if err != nil {
		return err
	}
	sess, err := g.open(c)
	if err != nil {
		return err
	}
	defer sess.Close()
	if err = g.Prompter(c).Confirm(fmt.Sprintf("Re-register the %d item(s) of bundle %s into this cluster?", len(b.Items), m.ID)); err != nil {
		return err
	}
	t := importTarget{send: clusterSender{g: g, c: c, s: sess}, only: kinds, warn: func(w string) { fmt.Fprintln(c.Err, "warning: "+w) }}
	steps, err := exportbundle.Import(c.Ctx, t, keepKinds(b, kinds))
	adopted, skipped := 0, 0
	for _, s := range steps {
		switch {
		case s.Action == "skip":
			skipped++
		case s.NewID != "":
			adopted++
			fmt.Fprintf(c.Out, "adopted %s/%s -> %s\n", s.Kind, s.OldID, s.NewID)
		}
	}
	fmt.Fprintf(c.Out, "%d adopted, %d already adopted\n", adopted, skipped)
	return err
}

// keepKinds is the bundle with only the items of kinds (all when none given).
func keepKinds(b exportbundle.Bundle, kinds []string) exportbundle.Bundle {
	if len(kinds) == 0 {
		return b
	}
	b.Items = slices.DeleteFunc(slices.Clone(b.Items), func(it exportbundle.Item) bool { return !slices.Contains(kinds, it.Kind) })
	return b
}
