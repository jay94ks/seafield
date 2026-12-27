// SPDX-License-Identifier: Apache-2.0

package exportbundle

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
)

// MaxSealBatch is how many values one Seal call asks for.
const MaxSealBatch = 256

// Record is what a Source reads for one fact of the old cluster: the fact
// without any secret value. HasSecret says the fact has a value (a vault
// secret, a certificate key) that only the old cluster can open; the exporter
// never reads it: the old cluster seals it (Sealer).
type Record struct {
	OldID       string
	OldRevision uint64
	Data        []byte
	HasSecret   bool
	// Depth is the item's depth in its kind's tree (0 for a flat kind).
	Depth uint32
}

// Source reads the old cluster, one kind at a time. It is read-only by
// construction: the interface has no write, and it returns no secret. The sfcli
// implementation uses the admin reads; tests use a fake. An error from a Source
// must never contain a secret value.
type Source interface {
	// Taken says which moment of the old cluster List and IDs read: the
	// applied index of the snapshot and when it was taken (Unix ms). The raw
	// snapshot stays in memory; only the bundle is written.
	Taken(ctx context.Context) (index, at uint64, err error)
	List(ctx context.Context, kind string) ([]Record, error)
	// IDs returns only the old IDs of a kind. The one-to-one check uses it.
	IDs(ctx context.Context, kind string) ([]string, error)
}

// SealRequest names a value to seal and the associated data to bind it with.
// The AAD is built here (AAD) and nowhere else; the old cluster only uses it.
type SealRequest struct {
	Kind, OldID string
	AAD         []byte
}

// SealedBox is one answer of the Sealer, named by the item it is for.
type SealedBox struct {
	Kind, OldID string
	// OldRevision is the revision of the item when the old cluster sealed it.
	// It must equal the revision the snapshot read: a second moment is never
	// mixed in silently.
	OldRevision uint64
	Box         []byte
	// Tag is the content tag of the value the old cluster sealed (ContentTag).
	// The old cluster put it into the box's associated data; every voter must
	// answer the same one.
	Tag string
}

// Sealer asks the old cluster to open the values with its master key and seal
// them to recipient (a read-only admin call). It answers every request once,
// each box named by kind and old ID (the order does not matter), or fails as a
// whole: there is no partial answer. No plaintext crosses this interface, and
// an error must never contain a value.
type Sealer interface {
	Seal(ctx context.Context, recipient [32]byte, reqs []SealRequest) ([]SealedBox, error)
}

// ErrChanged is a bundle whose sealed values were read at a later moment than
// its facts: the listed items changed in between (a secret rotated, a
// certificate renewed). Run the export again.
type ErrChanged struct{ Items []Fact }

func (e *ErrChanged) Error() string {
	return fmt.Sprintf("exportbundle: %d item(s) changed between the snapshot and the seal call: run the export again", len(e.Items))
}

// ErrSource wraps a failure of the Source or the Sealer, with what failed.
var ErrSource = errors.New("exportbundle: cannot read the old cluster")

// Export reads every kind from src and returns the bundle (schema 1), with
// every value sealed by the old cluster to the one import key recipient. It also
// returns the facts it read, which is what the one-to-one check compares the
// bundle with: reading the facts and building the items are separate steps on
// purpose, so the check cannot agree with a bug in the builder.
func Export(ctx context.Context, src Source, sealer Sealer, bundleID string, recipient [32]byte) (Bundle, []Fact, error) {
	return export(ctx, src, sealer, bundleID, bundleID, []sealTarget{{seal: recipient}}, Bundle{})
}

// ExportBoxes is Export for a schema-2 bundle: every value is sealed once for
// each voter of rec, to that voter's own seal key, bound to rec's import window.
func ExportBoxes(ctx context.Context, src Source, sealer Sealer, bundleID string, rec Recipients) (Bundle, []Fact, error) {
	if err := rec.Check(); err != nil {
		return Bundle{}, nil, err
	}
	targets := make([]sealTarget, len(rec.Voters))
	for i, v := range rec.Voters {
		targets[i] = sealTarget{voter: &rec.Voters[i].Key, seal: v.Seal}
	}
	return export(ctx, src, sealer, bundleID, BoundID(bundleID, rec.Cluster, rec.Epoch), targets, Bundle{ImportCluster: rec.Cluster, ImportEpoch: rec.Epoch})
}

// sealTarget is one key a value is sealed to; voter is nil for the single
// import key of a schema-1 bundle (the box goes to Item.Sealed).
type sealTarget struct {
	voter *[32]byte
	seal  [32]byte
}

func export(ctx context.Context, src Source, sealer Sealer, bundleID, bound string, targets []sealTarget, b Bundle) (Bundle, []Fact, error) {
	index, at, err := src.Taken(ctx)
	if err != nil {
		return Bundle{}, nil, fmt.Errorf("%w: snapshot: %v", ErrSource, err)
	}
	b.ID, b.SnapshotIndex, b.SnapshotAt = bundleID, index, at
	var facts []Fact
	var changed []Fact
	for _, kind := range Kinds {
		recs, err := src.List(ctx, kind)
		if err != nil {
			return Bundle{}, nil, fmt.Errorf("%w: %s: %v", ErrSource, kind, err)
		}
		items := make([]Item, len(recs))
		var at []int
		for i, r := range recs {
			items[i] = Item{Kind: kind, OldID: r.OldID, OldRevision: r.OldRevision, Data: slices.Clone(r.Data), Depth: r.Depth}
			facts = append(facts, Fact{kind, r.OldID})
			if r.HasSecret {
				at = append(at, i)
			}
		}
		for _, tg := range targets {
			reqs := make([]SealRequest, len(at))
			for j, i := range at {
				// Asked without a tag: the old cluster adds it to the AAD itself.
				bare := items[i]
				bare.Tag = ""
				reqs[j] = SealRequest{kind, items[i].OldID, AAD(bare, bound, tg.seal)}
			}
			for from := 0; from < len(reqs); from += MaxSealBatch {
				to := min(from+MaxSealBatch, len(reqs))
				boxes, err := sealer.Seal(ctx, tg.seal, reqs[from:to])
				if err != nil {
					return Bundle{}, nil, fmt.Errorf("%w: sealing %s failed: %v", ErrSource, kind, err)
				}
				if err := placeBoxes(kind, tg.voter, reqs[from:to], at[from:to], boxes, items, &changed); err != nil {
					return Bundle{}, nil, err
				}
			}
		}
		for _, i := range at {
			slices.SortFunc(items[i].Boxes, func(a, c Box) int { return bytes.Compare(a.Voter[:], c.Voter[:]) })
		}
		b.Items = append(b.Items, items...)
	}
	if len(changed) != 0 {
		return Bundle{}, nil, &ErrChanged{Items: changed}
	}
	return b, facts, nil
}

// placeBoxes matches the answer to the requests by (kind, old ID), never by
// position: every request is answered exactly once, nothing else is answered,
// and no box is empty.
func placeBoxes(kind string, voter *[32]byte, reqs []SealRequest, at []int, boxes []SealedBox, items []Item, changed *[]Fact) error {
	want := make(map[[2]string]int, len(reqs))
	for j, r := range reqs {
		want[[2]string{r.Kind, r.OldID}] = j
	}
	if len(boxes) != len(reqs) {
		return fmt.Errorf("%w: sealing %s answered %d of %d", ErrSource, kind, len(boxes), len(reqs))
	}
	done := make(map[int]bool, len(reqs))
	for _, bx := range boxes {
		j, ok := want[[2]string{bx.Kind, bx.OldID}]
		switch {
		case !ok:
			return fmt.Errorf("%w: sealing %s answered %s/%s, which was not asked", ErrSource, kind, bx.Kind, bx.OldID)
		case done[j]:
			return fmt.Errorf("%w: sealing %s answered %s/%s twice", ErrSource, kind, bx.Kind, bx.OldID)
		case len(bx.Box) == 0:
			return fmt.Errorf("%w: sealing %s/%s returned no box", ErrSource, bx.Kind, bx.OldID)
		case len(bx.Tag) != TagSize:
			return fmt.Errorf("%w: sealing %s/%s came back without a content tag: a server of the old cluster runs a build that does not make them; update every voter and export again", ErrSource, bx.Kind, bx.OldID)
		case items[at[j]].Tag != "" && items[at[j]].Tag != bx.Tag:
			return fmt.Errorf("%w: sealing %s/%s gave different content tags for the same value: the voters do not share one master key, or the value changed; export again", ErrSource, bx.Kind, bx.OldID)
		}
		items[at[j]].Tag = bx.Tag
		done[j] = true
		if voter == nil {
			items[at[j]].Sealed = bx.Box
		} else {
			items[at[j]].Boxes = append(items[at[j]].Boxes, Box{Voter: *voter, Sealed: bx.Box})
		}
		if bx.OldRevision != items[at[j]].OldRevision && !slices.Contains(*changed, Fact{bx.Kind, bx.OldID}) {
			*changed = append(*changed, Fact{bx.Kind, bx.OldID})
		}
	}
	return nil
}

// Verify is the one-to-one mapping check of an export: the bundle must pass its
// own checks and cover exactly the facts of a second, independent read of the
// old cluster. Independent means a fresh read through IDs, made after the
// export (so after every Seal call), never the snapshot Export used: a fact
// created or removed in between is exactly what it must find.
func Verify(ctx context.Context, src Source, b Bundle) error {
	if _, err := b.Manifest(); err != nil {
		return err
	}
	var facts []Fact
	for _, kind := range Kinds {
		ids, err := src.IDs(ctx, kind)
		if err != nil {
			return fmt.Errorf("%w: %s: %v", ErrSource, kind, err)
		}
		for _, id := range ids {
			facts = append(facts, Fact{kind, id})
		}
	}
	return b.Covers(facts)
}
