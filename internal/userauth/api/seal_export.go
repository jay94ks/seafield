// SPDX-License-Identifier: Apache-2.0

package api

// SealExportItem names one value to take out: Kind is "secrets" or "certs",
// OldID the item's id in this cluster, AAD the associated data the exporter
// built for it (exportbundle.AAD).
type SealExportItem struct {
	Kind  string
	OldID string
	AAD   []byte
}

// SealExportQuery asks for the items sealed to Recipient, an X25519 public
// key.
type SealExportQuery struct {
	Recipient [32]byte
	Items     []SealExportItem
}

// SealExportBox is one sealed answer; OldRevision is the revision of the item
// that owns the sealed value when it was sealed.
type SealExportBox struct {
	Kind        string
	OldID       string
	OldRevision uint64
	Box         []byte
	// Tag is the content tag of the sealed value.
	Tag string
}

// SealExportReply lists exactly one box per requested item, in no set order.
type SealExportReply struct {
	Boxes []SealExportBox
}

// SealExportMethod takes secret values and certificate keys out of the
// cluster sealed to a recipient key (internal/sealexport). System
// administrators only; read only, nothing is written to the cluster. A voter
// answers it; any other node refuses so the caller asks a voter.
var SealExportMethod = Method[SealExportQuery, SealExportReply]{Name: "seal-export"}
