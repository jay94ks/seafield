// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"crypto/sha256"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"syscall"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/registryclient"
)

// clientPusher is the production RegistryPusher shape over a real
// registryclient, for the throughput check (internal/app has the same glue).
type clientPusher struct {
	a    *registryclient.Access
	repo string
}

func (p *clientPusher) Have(ctx context.Context, d string) (int64, bool, error) {
	return p.a.HaveBlob(ctx, p.repo, d)
}
func (p *clientPusher) PutBlob(ctx context.Context, d string, n int64, b io.Reader) error {
	return p.a.PutBlob(ctx, p.repo, d, n, b)
}
func (p *clientPusher) PutManifest(ctx context.Context, ref, mt string, raw []byte) (string, error) {
	return p.a.PutManifest(ctx, p.repo, ref, mt, raw)
}
func (p *clientPusher) Close() error { p.a.Close(); return nil }

// discardRegistry speaks just enough of the distribution upload protocol to
// take a blob and throw it away: the measurement is the push path, not a
// registry's storage.
func discardRegistry(t *testing.T) (*registryclient.Access, string) {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/v2/", func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v2/":
			w.WriteHeader(200)
		case r.Method == http.MethodHead:
			w.WriteHeader(404)
		case r.Method == http.MethodPost:
			w.Header().Set("Location", r.URL.Path+"upload-1")
			w.WriteHeader(202)
		case r.Method == http.MethodPatch:
			_, _ = io.Copy(io.Discard, r.Body)
			w.Header().Set("Location", r.URL.Path)
			w.WriteHeader(202)
		case r.Method == http.MethodPut:
			_, _ = io.Copy(io.Discard, r.Body)
			w.WriteHeader(201)
		default:
			w.WriteHeader(404)
		}
	})
	server := httptest.NewTLSServer(mux)
	t.Cleanup(server.Close)
	_, port, _ := net.SplitHostPort(server.Listener.Addr().String())
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	authority := "example.com:" + port
	a, err := registryclient.NewRenewingAt(authority, server.Listener.Addr().String(), []byte("alice"), ca, func() ([]byte, error) { return []byte("grant"), nil })
	if err != nil {
		t.Fatal(err)
	}
	return a, authority
}

func cpuTime() time.Duration {
	var u syscall.Rusage
	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &u)
	return time.Duration(u.Utime.Nano() + u.Stime.Nano())
}

// 200 MB through the user stream, the node's chunk reader and a registry
// client's HTTPS upload, with no disk: the number to compare with the
// registry's own limits.
func TestRegistryPushThroughputToARegistryClient(t *testing.T) {
	if testing.Short() {
		t.Skip("streams 200 MB")
	}
	a, _ := discardRegistry(t)
	p, _ := pushFixture(t, &clientPusher{a: a, repo: "team/app"})
	const size = 200 << 20
	chunk := randomBytes(1 << 20)
	h := sha256.New()
	for i := 0; i < size/len(chunk); i++ {
		h.Write(chunk)
	}
	digest := fmt.Sprintf("sha256:%x", h.Sum(nil))
	cpu := cpuTime()
	start := time.Now()
	if err := p.PutBlob(digest, size, &repeatReader{chunk: chunk, left: size}); err != nil {
		t.Fatal(err)
	}
	elapsed := time.Since(start)
	t.Logf("200 MB user stream -> chunk reader -> registry HTTPS upload: %.1f MB/s, %.2f CPU-seconds in all (client, node side and fake registry in one process)", float64(size)/(1<<20)/elapsed.Seconds(), (cpuTime() - cpu).Seconds())
}

func (p *clientPusher) OpenUpload(ctx context.Context, id string, size int64) (string, int64, error) {
	return p.a.OpenUpload(ctx, p.repo, id, size)
}

func (p *clientPusher) FinishUpload(ctx context.Context, id, digest string, offset, size int64, body io.Reader) error {
	return p.a.FinishUpload(ctx, p.repo, id, digest, offset, size, body)
}
