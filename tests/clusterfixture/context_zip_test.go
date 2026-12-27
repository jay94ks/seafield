// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/app"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/imagebuild"
	"github.com/jay94ks/seafield/internal/nodestorage"
	"github.com/jay94ks/seafield/internal/registry"
	"github.com/jay94ks/seafield/internal/userauth"
	"github.com/jay94ks/seafield/internal/workload"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

// stoppingReader fails after left bytes, as a sender cut off mid range does.
type stoppingReader struct {
	r    io.Reader
	left int
}

func (s *stoppingReader) Read(p []byte) (int, error) {
	if s.left <= 0 {
		return 0, errors.New("cut off")
	}
	n, err := s.r.Read(p[:min(len(p), s.left)])
	s.left -= n
	return n, err
}

func contextZIPFile(t *testing.T) []byte {
	t.Helper()
	blob := make([]byte, 20<<20)
	_, _ = rand.Read(blob)
	var out bytes.Buffer
	w := zip.NewWriter(&out)
	for name, data := range map[string][]byte{"Dockerfile": []byte("FROM scratch\nCOPY blob /blob\n"), "blob": blob} {
		f, err := w.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// A context ZIP sent in ranges survives a cut range and a restart of the
// builder node, and becomes exactly one version.
func TestContextZIPResumesAcrossRestartAndPublishesOnce(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a real sfcd node")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	c := New(t, ctx, 1)
	node := c.Nodes[0]
	disk := t.TempDir()
	if err := os.Chmod(disk, 0o755); err != nil {
		t.Fatal(err)
	}

	c.Change(0, "tenant", "create-tenant", 0, control.TenantID{ID: "shop"})
	revision := func() uint64 {
		catalog, err := c.Policy.Catalog(c.State())
		if err != nil {
			t.Fatal(err)
		}
		tenant, _ := catalog.Tenant("shop")
		return tenant.Revision
	}
	c.Change(0, "nodes", "set-nodes", revision(), control.NodeChange{Tenant: "shop", Add: []string{node.ID}})
	c.Change(0, "trust", "set-trust", revision(), control.TrustChange{Tenant: "shop", Add: []access.TrustRule{{Registry: "registry.example", Repository: "**"}}})
	c.Change(0, "storage", "add-node-storage", 0, nodestorage.Definition{Node: node.ID, ID: "data", Path: disk, Tenants: []string{"shop"}})
	var root nodestorage.Root
	c.Wait("storage root", func() bool {
		roots, err := c.Policy.NodeStorage(c.State())
		if err != nil {
			return false
		}
		var ok bool
		root, ok = roots.Root(node.ID, "data")
		return ok
	})
	ref := root.Reference(c.ID)
	scope := volumes.Scope{Cluster: c.ID, Tenant: "shop", ID: "reg", Generation: 1}
	// The node accepts a volume once it has attested the storage root.
	applies := func(label, action string, payload any) {
		c.Wait(label, func() bool {
			code, err := c.Try(0, label+time.Now().Format("150405.000000"), action, 0, payload)
			if err != nil || code != state.Applied {
				time.Sleep(200 * time.Millisecond)
			}
			return err == nil && code == state.Applied
		})
	}
	applies("volume", "register-fixed-volume", control.VolumeFixedRegister{Scope: scope, Node: node.ID, Storage: "data", Path: "reg", RootGeneration: ref.Generation, QuotaMode: "observe"})
	spec := registry.Specification{Schema: 1, Tenant: "shop", ID: "r1", Node: node.ID, Volume: scope, Address: "127.0.0.1:5443", Authority: "reg.example.test:5443",
		Metadata: registry.MetadataLimits{ManifestBytes: 4 << 20, Records: 4096, TotalBytes: 64 << 20}, Blobs: registry.BlobLimits{BlobBytes: 1 << 30, TotalBytes: 1 << 30, Records: 16384},
		Budget: workload.Resources{CPU: 1000, Memory: 256 << 20}, MaxRequests: 64, MaxHeaderBytes: 16 << 10, RequestTimeoutMS: 60000, TokenSeconds: 300}
	applies("registry", "put-registry", control.RegistryPut{Spec: spec})
	c.Change(0, "policy", "set-image-build-policy", 0, control.ImageBuildPolicyPut{Spec: imagebuild.Policy{Schema: 1, Tenant: "shop", Nodes: []imagebuild.NodeRoot{{Node: node.ID, Root: ref}}, Concurrency: 1, Seconds: 600, CPUMillis: 1000, MemoryBytes: 1 << 30, WorkspaceBytes: 1 << 30, CacheBytes: 2 << 30, Registry: "r1", Platforms: []string{"linux/amd64"}, BuilderImage: "registry.example/moby/buildkit:v0.35", Cleanup: imagebuild.CleanupPolicy{HighWaterPercent: 80, UnusedDays: 14}}})
	c.Change(0, "context", "put-build-context", 0, control.ImageBuildContextPut{Spec: imagebuild.ContextSpec{Tenant: "shop", ID: "web", Kind: "upload", Root: ref, Dockerfile: "Dockerfile", Repository: "shop/web", Tags: []string{"latest"}, Platforms: []string{"linux/amd64"}}})

	data := contextZIPFile(t)
	size, digest := int64(len(data)), sha256.Sum256(data)
	const chunk, cut = 8 << 20, 3<<20 + 100
	// send is one request: the range at offset, read from body.
	send := func(offset, length int64, body io.Reader, commit bool) (userauth.ZIPRangeSent, error) {
		client, session := c.AdminSession()
		q := userauth.FolderBuildBegin{Schema: 1, Tenant: "shop", ID: "web-upload", Context: "web", Node: node.ID, ExpiresAt: time.Now().Unix() + 100}
		_, _ = rand.Read(q.Nonce[:])
		return client.SendZIPRange(ctx, c.Peer(0), session, q, userauth.ZIPRange{Size: size, Digest: digest, Offset: offset, Length: length, Data: body, Commit: commit})
	}
	at := func(offset int64) (int64, io.Reader) {
		n := min(int64(chunk), size-offset)
		return n, bytes.NewReader(data[offset : offset+n])
	}
	n, body := at(0)
	sent, err := send(0, n, body, false)
	if err != nil || sent.Held != chunk {
		t.Fatal("first range", sent.Held, err)
	}
	n, body = at(chunk)
	if _, err = send(chunk, n, &stoppingReader{body, cut}, false); err == nil {
		t.Fatal("the cut range succeeded")
	}
	var held int64
	c.Wait("the node to release the cut transfer", func() bool {
		sent, err = send(0, 0, nil, false)
		held = sent.Held
		return err == nil
	})
	if held != chunk+cut/imagebuild.FolderPieceBytes*imagebuild.FolderPieceBytes {
		t.Fatal("held after the cut", held)
	}

	if err = node.Runtime.Close(); err != nil {
		t.Fatal(err)
	}
	if node.Runtime, err = app.Open(node.Config); err != nil {
		t.Fatal("reopen", err)
	}
	if _, err = node.Runtime.InstallConfiguration(ctx); err != nil {
		t.Fatal(err)
	}
	c.serve(node)
	c.Wait("the builder after its restart", func() bool {
		sent, err = send(0, 0, nil, false)
		return err == nil
	})
	if sent.Held != held {
		t.Fatal("held after the restart", sent.Held, "before", held)
	}
	for held < size {
		n, body = at(held)
		if sent, err = send(held, n, body, false); err != nil || sent.Held <= held {
			t.Fatal("range", held, sent.Held, err)
		}
		held = sent.Held
	}

	first, err := send(size, 0, nil, true)
	if err != nil || first.Saved == nil {
		t.Fatal("commit", err)
	}
	again, err := send(size, 0, nil, true)
	if err != nil || again.Saved == nil || again.Saved.Fact.ZIP != digest {
		t.Fatal("commit again", err)
	}

	client, session := c.AdminSession()
	payload, err := json.Marshal(control.ImageBuildZIPPublish{Tenant: "shop", Context: "web", Saved: *again.Saved})
	if err != nil {
		t.Fatal(err)
	}
	op, err := client.Prepare(ctx, c.Peer(0), session, "publish", control.Change{Schema: 1, Principal: session.User, Action: "publish-build-zip", Expected: again.Saved.Plan.ContextRevision, Payload: payload})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		reply, err := client.Operation(ctx, c.Peer(0), op, false)
		if err != nil || reply.Result == nil || reply.Result.Code != state.Applied {
			t.Fatal("publish", i, reply.Code, err)
		}
	}
	var refused *userauth.FolderBuildError
	if _, err = send(size, 0, nil, true); !errors.As(err, &refused) {
		t.Fatal("a published upload ID still takes a commit", err)
	}
	page, err := client.ImageBuilds(ctx, c.Peer(0), session, "shop", control.ImageBuildQuery{Part: "versions", ID: "web"}, "")
	if err != nil || len(page.Versions) != 1 {
		t.Fatal("versions", len(page.Versions), err)
	}

	// The chunked upload, as a client that does not know the folder transfer
	// sends it, still makes a version on the same cluster.
	var small bytes.Buffer
	w := zip.NewWriter(&small)
	f, err := w.Create("Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.Write([]byte("FROM scratch\n")); err != nil {
		t.Fatal(err)
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	old := small.Bytes()
	begin := control.ImageBuildUploadBegin{Tenant: "shop", Context: "web", Upload: "chunk-upload", Length: int64(len(old)), Digest: sha256.Sum256(old), ExpiresAt: uint64(time.Now().Add(time.Hour).Unix()), ChunkBytes: imagebuild.UploadPartBytes}
	c.Change(0, "chunk-begin", "begin-build-zip-upload", 0, begin)
	upload := func() control.ImageBuildUploadView {
		client, session := c.AdminSession()
		page, err := client.ImageBuilds(ctx, c.Peer(0), session, "shop", control.ImageBuildQuery{Part: "uploads", Upload: "chunk-upload"}, "")
		if err != nil || len(page.Uploads) != 1 {
			t.Fatal("uploads", len(page.Uploads), err)
		}
		return page.Uploads[0]
	}
	u := upload()
	client, session = c.AdminSession()
	part, err := client.PutBuildZIPPart(ctx, c.Peer(0), session, u.Scope, u.Revision, 0, old, true)
	if err != nil || part.Code != "OK" || !part.Recorded {
		t.Fatal("part", part.Code, err)
	}
	seal, err := client.SealBuildZIP(ctx, c.Peer(0), session, u.Scope, part.UploadRevision)
	if err != nil || seal.Code != "OK" || seal.Seal == nil {
		t.Fatal("seal", seal.Code, err)
	}
	c.Change(0, "chunk-consume", "upload-build-zip", part.UploadRevision, control.ImageBuildZIPConsume{Tenant: "shop", ID: "web", Upload: "chunk-upload", Fact: *seal.Seal})
	client, session = c.AdminSession()
	page, err = client.ImageBuilds(ctx, c.Peer(0), session, "shop", control.ImageBuildQuery{Part: "versions", ID: "web"}, "")
	if err != nil || len(page.Versions) != 2 {
		t.Fatal("versions after the chunked upload", len(page.Versions), err)
	}
}
