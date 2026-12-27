// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/sfcp"
)

type fakePusher struct {
	mu        sync.Mutex
	blobs     map[string][]byte
	manifests map[string][]byte
	discard   bool
	failBlob  bool
	failHave  bool
	blobCalls int
	uploads   map[string][]byte
}

func (f *fakePusher) Have(_ context.Context, digest string) (int64, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failHave {
		return 0, false, errors.New("registry refused the login")
	}
	b, ok := f.blobs[digest]
	return int64(len(b)), ok, nil
}

func (f *fakePusher) PutBlob(_ context.Context, digest string, size int64, body io.Reader) error {
	f.mu.Lock()
	f.blobCalls++
	f.mu.Unlock()
	h := sha256.New()
	var keep bytes.Buffer
	var w io.Writer = h
	if !f.discard {
		w = io.MultiWriter(h, &keep)
	}
	if f.failBlob {
		return errors.New("registry refused the blob")
	}
	n, err := io.Copy(w, body)
	if err != nil || n != size || fmt.Sprintf("sha256:%x", h.Sum(nil)) != digest {
		return errors.New("blob digest mismatch")
	}
	if !f.discard {
		f.mu.Lock()
		f.blobs[digest] = keep.Bytes()
		f.mu.Unlock()
	}
	return nil
}

func (f *fakePusher) PutManifest(_ context.Context, ref, _ string, body []byte) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.manifests[ref] = bytes.Clone(body)
	return fmt.Sprintf("sha256:%x", sha256.Sum256(body)), nil
}

func (f *fakePusher) OpenUpload(_ context.Context, id string, _ int64) (string, int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if id == "" {
		id = fmt.Sprintf("%032x", len(f.uploads)+1)
	}
	if f.uploads == nil {
		f.uploads = map[string][]byte{}
	}
	f.uploads[id] = f.uploads[id]
	return id, int64(len(f.uploads[id])), nil
}

func (f *fakePusher) FinishUpload(ctx context.Context, id, digest string, offset, size int64, body io.Reader) error {
	rest, err := io.ReadAll(body)
	if err != nil {
		return err
	}
	f.mu.Lock()
	all := append(bytes.Clone(f.uploads[id][:offset]), rest...)
	f.mu.Unlock()
	return f.PutBlob(ctx, digest, size, bytes.NewReader(all))
}

func (f *fakePusher) Close() error { return nil }

// pushFixture serves the production step loop and chunk reader over a real
// Unix socket, with a fake registry behind it. Begin authorization against
// the cluster view is covered by registryCredential's own tests.
func pushFixture(t *testing.T, pusher RegistryPusher) (*RegistryPushClient, chan error) {
	t.Helper()
	return pushFixtureOn(t, pusher, false)
}

// pushFixtureOn is pushFixture over UDP when quic, as sfcli reaches a server:
// a stream that is reset there loses what is not yet delivered.
func pushFixtureOn(t *testing.T, pusher RegistryPusher, quic bool) (*RegistryPushClient, chan error) {
	t.Helper()
	_, c, session, node := journalFixture(t)
	root, err := os.MkdirTemp("", "sfc-registry-push-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	peer := c.Peers[0]
	peer.Endpoint = "unix://" + filepath.Join(root, "api.sock")
	lookup := func(key sfcp.Identity) (sfcp.Peer, bool) {
		if key == sfcp.Identity(c.Self.Public) {
			return sfcp.Peer{ID: "user", Policy: sfcp.Policy{Key: key, UserAuth: true}}, true
		}
		return peer, key == peer.Key
	}
	server, err := sfcp.NewTransport(node, c.Cluster, lookup)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { server.Close() })
	mesh, err := sfcp.NewTransport(c.Self, c.Cluster, lookup)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { mesh.Close() })
	c.Mesh = mesh
	service := Service{Mesh: server, Self: node, Policy: control.Policy{Cluster: c.Cluster}}
	finished := make(chan error, 2)
	if err = server.OnManagement(sfcp.RegistryPush, func(ctx context.Context, conn *sfcp.Session, stream sfcp.Stream, frame sfcp.Frame) error {
		result := func() error {
			header := sha256.Sum256(frame.Fields[0].Value)
			envelope, err := schema.Decode[Envelope](frame.Fields[0].Value)
			if err != nil {
				return err
			}
			q, err := schema.Decode[RegistryPushBegin](envelope.Body)
			if err != nil || !q.valid(time.Now().Unix()) || q.Registry != "images" || q.Repository != "team/app" {
				return sfcp.ErrFrame
			}
			if _, err = service.binding(conn, frame.Kind, envelope); err != nil {
				return err
			}
			if _, old := pusher.(oldNode); old && q.Resume {
				// A node from before resumable blobs cannot decode the field.
				return registryPushReply(stream, frame.Request, header, RegistryPushReply{Code: "denied"})
			}
			if err = registryPushReply(stream, frame.Request, header, RegistryPushReply{Code: "ready", Resume: q.Resume}); err != nil {
				return err
			}
			return service.registryPushSteps(ctx, conn, stream, frame.Request, header, q.Resume, RegistryPushTarget{Registry: q.Registry, Repository: q.Repository}, pusher)
		}()
		finished <- result
		return result
	}); err != nil {
		t.Fatal(err)
	}
	if quic {
		if err = server.Listen("127.0.0.1:0"); err != nil {
			t.Fatal(err)
		}
		peer.Endpoint = server.Addr().String()
	} else if err = server.ListenUnix(filepath.Join(root, "api.sock")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	p, err := c.OpenRegistryPush(ctx, peer, session, RegistryPushTarget{Tenant: "tenant", Registry: "images", Repository: "team/app"})
	if err != nil {
		t.Fatal(err)
	}
	return p, finished
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	rand.New(rand.NewSource(7)).Read(b)
	return b
}

func TestRegistryPushActualWireBlobManifestAndDone(t *testing.T) {
	f := &fakePusher{blobs: map[string][]byte{}, manifests: map[string][]byte{}}
	p, finished := pushFixture(t, f)
	blob := randomBytes(3<<20 + 123)
	digest := fmt.Sprintf("sha256:%x", sha256.Sum256(blob))
	if ok, err := p.Have(digest); err != nil || ok {
		t.Fatal("unknown blob reported present", ok, err)
	}
	if err := p.PutBlob(digest, int64(len(blob)), bytes.NewReader(blob)); err != nil {
		t.Fatal(err)
	}
	if ok, err := p.Have(digest); err != nil || !ok {
		t.Fatal("stored blob not reported", ok, err)
	}
	manifest := []byte(`{"schemaVersion":2}`)
	got, err := p.PutManifest("latest", "application/vnd.oci.image.manifest.v1+json", manifest)
	if err != nil || got != fmt.Sprintf("sha256:%x", sha256.Sum256(manifest)) {
		t.Fatal("manifest digest", got, err)
	}
	if err = p.Close(); err != nil {
		t.Fatal(err)
	}
	if err = <-finished; err != nil {
		t.Fatal("server loop failed", err)
	}
	if !bytes.Equal(f.blobs[digest], blob) || !bytes.Equal(f.manifests["latest"], manifest) {
		t.Fatal("bytes lost")
	}
}

func TestRegistryPushBlobFailureEndsTheStreamWithAnAnswer(t *testing.T) {
	f := &fakePusher{blobs: map[string][]byte{}, manifests: map[string][]byte{}, failBlob: true}
	p, _ := pushFixture(t, f)
	blob := randomBytes(1 << 20)
	err := p.PutBlob(fmt.Sprintf("sha256:%x", sha256.Sum256(blob)), int64(len(blob)), bytes.NewReader(blob))
	var e *Error
	if !errors.As(err, &e) || e.Code != "failed" {
		t.Fatal("registry failure not reported as failed", err)
	}
	if _, err = p.Have(fmt.Sprintf("sha256:%x", sha256.Sum256(blob))); err == nil {
		t.Fatal("stream kept going after a failed blob")
	}
}

func TestRegistryPushWrongDigestIsRefusedByTheRegistrySide(t *testing.T) {
	f := &fakePusher{blobs: map[string][]byte{}, manifests: map[string][]byte{}}
	p, _ := pushFixture(t, f)
	blob := randomBytes(100000)
	err := p.PutBlob("sha256:"+fmt.Sprintf("%064x", 1), int64(len(blob)), bytes.NewReader(blob))
	var e *Error
	if !errors.As(err, &e) || e.Code != "failed" {
		t.Fatal("wrong digest accepted", err)
	}
}

func TestRegistryPushShortBodyIsRefusedBeforeSending(t *testing.T) {
	f := &fakePusher{blobs: map[string][]byte{}, manifests: map[string][]byte{}}
	p, _ := pushFixture(t, f)
	blob := randomBytes(50000)
	if err := p.PutBlob(fmt.Sprintf("sha256:%x", sha256.Sum256(blob)), int64(len(blob))+10, bytes.NewReader(blob)); err == nil {
		t.Fatal("short body accepted")
	}
}

func TestRegistryPushStepRules(t *testing.T) {
	d := "sha256:" + fmt.Sprintf("%064x", 3)
	for _, tc := range []struct {
		s  RegistryPushStep
		ok bool
	}{
		{RegistryPushStep{Schema: 1, Op: "have", Digest: d}, true},
		{RegistryPushStep{Schema: 1, Op: "have"}, false},
		{RegistryPushStep{Schema: 1, Op: "blob", Digest: d, Size: 1}, true},
		{RegistryPushStep{Schema: 1, Op: "blob", Digest: d}, false},
		{RegistryPushStep{Schema: 1, Op: "blob", Digest: d, Size: 11 << 30}, false},
		{RegistryPushStep{Schema: 1, Op: "manifest", Ref: "latest", MediaType: "x", Size: 10}, true},
		{RegistryPushStep{Schema: 1, Op: "manifest", Ref: "latest", MediaType: "x", Size: registryPushManifestMax + 1}, false},
		{RegistryPushStep{Schema: 1, Op: "manifest", Digest: d, Ref: "latest", MediaType: "x", Size: 10}, false},
		{RegistryPushStep{Schema: 1, Op: "done"}, true},
		{RegistryPushStep{Schema: 1, Op: "done", Size: 1}, false},
		{RegistryPushStep{Schema: 1, Op: "other"}, false},
		{RegistryPushStep{Schema: 2, Op: "done"}, false},
	} {
		if tc.s.valid() != tc.ok {
			t.Fatal("step rule", tc.s, tc.ok)
		}
	}
}

// A 100 MB layer streams through with only chunk-sized buffers held: the
// heap must not grow with the layer.
func TestRegistryPushLargeLayerKeepsHeapFlatAndReportsThroughput(t *testing.T) {
	if testing.Short() {
		t.Skip("streams 100 MB")
	}
	f := &fakePusher{blobs: map[string][]byte{}, manifests: map[string][]byte{}, discard: true}
	p, _ := pushFixture(t, f)
	const size = 100 << 20
	chunk := randomBytes(1 << 20)
	h := sha256.New()
	for i := 0; i < size/len(chunk); i++ {
		h.Write(chunk)
	}
	digest := fmt.Sprintf("sha256:%x", h.Sum(nil))
	var before runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	var peak uint64
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		var m runtime.MemStats
		for {
			select {
			case <-stop:
				return
			case <-time.After(20 * time.Millisecond):
				runtime.ReadMemStats(&m)
				peak = max(peak, m.HeapAlloc)
			}
		}
	}()
	reader := &repeatReader{chunk: chunk, left: size}
	start := time.Now()
	if err := p.PutBlob(digest, size, reader); err != nil {
		t.Fatal(err)
	}
	elapsed := time.Since(start)
	close(stop)
	<-done
	t.Logf("100 MB over a Unix socket: %.1f MB/s", float64(size)/(1<<20)/elapsed.Seconds())
	if grew := int64(peak) - int64(before.HeapAlloc); grew > 32<<20 {
		t.Fatalf("heap grew %d MiB while a 100 MB layer streamed", grew>>20)
	}
}

type repeatReader struct {
	chunk []byte
	left  int
	pos   int
}

func (r *repeatReader) Read(p []byte) (int, error) {
	if r.left == 0 {
		return 0, io.EOF
	}
	n := copy(p, r.chunk[r.pos:])
	n = min(n, r.left)
	r.pos = (r.pos + n) % len(r.chunk)
	r.left -= n
	return n, nil
}

// oldNode marks the fixture as a node that does not know resumable blobs.
type oldNode struct{ *fakePusher }

func TestRegistryPushResumesAndFallsBack(t *testing.T) {
	f := &fakePusher{blobs: map[string][]byte{}, manifests: map[string][]byte{}}
	blob := bytes.Repeat([]byte("resumed layer "), 40000)
	digest := fmt.Sprintf("sha256:%x", sha256.Sum256(blob))
	size := int64(len(blob))
	p, _ := pushFixture(t, f)
	if !p.Resumable() {
		t.Fatal("not resumable")
	}
	id, offset, err := p.OpenUpload(digest, size, "")
	if err != nil || offset != 0 {
		t.Fatal(offset, err)
	}
	f.mu.Lock()
	f.uploads[id] = bytes.Clone(blob[:1000])
	f.mu.Unlock()
	again, offset, err := p.OpenUpload(digest, size, id)
	if err != nil || again != id || offset != 1000 {
		t.Fatal(again, offset, err)
	}
	if err = p.FinishUpload(id, digest, offset, size, bytes.NewReader(blob[offset:])); err != nil {
		t.Fatal(err)
	}
	// Everything already there: no bytes left to send.
	f.mu.Lock()
	f.uploads[id] = bytes.Clone(blob)
	f.mu.Unlock()
	if err = p.FinishUpload(id, digest, size, size, bytes.NewReader(nil)); err != nil {
		t.Fatal(err)
	}
	if err = p.Close(); err != nil {
		t.Fatal(err)
	}

	old := oldNode{&fakePusher{blobs: map[string][]byte{}, manifests: map[string][]byte{}}}
	q, _ := pushFixture(t, old)
	if q.Resumable() {
		t.Fatal("an old node was taken to resume")
	}
	if err = q.PutBlob(digest, size, bytes.NewReader(blob)); err != nil {
		t.Fatal(err)
	}
}

// The reason of a failed step reaches the client over QUIC: the node ends the
// stream after its answer instead of resetting it.
func TestRegistryPushFailureAnswerSurvivesTheStreamEnd(t *testing.T) {
	for range 20 {
		f := &fakePusher{blobs: map[string][]byte{}, manifests: map[string][]byte{}, failHave: true}
		p, _ := pushFixtureOn(t, f, true)
		_, err := p.Have(fmt.Sprintf("sha256:%x", sha256.Sum256(nil)))
		var e *Error
		if !errors.As(err, &e) || e.Code != "failed" {
			t.Fatal("the failure was not answered", err)
		}
	}
}
