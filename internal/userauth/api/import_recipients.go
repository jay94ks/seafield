// SPDX-License-Identifier: Apache-2.0

package api

import "github.com/jay94ks/seafield/internal/cluster/control"

// ImportRecipientsQuery asks for the voters an old cluster's export is sealed to.
type ImportRecipientsQuery struct{}

// ImportRecipientsReply says whether the cluster is open to an import and, if
// it is, the document to give `cluster export` and its fingerprint. Revision
// is the import window's revision a change to open or close it signs.
type ImportRecipientsReply struct {
	Open        bool
	Revision    uint64
	Recipients  control.ImportRecipients
	Fingerprint string `json:",omitempty"`
	// Voters is how many voters the cluster has and Needed the majority a
	// document needs; Missing names the voters left out because they have no
	// valid signed seal key for their current identity yet. When fewer than
	// Needed voters are listed there is no document (Fingerprint is empty) and
	// the caller says why from these numbers.
	Voters, Needed int
	Missing        []control.MissingVoter `json:",omitempty"`
}

var ImportRecipientsMethod = Method[ImportRecipientsQuery, ImportRecipientsReply]{Name: "import-recipients"}
