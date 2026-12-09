// SPDX-License-Identifier: Apache-2.0

package control

import (
	"regexp"

	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
)

// The cluster admin's view of one server's cluster image store and its
// discard-now (devel/design/cluster-images.md step 3b). The store lives on
// the server, not in Raft, so both go to that server like node logs: the
// entry server checks the session (ManageCluster) and the server reads its
// own store. Only digests, sizes and reference counts are shown, never
// which tenant or repository refers to a blob.

// ClusterImagesPageSize is the most blobs one page lists.
const ClusterImagesPageSize = 500

// ClusterImagesQuery lists node's shared blobs by digest, after After.
type ClusterImagesQuery struct {
	Node  string
	After string `json:",omitempty"`
}

var sharedDigest = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

func (q ClusterImagesQuery) Valid() bool {
	return lifecycle.ValidID(q.Node) && (q.After == "" || sharedDigest.MatchString(q.After))
}

// ClusterImagesBlob is one shared blob.
type ClusterImagesBlob struct {
	Digest string
	Size   int64
	Refs   int
	// Unreferenced and DiscardAt (Unix ms) are set when no registry
	// refers to the blob: it goes at DiscardAt, or at once on discard-now.
	Unreferenced int64 `json:",omitempty"`
	DiscardAt    int64 `json:",omitempty"`
}

// ClusterImagesPage is one page. Code "ok" has the store; "no-store" means
// the server has none (merging never turned on). The totals cover the whole
// store, not only the page: StoredBytes is kept once, SavedBytes is what
// the registries would hold more without merging, ReservedBytes the
// store's reservation on the default root.
type ClusterImagesPage struct {
	Schema                                 uint8
	Node, Code                             string
	Merging                                bool
	Blobs                                  []ClusterImagesBlob
	Next                                   string `json:",omitempty"`
	Count, Unreferenced                    int
	StoredBytes, SavedBytes, ReservedBytes int64
}

func (p ClusterImagesPage) Valid(q ClusterImagesQuery) bool {
	if p.Schema != 1 || p.Node != q.Node || len(p.Blobs) > ClusterImagesPageSize || p.Count < 0 || p.Unreferenced < 0 || p.StoredBytes < 0 || p.SavedBytes < 0 || p.ReservedBytes < 0 {
		return false
	}
	switch p.Code {
	case "ok":
	case "no-store":
		return len(p.Blobs) == 0 && p.Next == "" && p.Count == 0
	default:
		return false
	}
	last := q.After
	for _, b := range p.Blobs {
		if !sharedDigest.MatchString(b.Digest) || b.Digest <= last || b.Size < 0 || b.Refs < 0 || (b.Refs == 0) != (b.Unreferenced != 0) || (b.Unreferenced == 0) != (b.DiscardAt == 0) {
			return false
		}
		last = b.Digest
	}
	return p.Next == "" || sharedDigest.MatchString(p.Next) && p.Next == last
}

// ClusterImagesDiscard removes, now, node's shared blobs that no registry
// refers to: the listed digests, or every one when Digests is empty. A
// referenced blob is never touched.
type ClusterImagesDiscard struct {
	Node    string
	Digests []string `json:",omitempty"`
}

func (d ClusterImagesDiscard) Valid() bool {
	if !lifecycle.ValidID(d.Node) || len(d.Digests) > ClusterImagesPageSize {
		return false
	}
	for _, digest := range d.Digests {
		if !sharedDigest.MatchString(digest) {
			return false
		}
	}
	return true
}

// ClusterImagesDiscarded is what a discard removed.
type ClusterImagesDiscarded struct {
	Schema uint8
	Node   string
	Blobs  int
	Bytes  int64
}

func (d ClusterImagesDiscarded) Valid(q ClusterImagesDiscard) bool {
	return d.Schema == 1 && d.Node == q.Node && d.Blobs >= 0 && d.Bytes >= 0
}

// ClusterImagesRead is what the entry server sends to the store's server:
// the checked diagnostics read and the list query or the discard.
type ClusterImagesRead struct {
	Read    NodeDiagnosticsRead
	Query   *ClusterImagesQuery   `json:",omitempty"`
	Discard *ClusterImagesDiscard `json:",omitempty"`
}

func (r ClusterImagesRead) Valid() bool {
	switch {
	case r.Query != nil && r.Discard == nil:
		return r.Query.Valid() && r.Read.Node == r.Query.Node
	case r.Discard != nil && r.Query == nil:
		return r.Discard.Valid() && r.Read.Node == r.Discard.Node
	}
	return false
}
