// SPDX-License-Identifier: Apache-2.0

package api

// ImportKeyQuery asks for the key the cluster receives an import under.
type ImportKeyQuery struct{}

// ImportKeyReply says whether the cluster is open to an import and, if it is,
// the public key to seal to and its fingerprint. Revision is the import key
// book's revision a change to open or close it signs.
type ImportKeyReply struct {
	Open        bool
	Epoch       uint64
	Revision    uint64
	Public      [32]byte `json:",omitempty"`
	Fingerprint string   `json:",omitempty"`
}

var ImportKeyMethod = Method[ImportKeyQuery, ImportKeyReply]{Name: "import-key"}
