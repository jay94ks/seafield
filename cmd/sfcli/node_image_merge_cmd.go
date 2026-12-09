// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"flag"
	"fmt"
	"time"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// nodeImageMergeCommand is `sfcli node image-merge`: the servers that merge
// identical image blobs into the cluster image store (system administrator).
func nodeImageMergeCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "image-merge",
		Short: "Show or turn image blob merging on a node on or off (system administrator)",
		Sub:   []*cli.Command{nodeImageMergeListCommand(g), nodeImageMergeSetCommand(g), nodeImageMergeBlobsCommand(g), nodeImageMergeDiscardCommand(g)},
	}
}

func readImageMerge(c *cli.Context, g *globals, s *session) (control.ImageMerge, error) {
	ctx, cancel := g.Deadline(c)
	defer cancel()
	v, err := s.Client.ImageMerge(ctx, s.Target, s.Stored.Session)
	return v.Book, err
}

func nodeImageMergeListCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "list",
		Short: "List every node and whether it merges image blobs",
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 0 {
				return cli.Usagef("list takes no arguments")
			}
			book, err := readImageMerge(c, g, s)
			if err != nil {
				return err
			}
			ctx, cancel := g.Deadline(c)
			defer cancel()
			d, err := readNodes(ctx, s)
			if err != nil {
				return err
			}
			type row struct {
				Node  string `json:"node"`
				Merge bool   `json:"merge"`
			}
			rows := []row{}
			for _, e := range d.Members {
				rows = append(rows, row{Node: e.Peer.ID, Merge: book.Enabled(e.Peer.ID)})
			}
			out := map[string]any{"revision": book.Revision, "nodes": rows}
			return cli.Print(c.Out, g.output.Format(), out, func() cli.Rows {
				t := cli.Rows{Header: []string{"node", "merge"}}
				for _, r := range rows {
					t.Add(r.Node, onOff(r.Merge))
				}
				return t
			})
		}),
	}
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

func nodeImageMergeSetCommand(g *globals) *cli.Command {
	var id cli.IDFlag
	var revision cli.RevisionFlag
	return &cli.Command{
		Name:  "set",
		Args:  "NODE on|off",
		Short: "Turn image blob merging on a node on or off",
		Long: `on makes the node merge identical image blobs into the cluster image
store from now on. off stops new merging; blobs already merged stay and are
still served.`,
		Flags: func(fs *flag.FlagSet) {
			fs.Var(&id, "id", "operation ID (default: a new one)")
			fs.Var(&revision, "if-revision", "apply only if the image-merge book is still at this revision")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 2 || args[1] != "on" && args[1] != "off" {
				return cli.Usagef("set needs NODE and on or off")
			}
			node, err := nodeArg(args[:1], "set")
			if err != nil {
				return err
			}
			if node, err = g.node(c, s, node); err != nil {
				return err
			}
			shown := g.nodeShown(c, s, node)
			on := args[1] == "on"
			expected, err := revision.Resolve(func() (uint64, error) {
				book, err := readImageMerge(c, g, s)
				if err != nil {
					return 0, err
				}
				if book.Enabled(node) == on {
					return 0, fmt.Errorf("image merging on %s is already %s", shown, args[1])
				}
				return book.Revision, nil
			})
			if err != nil {
				return err
			}
			impact := fmt.Sprintf("%s merges identical image blobs from now on.", shown)
			if !on {
				impact = fmt.Sprintf("%s stops merging new image blobs. Blobs already merged stay and are still served.", shown)
			}
			return g.sendAndPrint(c, s, impact, change{ID: id.Get(), Summary: "node image-merge set " + node + " " + args[1],
				Action: control.ImageMergeAction, Expected: expected, Payload: control.ImageMergeChange{Node: node, Enabled: on}})
		}),
	}
}

// clusterImagesView is every page of one server's cluster image store.
type clusterImagesView struct {
	Node          string                      `json:"node"`
	Code          string                      `json:"code"`
	Merging       bool                        `json:"merging"`
	Count         int                         `json:"count"`
	Unreferenced  int                         `json:"unreferenced"`
	StoredBytes   int64                       `json:"stored_bytes"`
	SavedBytes    int64                       `json:"saved_bytes"`
	ReservedBytes int64                       `json:"reserved_bytes"`
	Blobs         []control.ClusterImagesBlob `json:"blobs"`
}

func nodeImageMergeBlobsCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "blobs",
		Args:  "NODE",
		Short: "List the image blobs a node keeps once for several registries",
		Long: `Shows each shared blob's digest, size and how many registries refer to it;
which tenant or repository refers to it is not shown. A blob no registry
refers to is discarded 7 days later ('discard --now' does it at once).`,
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			node, err := nodeArg(args, "blobs")
			if err != nil {
				return err
			}
			if node, err = g.node(c, s, node); err != nil {
				return err
			}
			shown := g.nodeShown(c, s, node)
			ctx, cancel := g.Deadline(c)
			defer cancel()
			v := clusterImagesView{Node: node, Blobs: []control.ClusterImagesBlob{}}
			after := ""
			for pages := 0; ; pages++ {
				if pages == 256 {
					return errors.New("too many blob pages")
				}
				page, err := s.Client.ClusterImages(ctx, s.Target, s.Stored.Session, control.ClusterImagesQuery{Node: node, After: after})
				if err != nil {
					return err
				}
				if pages == 0 {
					v.Code, v.Merging, v.Count, v.Unreferenced = page.Code, page.Merging, page.Count, page.Unreferenced
					v.StoredBytes, v.SavedBytes, v.ReservedBytes = page.StoredBytes, page.SavedBytes, page.ReservedBytes
				}
				v.Blobs = append(v.Blobs, page.Blobs...)
				if after = page.Next; after == "" {
					break
				}
			}
			if g.output.Format() == cli.Table {
				if v.Code == "no-store" {
					fmt.Fprintf(c.Err, "%s has no cluster image store (merging is %s).\n", shown, onOff(v.Merging))
				} else {
					fmt.Fprintf(c.Err, "%s: merging %s, %d blobs (%d waiting to be discarded), stored %s, saved %s, reserved %s\n", shown, onOff(v.Merging), v.Count, v.Unreferenced,
						cli.Size(max(v.StoredBytes, 0)), cli.Size(max(v.SavedBytes, 0)), cli.Size(max(v.ReservedBytes, 0)))
				}
			}
			return cli.Print(c.Out, g.output.Format(), v, func() cli.Rows {
				t := cli.Rows{Header: []string{"digest", "size", "refs", "discard at"}}
				for _, b := range v.Blobs {
					at := ""
					if b.DiscardAt != 0 {
						at = time.UnixMilli(b.DiscardAt).Local().Format("2006-01-02 15:04")
					}
					t.Add(b.Digest, cli.Size(max(b.Size, 0)), b.Refs, at)
				}
				return t
			})
		}),
	}
}

func nodeImageMergeDiscardCommand(g *globals) *cli.Command {
	var now bool
	return &cli.Command{
		Name:  "discard",
		Args:  "NODE [DIGEST...] --now",
		Short: "Discard shared blobs no registry refers to, without the 7-day wait (system administrator)",
		Long: `A shared blob no registry refers to is discarded 7 days after its last
reference went. discard --now removes them at once: the listed digests, or
every one waiting when none is given. A blob a registry still refers to is
never removed.`,
		Flags: func(fs *flag.FlagSet) {
			fs.BoolVar(&now, "now", false, "discard now instead of waiting 7 days")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) == 0 {
				return cli.Usagef("discard needs a node")
			}
			node, err := nodeArg(args[:1], "discard")
			if err != nil {
				return err
			}
			if node, err = g.node(c, s, node); err != nil {
				return err
			}
			shown := g.nodeShown(c, s, node)
			q := control.ClusterImagesDiscard{Node: node, Digests: args[1:]}
			if !q.Valid() {
				return cli.Usagef("give up to %d digests of the form sha256:<64 hex>", control.ClusterImagesPageSize)
			}
			if !now {
				return cli.Usagef("blobs no registry refers to are discarded automatically 7 days later; pass --now to discard them at once")
			}
			what := "every blob waiting to be discarded"
			if len(q.Digests) != 0 {
				what = fmt.Sprintf("%d blob(s), if no registry refers to them", len(q.Digests))
			}
			if err := g.Prompter(c).Confirm(fmt.Sprintf("Discard %s on %s now?", what, shown)); err != nil {
				return err
			}
			ctx, cancel := g.Deadline(c)
			defer cancel()
			r, err := s.Client.DiscardClusterImages(ctx, s.Target, s.Stored.Session, q)
			if err != nil {
				return err
			}
			return cli.Print(c.Out, g.output.Format(), map[string]any{"node": node, "blobs": r.Blobs, "bytes": r.Bytes}, func() cli.Rows {
				t := cli.Rows{Header: []string{"node", "blobs", "freed"}}
				t.Add(node, r.Blobs, cli.Size(max(r.Bytes, 0)))
				return t
			})
		}),
	}
}
