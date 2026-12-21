// SPDX-License-Identifier: Apache-2.0

package api

// AdoptedPageSize is the most rows one adopted page holds.
const AdoptedPageSize = 256

// AdoptedQuery asks which items of one export kind the cluster has adopted.
// After is the last old ID of the previous page.
type AdoptedQuery struct {
	Kind  string
	After string `json:",omitempty"`
}

// AdoptedRow is one adopted item: the export digest it came from and the ID
// the cluster gave it.
type AdoptedRow struct {
	OldID  string
	Digest string
	NewID  string
}

// AdoptedPage is one page of adopted rows sorted by old ID. Next is empty on
// the last page.
type AdoptedPage struct {
	Kind string
	Rows []AdoptedRow
	Next string `json:",omitempty"`
}

var AdoptedMethod = Method[AdoptedQuery, AdoptedPage]{Name: "adopted"}
