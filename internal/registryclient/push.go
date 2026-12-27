// SPDX-License-Identifier: Apache-2.0

package registryclient

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	registrytransport "github.com/google/go-containerregistry/pkg/v1/remote/transport"
	"github.com/google/go-containerregistry/pkg/v1/types"
)

// NewRenewingAt is NewAt whose password is asked from renew every time the
// SDK logs in to the registry's token endpoint, so a transfer that outlives
// one login still commits: the password is a short-lived grant. renew
// returns a fresh password; its result is copied and not kept.
func NewRenewingAt(authority, address string, username, ca []byte, renew func() ([]byte, error)) (*Access, error) {
	if renew == nil || len(username) == 0 {
		return nil, &Error{Code: "INVALID_CREDENTIAL"}
	}
	a, err := NewAt(authority, address, username, []byte{'-'}, ca)
	if err != nil {
		return nil, err
	}
	a.auth.mu.Lock()
	a.auth.renew = renew
	a.auth.mu.Unlock()
	return a, nil
}

func (a *Access) pushRepository(repository string) (name.Repository, error) {
	repo, err := name.NewRepository(a.authority+"/"+repository, name.StrictValidation)
	if err != nil || repo.RegistryStr() != a.authority {
		return name.Repository{}, &Error{Code: "AUTHORITY_MISMATCH"}
	}
	return repo, nil
}

func (a *Access) pushOptions(ctx context.Context) []remote.Option {
	return []remote.Option{remote.WithContext(ctx), remote.WithAuth(a.auth), remote.WithTransport(a.bound), remote.WithJobs(1), remote.WithRetryPredicate(func(error) bool { return false })}
}

func validBlobDigest(digest string) (v1.Hash, bool) {
	h, err := v1.NewHash(digest)
	return h, err == nil && h.Algorithm == "sha256" && len(h.Hex) == 64
}

// HaveBlob reports whether the repository holds blob digest, and its size.
func (a *Access) HaveBlob(ctx context.Context, repository, digest string) (int64, bool, error) {
	repo, err := a.pushRepository(repository)
	h, ok := validBlobDigest(digest)
	if err != nil || !ok {
		return 0, false, &Error{Code: "INVALID_IMAGE"}
	}
	transport, err := registrytransport.NewWithContext(ctx, repo.Registry, a.auth, a.bound, []string{repo.Scope(registrytransport.PullScope)})
	if err != nil {
		return 0, false, Sanitize(err)
	}
	q, err := http.NewRequestWithContext(ctx, http.MethodHead, fmt.Sprintf("https://%s/v2/%s/blobs/%s", repo.RegistryStr(), repo.RepositoryStr(), h.String()), nil)
	if err != nil {
		return 0, false, err
	}
	resp, err := (&http.Client{Transport: transport}).Do(q)
	if err != nil {
		return 0, false, Sanitize(err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		return resp.ContentLength, true, nil
	case http.StatusNotFound:
		return 0, false, nil
	}
	return 0, false, Sanitize(registrytransport.CheckError(resp, http.StatusOK))
}

// streamLayer is a blob whose bytes come once from body. Its digest and size
// are declared; the registry verifies them when it commits the upload.
type streamLayer struct {
	hash v1.Hash
	size int64
	body io.Reader
}

func (l *streamLayer) Digest() (v1.Hash, error) { return l.hash, nil }
func (l *streamLayer) DiffID() (v1.Hash, error) {
	return v1.Hash{}, fmt.Errorf("no diff id for a streamed blob")
}
func (l *streamLayer) Size() (int64, error)                { return l.size, nil }
func (l *streamLayer) MediaType() (types.MediaType, error) { return types.OCILayer, nil }
func (l *streamLayer) Compressed() (io.ReadCloser, error) {
	return io.NopCloser(io.LimitReader(l.body, l.size)), nil
}
func (l *streamLayer) Uncompressed() (io.ReadCloser, error) {
	return nil, fmt.Errorf("streamed blob has no uncompressed form")
}

// PutBlob uploads size bytes of body as blob digest. It reads body to the
// end even when the registry already holds the blob, and the registry
// checks the digest and size when it commits.
func (a *Access) PutBlob(ctx context.Context, repository, digest string, size int64, body io.Reader) error {
	repo, err := a.pushRepository(repository)
	h, ok := validBlobDigest(digest)
	if err != nil || !ok || size <= 0 || body == nil {
		return &Error{Code: "INVALID_IMAGE"}
	}
	layer := &streamLayer{hash: h, size: size, body: body}
	err = remote.WriteLayer(repo, layer, a.pushOptions(ctx)...)
	if _, e := io.Copy(io.Discard, io.LimitReader(body, size)); err == nil && e != nil {
		err = e
	}
	return sanitizeUpload(err)
}

type rawManifest struct {
	raw []byte
	mt  types.MediaType
}

func (m rawManifest) RawManifest() ([]byte, error)        { return m.raw, nil }
func (m rawManifest) MediaType() (types.MediaType, error) { return m.mt, nil }

// PutManifest stores raw under ref (a tag, or a sha256 digest) and returns
// the manifest's digest.
func (a *Access) PutManifest(ctx context.Context, repository, ref, mediaType string, raw []byte) (string, error) {
	repo, err := a.pushRepository(repository)
	if err != nil || len(raw) == 0 || ref == "" || mediaType == "" {
		return "", &Error{Code: "INVALID_IMAGE"}
	}
	sum := sha256.Sum256(raw)
	digest := "sha256:" + hex.EncodeToString(sum[:])
	var target name.Reference
	if strings.HasPrefix(ref, "sha256:") {
		if ref != digest {
			return "", &Error{Code: "INVALID_IMAGE"}
		}
		target, err = name.NewDigest(repo.Name()+"@"+ref, name.StrictValidation)
	} else {
		target, err = name.NewTag(repo.Name()+":"+ref, name.StrictValidation)
	}
	if err != nil {
		return "", &Error{Code: "INVALID_IMAGE"}
	}
	if err = remote.Put(target, rawManifest{raw: raw, mt: types.MediaType(mediaType)}, a.pushOptions(ctx)...); err != nil {
		return "", sanitizeUpload(err)
	}
	return digest, nil
}
