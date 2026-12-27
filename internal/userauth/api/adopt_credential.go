// SPDX-License-Identifier: Apache-2.0

package api

import "github.com/jay94ks/seafield/internal/exportbundle"

// AdoptCredentialQuery carries one sealed "user-credentials" item of an
// export: the verifier of one account credential. The voter that answers opens
// its own box with its own seal key and stores the verifier as a builtin
// credential record sealed under a data key the voters hold. OldID is the
// credential's verifier reference; Data names whose verifier it is.
type AdoptCredentialQuery struct {
	OldID    string
	BundleID string
	// ImportCluster and ImportEpoch are the import window the boxes were sealed
	// for; the voter that answers opens its own box.
	ImportCluster [32]byte
	ImportEpoch   uint64
	Data          []byte
	Boxes         []exportbundle.Box
	// Tag is the item's content tag: the boxes open only under it.
	Tag string `json:",omitempty"`
}

// AdoptCredentialReply says the record is stored. Already is set when the
// record was there before (a retried import): nothing was written.
type AdoptCredentialReply struct {
	Already bool `json:",omitempty"`
}

var AdoptCredentialMethod = Method[AdoptCredentialQuery, AdoptCredentialReply]{Name: "adopt-credential"}
