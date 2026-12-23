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
	// OldRoot (with OldSockets) asks the other question: is the old cluster
	// that owns this state root stopped on the node. Native and Owner are
	// then empty. The answer is a Check of kind old-cluster-stopped.
	OldRoot    string   `json:",omitempty"`
	OldSockets []string `json:",omitempty"`
	// FixedRoot and FixedPath ask about a fixed directory instead: the
	// storage root's ID and the directory's path. Native and Owner are then
	// empty. The answer is a Check of kind volume-fixed.
	FixedRoot string `json:",omitempty"`
	FixedPath string `json:",omitempty"`
}

// Stop says whether q asks for the stop proof.
func (q AdoptCheckQuery) Stop() bool { return q.OldRoot != "" }

// Fixed says whether q asks about a fixed directory.
func (q AdoptCheckQuery) Fixed() bool { return q.FixedPath != "" }

// MaxOldSockets bounds the sockets a stop question names.
const MaxOldSockets = 8

// AdoptCheckReply is the node's own signed answer, unchanged. The leader fills
// the new cluster into the question; it never signs or alters the answer.
type AdoptCheckReply struct {
	Check adopt.Check
}

// AdoptCheckMethod asks a node for an adopt Check (read only, nothing is kept).
// System administrators only.
var AdoptCheckMethod = Method[AdoptCheckQuery, AdoptCheckReply]{Name: "adopt-check"}
