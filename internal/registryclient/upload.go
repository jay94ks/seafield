// SPDX-License-Identifier: Apache-2.0

package registryclient

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/google/go-containerregistry/pkg/name"
	registrytransport "github.com/google/go-containerregistry/pkg/v1/remote/transport"
)

// A resumable upload of one blob: the bytes go in pieces of UploadPiece, and
// the registry keeps every whole piece it took, so a later push continues at
// that offset.

// UploadPiece is the most one request carries, and so the most an
// interruption loses.
const UploadPiece = 32 << 20

// ValidUploadID reports whether id names an upload of the built-in registry.
func ValidUploadID(id string) bool {
	return len(id) == 32 && strings.Trim(id, "0123456789abcdef") == ""
}

func (a *Access) uploadClient(ctx context.Context, repository string) (name.Repository, *http.Client, error) {
	repo, err := a.pushRepository(repository)
	if err != nil {
		return repo, nil, err
	}
	transport, err := registrytransport.NewWithContext(ctx, repo.Registry, a.auth, a.bound, []string{repo.Scope(registrytransport.PushScope)})
	if err != nil {
		return repo, nil, Sanitize(err)
	}
	// A redirect would send blob bytes elsewhere.
	return repo, &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, nil
}

// upload sends one request of an upload and returns its answer, whose status
// must be one of want.
func upload(ctx context.Context, client *http.Client, method, target string, body io.Reader, length int64, header map[string]string, want ...int) (*http.Response, error) {
	q, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return nil, err
	}
	q.ContentLength = length
	for key, value := range header {
		q.Header.Set(key, value)
	}
	resp, err := client.Do(q)
	if err != nil {
		return nil, Sanitize(err)
	}
	defer resp.Body.Close()
	for _, status := range want {
		if resp.StatusCode == status {
			return resp, nil
		}
	}
	return resp, sanitizeUpload(registrytransport.CheckError(resp, want...))
}

func uploadURL(repo name.Repository, id string) string {
	return fmt.Sprintf("https://%s/v2/%s/blobs/uploads/%s", repo.RegistryStr(), repo.RepositoryStr(), id)
}

// OpenUpload continues the upload id of a blob of size bytes when the
// registry still has it, and starts one otherwise (id ""). offset is how many
// bytes it holds. An upload that holds more than size was made of other bytes
// (another compressor, or another build's note): it is dropped and a new one
// starts.
func (a *Access) OpenUpload(ctx context.Context, repository, id string, size int64) (string, int64, error) {
	repo, client, err := a.uploadClient(ctx, repository)
	if err != nil {
		return "", 0, err
	}
	if ValidUploadID(id) {
		resp, err := upload(ctx, client, http.MethodGet, uploadURL(repo, id), nil, 0, nil, http.StatusNoContent)
		if err == nil {
			// "0-0" is an empty upload: a piece is never one byte long
			// unless the whole blob is, and that one just goes again.
			_, last, ok := strings.Cut(resp.Header.Get("Range"), "-")
			end, e := strconv.ParseInt(last, 10, 64)
			if !ok || e != nil || end < 0 {
				return "", 0, &Error{Code: "UNAVAILABLE"}
			}
			if end > 0 {
				end++
			}
			if end <= size {
				return id, end, nil
			}
			// 416: a request still holds it (a piece that was cut off is
			// being undone). It is left behind for the registry to drop.
			resp, err = upload(ctx, client, http.MethodDelete, uploadURL(repo, id), nil, 0, nil, http.StatusNoContent)
			if err != nil && (resp == nil || resp.StatusCode != http.StatusRequestedRangeNotSatisfiable) {
				return "", 0, err
			}
		} else if resp == nil || resp.StatusCode != http.StatusNotFound {
			return "", 0, err
		}
	}
	resp, err := upload(ctx, client, http.MethodPost, uploadURL(repo, ""), nil, 0, nil, http.StatusAccepted)
	if err != nil {
		return "", 0, err
	}
	location, err := url.Parse(resp.Header.Get("Location"))
	if err != nil {
		return "", 0, &Error{Code: "UNAVAILABLE"}
	}
	id = location.Path[strings.LastIndexByte(location.Path, '/')+1:]
	if !ValidUploadID(id) {
		return "", 0, &Error{Code: "UNAVAILABLE"}
	}
	return id, 0, nil
}

// FinishUpload sends bytes offset to size of blob digest from body into the
// upload id and commits it. A registry that finds other bytes than digest
// names drops the upload, so it is never continued again.
func (a *Access) FinishUpload(ctx context.Context, repository, id, digest string, offset, size int64, body io.Reader) error {
	repo, client, err := a.uploadClient(ctx, repository)
	if _, ok := validBlobDigest(digest); err != nil || !ok || !ValidUploadID(id) || offset < 0 || offset > size || body == nil {
		return &Error{Code: "INVALID_IMAGE"}
	}
	target := uploadURL(repo, id)
	for offset < size {
		length := min(size-offset, UploadPiece)
		piece := &io.LimitedReader{R: body, N: length}
		header := map[string]string{"Content-Type": "application/octet-stream", "Content-Range": fmt.Sprintf("%d-%d", offset, offset+length-1)}
		if _, err = upload(ctx, client, http.MethodPatch, target, io.NopCloser(piece), length, header, http.StatusAccepted); err != nil {
			return err
		}
		offset += length
	}
	resp, err := upload(ctx, client, http.MethodPut, target+"?digest="+url.QueryEscape(digest), nil, 0, nil, http.StatusCreated)
	if err != nil && resp != nil && resp.StatusCode >= 400 && resp.StatusCode < 500 {
		_, _ = upload(ctx, client, http.MethodDelete, target, nil, 0, nil, http.StatusNoContent)
	}
	return err
}
