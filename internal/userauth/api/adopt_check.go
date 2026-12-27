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
	// Images asks which of these images the node's engine holds. Nothing
	// else is set but Node. The reply answers them in Images, in the same
	// order, and has no Check.
	Images []ImageWanted `json:",omitempty"`
	// SystemRange asks whether another bridge on the node uses a /24 that
	// the node's system network member has or can be given. Nothing else is
	// set but Node. The reply answers in Taken and has no Check.
	SystemRange bool `json:",omitempty"`
}

// MaxImageQuestion and MaxImageQuestionBytes (the length of every Ref and
// Task) bound one question, so that both it and its answer fit one frame.
const (
	MaxImageQuestion      = 48
	MaxImageQuestionBytes = 8 << 10
)

// ImageWanted is one image of a question. Ref is the reference as a deploy
// would start it. Task ("tenant/app/service") is set for a tag: the engine
// may hold the image of the old container under its digest only.
type ImageWanted struct {
	Ref  string
	Task string `json:",omitempty"`
}

// ImageHeld is what a node's engine holds of one wanted image: ID is the
// digest it has there. Old means that it is the image of a running container
// of another cluster's Task.
type ImageHeld struct {
	Present bool
	ID      string `json:",omitempty"`
	Old     bool   `json:",omitempty"`
}

// ImageQuestionFits says whether images is within the bounds of one question.
func ImageQuestionFits(images []ImageWanted) bool {
	n := 0
	for _, w := range images {
		n += len(w.Ref) + len(w.Task)
	}
	return len(images) <= MaxImageQuestion && n <= MaxImageQuestionBytes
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
	Check  adopt.Check
	Images []ImageHeld `json:",omitempty"`
	// Taken names each bridge that uses a /24 a SystemRange question asks
	// about, with the /24; empty when none does.
	Taken []string `json:",omitempty"`
}

// AdoptCheckMethod asks a node for an adopt Check (read only, nothing is kept).
// System administrators only.
var AdoptCheckMethod = Method[AdoptCheckQuery, AdoptCheckReply]{Name: "adopt-check"}
