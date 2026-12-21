// SPDX-License-Identifier: Apache-2.0

package main

import (
	"flag"
	"fmt"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// clusterImportKeyCommand is `sfcli cluster import-key`: the key an old
// cluster's export is sealed to. The key is derived from the cluster master
// and is stored nowhere, so showing it twice gives the same key until it is
// revoked.
func clusterImportKeyCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "import-key",
		Short: "Show or revoke the key an old cluster's export is sealed to (system administrator)",
		Sub: []*cli.Command{
			clusterImportKeyShowCommand(g),
			clusterImportKeyRevokeCommand(g),
		},
	}
}

func clusterImportKeyShowCommand(g *globals) *cli.Command {
	var f changeFlags
	return &cli.Command{
		Name:  "show",
		Short: "Open this cluster to an import and print the key to give `cluster export`",
		Long: `Prints the public key and its fingerprint. Give both to sfcli cluster export
on the old cluster (--import-key and --import-key-fingerprint) and check that
the fingerprint it prints is the same.

The first call opens the cluster to an import (a recorded change); later calls
print the same key. Revoke it with import-key revoke when the import is done:
a key shown after that is a new one and the old key opens nothing.`,
		Flags: func(fs *flag.FlagSet) { f.register(fs, false, false) },
		Run: func(c *cli.Context, args []string) error {
			if len(args) != 0 {
				return cli.Usagef("show takes no arguments")
			}
			s, err := g.open(c)
			if err != nil {
				return err
			}
			defer s.Close()
			ctx, cancel := g.Deadline(c)
			defer cancel()
			r, err := s.Client.ImportKey(ctx, s.Target, s.Stored.Session)
			if err != nil {
				return err
			}
			if !r.Open {
				if err := g.apply(c, s, change{Summary: "cluster import-key show", ID: f.id.Get(), Action: control.OpenImportKeyAction,
					Expected: f.expect(r.Revision), Payload: control.ImportKeyChange{}}, false); err != nil {
					return err
				}
				if r, err = s.Client.ImportKey(ctx, s.Target, s.Stored.Session); err != nil {
					return err
				}
				if !r.Open {
					return fmt.Errorf("the cluster did not open to an import; run import-key show again")
				}
			}
			return printImportKey(c, g, r)
		},
	}
}

func printImportKey(c *cli.Context, g *globals, r api.ImportKeyReply) error {
	key := fmt.Sprintf("%x", r.Public)
	return cli.Print(c.Out, g.output.Format(), struct {
		Epoch       uint64 `json:"epoch"`
		Key         string `json:"key"`
		Fingerprint string `json:"fingerprint"`
	}{r.Epoch, key, r.Fingerprint}, func() cli.Rows {
		t := cli.Rows{Header: []string{"epoch", "import key", "fingerprint"}}
		t.Add(r.Epoch, key, r.Fingerprint)
		return t
	})
}

func clusterImportKeyRevokeCommand(g *globals) *cli.Command {
	var f changeFlags
	return &cli.Command{
		Name:  "revoke",
		Short: "Close the cluster to an import: the key shown before opens nothing",
		Long: `Closes the import. No voter derives the key again, so a bundle sealed to it
can no longer be opened. Run it when the import is finished or when the key
may have been seen by someone it should not.`,
		Flags: func(fs *flag.FlagSet) { f.register(fs, false, false) },
		Run: func(c *cli.Context, args []string) error {
			if len(args) != 0 {
				return cli.Usagef("revoke takes no arguments")
			}
			s, err := g.open(c)
			if err != nil {
				return err
			}
			defer s.Close()
			ctx, cancel := g.Deadline(c)
			defer cancel()
			r, err := s.Client.ImportKey(ctx, s.Target, s.Stored.Session)
			if err != nil {
				return err
			}
			if !r.Open {
				fmt.Fprintln(c.Out, "the cluster is not open to an import")
				return nil
			}
			return g.apply(c, s, change{Summary: "cluster import-key revoke", ID: f.id.Get(), Action: control.RevokeImportKeyAction,
				Expected: f.expect(r.Revision), Payload: control.ImportKeyChange{}}, false)
		},
	}
}
