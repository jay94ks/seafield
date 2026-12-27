// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/jay94ks/seafield/internal/access"
	"io"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/exportbundle"
)

// clusterImportCommand is `sfcli cluster import`: re-register the operating
// data of an old cluster, from a bundle `cluster export` wrote, into this
// cluster. Re-registration is its own operation (adopt), never re-entry.
func clusterImportCommand(g *globals) *cli.Command {
	var check, dryRun, allowFirst bool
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
			fs.BoolVar(&allowFirst, "allow-first-bundle", false, "import the bundle of the first import after the switch (it is refused by default: use the last export)")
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
				if err := checkItems(b); err != nil {
					return err
				}
				if err := checkNodeReferences(b); err != nil {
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
				return realImport(c, g, args[0], kinds, old, allowFirst)
			}
			b, m, err := exportbundle.Read(args[0])
			if err != nil {
				return err
			}
			if err := checkItems(b); err != nil {
				return err
			}
			counts := map[string]int{}
			sealed := 0
			for _, it := range b.Items {
				counts[it.Kind]++
				if len(it.Boxes) > 0 {
					sealed++
				}
			}
			fmt.Fprintf(c.Out, "bundle %s: verified (digest %s)\n", m.ID, m.Digest)
			fmt.Fprintf(c.Out, "snapshot index %d, taken at %d (unix ms) %s\n", m.SnapshotIndex, m.SnapshotAt, time.UnixMilli(int64(m.SnapshotAt)).UTC().Format(time.RFC3339))
			for _, k := range exportbundle.Kinds {
				fmt.Fprintf(c.Out, "  %-10s %d\n", k, counts[k])
			}
			fmt.Fprintf(c.Out, "%d item(s) carry a sealed secret; this check does not open them\n", sealed)
			// Last, so the summary above is printed whatever it finds.
			return checkNodeReferences(b)
		},
	}
}

// checkItems refuses, before any cluster is asked, an item this build reads
// and finds unusable.
func checkItems(b exportbundle.Bundle) error {
	verifiers := map[string]bool{}
	for _, it := range b.Items {
		if it.Kind == "user-credentials" {
			verifiers[it.OldID] = true
		}
	}
	for _, it := range b.Items {
		switch it.Kind {
		case "nodes":
			if err := control.CheckNodeItem(it.Data); err != nil {
				return err
			}
		case "registries":
			// A hosted registry that was made again on a row that was deleted keeps
			// its images in a folder of its own life. This build does not take that
			// folder over, and would not find the images, so it refuses the item
			// by name instead of ignoring the field.
			var d struct {
				Type string
				Life uint64
			}
			if json.Unmarshal(it.Data, &d) == nil && d.Type == "hosted" && d.Life != 0 {
				return fmt.Errorf("the hosted registry %s keeps its images in the folder of life %d (registry-%d), which this build does not take over: use a build that does, or export again after the registry is made anew", it.OldID, d.Life, d.Life)
			}
		case "users":
			// An account that names a verifier the bundle does not carry could
			// never log in with it: the export is incomplete.
			var d access.UserAdoption
			if json.Unmarshal(it.Data, &d) != nil {
				return fmt.Errorf("the account %s is not an account of an export", it.OldID)
			}
			for _, cr := range d.Credentials {
				if cr.VerifierRef != "" && !verifiers[cr.VerifierRef] {
					return fmt.Errorf("the account %s names the verifier %s of its credential %s, which the bundle does not carry: export again", it.OldID, cr.VerifierRef, cr.ID)
				}
			}
		}
	}
	return nil
}

// dryRunImport prints the plan of an import of b into t, in order, and the
// totals per kind. It calls Adopted only.
func dryRunImport(ctx context.Context, out io.Writer, t exportbundle.Target, b exportbundle.Bundle) error {
	steps, problems, err := exportbundle.PlanProblems(ctx, t, b)
	if err != nil {
		return err
	}
	adopt := map[string]int{}
	skip := map[string]int{}
	replace := map[string]int{}
	remove := map[string]int{}
	for _, s := range steps {
		if s.Kind == "registries" && (s.Action == "replace" || s.Action == "remove") {
			if err := hostedRegistryStays(s.OldID); err != nil {
				problems = append(problems, fmt.Errorf("%w: %v", exportbundle.ErrImport, err))
				continue
			}
		}
		if s.Kind == "networks" && s.Action == "remove" {
			problems = append(problems, fmt.Errorf("%w: %v", exportbundle.ErrImport, networkStays(s.OldID)))
			continue
		}
		if s.Kind == "tenants" && s.Action == "remove" {
			problems = append(problems, fmt.Errorf("%w: %v", exportbundle.ErrImport, tenantStays(s.OldID)))
			continue
		}
		fmt.Fprintf(out, "%-6s %s/%s\n", s.Action, s.Kind, s.OldID)
		switch s.Action {
		case "adopt":
			adopt[s.Kind]++
		case "replace":
			replace[s.Kind]++
		case "remove":
			remove[s.Kind]++
		default:
			skip[s.Kind]++
		}
	}
	fmt.Fprintln(out, "dry run: nothing was changed")
	if len(problems) > 0 {
		// Every item the import cannot take, at once: one reset of the standby
		// and not one per item.
		for _, p := range problems {
			fmt.Fprintf(out, "stops: %v\n", p)
		}
		return fmt.Errorf("%w: %d item(s) stop the import, listed above", exportbundle.ErrImport, len(problems))
	}
	total := 0
	for _, k := range exportbundle.Kinds {
		if adopt[k]+skip[k]+replace[k]+remove[k] > 0 {
			fmt.Fprintf(out, "  %-16s adopt %d, replace %d, remove %d, skip %d\n", k, adopt[k], replace[k], remove[k], skip[k])
		}
		total += adopt[k] + replace[k] + remove[k]
	}
	fmt.Fprintf(out, "%d item(s) would be adopted, replaced or removed\n", total)
	if adopt["user-credentials"]+skip["user-credentials"] > 0 {
		// The new cluster keeps no adopted record of a credential, so the plan
		// cannot say which are stored: the import checks each reference and
		// writes nothing for one that is stored.
		fmt.Fprintln(out, "user-credentials: a credential whose verifier is stored already is not written again; it is skipped when the import runs, though it is listed as adopt here")
	}
	appReport(out, b)
	var images error
	if q, ok := t.(interface {
		ImageQuestions(context.Context, io.Writer, exportbundle.Bundle) error
	}); ok {
		// Asked while the old cluster still runs, so that what is missing can
		// still be pulled by it.
		images = q.ImageQuestions(ctx, out, b)
	}
	if q, ok := t.(interface {
		SystemRangeQuestions(context.Context, io.Writer, exportbundle.Bundle) error
	}); ok {
		images = errors.Join(images, q.SystemRangeQuestions(ctx, out, b))
	}
	if q, ok := t.(interface {
		StopQuestions(context.Context, exportbundle.Bundle, []exportbundle.Step) ([]stopAnswer, error)
	}); ok {
		answers, err := q.StopQuestions(ctx, b, steps)
		if err != nil {
			return errors.Join(images, err)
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
			return errors.Join(images, fmt.Errorf("%d node(s) with volumes do not confirm that the old cluster is stopped; stop it (or name its state root with --old-root or --old-root-node), then run the import again", bad))
		}
	}
	return images
}

// validOldPath is an absolute, clean path on the node, which is Linux whatever
// this machine is (the node checks the rest).
func validOldPath(p string) bool {
	return strings.HasPrefix(p, "/") && path.Clean(p) == p && len(p) <= 1024
}

// realImport adopts the bundle into this cluster, in kind order. Re-running it
// continues where it stopped: what is adopted is recorded in the cluster.
func realImport(c *cli.Context, g *globals, dir string, kinds []string, old oldCluster, allowFirst bool) error {
	b, m, err := exportbundle.Read(dir)
	if err != nil {
		return err
	}
	if err := checkItems(b); err != nil {
		return err
	}
	if err := checkNodeReferences(b); err != nil {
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
	if err := guardBundle(c.Ctx, c.Out, t.send, m.ID, m.SnapshotIndex, m.SnapshotAt, allowFirst); err != nil {
		return err
	}
	steps, err := exportbundle.Import(c.Ctx, t, keepKinds(b, kinds))
	adopted, skipped, later := 0, 0, 0
	for _, s := range steps {
		switch {
		case s.Action == "later":
			later++
			fmt.Fprintf(c.Out, "later %s/%s\n", s.Kind, s.OldID)
		case s.Action == "skip":
			skipped++
		case s.Action == "remove":
			fmt.Fprintf(c.Out, "removed %s/%s\n", s.Kind, s.OldID)
		case s.Action == "replace" && s.NewID != "":
			adopted++
			fmt.Fprintf(c.Out, "replaced %s/%s -> %s\n", s.Kind, s.OldID, s.NewID)
		case s.NewID != "":
			adopted++
			fmt.Fprintf(c.Out, "adopted %s/%s -> %s\n", s.Kind, s.OldID, s.NewID)
		}
	}
	fmt.Fprintf(c.Out, "%d adopted, %d already adopted\n", adopted, skipped)
	if later > 0 {
		fmt.Fprintf(c.Out, "%d volume and app item(s) are left for after the switch: run the same command again then to finish them\n", later)
	}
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
