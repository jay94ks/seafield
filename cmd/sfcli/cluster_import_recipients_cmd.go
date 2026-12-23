// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/exportseal"
)

// clusterImportRecipientsCommand is `sfcli cluster import-recipients`: the
// voters an old cluster's export is sealed to. Each voter's own seal key opens
// its own box; the cluster has no key that opens them all.
func clusterImportRecipientsCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "import-recipients",
		Short: "Show or close the voters an old cluster's export is sealed to (system administrator)",
		Sub: []*cli.Command{
			clusterImportRecipientsShowCommand(g),
			clusterImportRecipientsRevokeCommand(g),
		},
	}
}

func clusterImportRecipientsShowCommand(g *globals) *cli.Command {
	var f changeFlags
	var out string
	return &cli.Command{
		Name:  "show",
		Short: "Open this cluster to an import and write the recipients file to give `cluster export`",
		Long: `Writes the voters' public seal keys, each with the report the voter signed
when it published the key, to --out, and prints the fingerprint. Give the file
and the fingerprint to sfcli cluster export on the old cluster
(--import-recipients and --import-recipients-fingerprint) and check that the
fingerprint it prints is the same.

The first call opens the cluster to an import (a recorded change); later calls
print the same voters. The exported secrets are sealed once per voter: a voter
opens only its own box, and no key of this cluster opens them all. Close the
import with import-recipients revoke when it is done.`,
		Flags: func(fs *flag.FlagSet) {
			f.register(fs, false, false)
			fs.StringVar(&out, "out", "", "recipients `file` to write (must not exist)")
		},
		Run: func(c *cli.Context, args []string) error {
			if len(args) != 0 || out == "" {
				return cli.Usagef("show takes no arguments and needs --out FILE")
			}
			s, err := g.open(c)
			if err != nil {
				return err
			}
			defer s.Close()
			ctx, cancel := g.Deadline(c)
			defer cancel()
			r, err := s.Client.ImportRecipients(ctx, s.Target, s.Stored.Session)
			if err != nil {
				return err
			}
			if !r.Open {
				if err := g.apply(c, s, change{Summary: "cluster import-recipients show", ID: f.id.Get(), Action: control.OpenImportKeyAction,
					Expected: f.expect(r.Revision), Payload: control.ImportKeyChange{}}, false); err != nil {
					return err
				}
				if r, err = s.Client.ImportRecipients(ctx, s.Target, s.Stored.Session); err != nil {
					return err
				}
				if !r.Open {
					return fmt.Errorf("the cluster did not open to an import; run import-recipients show again")
				}
			}
			if r.Fingerprint == "" {
				return errors.New(noRecipientsText(r.Voters, r.Needed, r.Missing))
			}
			if len(r.Missing) != 0 {
				fmt.Fprintf(c.Err, "%d voter(s) have no valid signed seal key yet and get no box: %s\n", len(r.Missing), missingVoters(r.Missing))
			}
			raw, err := control.MarshalRecipients(r.Recipients)
			if err != nil {
				return err
			}
			file, err := os.OpenFile(out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
			if err != nil {
				return err
			}
			if _, err = file.Write(raw); err != nil {
				file.Close()
				_ = os.Remove(out)
				return err
			}
			if err = file.Close(); err != nil {
				return err
			}
			return cli.Print(c.Out, g.output.Format(), struct {
				Epoch       uint64 `json:"epoch"`
				Voters      int    `json:"voters"`
				File        string `json:"file"`
				Fingerprint string `json:"fingerprint"`
			}{r.Recipients.Epoch, len(r.Recipients.Voters), out, r.Fingerprint}, func() cli.Rows {
				t := cli.Rows{Header: []string{"epoch", "voters", "file", "fingerprint"}}
				t.Add(r.Recipients.Epoch, len(r.Recipients.Voters), out, r.Fingerprint)
				return t
			})
		},
	}
}

func clusterImportRecipientsRevokeCommand(g *globals) *cli.Command {
	var f changeFlags
	return &cli.Command{
		Name:  "revoke",
		Short: "Close the cluster to an import: no voter opens a box sealed for it",
		Long: `Closes the import window. A voter opens a box only while the window of the
epoch it was sealed for is open, so a bundle exported for this window can no
longer be imported. Run it when the import is finished or when the file may
have been seen by someone it should not.`,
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
			r, err := s.Client.ImportRecipients(ctx, s.Target, s.Stored.Session)
			if err != nil {
				return err
			}
			if !r.Open {
				fmt.Fprintln(c.Out, "the cluster is not open to an import")
				return nil
			}
			return g.apply(c, s, change{Summary: "cluster import-recipients revoke", ID: f.id.Get(), Action: control.RevokeImportKeyAction,
				Expected: f.expect(r.Revision), Payload: control.ImportKeyChange{}}, false)
		},
	}
}

// missingVoters names voters by node name and the fingerprint of their identity key.
func missingVoters(missing []control.MissingVoter) string {
	out := make([]string, len(missing))
	for i, m := range missing {
		out[i] = fmt.Sprintf("%s (%s)", m.Name, exportseal.Fingerprint(m.Key))
	}
	return strings.Join(out, ", ")
}

// noRecipientsText says why there is no recipients file yet: how many voters
// have a valid signed seal key, the majority needed, which are missing, and
// that a new or rotated voter publishes its key by itself shortly.
func noRecipientsText(voters, needed int, missing []control.MissingVoter) string {
	return fmt.Sprintf("only %d of %d voters have a valid signed seal key, and a majority of %d is needed; voters without one: %s. A new or restarted voter publishes its key by itself shortly (and again after it rotates its identity key); run import-recipients show again then",
		voters-len(missing), voters, needed, missingVoters(missing))
}
