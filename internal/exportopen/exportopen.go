// SPDX-License-Identifier: Apache-2.0

// Package exportopen opens the box an export holds for one voter of the
// importing cluster. It is the only place a box is opened: the exportbundle
// package (the importer's side) never opens one. A voter opens its own box
// with its own seal key; no key of the cluster opens them all.
package exportopen

import (
	"errors"
	"slices"

	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/exportseal"
)

// ErrNoBox is the one answer when the adoption has no box for the voter: the
// export was made for other voters (a node joined after it, or the window
// changed), and the operator exports again against the current recipients.
var ErrNoBox = errors.New("exportopen: no box for this voter")

// ErrOpen is every other failure: a box of another item, bundle, window or
// voter, or a damaged one. It says nothing about which.
var ErrOpen = errors.New("exportopen: the box does not open for this item")

// Open opens a's box for voter (the voter's identity key) with the voter's own
// seal key. The AAD is rebuilt from the adoption and the key's own public
// half, so a box of another item, bundle, import window or voter does not
// open. The caller clears the plaintext.
func Open(a exportbundle.Adoption, voter [32]byte, seal *exportseal.PrivateKey) ([]byte, error) {
	i := slices.IndexFunc(a.Boxes, func(b exportbundle.Box) bool { return b.Voter == voter })
	if i < 0 {
		return nil, ErrNoBox
	}
	aad := exportbundle.AAD(exportbundle.Item{Kind: a.Kind, OldID: a.OldID, Data: a.Data, Tag: a.Tag}, exportbundle.BoundID(a.BundleID, a.ImportCluster, a.ImportEpoch), seal.Public())
	plain, err := exportseal.Open(seal, aad, a.Boxes[i].Sealed)
	if err != nil {
		return nil, ErrOpen
	}
	return plain, nil
}
