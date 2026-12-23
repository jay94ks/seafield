// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/clusterbackup"
	"github.com/jay94ks/seafield/internal/nodeseal"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"github.com/jay94ks/seafield/internal/volumearchive"
)

// keyFingerprint names a public key in a message: a prefix of its hash.
func keyFingerprint(k [32]byte) string {
	h := sha256.Sum256(k[:])
	return hex.EncodeToString(h[:8])
}

// followOwnerKey walks the node's identity transitions from the key that packed
// the archive to the node's current key; false when they do not chain.
func followOwnerKey(cluster [32]byte, node string, owner [32]byte, rows []lifecycle.IdentityTransition) ([32]byte, bool) {
	from := len(rows)
	for i, row := range rows {
		if row.Proof.Old == owner {
			from = i
			break
		}
	}
	return lifecycle.ValidIdentityTransitions(cluster, node, owner, rows[from:])
}

// sealArchiveKey is the whole of the tool's judgment, on what the cluster's
// committed state said and what the owner's package header holds: it opens the
// data key with the administrator's key under the context the committed row
// fixes (never one the node names), and seals it to the owner's seal key. The
// scope, ID and context form come from the committed row only; a box the node
// took from another archive cannot open under this archive's binding.
func sealArchiveKey(reply api.VolumeArchiveKeyReply, q api.VolumeArchiveKeyQuery, cluster [32]byte, admin clusterbackup.Recipient, acceptIDOnly bool) (box []byte, fp string, err error) {
	b := reply.Archive.Binding
	m := reply.Archive.Manifest
	switch {
	case m == nil || b.Scope != q.Scope || b.ID != q.ID || b.Scope.Cluster != cluster:
		return nil, "", errors.New("the cluster's answer is not for the archive asked for")
	case len(reply.Boxes) == 0 || len(reply.Boxes) > 8:
		return nil, "", errors.New("the owner node's answer has no usable package header")
	case m.ID != b.ID || m.Scope != b.Scope:
		return nil, "", errors.New("the committed manifest is not this archive's")
	case !m.IDOnlyContext() && m.Binding != b.Digest():
		return nil, "", errors.New("the committed manifest is bound to another archive")
	}
	// The seal key counts only as the owner node's own signed statement: for
	// this archive's binding, signed by the key that packed it or one that
	// follows it in the node's identity chain. The leader cannot name another.
	st := reply.Seal
	signer, followed := followOwnerKey(cluster, b.Source.Owner.Node, b.Source.Owner.Key, reply.Keys)
	switch {
	case !st.Valid() || st.Cluster != cluster || st.Binding != b.Digest():
		return nil, "", errors.New("the owner node's statement of its seal key is not signed for this archive")
	case !followed || st.Signer != signer:
		return nil, "", fmt.Errorf("the owner node's statement is signed by key %s, which is not the node %s that packed the archive (key %s) or a later key of it", keyFingerprint(st.Signer), b.Source.Owner.Node, keyFingerprint(b.Source.Owner.Key))
	}
	if m.IDOnlyContext() {
		// A 0.1.2.x box is bound by the archive ID alone, so nothing in it ties
		// the package to this owner or scope: the administrator says so.
		fmt.Fprintf(os.Stderr, "Archive %s of volume %s (tenant %s) was packed by a 0.1.2.x node: its box is bound by the archive ID only. Owner node %s, key %s.\n", b.ID, volumeName(b.Scope), b.Scope.Tenant, b.Source.Owner.Node, keyFingerprint(b.Source.Owner.Key))
		if !acceptIDOnly {
			return nil, "", errors.New("the box of a 0.1.2.x package is bound by the archive ID only; check that the owner node above is the one that packed it and run again with --accept-id-only")
		}
	}
	if admin.Public() != b.Admin {
		return nil, "", fmt.Errorf("the package was sealed to administrator key %s, this key file is %s", keyFingerprint(b.Admin), keyFingerprint(admin.Public()))
	}
	key, err := admin.UnsealDataKey(clusterbackup.SealedTo{Cluster: b.Scope.Cluster, Context: m.ContextOf()}, reply.Boxes)
	if err != nil {
		return nil, "", errors.New("the administrator key does not open the package header the owner node sent (it is another archive's, or was changed)")
	}
	defer clear(key)
	box, err = nodeseal.SealTo(control.ArchiveKeyTransit(b), b.Admin, st.Seal, key)
	if err != nil {
		return nil, "", err
	}
	return box, keyFingerprint(st.Seal), nil
}

// volumeArchiveRekeyCommand gives an archive's data key back to its owner node
// with the administrator's key, from anywhere: the key file never leaves this
// machine, only a box only the owner node can open does.
func volumeArchiveRekeyCommand(g *globals) *cli.Command {
	var keyFile string
	var acceptIDOnly bool
	return &cli.Command{
		Name:  "rekey",
		Args:  "APP/VOLUME [ARCHIVE]",
		Short: "Give an archive's data key to its owner node again with the administrator's key (system administrator)",
		Long: `An archive's data key is kept only by its owner node. When that node lost it
(its store, or a recovery that could not copy it), restoring waits. This
command asks the owner node for the package's header, opens the data key
here with --key-file (the key file given to 'volume archive admin-key'), seals
it to the owner node's own key and hands it back. The key file and the data key
never reach a node in the clear; nothing is written to the cluster's state.
It can be run again; the owner node checks the key against the package before
it keeps it.`,
		Flags: func(fs *flag.FlagSet) {
			fs.StringVar(&keyFile, "key-file", "", "the administrator's key `file`")
			fs.BoolVar(&acceptIDOnly, "accept-id-only", false, "accept a 0.1.2.x package whose box is bound by the archive ID alone although another volume has an archive of that ID")
		},
		Run: func(c *cli.Context, args []string) error {
			if len(args) < 1 || len(args) > 2 || keyFile == "" {
				return cli.Usagef("rekey needs APP/VOLUME, optionally an archive ID, and --key-file")
			}
			ref, err := parseVolumeRef(args[0], true)
			if err != nil {
				return err
			}
			id := ""
			if len(args) == 2 {
				id = args[1]
			}
			raw, err := os.ReadFile(keyFile)
			if err != nil {
				return err
			}
			key, err := clusterbackup.KeyFromFile(raw)
			clear(raw)
			if err != nil {
				return err
			}
			admin, err := key.Recipient(volumearchive.AdminKeyLabel)
			key.Clear()
			if err != nil {
				return err
			}
			s, tenant, err := g.volumeSession(c, nil, 0, "")
			if err != nil {
				return err
			}
			defer s.Close()
			ctx, cancel := g.Deadline(c)
			defer cancel()
			view, err := findVolumeArchive(ctx, s, tenant, ref, id)
			if err != nil {
				return err
			}
			q := api.VolumeArchiveKeyQuery{Scope: view.Scope, ID: view.ID}
			reply, err := s.Client.VolumeArchiveKey(ctx, s.Target, s.Stored.Session, q)
			if err != nil {
				return err
			}
			box, fp, err := sealArchiveKey(reply, q, s.Client.Cluster, admin, acceptIDOnly)
			if err != nil {
				return cli.ExitError{Code: 3, Err: err}
			}
			done, err := s.Client.VolumeArchiveKeyPut(ctx, s.Target, s.Stored.Session, api.VolumeArchiveKeyPut{Scope: q.Scope, ID: q.ID, SealKey: reply.Seal.Seal, Box: bytes.Clone(box)})
			if err != nil {
				return err
			}
			fmt.Fprintf(c.Err, "The owner node %s now holds the data key of archive %s of %s (key %s, sealed to node key %s).\n", reply.Archive.Binding.Source.Owner.Node, view.ID, ref, done.Fingerprint, fp)
			return nil
		},
	}
}
