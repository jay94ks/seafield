// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"net/http"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/web/sfc"
)

// The cluster page's "공유 이미지" tab (devel/design/cluster-images.md
// step 3b): one node's shared image blobs and discard-now. The store lives
// on that node, so both go there like node logs; no Raft, no op. Which
// tenant or repository refers to a blob is never shown.

type clusterImagesBlob struct {
	Digest string `json:"digest"`
	Size   int64  `json:"size"`
	Refs   int    `json:"refs"`
	// Unreferenced (when the last reference went) and DiscardAt (when the
	// store removes it), Unix ms; only on a blob no registry refers to.
	Unreferenced int64 `json:"unreferenced,omitempty"`
	DiscardAt    int64 `json:"discardAt,omitempty"`
}

type clusterImagesView struct {
	Node string `json:"node"`
	// Code: "ok", or "no-store" when the node has no store (merging never
	// turned on there).
	Code    string              `json:"code"`
	Merging bool                `json:"merging"`
	Items   []clusterImagesBlob `json:"items"`
	Next    string              `json:"next,omitempty"`
	// The totals cover the whole store, not only this page.
	Count         int   `json:"count"`
	Unreferenced  int   `json:"unreferenced"`
	StoredBytes   int64 `json:"storedBytes"`
	SavedBytes    int64 `json:"savedBytes"`
	ReservedBytes int64 `json:"reservedBytes"`
}

// GET /cluster/images?node=&after= → cluster-images: 500 blobs by digest
// after after; next is the after of the following page. ManageCluster.
func (s *Server) handleClusterImages(w http.ResponseWriter, r *http.Request, ws *webSession) {
	q := control.ClusterImagesQuery{Node: r.URL.Query().Get("node"), After: r.URL.Query().Get("after")}
	if !q.Valid() {
		writeError(w, http.StatusUnprocessableEntity, "invalid", "node is required; after is a sha256 digest")
		return
	}
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (clusterImagesView, error) {
		p, err := c.ClusterImages(ctx, q)
		if err != nil {
			return clusterImagesView{}, err
		}
		v := clusterImagesView{Node: p.Node, Code: p.Code, Merging: p.Merging, Items: []clusterImagesBlob{}, Next: p.Next,
			Count: p.Count, Unreferenced: p.Unreferenced, StoredBytes: p.StoredBytes, SavedBytes: p.SavedBytes, ReservedBytes: p.ReservedBytes}
		for _, b := range p.Blobs {
			v.Items = append(v.Items, clusterImagesBlob{b.Digest, b.Size, b.Refs, b.Unreferenced, b.DiscardAt})
		}
		return v, nil
	})
}

type clusterImagesDiscarded struct {
	Node  string `json:"node"`
	Blobs int    `json:"blobs"`
	Bytes int64  `json:"bytes"`
}

// POST /cluster/images/discard {node, digests?} → cluster-images-discard:
// removes now the node's blobs no registry refers to, the listed ones (at
// most 500) or every one when digests is empty; a referenced blob stays.
// System administrator. → {node, blobs, bytes} removed.
func (s *Server) handleDiscardClusterImages(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req struct {
		Node    string   `json:"node"`
		Digests []string `json:"digests,omitempty"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	d := control.ClusterImagesDiscard{Node: req.Node, Digests: req.Digests}
	if !d.Valid() {
		writeError(w, http.StatusUnprocessableEntity, "invalid", "node is required; digests are at most 500 sha256 digests")
		return
	}
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (clusterImagesDiscarded, error) {
		done, err := c.DiscardClusterImages(ctx, d)
		return clusterImagesDiscarded{done.Node, done.Blobs, done.Bytes}, err
	})
}
