// SPDX-License-Identifier: Apache-2.0

package app

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/imagebuild"
	"github.com/jay94ks/seafield/internal/nodestorage"
	"github.com/jay94ks/seafield/internal/storage"
	"github.com/jay94ks/seafield/internal/userauth"
)

type zipSinkFixture struct {
	t     *testing.T
	r     *Runtime
	book  control.ImageBuildCatalog
	root  nodestorage.Root
	ref   nodestorage.Reference
	place control.FolderBuildPlace
}

// Real RootManager, native DB and storage root; the cluster catalog is fixed.
func newZIPSinkFixture(t *testing.T) *zipSinkFixture {
	t.Helper()
	ctx := context.Background()
	private := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, 32))
	public := [32]byte(private.Public().(ed25519.PublicKey))
	cluster := [32]byte{2}
	root := nodestorage.Root{Definition: nodestorage.Definition{Node: "node-a", Key: public, ID: "data", Path: t.TempDir(), Tenants: []string{"tenant-a"}}, Generation: 1, Revision: 1}
	handle, err := nodestorage.OpenDirectory(root.Definition.Path)
	if errors.Is(err, nodestorage.ErrUnsupported) {
		t.Skip("host lacks required native ext4 identity")
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := handle.Close(); err != nil {
		t.Fatal(err)
	}
	roots, err := nodestorage.OpenRoots(filepath.Join(t.TempDir(), "roots.db"), cluster, "node-a", private)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = roots.Close() })
	if err := roots.Desired(root); err != nil {
		t.Fatal(err)
	}
	if err := roots.Step(ctx, nodestorage.RootNativeKey(root.Reference(cluster))); err != nil {
		t.Fatal(err)
	}
	db, err := storage.Open(filepath.Join(t.TempDir(), "observations.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ref := root.Reference(cluster)
	node := imagebuild.NodeRoot{Node: "node-a", Root: ref}
	f := &zipSinkFixture{t: t, root: root, ref: ref, place: control.FolderBuildPlace{Root: node, Owner: public}}
	f.book = control.ImageBuildCatalog{
		Policies: []control.ImageBuildPolicyRecord{{Spec: imagebuild.Policy{Schema: 1, Tenant: "tenant-a", Nodes: []imagebuild.NodeRoot{node}, Concurrency: 1, Seconds: 600, CPUMillis: 1000, MemoryBytes: 128 << 20, WorkspaceBytes: 1 << 20, CacheBytes: 1 << 20, Registry: "private", Platforms: []string{"linux/amd64"}}, Revision: 1}},
		Contexts: []control.ImageBuildContextRecord{{Spec: imagebuild.ContextSpec{Tenant: "tenant-a", ID: "source", Kind: "upload", Root: ref, Dockerfile: "Dockerfile", Repository: "team/app", Tags: []string{"latest"}, Platforms: []string{"linux/amd64"}}, Revision: 1}},
	}
	f.r = &Runtime{ctx: ctx, reports: db, nodeRoots: roots, Identity: &identity.Identity{Public: public, Private: private}, controlPolicy: control.Policy{Cluster: cluster}}
	f.r.imageBuild.folders = imagebuild.NewFolderStores()
	f.r.imageBuild.zipJudge = func(context.Context) (control.ImageBuildCatalog, rootLookup, error) {
		return f.book, func(string, string) (nodestorage.Root, bool) { return f.root, true }, nil
	}
	return f
}

func (f *zipSinkFixture) folder(body []byte) *imagebuild.Folder {
	f.t.Helper()
	path := filepath.Join(f.t.TempDir(), "context.zip")
	if err := os.WriteFile(path, body, 0o600); err != nil {
		f.t.Fatal(err)
	}
	folder, err := imagebuild.ZIPFolder(path)
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { _ = folder.Close() })
	return folder
}

func (f *zipSinkFixture) open(id string, folder *imagebuild.Folder) (*zipSink, error) {
	q := userauth.FolderBuildBegin{Tenant: "tenant-a", ID: id, Context: "source", Node: "node-a"}
	return f.r.openZIPSink(context.Background(), access.Session{User: "alice"}, q, f.place, folder.List)
}

func (f *zipSinkFixture) send(sink *zipSink, folder *imagebuild.Folder) {
	f.t.Helper()
	if err := folder.Pieces(sink.Needs(), sink.Piece); err != nil {
		f.t.Fatal(err)
	}
}

// left reports the record, the root pin and the folder store of a send.
func (f *zipSinkFixture) left(plan imagebuild.ZIPSavePlan) (record, pin, store bool) {
	f.t.Helper()
	_, record, _, err := imagebuild.StoredZIPSave(f.r.reports, f.ref, plan.Tenant, plan.ID)
	if err != nil {
		f.t.Fatal(err)
	}
	_, pin, err = f.r.nodeRoots.RecordedPin(f.ref, zipSaveConsumer(plan))
	if err != nil {
		f.t.Fatal(err)
	}
	dir, err := imagebuild.FolderStoreDir(filepath.Join(f.root.Definition.Path, "folders"), plan.Tenant, zipStoreKey(plan.Context, plan.ID))
	if err != nil {
		f.t.Fatal(err)
	}
	_, err = os.Stat(dir)
	return record, pin, err == nil
}

func contextZIPBytes(t *testing.T, dockerfile string) []byte {
	t.Helper()
	var body bytes.Buffer
	writer := zip.NewWriter(&body)
	entry, err := writer.Create("Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write([]byte(dockerfile)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return body.Bytes()
}

func TestZIPSinkRefusedFileLeavesNothing(t *testing.T) {
	f := newZIPSinkFixture(t)
	folder := f.folder([]byte("not a zip"))
	sink, err := f.open("bad", folder)
	if err != nil {
		t.Fatal(err)
	}
	defer sink.Close()
	f.send(sink, folder)
	if _, err := sink.Commit(); !errors.Is(err, userauth.ErrContextZIP) {
		t.Fatal("refusal", err)
	}
	if record, pin, store := f.left(sink.plan); record || pin || store {
		t.Fatal("left behind", record, pin, store)
	}
	var files []string
	_ = filepath.Walk(f.root.Definition.Path, func(path string, info os.FileInfo, err error) error {
		if err == nil && info.Mode().IsRegular() {
			files = append(files, path)
		}
		return nil
	})
	if len(files) != 0 {
		t.Fatal("files left", files)
	}
}

func TestZIPSinkKeptSendAsksForNothingAndReportsOutdatedEvidence(t *testing.T) {
	f := newZIPSinkFixture(t)
	folder := f.folder(contextZIPBytes(t, "FROM scratch\n"))
	first, err := f.open("one", folder)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.open("one", folder); !errors.Is(err, imagebuild.ErrFolderBusy) {
		t.Fatal("the ID is being sent", err)
	}
	f.send(first, folder)
	saved, err := first.Commit()
	first.Close()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, store := f.left(saved.Plan); store {
		t.Fatal("the folder store keeps a second copy")
	}
	again, err := f.open("one", folder)
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Needs()) != 0 {
		t.Fatal("bytes asked for again")
	}
	repeated, err := again.Commit()
	again.Close()
	if err != nil || repeated.Plan != saved.Plan {
		t.Fatal("evidence", err)
	}
	if _, err := f.open("one", f.folder(contextZIPBytes(t, "FROM busybox\n"))); !errors.Is(err, userauth.ErrUploadIDUsed) {
		t.Fatal("another file", err)
	}
	f.book.Contexts[0].Revision = 2
	if _, err := f.open("one", folder); !errors.Is(err, userauth.ErrUploadStale) {
		t.Fatal("outdated evidence", err)
	}
}

func TestZIPSinkPlansAnOutdatedIncompleteSaveAnew(t *testing.T) {
	f := newZIPSinkFixture(t)
	folder := f.folder(contextZIPBytes(t, "FROM scratch\n"))
	first, err := f.open("one", folder)
	if err != nil {
		t.Fatal(err)
	}
	old := first.plan
	first.Close()
	f.book.Contexts[0].Revision = 2
	second, err := f.open("one", folder)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if second.plan.ContextRevision != 2 {
		t.Fatal("the old plan is used")
	}
	if _, pin, _ := f.left(old); pin {
		t.Fatal("the old plan's pin stays")
	}
	f.send(second, folder)
	if _, err := second.Commit(); err != nil {
		t.Fatal(err)
	}
}

func TestZIPSaveDoesNotHoldTheGateAndIsNotCollected(t *testing.T) {
	f := newZIPSinkFixture(t)
	folder := f.folder(contextZIPBytes(t, "FROM scratch\n"))
	sink, err := f.open("slow", folder)
	if err != nil {
		t.Fatal(err)
	}
	defer sink.Close()
	f.send(sink, folder)
	saving, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	f.r.imageBuild.zipSaving = func() { close(saving); <-release }
	go func() {
		_, err := sink.Commit()
		done <- err
	}()
	<-saving
	if !f.r.imageBuild.mu.TryLock() {
		close(release)
		t.Fatal("the save holds the image build gate")
	}
	err = f.r.collectImageBuildZIPPartials(context.Background(), f.book.Contexts[0])
	f.r.imageBuild.mu.Unlock()
	record, pin, _ := f.left(sink.plan)
	close(release)
	if err := errors.Join(err, <-done); err != nil {
		t.Fatal(err)
	}
	if !record || !pin {
		t.Fatal("collected while saving")
	}
}

func TestZIPSinkCollectsAnExpiredIncompleteSave(t *testing.T) {
	f := newZIPSinkFixture(t)
	ctx := context.Background()
	plan := imagebuild.ZIPSavePlan{Schema: 1, Tenant: "tenant-a", Context: "source", ID: "old", Creator: "alice", Root: f.ref, ContextRevision: 1, PolicyRevision: 1, Dockerfile: "Dockerfile", ExpandedLimit: 1 << 20, Length: 10, Digest: sha256.Sum256([]byte("original")), CreatedAt: 100, ExpiresAt: 1000}
	pin, err := f.r.retainBuildRoot(ctx, f.ref, f.root, zipSaveConsumer(plan))
	if err != nil {
		t.Fatal(err)
	}
	defer pin.Directory.Close()
	spool, err := imagebuild.OpenSpool(pin.Directory.FD(), f.ref, f.r.reports)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(spool.PlanZIP(plan), spool.Close()); err != nil {
		t.Fatal(err)
	}
	// Pieces of a send that was abandoned part way.
	dir, err := imagebuild.FolderStoreDir(folderStoreBase(pin), plan.Tenant, zipStoreKey(plan.Context, plan.ID))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "partial"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "partial", "piece"), []byte("orig"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, store := f.left(plan); !store {
		t.Fatal("no pieces to collect")
	}
	if err := f.r.collectImageBuildZIPPartials(ctx, f.book.Contexts[0]); err != nil {
		t.Fatal(err)
	}
	if record, pinned, store := f.left(plan); record || pinned || store {
		t.Fatal("left behind", record, pinned, store)
	}
}
