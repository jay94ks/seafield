// SPDX-License-Identifier: Apache-2.0

package exportsnapshot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/jay94ks/seafield/internal/exportbundle"
)

// Fingerprint is how an import public key is named to a person: the first 16
// bytes of its SHA-256, in hex. `cluster import-key show` prints the same.
func Fingerprint(recipient [32]byte) string {
	sum := sha256.Sum256(recipient[:])
	return hex.EncodeToString(sum[:16])
}

// Options of one export run.
type Options struct {
	BundleID  string
	Recipient [32]byte
	// Recipients seals to the voters of the new cluster instead (a schema-2
	// bundle, exportbundle.ParseRecipients checks the file and the fingerprint
	// the operator read on the new cluster). Exactly one of Recipient and
	// Recipients is set.
	Recipients exportbundle.Recipients
	// Fingerprint is the fingerprint the operator read on the new cluster and
	// typed or confirmed here. Export refuses if it is not the recipient's.
	Fingerprint string
	// Out is the empty directory the bundle is written to. Empty with Check.
	Out string
	// Fresh reads the old cluster again, as a new snapshot, after every seal
	// call is done. Verify compares the bundle with that second moment, so a
	// fact added or removed during the export is caught. Required unless Check.
	Fresh func(ctx context.Context) (exportbundle.Source, error)
	// Check writes nothing: it reports what an export would carry. With a
	// sealer and a fresh read it also runs the whole seal and the one-to-one
	// read-back against Recipient and drops the result, so a key that will not
	// be used again proves the export works before the new cluster exists.
	Check bool
}

// Report is what a run found, for the operator.
type Report struct {
	SnapshotIndex, SnapshotAt uint64
	Counts                    map[string]int
	Written                   bool
	// Notes are what the export drops or carries with a caveat; Problems are,
	// in --check, every refusal found, one per line, so the operator sees all of
	// them at once. A non-empty Problems comes with an error.
	Notes, Problems []string
}

// ErrFingerprint is returned when the confirmed fingerprint is not the
// recipient's. The operator is told to re-read it on the new cluster.
var ErrFingerprint = errors.New("exportsnapshot: the import key fingerprint does not match")

// Run exports src into Options.Out. It refuses before reading anything when a
// kind cannot be exported, so no partial bundle is ever written. A bundle is
// written only after the one-to-one Verify of a fresh read passes.
func Run(ctx context.Context, src exportbundle.Source, sealer exportbundle.Sealer, o Options) (Report, error) {
	var rep Report
	if g, ok := src.(interface{ Missing() []string }); ok {
		if m := g.Missing(); len(m) > 0 {
			return rep, fmt.Errorf("%w: %v", ErrKindNotExportable, m)
		}
	}
	if o.Recipients.Cluster != ([32]byte{}) {
		if o.Recipient != ([32]byte{}) {
			return rep, errors.New("exportsnapshot: both an import key and recipients are given")
		}
		if err := o.Recipients.Check(); err != nil {
			return rep, err
		}
	} else if o.Fingerprint != Fingerprint(o.Recipient) {
		return rep, ErrFingerprint
	}
	if !o.Check && o.Fresh == nil {
		return rep, errors.New("exportsnapshot: no fresh read of the old cluster to verify against")
	}
	index, at, err := src.Taken(ctx)
	if err != nil {
		return rep, err
	}
	rep.SnapshotIndex, rep.SnapshotAt = index, at
	rep.Counts = map[string]int{}
	if n, ok := src.(interface{ Notes() []string }); ok {
		rep.Notes = n.Notes()
	}
	if b, ok := src.(interface{ Books() ([]string, []string) }); ok {
		notes, unclassified := b.Books()
		rep.Notes = append(rep.Notes, notes...)
		if len(unclassified) > 0 {
			rep.Problems = append(rep.Problems, unclassified...)
			return rep, fmt.Errorf("%w: %d book(s) with no disposition", ErrKindNotExportable, len(unclassified))
		}
	}
	if o.Check {
		var refused []error
		for _, k := range exportbundle.Kinds {
			ids, err := src.IDs(ctx, k)
			if err != nil {
				refused = append(refused, err)
				rep.Problems = append(rep.Problems, strings.Split(err.Error(), "\n")...)
				continue
			}
			rep.Counts[k] = len(ids)
		}
		if len(refused) != 0 || sealer == nil || o.Fresh == nil {
			return rep, errors.Join(refused...)
		}
		b, _, err := o.export(ctx, src, sealer)
		if err != nil {
			return rep, err
		}
		again, err := o.Fresh(ctx)
		if err != nil {
			return rep, err
		}
		if err := exportbundle.Verify(ctx, again, b); err != nil {
			return rep, err
		}
		return rep, nil
	}
	b, _, err := o.export(ctx, src, sealer)
	if err != nil {
		return rep, err
	}
	again, err := o.Fresh(ctx)
	if err != nil {
		return rep, err
	}
	if err := exportbundle.Verify(ctx, again, b); err != nil {
		return rep, err
	}
	for _, it := range b.Items {
		rep.Counts[it.Kind]++
	}
	if err := exportbundle.Write(o.Out, b); err != nil {
		return rep, err
	}
	rep.Written = true
	return rep, nil
}

// export builds the bundle of the schema the options name.
func (o Options) export(ctx context.Context, src exportbundle.Source, sealer exportbundle.Sealer) (exportbundle.Bundle, []exportbundle.Fact, error) {
	if o.Recipients.Cluster != ([32]byte{}) {
		return exportbundle.ExportBoxes(ctx, src, sealer, o.BundleID, o.Recipients)
	}
	return exportbundle.Export(ctx, src, sealer, o.BundleID, o.Recipient)
}
