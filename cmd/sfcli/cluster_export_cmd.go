// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/exportseal"
	"github.com/jay94ks/seafield/internal/exportsnapshot"
	"github.com/jay94ks/seafield/internal/userauth"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// maxExportSnapshot bounds the snapshot the export keeps in memory.
const maxExportSnapshot = 1 << 30

// clusterExportCommand is `sfcli cluster export`: the old cluster's operating
// data in a bundle for the new cluster to re-register (adopt). It only reads
// the old cluster. Secrets leave sealed to the new cluster's import key.
func clusterExportCommand(g *globals) *cli.Command {
	var out, recipient, fingerprint, recipientsFile, recipientsFP string
	var check bool
	return &cli.Command{
		Name:  "export",
		Short: "Export the operating data for a new cluster to re-register (system administrator)",
		Long: `Reads the cluster once as a snapshot (nothing is written to the cluster),
seals every secret value and certificate key to the new cluster's import key
and writes a bundle directory. The snapshot stays in memory and is never
written. Give the import key and the fingerprint the new cluster showed for
it; the export refuses if they do not match. If anything changed while the export ran, it
fails and writes nothing: run it again.

--check reads the snapshot, prints what an export would carry and runs the
whole seal and the one-to-one read-back; it writes nothing. Without
--import-key it seals to a throwaway key made in memory and dropped, so an
operator can dry-run before the new cluster exists.`,
		Flags: func(fs *flag.FlagSet) {
			fs.StringVar(&out, "out", "", "empty or new `directory` to write the bundle to")
			fs.StringVar(&recipient, "import-key", "", "import public key: 64 hex digits, or a `file` holding them (not needed with --check)")
			fs.StringVar(&recipientsFile, "import-recipients", "", "import recipients `file` of the new cluster's voters (instead of --import-key): every secret is sealed once per voter")
			fs.StringVar(&recipientsFP, "import-recipients-fingerprint", "", "fingerprint the new cluster printed for that recipients file")
			fs.StringVar(&fingerprint, "import-key-fingerprint", "", "fingerprint the new cluster printed for that key")
			fs.BoolVar(&check, "check", false, "print what would be exported and run the seal and read-back against a throwaway key; write nothing")
		},
		Run: func(c *cli.Context, args []string) error {
			if len(args) != 0 {
				return cli.Usagef("export takes no arguments")
			}
			if out == "" && !check {
				return cli.Usagef("give --out")
			}
			var rcpt [32]byte
			var recipients exportbundle.Recipients
			if recipientsFile != "" {
				if recipient != "" || fingerprint != "" {
					return cli.Usagef("give --import-recipients or --import-key, not both")
				}
				raw, err := os.ReadFile(recipientsFile)
				if err != nil {
					return cli.Usagef("--import-recipients: %v", err)
				}
				recipients, _, err = exportbundle.ParseRecipients(raw, strings.ToLower(strings.TrimSpace(recipientsFP)))
				if err != nil {
					return cli.Usagef("the recipients file or its fingerprint is not accepted: %v", err)
				}
			} else if recipientsFP != "" {
				return cli.Usagef("--import-recipients-fingerprint needs --import-recipients")
			} else if check && recipient == "" {
				// A dry run needs no real key: seal to one that exists only in
				// this process and is dropped with it.
				pub, priv, err := exportseal.GenerateKey()
				if err != nil {
					return err
				}
				defer priv.Destroy()
				rcpt = pub
				if fingerprint == "" {
					fingerprint = exportsnapshot.Fingerprint(pub)
				}
			} else {
				var err error
				if rcpt, err = parseImportKey(recipient); err != nil {
					return cli.Usagef("%v", err)
				}
			}
			s, err := g.open(c)
			if err != nil {
				return err
			}
			defer s.Close()
			var taken exportsnapshot.Snapshot
			fetch := func(ctx context.Context) (exportbundle.Source, error) {
				snap, err := takeExportSnapshot(ctx, s)
				if err != nil {
					return nil, err
				}
				taken = snap
				return exportsnapshot.New(snap), nil
			}
			src, err := fetch(c.Ctx)
			if err != nil {
				return err
			}
			// Images that only a server's shared store holds would be lost
			// without a word: nothing is written while there are any.
			stores, err := registriesByImageStore(taken)
			if err != nil {
				return err
			}
			refused := sharedImageRefusals(c.Ctx, stores, func(ctx context.Context, q control.ClusterImagesQuery) (control.ClusterImagesPage, error) {
				return s.Client.ClusterImages(ctx, s.Target, s.Stored.Session, q)
			})
			names, err := serverNames(taken)
			if err != nil {
				return err
			}
			for _, p := range nameServers(refused, names) {
				fmt.Fprintf(c.Out, "refused: %s\n", p)
			}
			if len(refused) > 0 && !check {
				return fmt.Errorf("%d server(s) hold images only in their cluster image store; nothing was written", len(refused))
			}
			sealer := newUserSealer(func(ctx context.Context, q api.SealExportQuery) (api.SealExportReply, error) {
				return s.Client.SealExport(ctx, s.Target, s.Stored.Session, q)
			})
			bundleID, err := newBundleID()
			if err != nil {
				return err
			}
			rep, err := exportsnapshot.Run(c.Ctx, src, sealer, exportsnapshot.Options{
				BundleID: bundleID, Recipient: rcpt, Recipients: recipients, Fingerprint: strings.ToLower(fingerprint),
				Out: out, Check: check, Fresh: fetch,
			})
			for _, n := range rep.Notes {
				fmt.Fprintf(c.Out, "note: %s\n", n)
			}
			for _, p := range rep.Problems {
				fmt.Fprintf(c.Out, "refused: %s\n", p)
			}
			if err != nil {
				var ch *exportbundle.ErrChanged
				if errors.As(err, &ch) {
					return fmt.Errorf("%d item(s) changed while the export ran; nothing was written: run it again", len(ch.Items))
				}
				return err
			}
			fmt.Fprintf(c.Out, "snapshot index %d, taken at %s\n", rep.SnapshotIndex, time.UnixMilli(int64(rep.SnapshotAt)).UTC().Format(time.RFC3339))
			kinds := make([]string, 0, len(rep.Counts))
			for k := range rep.Counts {
				kinds = append(kinds, k)
			}
			sort.Strings(kinds)
			for _, k := range kinds {
				fmt.Fprintf(c.Out, "  %-10s %d\n", k, rep.Counts[k])
			}
			if rep.Written {
				fmt.Fprintf(c.Out, "wrote the bundle to %s\n", out)
			}
			if len(refused) > 0 {
				return fmt.Errorf("%d server(s) hold images only in their cluster image store", len(refused))
			}
			return nil
		},
	}
}

// newBundleID names one export. Every bundle gets its own.
func newBundleID() (string, error) {
	id, err := operationID(cli.NewID())
	if err != nil {
		return "", fmt.Errorf("no bundle id: %w", err)
	}
	return id, nil
}

// parseImportKey reads the import public key from 64 hex digits or a file.
func parseImportKey(v string) ([32]byte, error) {
	var k [32]byte
	if v == "" {
		return k, errors.New("give --import-key")
	}
	text := v
	if raw, err := os.ReadFile(v); err == nil {
		text = strings.TrimSpace(string(raw))
	}
	b, err := hex.DecodeString(strings.ToLower(text))
	if err != nil || len(b) != len(k) {
		return k, errors.New("--import-key must be 64 hex digits, or a file holding them")
	}
	copy(k[:], b)
	return k, nil
}

// takeExportSnapshot reads one snapshot of the cluster into memory through
// the read-only snapshot call and decodes it there. Nothing is written.
func takeExportSnapshot(ctx context.Context, s *session) (exportsnapshot.Snapshot, error) {
	var buf bytes.Buffer
	var m userauth.ClusterBackupReply
	ready := func(r userauth.ClusterBackupReply) error {
		if r.Manifest == nil || r.Manifest.SnapshotSize == 0 || r.Manifest.SnapshotSize > maxExportSnapshot {
			return errors.New("the snapshot is empty or too large to export")
		}
		m = r
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(control.ClusterBackupWindow)*time.Second)
	defer cancel()
	if _, err := s.Client.SnapshotExport(ctx, s.Target, s.Stored.Session, ready, &limitedBuffer{b: &buf, left: maxExportSnapshot}); err != nil {
		return exportsnapshot.Snapshot{}, err
	}
	if m.Manifest == nil {
		return exportsnapshot.Snapshot{}, errors.New("the cluster sent no snapshot")
	}
	mf := m.Manifest
	_, st, err := cluster.ReadSnapshot(mf.Cluster, &buf)
	buf.Reset()
	if err != nil {
		return exportsnapshot.Snapshot{}, fmt.Errorf("the snapshot does not read: %w", err)
	}
	return exportsnapshot.Snapshot{
		Policy: control.Policy{Cluster: mf.Cluster, BootstrapKey: mf.Admin, TrustRoot: mf.TrustRoot, Genesis: mf.Genesis},
		State:  st,
		At:     uint64(mf.CreatedAt) * 1000,
	}, nil
}

// limitedBuffer stops a snapshot that runs past its declared bound.
type limitedBuffer struct {
	b    *bytes.Buffer
	left int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if len(p) > l.left {
		return 0, io.ErrShortWrite
	}
	l.left -= len(p)
	return l.b.Write(p)
}

// newUserSealer adapts the seal-export call to exportbundle.Sealer.
func newUserSealer(call func(context.Context, api.SealExportQuery) (api.SealExportReply, error)) exportbundle.Sealer {
	return userSealer{call: call}
}

type userSealer struct {
	call func(context.Context, api.SealExportQuery) (api.SealExportReply, error)
}

func (u userSealer) Seal(ctx context.Context, recipient [32]byte, reqs []exportbundle.SealRequest) ([]exportbundle.SealedBox, error) {
	q := api.SealExportQuery{Recipient: recipient}
	for _, r := range reqs {
		q.Items = append(q.Items, api.SealExportItem{Kind: r.Kind, OldID: r.OldID, AAD: r.AAD})
	}
	rep, err := u.call(ctx, q)
	if err != nil {
		return nil, err
	}
	out := make([]exportbundle.SealedBox, 0, len(rep.Boxes))
	for _, b := range rep.Boxes {
		out = append(out, exportbundle.SealedBox{Kind: b.Kind, OldID: b.OldID, OldRevision: b.OldRevision, Box: b.Box, Tag: b.Tag})
	}
	return out, nil
}
