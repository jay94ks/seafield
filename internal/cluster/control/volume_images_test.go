// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/nodestorage"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

func (f *nodeStorageFixture) imagesDefaultRoot() nodestorage.Root {
	f.t.Helper()
	d := nodestorage.DefaultDefinition("node-a", f.p.TrustRoot, "/var/lib/sfc-storage")
	f.report(NodeStorageReport{Action: "default", Default: &d}, f.node, state.Applied)
	r, _ := f.defaultRoot()
	fact := nodestorage.RootFact{Schema: 1, Root: r.Reference(f.p.Cluster), Directory: nodestorage.Directory{Filesystem: "ext4", FilesystemPath: "/sfc-storage", UUID: [16]byte{1}, HandleType: 1, Handle: bytes.Repeat([]byte{5}, 8), Inode: 5, DeviceMajor: 8, DeviceMinor: 1, Boot: [32]byte{1}, Namespace: [32]byte{2}, MountID: 3}}
	fact.Signature = ed25519.Sign(f.node, nodestorage.RootFactBytes(fact))
	f.report(NodeStorageReport{Action: "registered", Expected: r.Revision, Ready: &fact}, f.node, state.Applied)
	r, _ = f.defaultRoot()
	return r
}

func (f *nodeStorageFixture) imagesReady(r nodestorage.Root, scope volumes.Scope) volumes.NativeReady {
	f.t.Helper()
	dir := r.Attestation.Directory
	dir.Handle, dir.Inode = bytes.Repeat([]byte{9}, 8), 9
	dir.FilesystemPath += "/" + volumes.ClusterImagesDirectory + "/blobs-1"
	fixed := &nodestorage.FixedDirectory{Root: *r.Attestation, RootDirectory: r.Attestation.Directory, Path: volumes.ClusterImagesPath(r.Definition.Path, scope), Directory: dir}
	ready := volumes.NativeReady{Schema: 1, Spec: volumes.ClusterImagesSpec(scope, f.p.TrustRoot), Generation: scope.Generation, Owner: volumes.Owner{Node: "node-a", Key: f.p.TrustRoot, Native: volumes.ClusterImagesNativeName(scope)}, Fixed: fixed}
	ready.Signature = ed25519.Sign(f.node, volumes.NativeReadyBytes(ready))
	if err := ready.Verify(); err != nil {
		f.t.Fatal(err)
	}
	return ready
}

func (f *nodeStorageFixture) imagesReport(r VolumeImagesReport, private ed25519.PrivateKey, want state.Code) {
	f.t.Helper()
	r.Operation, r.Schema, r.Epoch, r.RootRevision, r.At = volumeImagesOperation, 1, f.s.ModuleEpoch(), f.s.Object(VolumesKey).Revision, 2
	r.Signature = ed25519.Sign(private, VolumeImagesReportBytes(r))
	raw, _ := json.Marshal(r)
	cmd, err := f.p.ResolveVolumeImagesReport(f.s, [32]byte(private.Public().(ed25519.PublicKey)), raw)
	if want == state.Forbidden && err != nil {
		return
	}
	if err != nil {
		f.t.Fatal("resolve", r.Action, err)
	}
	n, result, err := state.ApplyAdmitted(f.s, f.s.Index()+1, cmd, f.p.Validate, f.p.Reduce, f.p.AdmitModule)
	if err != nil || result.Code != want {
		f.t.Fatal("images report", r.Action, result.Code, want, err)
	}
	f.s = n
}

func (f *nodeStorageFixture) imagesStore(scope volumes.Scope) (registeredVolume, bool) {
	f.t.Helper()
	v, err := f.p.Volumes(f.s)
	if err != nil {
		f.t.Fatal(err)
	}
	e, ok := v.entries[volumeKey(scope)]
	return e, ok
}

// A server's cluster image store is created, grown and removed only by that
// server's node reports, and it is counted on its default root.
func TestClusterImagesStoreLifecycle(t *testing.T) {
	f := newNodeStorageFixture(t)
	root := f.imagesDefaultRoot()
	scope := volumes.Scope{Cluster: f.p.Cluster, Images: "node-a", ID: "blobs", Generation: 1}
	if scope.Key() != "@cluster/@images/node-a/blobs" {
		t.Fatal(scope.Key())
	}
	ready := f.imagesReady(root, scope)

	// A person cannot create it through create-volume.
	f.apply("admin", "create-volume", 0, ready, state.Forbidden)
	// Another key cannot report for node-a.
	f.imagesReport(VolumeImagesReport{Action: "ready", Scope: scope, CapacityBytes: 1 << 20, Ready: &ready}, f.manager, state.Forbidden)

	limit := uint64(4 << 20)
	f.apply("admin", "set-node-storage-policy", root.Revision, NodeStoragePolicy{Node: "node-a", ID: nodestorage.DefaultRootID, CapacityBytes: &limit}, state.Applied)
	root, _ = f.defaultRoot()
	// Only a server with merging on makes its store; the node is told why.
	if why := f.p.ClusterImagesReadyRefusal(f.s, scope, ready, 2<<20); why != "image merging is off for node-a" {
		t.Fatal("refusal reason", why)
	}
	f.imagesReport(VolumeImagesReport{Action: "ready", Scope: scope, CapacityBytes: 2 << 20, Ready: &ready}, f.node, state.ConditionFailed)
	f.apply("admin", ImageMergeAction, 0, ImageMergeChange{Node: "node-a", Enabled: true}, state.Applied)
	// The limit was set after the fact was signed; the attestation stays.
	f.imagesReport(VolumeImagesReport{Action: "ready", Scope: scope, CapacityBytes: 8 << 20, Ready: &ready}, f.node, state.ConditionFailed)
	if why := f.p.ClusterImagesReadyRefusal(f.s, scope, ready, 8<<20); why != "the storage root node-a/default has no room left" {
		t.Fatal("refusal reason", why)
	}
	if why := f.p.ClusterImagesReadyRefusal(f.s, scope, ready, 0); why != "" {
		t.Fatal("an empty store is refused", why)
	}
	f.imagesReport(VolumeImagesReport{Action: "ready", Scope: scope, CapacityBytes: 1 << 20, Ready: &ready}, f.node, state.Applied)
	if why := f.p.ClusterImagesReadyRefusal(f.s, scope, ready, 0); why != "the book already has "+scope.Key() {
		t.Fatal("refusal reason", why)
	}
	e, ok := f.imagesStore(scope)
	if !ok || e.CapacityBytes != 1<<20 || !e.State.Scope().ClusterImages() {
		t.Fatal("store missing", ok, e.CapacityBytes)
	}
	v, _ := f.p.Volumes(f.s)
	if held, _ := reservedOnRoot(v, root.Reference(f.p.Cluster)); held != 1<<20 {
		t.Fatal("default root does not count the store", held)
	}
	second := scope
	second.ID = "other"
	f.imagesReport(VolumeImagesReport{Action: "ready", Scope: second, CapacityBytes: 1 << 20, Ready: &ready}, f.node, state.Forbidden)

	// Grow only, within the root limit.
	f.imagesReport(VolumeImagesReport{Action: "resize", Scope: scope, CapacityBytes: 5 << 20}, f.node, state.ConditionFailed)
	// Off stops growth; the store stays.
	f.apply("admin", ImageMergeAction, 1, ImageMergeChange{Node: "node-a"}, state.Applied)
	f.imagesReport(VolumeImagesReport{Action: "resize", Scope: scope, CapacityBytes: 2 << 20}, f.node, state.ConditionFailed)
	f.apply("admin", ImageMergeAction, 2, ImageMergeChange{Node: "node-a", Enabled: true}, state.Applied)
	f.imagesReport(VolumeImagesReport{Action: "resize", Scope: scope, CapacityBytes: 1 << 20}, f.node, state.ConditionFailed)
	f.imagesReport(VolumeImagesReport{Action: "resize", Scope: scope, CapacityBytes: 3 << 20}, f.node, state.Applied)
	if e, _ = f.imagesStore(scope); e.CapacityBytes != 3<<20 {
		t.Fatal("resize", e.CapacityBytes)
	}

	// No person moves or acquires it.
	f.apply("admin", "acquire-volume", 1, VolumeAcquire{scope, "writer", 1, true}, state.Forbidden)

	gone := volumes.NativeRemoved{Schema: 1, Scope: scope, Owner: ready.Owner, Key: volumes.ClusterImagesNativeKey(scope), Generation: 1, DeleteRevision: 1}
	gone.Signature = ed25519.Sign(f.node, volumes.NativeRemovedBytes(gone))
	f.imagesReport(VolumeImagesReport{Action: "removed", Scope: scope, Gone: &gone}, f.node, state.Applied)
	if _, ok = f.imagesStore(scope); ok {
		t.Fatal("store not removed")
	}
	f.imagesReport(VolumeImagesReport{Action: "removed", Scope: scope, Gone: &gone}, f.node, state.ConditionFailed)
}

// The node reports its store ready with no reservation; a default root with
// a capacity limit takes it, and the first merge asks for room.
func TestClusterImagesStoreStartsEmptyOnALimitedRoot(t *testing.T) {
	f := newNodeStorageFixture(t)
	root := f.imagesDefaultRoot()
	scope := volumes.Scope{Cluster: f.p.Cluster, Images: "node-a", ID: "blobs", Generation: 1}
	ready := f.imagesReady(root, scope)
	limit := uint64(4 << 20)
	f.apply("admin", "set-node-storage-policy", root.Revision, NodeStoragePolicy{Node: "node-a", ID: nodestorage.DefaultRootID, CapacityBytes: &limit}, state.Applied)
	f.apply("admin", ImageMergeAction, 0, ImageMergeChange{Node: "node-a", Enabled: true}, state.Applied)
	f.imagesReport(VolumeImagesReport{Action: "ready", Scope: scope, Ready: &ready}, f.node, state.Applied)
	if e, ok := f.imagesStore(scope); !ok || e.CapacityBytes != 0 {
		t.Fatal("empty store", ok, e.CapacityBytes)
	}
	f.imagesReport(VolumeImagesReport{Action: "resize", Scope: scope, CapacityBytes: 8 << 20}, f.node, state.ConditionFailed)
	f.imagesReport(VolumeImagesReport{Action: "resize", Scope: scope, CapacityBytes: 2 << 20}, f.node, state.Applied)
}

// A server with an original-storage limit still makes its store: the store
// is no tenant's original volume and starts with no reservation.
func TestClusterImagesStoreUnderAnOriginalLimit(t *testing.T) {
	f := newNodeStorageFixture(t)
	root := f.imagesDefaultRoot()
	scope := volumes.Scope{Cluster: f.p.Cluster, Images: "node-a", ID: "blobs", Generation: 1}
	ready := f.imagesReady(root, scope)
	f.apply("admin", "set-volume-backup-limit", 0, VolumeBackupLimit{Node: "node-a", Bytes: 64 << 20, Count: 8, StagingBytes: 64 << 20, StagingCount: 2, Original: &OriginalVolumeLimit{Bytes: 64 << 20, Count: 8}}, state.Applied)
	f.apply("admin", ImageMergeAction, 0, ImageMergeChange{Node: "node-a", Enabled: true}, state.Applied)
	if why := f.p.ClusterImagesReadyRefusal(f.s, scope, ready, 0); why != "" {
		t.Fatal("refusal reason", why)
	}
	f.imagesReport(VolumeImagesReport{Action: "ready", Scope: scope, Ready: &ready}, f.node, state.Applied)
	// Growing it is the root's business, not the original limit's.
	f.imagesReport(VolumeImagesReport{Action: "resize", Scope: scope, CapacityBytes: 256 << 20}, f.node, state.Applied)
}
