// SPDX-License-Identifier: Apache-2.0

package registry

import (
	"bytes"
	"context"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/v1/types"

	v1 "github.com/google/go-containerregistry/pkg/v1"
)

type sharedImage struct {
	s     *Store
	path  string
	scope Scope
	image v1.Manifest
	ref   string
}

func sharedFixture(t *testing.T) (*SharedBlobs, string) {
	t.Helper()
	path := privateRegistryRoot(t)
	scope := metadataScope("x")
	shared, err := OpenShared(context.Background(), path, SharedScope{Schema: 1, Cluster: scope.Cluster, Node: scope.Node}, SharedLimits{Records: 64, Refs: 8})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = shared.Close() })
	return shared, path
}

func openSharedImageStore(t *testing.T, path string, scope Scope, shared *SharedBlobs) *Store {
	t.Helper()
	s, err := OpenStoreShared(context.Background(), path, scope, MetadataLimits{ManifestBytes: 4096, Records: 128, TotalBytes: 1 << 20}, smallBlobLimits(), shared)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// sharedImageFixture is one workspace registry on the shared store's server
// with the same small image pushed.
func sharedImageFixture(t *testing.T, tenant string, shared *SharedBlobs) *sharedImage {
	t.Helper()
	path := privateRegistryRoot(t)
	scope := metadataScope(tenant)
	s := openSharedImageStore(t, path, scope, shared)
	h, err := s.Handler(context.Background(), log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	config := storeBlob(t, s, "team/app", []byte(`{"architecture":"amd64","os":"linux"}`))
	layer := storeBlob(t, s, "team/app", []byte("shared layer"))
	layer.MediaType = types.OCILayer
	image := v1.Manifest{SchemaVersion: 2, MediaType: types.OCIManifestSchema1, Config: config, Layers: []v1.Descriptor{layer}}
	raw := putHandlerManifest(t, h, "team/app", "stable", image, types.OCIManifestSchema1, 201)
	f := &sharedImage{s: s, path: path, scope: scope, image: image, ref: blobDigest(raw)}
	t.Cleanup(func() { _ = f.s.Close() })
	return f
}

func (f *sharedImage) reopen(t *testing.T, shared *SharedBlobs) {
	t.Helper()
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	f.s = openSharedImageStore(t, f.path, f.scope, shared)
}

func (f *sharedImage) layerFile() string {
	return filepath.Join(f.path, "objects", "blobs", f.image.Layers[0].Digest.Hex)
}

func readLayer(t *testing.T, f *sharedImage) []byte {
	t.Helper()
	return readFixtureBlob(t, f.s.Blobs, "team/app", f.image.Layers[0].Digest.String())
}

func refsOf(shared *SharedBlobs, digest string) ([]string, uint64, bool) {
	for _, v := range shared.List() {
		if v.Digest == digest {
			return v.Refs, v.Unreferenced, true
		}
	}
	return nil, 0, false
}

func TestSharedStoreKeepsOneCopyAndRegistriesKeepServing(t *testing.T) {
	ctx := context.Background()
	shared, sharedPath := sharedFixture(t)
	a, b := sharedImageFixture(t, "alpha", shared), sharedImageFixture(t, "beta", shared)
	layer := a.image.Layers[0].Digest.String()
	for _, f := range []*sharedImage{a, b} {
		candidates, err := f.s.Blobs.MergeCandidates(ctx)
		if err != nil || candidates[layer] != a.image.Layers[0].Size {
			t.Fatal("layer is not a merge candidate", candidates, err)
		}
		used := f.s.Blobs.used
		if err = f.s.Blobs.Share(ctx, layer); err != nil {
			t.Fatal(err)
		}
		if _, err = os.Lstat(f.layerFile()); !os.IsNotExist(err) {
			t.Fatal("registry kept its own copy", err)
		}
		if f.s.Blobs.used != used {
			t.Fatal("usage is not logical", used, f.s.Blobs.used)
		}
		if !bytes.Equal(readLayer(t, f), []byte("shared layer")) {
			t.Fatal("merged layer unreadable")
		}
	}
	if refs, _, ok := refsOf(shared, layer); !ok || !slices.Equal(refs, []string{"alpha/private", "beta/private"}) {
		t.Fatal("shared refs", refs)
	}
	if _, err := os.Lstat(filepath.Join(sharedPath, "blobs", a.image.Layers[0].Digest.Hex)); err != nil {
		t.Fatal("shared file", err)
	}
	if candidates, _ := a.s.Blobs.MergeCandidates(ctx); candidates[layer] != 0 {
		t.Fatal("merged layer offered again")
	}

	// The same bytes pushed again keep no second copy.
	storeBlob(t, a.s, "other/app", []byte("shared layer"))
	if _, err := os.Lstat(a.layerFile()); !os.IsNotExist(err) {
		t.Fatal("re-push wrote a local copy", err)
	}

	// Reopening keeps serving; without the shared store the bytes are gone,
	// not silently empty.
	a.reopen(t, shared)
	if !bytes.Equal(readLayer(t, a), []byte("shared layer")) {
		t.Fatal("reopened registry lost the merged layer")
	}
	a.reopen(t, nil)
	if _, err := a.s.Blobs.Stat(ctx, "team/app", a.image.Layers[0].Digest); err == nil {
		t.Fatal("served a merged layer without its shared store")
	}
	a.reopen(t, shared)

	// Collection releases this registry's reference only.
	if _, err := a.s.DeleteImage(ctx, deleteRequest("delete", a.ref, a.ref), allowNativeImage); err != nil {
		t.Fatal(err)
	}
	if err := a.s.RegisterPushLease(ctx, "other/app", 100, 200, 100, true); err != nil {
		t.Fatal(err)
	}
	if done, err := a.s.GarbageCollect(ctx, GCRequest{Operation: "collect", Authority: "registry.example"}, allowNativeImage); err != nil || done.State != "done" {
		t.Fatal(done, err)
	}
	if refs, _, _ := refsOf(shared, layer); !slices.Equal(refs, []string{"beta/private"}) {
		t.Fatal("collection did not release only its reference", refs)
	}
	if digests, _ := a.s.Blobs.SharedDigests(ctx); len(digests) != 0 {
		t.Fatal("marker survived collection", digests)
	}
	if !bytes.Equal(readLayer(t, b), []byte("shared layer")) {
		t.Fatal("other registry lost the layer")
	}

	// Unshare copies it back; the blob then waits unreferenced.
	if err := b.s.Blobs.Unshare(ctx, layer); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Lstat(b.layerFile()); err != nil || st.Size() != b.image.Layers[0].Size {
		t.Fatal("unshare did not restore the copy", err)
	}
	if refs, since, ok := refsOf(shared, layer); !ok || len(refs) != 0 || since == 0 {
		t.Fatal("unreferenced blob", refs, since, ok)
	}
	b.reopen(t, nil)
	if !bytes.Equal(readLayer(t, b), []byte("shared layer")) {
		t.Fatal("restored layer unreadable")
	}
}

func TestSharedStoreRecoversInterruptedMerges(t *testing.T) {
	ctx := context.Background()
	shared, sharedPath := sharedFixture(t)
	a := sharedImageFixture(t, "alpha", shared)
	layer := a.image.Layers[0].Digest.String()
	config := a.image.Config.Digest.String()
	if err := a.s.Blobs.Share(ctx, layer); err != nil {
		t.Fatal(err)
	}
	// A crash after the marker but before the local copy went.
	raw, err := os.ReadFile(filepath.Join(sharedPath, "blobs", a.image.Layers[0].Digest.Hex))
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(a.layerFile(), raw, 0600); err != nil {
		t.Fatal(err)
	}
	a.reopen(t, shared)
	if _, err = os.Lstat(a.layerFile()); !os.IsNotExist(err) {
		t.Fatal("recovery kept the extra copy", err)
	}
	// A crash after the shared reference but before the marker.
	if err = shared.adopt(ctx, a.scope, config, a.image.Config.Size, filepath.Join(a.path, "objects", "blobs", a.image.Config.Digest.Hex)); err != nil {
		t.Fatal(err)
	}
	if err = a.s.Blobs.ReconcileShared(ctx); err != nil {
		t.Fatal(err)
	}
	if refs, _, _ := refsOf(shared, config); len(refs) != 0 {
		t.Fatal("reconcile kept an unmarked reference", refs)
	}
	if refs, _, _ := refsOf(shared, layer); !slices.Equal(refs, []string{"alpha/private"}) {
		t.Fatal("reconcile dropped a marked reference", refs)
	}
	// An unfinished shared copy is dropped; a stray file refuses the store.
	if err = shared.Close(); err != nil {
		t.Fatal(err)
	}
	if err = a.s.Close(); err != nil {
		t.Fatal(err)
	}
	part := filepath.Join(sharedPath, "blobs", strings.Repeat("a", 64)+".part")
	if err = os.WriteFile(part, []byte("partial"), 0600); err != nil {
		t.Fatal(err)
	}
	owner := SharedScope{Schema: 1, Cluster: a.scope.Cluster, Node: a.scope.Node}
	reopened, err := OpenShared(ctx, sharedPath, owner, SharedLimits{Records: 64, Refs: 8})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = os.Lstat(part); !os.IsNotExist(err) {
		t.Fatal("partial copy kept", err)
	}
	_ = reopened.Close()
	if err = os.WriteFile(filepath.Join(sharedPath, "blobs", strings.Repeat("b", 64)), []byte("stray"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = OpenShared(ctx, sharedPath, owner, SharedLimits{Records: 64, Refs: 8}); err == nil {
		t.Fatal("stray shared file accepted")
	}
	other := owner
	other.Node[0] ^= 1
	if _, err = OpenShared(ctx, sharedPath, other, SharedLimits{Records: 64, Refs: 8}); err == nil {
		t.Fatal("another server opened the store")
	}
}

func TestSharedStoreRefusesUnpublishedAndForeignRegistries(t *testing.T) {
	ctx := context.Background()
	shared, _ := sharedFixture(t)
	a := sharedImageFixture(t, "alpha", shared)
	pending := storeBlob(t, a.s, "pending/app", []byte("pending bytes"))
	if candidates, _ := a.s.Blobs.MergeCandidates(ctx); candidates[pending.Digest.String()] != 0 {
		t.Fatal("unpublished upload offered for merging")
	}
	if err := a.s.Blobs.Share(ctx, pending.Digest.String()); err == nil {
		t.Fatal("unpublished upload merged")
	}
	foreign := metadataScope("alpha")
	foreign.Node[0] ^= 1
	if err := shared.adopt(ctx, foreign, a.image.Layers[0].Digest.String(), a.image.Layers[0].Size, a.layerFile()); err == nil {
		t.Fatal("another server's registry referred to the store")
	}
}
