// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/web/sfc"
)

// A context zip goes one of two ways: as a stream to the builder node
// (build_zip_upload.go) when every server of the cluster announces
// app-folder-build, in chunks (build_zip_chunks.go) otherwise. The way is
// asked for before an upload starts; one begun in chunks is finished in
// chunks.

func zipStreams(ctx context.Context, c sfc.Conn) (bool, error) {
	v, err := c.ServerVersion(ctx)
	if err != nil {
		return false, err
	}
	return slices.Contains(v.ClusterFeatures, buildinfo.AppFolderBuildV1.String()), nil
}

// GET /t/{t}/build-contexts/{id}/zip-uploads → {way: "stream" | "chunks"}.
func (s *Server) handleZipWay(w http.ResponseWriter, r *http.Request, ws *webSession) {
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (map[string]string, error) {
		stream, err := zipStreams(ctx, c)
		way := "chunks"
		if stream {
			way = "stream"
		}
		return map[string]string{"way": way}, err
	})
}

func (s *Server) handlePutZip(w http.ResponseWriter, r *http.Request, ws *webSession) {
	ctx, cancel := s.callCtx(r)
	defer cancel()
	var stream bool
	err := ws.do(ctx, func(ctx context.Context, c sfc.Conn) error {
		var err error
		if stream, err = zipStreams(ctx, c); err != nil || !stream {
			return err
		}
		_, begun, err := readZipUpload(ctx, c, r.PathValue("t"), r.PathValue("id"), "web-"+r.URL.Query().Get("opId"))
		stream = !begun
		return err
	})
	switch {
	case err != nil:
		s.writeOpOutcome(w, ws, nil, 0, err)
	case stream:
		s.handleUploadBuildZip(w, r, ws)
	default:
		s.handleUploadBuildZipParts(w, r, ws)
	}
}

// A stream request names the file's length; the chunked view does not.
func (s *Server) handleGetZipUpload(w http.ResponseWriter, r *http.Request, ws *webSession) {
	if r.URL.Query().Has("length") {
		s.handleZipUpload(w, r, ws)
		return
	}
	s.handleZipPartsView(w, r, ws)
}

func (s *Server) handleFinishZip(w http.ResponseWriter, r *http.Request, ws *webSession) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad-request", "invalid JSON body")
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	var fields map[string]json.RawMessage
	if json.Unmarshal(body, &fields) == nil && fields["length"] != nil {
		s.handleFinishZipUpload(w, r, ws)
		return
	}
	s.handleFinishZipParts(w, r, ws)
}
