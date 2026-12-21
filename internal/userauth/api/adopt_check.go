// SPDX-License-Identifier: Apache-2.0

package api

import "github.com/jay94ks/seafield/internal/adopt"

// AdoptCheckQuery asks the node Node what it finds of the engine volume
// Native that an old cluster left, which carries the owner label Owner, for
// the export whose digest is ExportDigest. The importer cannot sign for the
// node and the reducer cannot ask one, so the importer asks here and carries
// the answer in its signed adopt operation.
type AdoptCheckQuery struct {
	Node         string
	Native       string
	Owner        string
	ExportDigest [32]byte
}

// AdoptCheckReply is the node's own signed answer, unchanged. The leader fills
// the new cluster into the question; it never signs or alters the answer.
type AdoptCheckReply struct {
	Check adopt.Check
}

// AdoptCheckMethod asks a node for an adopt Check (read only, nothing is kept).
// System administrators only.
var AdoptCheckMethod = Method[AdoptCheckQuery, AdoptCheckReply]{Name: "adopt-check"}
