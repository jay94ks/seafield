// SPDX-License-Identifier: Apache-2.0

package exportbundle

import (
	"context"
	"errors"
	"fmt"
	"sort"
)

// Adoption is one item handed to the new cluster's adopt command: the fact, the
// digest that identifies it in the export, and, for a kind with a secret, the
// sealed box exactly as the bundle holds it. The importer never opens a box and
// never holds the import private key: the leader's adopt handler opens it with
// AAD(item, BundleID, its own import public key), re-seals the value with the
// new master and clears it. The new cluster records Digest with the adopted
// resource; that record is the only progress state of an import.
type Adoption struct {
	Kind        string
	OldID       string
	OldRevision uint64
	Digest      string
	BundleID    string
	// Sealed is the box of a schema-1 bundle; ImportCluster, ImportEpoch and
	// Boxes are those of a schema-2 bundle (one box per voter of the new cluster).
	Sealed        []byte
	ImportCluster [32]byte
	ImportEpoch   uint64
	Data          []byte
	Boxes         []Box
	// Tag is the item's content tag (Item.Tag); the digest covers it instead of
	// the boxes, and a box opens only under it (AAD).
	Tag string
}

// Target is the new cluster, as the importer sees it. The sfcli implementation
// calls the adopt-* commands; tests use a fake. Adopt never creates: a Target
// that cannot verify the resource (a volume's native directory, a certificate's
// live copy) refuses, and the importer stops there without falling back.
type Target interface {
	// Adopted returns what the new cluster has already adopted of a kind,
	// by old ID.
	Adopted(ctx context.Context, kind string) (map[string]Adopted, error)
	// Adopt registers one item and returns the ID the new cluster gave it. It
	// must be idempotent for the same Digest. An error must never contain a
	// secret value.
	Adopt(ctx context.Context, a Adoption) (newID string, err error)
}

// Adopted is the new cluster's record of one adopted item: the export digest it
// was adopted from and the ID it has there (a certificate's 32-byte old ID
// becomes a 64-bit one).
type Adopted struct{ Digest, NewID string }

// Step is what an import does (or would do) with one item.
type Step struct {
	Kind, OldID string
	Action      string // "adopt" or "skip" (already adopted with the same digest)
	// NewID is the ID in the new cluster: known for "skip" from the first read,
	// and for "adopt" once Import has adopted it. Plan leaves it empty for
	// "adopt".
	NewID string
}

// ErrImport marks an import that stopped: the item that stopped it is named.
var ErrImport = errors.New("exportbundle: the import stopped")

// Plan compares the bundle with what the target has adopted, in
// re-registration order, and changes nothing. An item adopted under another
// digest means the export changed after it was adopted: that is an error, not
// something to overwrite; an adopted ID that is not in the bundle is reported
// the same way.
func Plan(ctx context.Context, t Target, b Bundle) ([]Step, error) {
	m, err := b.Manifest()
	if err != nil {
		return nil, err
	}
	var steps []Step
	for _, kind := range Kinds {
		have, err := t.Adopted(ctx, kind)
		if err != nil {
			return nil, fmt.Errorf("%w: %s: %v", ErrImport, kind, err)
		}
		inBundle := map[string]bool{}
		digests := map[string]string{}
		for _, e := range m.Entries {
			if e.Kind == kind {
				digests[e.OldID] = e.Digest
			}
		}
		// Shallower items first, then by old ID: a parent is adopted before its
		// children, and the order never depends on the target.
		var own []Item
		for _, it := range b.Items {
			if it.Kind == kind {
				own = append(own, it)
			}
		}
		sort.SliceStable(own, func(i, j int) bool {
			return own[i].Depth < own[j].Depth || own[i].Depth == own[j].Depth && own[i].OldID < own[j].OldID
		})
		for _, it := range own {
			e := Entry{Kind: kind, OldID: it.OldID, Digest: digests[it.OldID]}
			inBundle[e.OldID] = true
			switch d, ok := have[e.OldID]; {
			case !ok:
				steps = append(steps, Step{kind, e.OldID, "adopt", ""})
			case d.Digest == e.Digest:
				steps = append(steps, Step{kind, e.OldID, "skip", d.NewID})
			default:
				return nil, fmt.Errorf("%w: %s/%s was adopted from a different export", ErrImport, kind, e.OldID)
			}
		}
		for id := range have {
			if !inBundle[id] {
				return nil, fmt.Errorf("%w: %s/%s is adopted but not in this bundle", ErrImport, kind, id)
			}
		}
	}
	return steps, nil
}

// Import adopts every item the plan marks "adopt", in order, and stops at the
// first refusal. Running it again continues where it stopped: the adopted
// records are the progress. No plaintext exists on this side: a sealed box goes
// to the target unchanged.
func Import(ctx context.Context, t Target, b Bundle) ([]Step, error) {
	steps, err := Plan(ctx, t, b)
	if err != nil {
		return nil, err
	}
	m, _ := b.Manifest()
	digest := map[[2]string]string{}
	for _, e := range m.Entries {
		digest[[2]string{e.Kind, e.OldID}] = e.Digest
	}
	index := make(map[[2]string]int, len(b.Items))
	for i, it := range b.Items {
		index[[2]string{it.Kind, it.OldID}] = i
	}
	for i, s := range steps {
		if s.Action != "adopt" {
			continue
		}
		k := [2]string{s.Kind, s.OldID}
		it := b.Items[index[k]]
		a := Adoption{Kind: it.Kind, OldID: it.OldID, OldRevision: it.OldRevision, Digest: digest[k], BundleID: b.ID, ImportCluster: b.ImportCluster, ImportEpoch: b.ImportEpoch, Data: compact(it.Data), Sealed: it.Sealed, Boxes: it.Boxes, Tag: it.Tag}
		id, err := t.Adopt(ctx, a)
		if err != nil {
			return steps, fmt.Errorf("%w: %s/%s: %v", ErrImport, it.Kind, it.OldID, err)
		}
		if id == "" {
			// A mapping report with a blank is not a mapping.
			return steps, fmt.Errorf("%w: %s/%s: the new cluster adopted it but returned no ID", ErrImport, it.Kind, it.OldID)
		}
		steps[i].NewID = id
	}
	return steps, nil
}

// AdoptionDigest recomputes the digest an Adoption carries from its own
// fields: the one function the new cluster uses to check a digest, so it never
// trusts the client's. It is the manifest entry digest of the same item.
func AdoptionDigest(a Adoption) string {
	return itemDigest(Item{Kind: a.Kind, OldID: a.OldID, OldRevision: a.OldRevision, Data: a.Data, Sealed: a.Sealed, Boxes: a.Boxes, Tag: a.Tag}, a.ImportEpoch != 0)
}
