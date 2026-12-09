// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"net/http"
	"slices"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/web/sfc"
)

// Image merging ("이미지 합치기", devel/design/cluster-images.md step 2b-1):
// which nodes merge identical image blobs of their registries into their
// cluster image store. System admin, per node; every node starts off. Off
// stops new merging only: blobs already merged stay and keep being served.

type imageMergeView struct {
	Revision uint64   `json:"revision"`
	On       []string `json:"on"`
}

func newImageMergeView(b control.ImageMerge) imageMergeView {
	on := slices.Clone(b.On)
	if on == nil {
		on = []string{}
	}
	return imageMergeView{Revision: b.Revision, On: on}
}

// GET /image-merge → image-merge.
func (s *Server) handleImageMerge(w http.ResponseWriter, r *http.Request, ws *webSession) {
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (imageMergeView, error) {
		v, err := c.ImageMerge(ctx)
		return newImageMergeView(v.Book), err
	})
}

// POST /nodes/{node}/image-merge {opId, revision, enabled} →
// set-image-merge {Node, Enabled}, Expected = revision (the book's).
func (s *Server) handleImageMergeChange(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req struct {
		OpID     string `json:"opId"`
		Revision uint64 `json:"revision"`
		Enabled  *bool  `json:"enabled"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	node := r.PathValue("node")
	s.sharedCreate(w, r, ws, req.OpID, req, func(ctx context.Context, c sfc.Conn, _ sfc.Session) (string, any, uint64, string, error) {
		if req.Enabled == nil {
			return "", nil, 0, "", invalid("enabled is required")
		}
		// The same value is a refused change in sfcd: say so before signing.
		v, err := c.ImageMerge(ctx)
		if err != nil {
			return "", nil, 0, "", err
		}
		if v.Book.Enabled(node) == *req.Enabled {
			return "", nil, 0, "", invalidCode("IMAGE_MERGE_UNCHANGED", "image merging on "+node+" is already "+onOff(*req.Enabled))
		}
		return sfc.ActionSetImageMerge, control.ImageMergeChange{Node: node, Enabled: *req.Enabled}, req.Revision, "image-merge", nil
	})
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}
