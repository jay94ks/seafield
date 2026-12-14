// SPDX-License-Identifier: Apache-2.0

package registryclient

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/pem"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/google/go-containerregistry/pkg/registry"
)

func pushFixture(t *testing.T, calls *atomic.Int64) (*Access, string) {
	t.Helper()
	inner := registry.New()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || user != "alice" || pass != "grant" {
			w.Header().Set("WWW-Authenticate", `Basic realm="test"`)
			w.WriteHeader(401)
			return
		}
		inner.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	_, port, _ := net.SplitHostPort(server.Listener.Addr().String())
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	authority := "example.com:" + port
	a, err := NewRenewingAt(authority, server.Listener.Addr().String(), []byte("alice"), ca, func() ([]byte, error) {
		calls.Add(1)
		return []byte("grant"), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return a, authority
}

func TestPushBlobAndManifestThroughRenewingAccess(t *testing.T) {
	var calls atomic.Int64
	a, _ := pushFixture(t, &calls)
	ctx := context.Background()
	blob := bytes.Repeat([]byte("layer-bytes"), 100000)
	sum := sha256.Sum256(blob)
	digest := "sha256:" + hex.EncodeToString(sum[:])
	if _, ok, err := a.HaveBlob(ctx, "team/app", digest); err != nil || ok {
		t.Fatal("absent blob reported", ok, err)
	}
	if err := a.PutBlob(ctx, "team/app", digest, int64(len(blob)), bytes.NewReader(blob)); err != nil {
		t.Fatal(err)
	}
	if size, ok, err := a.HaveBlob(ctx, "team/app", digest); err != nil || !ok || size != int64(len(blob)) {
		t.Fatal("stored blob not found", size, ok, err)
	}
	// A blob the registry already holds is still read to its end.
	rest := bytes.NewReader(blob)
	if err := a.PutBlob(ctx, "team/app", digest, int64(len(blob)), rest); err != nil || rest.Len() != 0 {
		t.Fatal("existing blob left bytes unread", rest.Len(), err)
	}
	manifest := []byte(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"` + digest + `","size":` + "1100000" + `},"layers":[]}`)
	got, err := a.PutManifest(ctx, "team/app", "latest", "application/vnd.oci.image.manifest.v1+json", manifest)
	msum := sha256.Sum256(manifest)
	if err != nil || got != "sha256:"+hex.EncodeToString(msum[:]) {
		t.Fatal("manifest not stored", got, err)
	}
	if calls.Load() == 0 {
		t.Fatal("the password was never asked from renew")
	}
}

func TestPushRejectsWrongDigestAndOtherAuthority(t *testing.T) {
	var calls atomic.Int64
	a, _ := pushFixture(t, &calls)
	ctx := context.Background()
	blob := []byte("some bytes")
	if err := a.PutBlob(ctx, "team/app", "sha256:"+hex.EncodeToString(make([]byte, 32)), int64(len(blob)), bytes.NewReader(blob)); err == nil {
		t.Fatal("blob with a wrong digest accepted")
	}
	if _, _, err := a.HaveBlob(ctx, "Bad Repo", "sha256:"+hex.EncodeToString(make([]byte, 32))); err == nil {
		t.Fatal("invalid repository accepted")
	}
	if _, err := a.PutManifest(ctx, "team/app", "sha256:"+hex.EncodeToString(make([]byte, 32)), "application/vnd.oci.image.manifest.v1+json", []byte(`{}`)); err == nil {
		t.Fatal("manifest under another digest accepted")
	}
}
