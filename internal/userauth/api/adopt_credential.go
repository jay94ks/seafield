// SPDX-License-Identifier: Apache-2.0

package api

// AdoptCredentialQuery carries one sealed "user-credentials" item of an
// export: the verifier of one account credential. The voter that answers opens
// the box with the cluster's import key and stores the verifier as a builtin
// credential record sealed under this cluster's master key. OldID is the
// credential's verifier reference; Data names whose verifier it is.
type AdoptCredentialQuery struct {
	OldID    string
	BundleID string
	Data     []byte
	Sealed   []byte
}

// AdoptCredentialReply says the record is stored. Already is set when the
// record was there before (a retried import): nothing was written.
type AdoptCredentialReply struct {
	Already bool `json:",omitempty"`
}

var AdoptCredentialMethod = Method[AdoptCredentialQuery, AdoptCredentialReply]{Name: "adopt-credential"}
