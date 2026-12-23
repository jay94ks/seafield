// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/imagebuild"
	"github.com/jay94ks/seafield/internal/userauth"
	"github.com/jay94ks/seafield/internal/web/sfc"
)

// Context zip uploads (upload kind) go to the context's builder node over the
// folder transfer (docs/reference/image-build-contexts.md). The browser
// names the upload, sends the file's size and SHA-256 with every request and
// sends its bytes in order, at most 8 MiB a request. Each request opens one
// transfer and streams its body through in 1 MiB pieces; the answer's held
// is where the next request starts, whatever the browser believes it sent.
// The daemon keeps nothing between requests. finish commits the file on the
// builder node and publishes the saved evidence; repeating it gives the same
// one version.

// maxZipChunkBytes bounds one upload request body.
const maxZipChunkBytes = 8 << 20

const zipTransferTimeout = 2 * time.Minute

type zipUploadView struct {
	Upload     string `json:"upload"`
	Length     int64  `json:"length"`
	Held       int64  `json:"held"`
	ChunkBytes int    `json:"chunkBytes"`
}

// zipFile names the file of one upload.
type zipFile struct {
	upload string
	length int64
	digest [32]byte
}

func newZipFile(upload string, length int64, digest string) (zipFile, error) {
	dg, ok := parseHex32(digest)
	if !lifecycle.ValidID(upload) || length <= 0 || length > imagebuild.MaxZIPBytes || !ok || dg == ([32]byte{}) {
		return zipFile{}, invalid("upload: an ID, length (1 byte to 500 MB) and digest (sha256 of the whole zip, 64 hex)")
	}
	return zipFile{upload, length, dg}, nil
}

// sendZipRange sends one stretch of f to the builder node of the context.
func sendZipRange(ctx context.Context, c sfc.Conn, tenant, buildCtx string, f zipFile, offset, length int64, data io.Reader, commit bool) (userauth.ZIPRangeSent, error) {
	var none userauth.ZIPRangeSent
	p, err := c.ImageBuilds(ctx, tenant, control.ImageBuildQuery{Part: "contexts", ID: buildCtx}, "")
	if err != nil {
		return none, err
	}
	i := slices.IndexFunc(p.Contexts, func(x control.ImageBuildContextView) bool { return x.Spec.ID == buildCtx && !x.Deleted })
	if i < 0 {
		return none, &httpErr{http.StatusNotFound, "not-found", "no such build context"}
	}
	spec := p.Contexts[i].Spec
	if spec.Kind != "upload" {
		return none, &httpErr{http.StatusConflict, "not-upload", "this context does not take a zip"}
	}
	sent, err := c.SendZIPRange(ctx, userauth.FolderBuildBegin{Tenant: tenant, ID: f.upload, Context: buildCtx, Node: spec.Root.Node},
		userauth.ZIPRange{Size: f.length, Digest: f.digest, Offset: offset, Length: length, Data: data, Commit: commit})
	return sent, zipRefusal(err)
}

// zipRefusal words a builder node's refusal; the codes are the upload's.
func zipRefusal(err error) error {
	var refused *userauth.FolderBuildError
	if !errors.As(err, &refused) {
		return err
	}
	switch refused.Code {
	case "busy":
		return &httpErr{http.StatusConflict, "busy", "this upload is already being sent, perhaps from another tab"}
	case "id-used":
		return &httpErr{http.StatusConflict, "id-used", "this upload ID already names another file or a saved version"}
	case "stale-id":
		return &httpErr{http.StatusConflict, "stale-id", "the context or build policy changed, or the upload expired; upload the zip again"}
	case "context-changed":
		return &httpErr{http.StatusConflict, "conflict", "the build context or policy changed while the zip was sent"}
	case "bad-zip":
		return &httpErr{http.StatusUnprocessableEntity, "bad-zip", "not a context zip: a path leads outside, the Dockerfile is missing or a file is damaged"}
	case "too-large":
		return &httpErr{http.StatusRequestEntityTooLarge, "too-large", "the zip does not fit the build policy's cache size, or unpacks to more than the build workspace"}
	case "digest":
		return &httpErr{http.StatusUnprocessableEntity, "digest", "the zip did not arrive as its digest says"}
	case "denied":
		return &httpErr{http.StatusForbidden, "denied", "not allowed to upload to this context"}
	case "no-policy", "not-builder":
		return &httpErr{http.StatusConflict, "conflict", "the tenant's build policy does not build on this context's node"}
	case "storage":
		return &httpErr{http.StatusServiceUnavailable, "storage-unavailable", "the builder node cannot store the zip now; try again"}
	}
	return &httpErr{http.StatusServiceUnavailable, "unavailable", "the builder node cannot take the zip now; try again"}
}

// publishZip commits a completely sent file and gives the change that makes
// it the context's next version.
func publishZip(ctx context.Context, c sfc.Conn, tenant, buildCtx string, f zipFile) (control.ImageBuildZIPPublish, uint64, error) {
	var q control.ImageBuildZIPPublish
	sent, err := sendZipRange(ctx, c, tenant, buildCtx, f, f.length, 0, nil, true)
	if err != nil {
		return q, 0, err
	}
	if sent.Saved == nil {
		return q, 0, &httpErr{http.StatusConflict, "incomplete", fmt.Sprintf("the builder node holds %d of %d bytes", sent.Held, f.length)}
	}
	q = control.ImageBuildZIPPublish{Tenant: tenant, Context: buildCtx, Saved: *sent.Saved}
	return q, sent.Saved.Plan.ContextRevision, nil
}

// PUT /t/{t}/build-contexts/{id}/zip?opId= with the zip as the body
// (application/zip, at most 8 MiB) → a new version. The upload is
// "web-<opId>", so a retry with the same opId carries on with it.
func (s *Server) handleUploadBuildZip(w http.ResponseWriter, r *http.Request, ws *webSession) {
	zip, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBuildZipWeb))
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, "too-large", "the zip is larger than 8 MiB; use the chunked upload or the CLI")
		return
	}
	if len(zip) == 0 {
		writeError(w, http.StatusUnprocessableEntity, "invalid", "body: the context zip")
		return
	}
	opID := r.URL.Query().Get("opId")
	sum := sha256.Sum256(zip)
	body := struct{ Zip string }{hex.EncodeToString(sum[:])}
	tenant, id := r.PathValue("t"), r.PathValue("id")
	s.sharedCreate(w, r, ws, opID, body, func(ctx context.Context, c sfc.Conn, _ sfc.Session) (string, any, uint64, string, error) {
		f := zipFile{"web-" + opID, int64(len(zip)), sum}
		sent, err := sendZipRange(ctx, c, tenant, id, f, 0, f.length, bytes.NewReader(zip), false)
		if err != nil {
			return "", nil, 0, "", err
		}
		if sent.Held != f.length {
			return "", nil, 0, "", &httpErr{http.StatusBadGateway, "transfer", "the builder node did not take the whole zip; try again"}
		}
		q, revision, err := publishZip(ctx, c, tenant, id, f)
		return sfc.ActionPublishBuildZip, q, revision, "build-context/" + id, err
	})
}

// GET  /t/{t}/build-contexts/{id}/zip-uploads/{upload}?length=&digest=
// PUT  the same with &offset= and the bytes from there as the body
// → {upload, length, held, chunkBytes}. held is where to send from next.
func (s *Server) handleZipUpload(w http.ResponseWriter, r *http.Request, ws *webSession) {
	query := r.URL.Query()
	length, _ := strconv.ParseInt(query.Get("length"), 10, 64)
	f, err := newZipFile(r.PathValue("upload"), length, query.Get("digest"))
	var offset, size int64
	var data io.Reader
	if err == nil && r.Method == http.MethodPut {
		offset, err = strconv.ParseInt(query.Get("offset"), 10, 64)
		size = r.ContentLength
		if err != nil || offset < 0 || size <= 0 || size > maxZipChunkBytes || offset > f.length-size {
			err = invalid(fmt.Sprintf("offset and body: a stretch of the file of at most %d bytes", maxZipChunkBytes))
		}
		data = http.MaxBytesReader(w, r.Body, size)
	}
	if err != nil {
		s.writeOpOutcome(w, ws, nil, 0, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), zipTransferTimeout)
	defer cancel()
	var sent userauth.ZIPRangeSent
	err = ws.do(ctx, func(ctx context.Context, c sfc.Conn) error {
		sent, err = sendZipRange(ctx, c, r.PathValue("t"), r.PathValue("id"), f, offset, size, data, false)
		return err
	})
	if err != nil {
		s.writeOpOutcome(w, ws, nil, 0, err)
		return
	}
	writeJSON(w, http.StatusOK, zipUploadView{Upload: f.upload, Length: f.length, Held: sent.Held, ChunkBytes: maxZipChunkBytes})
}

// POST /t/{t}/build-contexts/{id}/zip-uploads/{upload}/finish {opId, length,
// digest} → the context's new version (409 incomplete while the builder node
// lacks bytes).
func (s *Server) handleFinishZipUpload(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req struct {
		OpID   string `json:"opId"`
		Length int64  `json:"length"`
		Digest string `json:"digest"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	tenant, id := r.PathValue("t"), r.PathValue("id")
	s.sharedCreate(w, r, ws, req.OpID, req, func(ctx context.Context, c sfc.Conn, _ sfc.Session) (string, any, uint64, string, error) {
		f, err := newZipFile(r.PathValue("upload"), req.Length, req.Digest)
		if err != nil {
			return "", nil, 0, "", err
		}
		q, revision, err := publishZip(ctx, c, tenant, id, f)
		return sfc.ActionPublishBuildZip, q, revision, "build-context/" + id, err
	})
}
