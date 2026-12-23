// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"path"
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
	var old oldCluster
	return &cli.Command{
		Name:  "import",
		Args:  "BUNDLE_DIR",
		Short: "Re-register an old cluster's operating data from an export bundle (system administrator)",
		Long: `--check reads the bundle and verifies it against its manifest without
contacting any cluster, then prints what it carries per kind and the snapshot
it was taken from. Nothing is written.

--dry-run reads the bundle, then asks this cluster what it has adopted of each
kind and prints, in re-registration order, what an import would adopt and what
it would skip because it is already adopted from the same export. It also
asks every node that holds a volume to be adopted whether the old cluster is
stopped on it (a read-only question), and lists the nodes where the old sfcd
still runs or the old state root is missing or unreadable. It changes
nothing. It stops with an error when an item was adopted from a different
export, or when this cluster holds an adopted item the bundle does not, and
when a node with volumes does not confirm the old cluster is stopped.

A volume is adopted only after its node proves the old cluster is stopped (two
clusters never write one disk). The old state root defaults to /var/lib/sfc and
the old socket to /run/sfc/mgmt.sock; if the migration guide had you move the
old directory aside, name it with --old-root (every node) or --old-root-node
(one node). A path that does not exist is a refusal, never "stopped".`,
		Flags: func(fs *flag.FlagSet) {
			fs.BoolVar(&check, "check", false, "verify the bundle and print its contents; contact no cluster")
			fs.BoolVar(&dryRun, "dry-run", false, "print what an import would adopt and skip; change nothing")
			fs.StringVar(&old.Root, "old-root", "", "the old cluster's state `dir` on every node (default /var/lib/sfc)")
			fs.Func("old-root-node", "the old state dir of one node, as `NODE=DIR` (repeatable)", func(v string) error {
				n, p, ok := strings.Cut(v, "=")
				if !ok || n == "" || !validOldPath(p) {
					return fmt.Errorf("want NODE=DIR with an absolute, clean DIR, got %q", v)
				}
				if old.Roots == nil {
					old.Roots = map[string]string{}
				}
				old.Roots[n] = p
				return nil
			})
			fs.Func("old-socket", "a local `socket` of the old daemon (repeatable; default /run/sfc/mgmt.sock)", func(v string) error {
				if !validOldPath(v) {
					return fmt.Errorf("want an absolute, clean socket path, got %q", v)
				}
				old.Sockets = append(old.Sockets, v)
				return nil
			})
			fs.StringVar(&only, "only", "", "adopt or plan only these `kinds` (comma-separated); the rest are left alone")
		},
		Run: func(c *cli.Context, args []string) error {
			if len(args) != 1 {
				return cli.Usagef("import takes the bundle directory")
			}
			if check && dryRun {
				return cli.Usagef("--check and --dry-run are different modes; give one")
			}
			if old.Root != "" && !validOldPath(old.Root) {
				return cli.Usagef("--old-root wants an absolute, clean directory, got %q", old.Root)
			}
			if check && (old.Root != "" || len(old.Roots) > 0 || len(old.Sockets) > 0) {
				return cli.Usagef("--check contacts no cluster; the old-state options go with --dry-run or a real import")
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
				return dryRunImport(ctx, c.Out, importTarget{send: clusterSender{g: g, c: c, s: sess}, only: kinds, old: old}, keepKinds(b, kinds))
			}
			if !check {
				return realImport(c, g, args[0], kinds, old)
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
	appReport(out, b)
	if q, ok := t.(interface {
		StopQuestions(context.Context, exportbundle.Bundle, []exportbundle.Step) ([]stopAnswer, error)
	}); ok {
		answers, err := q.StopQuestions(ctx, b, steps)
		if err != nil {
			return err
		}
		bad := 0
		for _, a := range answers {
			if a.OK {
				fmt.Fprintf(out, "old cluster stopped on %s (%s)\n", a.Node, a.Root)
				continue
			}
			bad++
			fmt.Fprintf(out, "NOT STOPPED on %s (%s): %s\n", a.Node, a.Root, a.Reason)
		}
		if bad > 0 {
			return fmt.Errorf("%d node(s) with volumes do not confirm that the old cluster is stopped; stop it (or name its state root with --old-root or --old-root-node), then run the import again", bad)
		}
	}
	return nil
}

// validOldPath is an absolute, clean path on the node, which is Linux whatever
// this machine is (the node checks the rest).
func validOldPath(p string) bool {
	return strings.HasPrefix(p, "/") && path.Clean(p) == p && len(p) <= 1024
}

// realImport adopts the bundle into this cluster, in kind order. Re-running it
// continues where it stopped: what is adopted is recorded in the cluster.
func realImport(c *cli.Context, g *globals, dir string, kinds []string, old oldCluster) error {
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
	t := importTarget{send: clusterSender{g: g, c: c, s: sess}, only: kinds, old: old, warn: func(w string) { fmt.Fprintln(c.Err, "warning: "+w) }}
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
	if err == nil {
		appReport(c.Out, keepKinds(b, kinds))
	}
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
